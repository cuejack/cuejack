// Package safehttp makes the daemon's outbound https requests to addresses
// that a remote caller names: a client's metadata document and
// a channel plugin's push target. The checks: https only, no redirect, the URL's host a
// public name or a public literal address, and the TLS name the URL's host.
// With an environment proxy the request goes through it and the proxy
// resolves the name; without one, each connection's address is checked
// when it is made (after DNS, so a name that resolves again to a private
// address is refused too).
package safehttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Client makes the requests. The zero value uses the environment proxy
// (HTTPS_PROXY, NO_PROXY) and the system roots.
type Client struct {
	// Proxy picks the proxy of a request; nil is http.ProxyFromEnvironment.
	Proxy func(*http.Request) (*url.URL, error)
	// Roots replaces the system roots (tests).
	Roots *x509.CertPool
}

// Response is what a request got: its status and at most the body limit
// of its body.
type Response struct {
	Status int
	Body   []byte
}

// The classes of a failed request.
const (
	InvalidDestination = "invalid_destination" // not https, or a host or address that is not public
	Timeout            = "timeout"
	ConnectionFailed   = "connection_failed" // DNS, connect, proxy or a broken answer
	TLSFailed          = "tls_error"         // the TLS handshake or the certificate failed
	TooLarge           = "too_large"         // the body exceeds the limit
)

// Error is a failed request: its class only. Go's own error
// names the full URL, which can be a capability (a webhook secret in its
// path), so neither it nor the URL is kept.
type Error struct{ Class string }

func (e *Error) Error() string    { return "the https request failed: " + e.Class }
func (e *Error) Describe() string { return e.Error() }

// Timeout reports the timeout class, as net.Error does.
func (e *Error) Timeout() bool { return e.Class == Timeout }

// errNotPublic marks a connection the dialer refused: the address a name
// resolved to is not public.
var errNotPublic = errors.New("the address is not public")

// classify is the class of a failed request or body read; handshake says
// that a TLS handshake failed on the way (the transport's own report of
// it, whatever its error type: a certificate, an alert, a version).
func classify(err error, handshake bool) *Error {
	var timeout interface{ Timeout() bool }
	switch {
	case errors.Is(err, errNotPublic):
		return &Error{Class: InvalidDestination}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return &Error{Class: Timeout}
	case handshake:
		return &Error{Class: TLSFailed}
	}
	return &Error{Class: ConnectionFailed}
}

// Do sends req, whose URL must be https with a public host, within
// timeout, and reads at most limit bytes of the response body (more is an
// error). A redirect is returned as it is, never followed. Every error is
// an *Error. When the answer's head arrived, the Response has its status
// even with an error of its body (too large, broken): a caller that needs
// only the status reads it there.
func (c Client) Do(req *http.Request, timeout time.Duration, limit int64) (Response, error) {
	if req.URL.Scheme != "https" || CheckHost(req.URL.Hostname()) != nil {
		return Response{}, &Error{Class: InvalidDestination}
	}
	ctx, cancel := context.WithTimeout(req.Context(), timeout)
	defer cancel()
	req = req.WithContext(ctx)
	proxy := c.Proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	via, err := proxy(req)
	if err != nil {
		return Response{}, &Error{Class: ConnectionFailed}
	}
	dialer := &net.Dialer{Timeout: timeout}
	if via == nil {
		dialer.Control = func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if a, err := netip.ParseAddr(host); err != nil || !Dialable(a) {
				return errNotPublic
			}
			return nil
		}
	}
	tr := &http.Transport{Proxy: http.ProxyURL(via), DialContext: dialer.DialContext, TLSHandshakeTimeout: timeout,
		ResponseHeaderTimeout: timeout, MaxResponseHeaderBytes: 16 << 10, DisableKeepAlives: true}
	if c.Roots != nil {
		tr.TLSClientConfig = &tls.Config{RootCAs: c.Roots}
	}
	hc := &http.Client{Transport: tr, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var handshake atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err != nil {
				handshake.Store(true)
			}
		},
	}))
	resp, err := hc.Do(req)
	if err != nil {
		return Response{}, classify(err, handshake.Load())
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Response{Status: resp.StatusCode}, classify(err, false)
	}
	if int64(len(body)) > limit {
		return Response{Status: resp.StatusCode}, &Error{Class: TooLarge}
	}
	return Response{Status: resp.StatusCode, Body: body}, nil
}

// fakeIP is the RFC 2544 benchmark range, the conventional address pool
// of a local proxy in TUN fake-IP mode (Clash, sing-box): the system
// resolver answers a name with such an address and the proxy connects to
// the real host by name. No real host has one, so a resolved address in
// it is allowed; a literal one in a URL is not (Public refuses it).
var fakeIP = netip.MustParsePrefix("198.18.0.0/15")

// Dialable reports whether a resolved address may be connected to without
// a proxy: a public one or a fake-IP one.
func Dialable(a netip.Addr) bool { return Public(a) || fakeIP.Contains(a.Unmap()) }

// CheckHost refuses a URL host that is not public before any
// connection. A host that is not ASCII is refused first: net/http maps
// it with IDNA after this check, so a Unicode spelling (fullwidth letters,
// an ideographic full stop) could become a local name. The host is then
// normalized once (lower case, one trailing dot
// removed) and then refused when it is a literal address that is not
// public, or a name that is local by form (localhost, a single label, a
// local or internal suffix) or whose last label does not start with a
// letter (no top-level domain does; "127.1" or "0x7f.1" may be read as an
// address by a resolver). Through a proxy this is the only check, as the
// proxy resolves the name.
func CheckHost(host string) error {
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 {
			return fmt.Errorf("the host %q is not ASCII", host)
		}
	}
	name := Host(host)
	if a, err := netip.ParseAddr(name); err == nil {
		if !Public(a) {
			return fmt.Errorf("the address %s is not public", host)
		}
		return nil
	}
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 || dot == len(name)-1 || name[dot+1] < 'a' || name[dot+1] > 'z' {
		return fmt.Errorf("the host %q is not public", host)
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".localdomain", ".lan", ".home.arpa"} {
		if strings.HasSuffix(name, suffix) {
			return fmt.Errorf("the host %q is not public", host)
		}
	}
	return nil
}

// Host is a URL host in the form CheckHost judges: lower case, one
// trailing dot removed.
func Host(host string) string { return strings.TrimSuffix(strings.ToLower(host), ".") }

// nonPublic are the special-purpose ranges no request may reach, beyond
// what netip's predicates name.
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

// Public reports whether a is a public unicast address. An IPv4-mapped
// IPv6 address is judged as its IPv4 address.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
