package federation

import (
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Bounds of direct addresses.
const (
	// MaxAddress is the most bytes of one address.
	MaxAddress = 200
	// MaxAddresses is the most addresses of one machine from one source.
	MaxAddresses = 8
)

// An Address is one direct address of a machine: the WebSocket origin
// of its direct listener, as its owner's proxy serves it.
type Address struct {
	// URL is the normalized form, wss://host[:port] (ws:// only for a
	// loopback host).
	URL string
	// Host is host[:port] in lower case: the route's name in the record
	// and the log, and the key of the route memory.
	Host string
	// Dial, when valid, is the IP address that a typed address connects
	// to in place of its name. A learned address never has one.
	Dial netip.Addr
	// Hints are the IPs that the machine says its name resolves to on
	// its side, at most MaxHints.
	Hints []netip.Addr
}

// String is the address as the owner sees it: the URL, and its dial IP
// after it.
func (a Address) String() string {
	if a.Dial.IsValid() {
		return a.URL + " (dial " + a.Dial.String() + ")"
	}
	return a.URL
}

// dialAddr is ip:port of a pinned address: the dial IP and the address's
// port, 443 without one (only wss:// has a pin).
func (a Address) dialAddr() string {
	port := 443
	if u, err := url.Parse("//" + a.Host); err == nil && u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	return netip.AddrPortFrom(a.Dial, uint16(port)).String()
}

// A TypedAddress is one address that the owner typed for a paired
// machine, as stored: the address's text and, when set, the text of the
// IP to dial.
type TypedAddress struct {
	URL  string `json:"url"`
	Dial string `json:"dial,omitempty"`
}

// ErrDial: a text is not an IP address to dial.
var ErrDial = errors.New("federation: not an IP address to dial")

// MaxDial is the most bytes of a dial IP's text.
const MaxDial = 45

// ParseDial reads the IP address that a typed address dials. The
// result's String is the stored form: lower case, IPv6 compressed.
func ParseDial(s string) (netip.Addr, error) {
	if s == "" || len(s) > MaxDial {
		return netip.Addr{}, ErrDial
	}
	ip, err := netip.ParseAddr(s)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.IsUnspecified() || ip.IsMulticast() ||
		(ip.Is6() && ip.IsLinkLocalUnicast()) {
		return netip.Addr{}, ErrDial
	}
	return ip, nil
}

// MaxHints is the most dial hints of one name.
const MaxHints = 4

// ParseHint reads one dial hint: ParseDial's rules, and no loopback
// address, which is the advertising machine's own.
func ParseHint(s string) (netip.Addr, error) {
	ip, err := ParseDial(s)
	if err != nil || ip.IsLoopback() {
		return netip.Addr{}, ErrDial
	}
	return ip, nil
}

// ParseTyped reads a typed address with its dial IP: ParseAddress of
// URL, and ParseDial of Dial when it is set. Only a wss:// address can
// have a dial IP: a ws:// one is plain text and loopback only.
func ParseTyped(t TypedAddress) (Address, error) {
	a, err := ParseAddress(t.URL)
	if err != nil || t.Dial == "" {
		return a, err
	}
	if !strings.HasPrefix(a.URL, "wss://") {
		return Address{}, ErrDial
	}
	if a.Dial, err = ParseDial(t.Dial); err != nil {
		return Address{}, err
	}
	return a, nil
}

// ErrAddress: a text is not a direct address.
var ErrAddress = errors.New("federation: not a direct address (wss://host[:port])")

// ParseAddress reads one direct address: wss://host[:port] of at most
// MaxAddress bytes, without userinfo, path, query or fragment; ws:// only
// for a loopback host. The host is a DNS name or an IP address, an IPv6
// address in brackets. The result is in lower case, without the port 443
// of wss. The cases of testdata/addresses.json hold for this parser and
// for the phone's.
func ParseAddress(s string) (Address, error) {
	if len(s) > MaxAddress {
		return Address{}, ErrAddress
	}
	// ASCII only, checked on the bytes before any case conversion: the
	// Unicode lower case of U+212A is "k" and of U+0130 is "i", and such
	// a text is not the name it then reads as.
	for i := range len(s) {
		if s[i] >= 0x80 {
			return Address{}, ErrAddress
		}
	}
	scheme, rest, ok := strings.Cut(s, "://")
	scheme = strings.ToLower(scheme)
	if !ok || (scheme != "wss" && scheme != "ws") || rest == "" || strings.ContainsAny(rest, "/?#@\\ ") {
		return Address{}, ErrAddress
	}
	u, err := url.Parse(scheme + "://" + rest)
	if err != nil || u.Host != rest {
		return Address{}, ErrAddress
	}
	name := strings.ToLower(u.Hostname())
	// An IPv6 address has its brackets: without them "::1:7777" would
	// read as the address ::1 and a port.
	if !hostName(name) || (strings.Contains(name, ":") && !strings.HasPrefix(rest, "[")) {
		return Address{}, ErrAddress
	}
	port := u.Port()
	if port == "" && strings.HasSuffix(rest, ":") {
		return Address{}, ErrAddress
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return Address{}, ErrAddress
		}
	}
	if scheme == "ws" && !loopback(name) {
		return Address{}, ErrAddress
	}
	host := strings.ToLower(rest)
	if scheme == "wss" {
		host = strings.TrimSuffix(host, ":443")
	}
	return Address{URL: scheme + "://" + host, Host: host}, nil
}

// hostName says whether name (lower case, an IPv6 address without its
// brackets) is an IP address or has the letters of a DNS name.
func hostName(name string) bool {
	if name == "" {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return true
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

// loopback says whether name is localhost or a loopback IP address.
func loopback(name string) bool {
	if name == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(name)
	return err == nil && ip.IsLoopback()
}

// Routes is what a machine advertises in its health, from the https Host
// names its running direct listener accepts. cut is how many more than
// MaxAddresses there were.
func Routes(hosts []string) (routes []string, cut int) {
	seen := map[string]bool{}
	for _, h := range hosts {
		a, err := ParseAddress("wss://" + h)
		if err != nil || seen[a.URL] || loopback(strings.ToLower(hostOnly(a.Host))) {
			continue
		}
		seen[a.URL] = true
		if len(routes) == MaxAddresses {
			cut++
			continue
		}
		routes = append(routes, a.URL)
	}
	return routes, cut
}

// hostOnly is host[:port] without the port and an IPv6 address's
// brackets.
func hostOnly(host string) string {
	u, err := url.Parse("//" + host)
	if err != nil {
		return host
	}
	return u.Hostname()
}

// Addresses is the direct addresses that A knows of one paired machine,
// in memory: the set that the machine's newest health answer named.
type Addresses struct {
	mu      sync.Mutex
	learned []Address
	// last is the host of the last direct channel that a race won.
	last string
}

// Learn replaces the learned set with the routes and dial hints of a
// health answer. hints maps a route's text to the IPs of its name on the
// machine.
func (a *Addresses) Learn(routes []string, hints map[string][]string) {
	var set []Address
	seen := map[string]bool{}
	for _, r := range routes {
		addr, err := ParseAddress(r)
		if err != nil || seen[addr.URL] {
			continue
		}
		seen[addr.URL] = true
		for _, h := range hints[r] {
			if !strings.HasPrefix(addr.URL, "wss://") {
				break
			}
			if len(addr.Hints) == MaxHints {
				break
			}
			if ip, err := ParseHint(h); err == nil && !slices.Contains(addr.Hints, ip) {
				addr.Hints = append(addr.Hints, ip)
			}
		}
		if set = append(set, addr); len(set) == MaxAddresses {
			break
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.learned = set
}

// Unusable is the URL texts of the entries of typed that ParseTyped
// refuses: a text that an earlier parser stored and this one refuses (an
// IPv6 address without brackets). Candidates skips them; the owner sees
// them marked and can remove them by their stored text.
func Unusable(typed []TypedAddress) []string {
	var out []string
	for _, t := range typed {
		if _, err := ParseTyped(t); err != nil {
			out = append(out, t.URL)
		}
	}
	return out
}

// Candidates is the addresses a race tries, in order: typed, the
// addresses that the owner typed for the machine, then the learned set.
// A host is in the list once, at its first place: the race keys a route
// on its host, so every candidate in the list is one the race can run.
func (a *Addresses) Candidates(typed []TypedAddress) []Address {
	var out []Address
	at := map[string]int{}
	add := func(addr Address) {
		i, ok := at[addr.Host]
		if !ok {
			at[addr.Host] = len(out)
			out = append(out, addr)
			return
		}
		if !out[i].Dial.IsValid() && out[i].Hints == nil && strings.HasPrefix(out[i].URL, "wss://") {
			out[i].Hints = addr.Hints
		}
	}
	for _, t := range typed {
		if addr, err := ParseTyped(t); err == nil {
			add(addr)
		}
	}
	if a == nil {
		return out
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, addr := range a.learned {
		if addr.Host == a.last {
			add(addr)
		}
	}
	for _, addr := range a.learned {
		add(addr)
	}
	return out
}

// Learned is the learned set's URLs, in the machine's order.
func (a *Addresses) Learned() []string {
	out := []string{}
	if a == nil {
		return out
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, addr := range a.learned {
		out = append(out, addr.URL)
	}
	return out
}

// won notes the host of a direct channel that a race won.
func (a *Addresses) won(host string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.last = host
}
