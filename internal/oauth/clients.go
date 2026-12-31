package oauth

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/safehttp"
)

// A client is who asks for a grant: a Client ID Metadata Document's (its
// client_id is the document's https URL) or a registered one (RFC 7591).
// Every client is public: no secret, PKCE instead.
type client struct {
	ID        string
	Name      string
	Host      string
	Redirects []string
}

const (
	// dcrPrefix starts a registered client's id. The id carries the
	// registration itself (name and redirect addresses), so nothing is
	// stored: registration is open to anyone, as RFC 7591 allows, and a
	// stored copy would add no check.
	dcrPrefix    = "cjd_"
	maxClientID  = 2048
	maxRedirects = 8
	maxName      = 80
	// Fetch bounds of a metadata document (phase2-remote §6).
	fetchTimeout = 5 * time.Second
	maxDocument  = 64 << 10
	maxFetches   = 4
	cacheFor     = 10 * time.Minute
	maxCached    = 64
)

type registration struct {
	Name      string   `json:"n"`
	Redirects []string `json:"r"`
}

// register is the RFC 7591 registration endpoint.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, oauthError("invalid_request", "POST only"))
		return
	}
	var in struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
		GrantTypes   []string `json:"grant_types"`
		Response     []string `json:"response_types"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxForm)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_client_metadata", "the body must be a JSON object"))
		return
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			writeJSON(w, http.StatusBadRequest, oauthError("invalid_client_metadata", "grant_types may hold only authorization_code and refresh_token"))
			return
		}
	}
	for _, t := range in.Response {
		if t != "code" {
			writeJSON(w, http.StatusBadRequest, oauthError("invalid_client_metadata", "response_types may hold only code"))
			return
		}
	}
	if err := checkRedirects(in.RedirectURIs); err != nil {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_redirect_uri", err.Error()))
		return
	}
	name := cleanName(in.ClientName)
	raw, _ := json.Marshal(registration{Name: name, Redirects: in.RedirectURIs})
	id := dcrPrefix + base64.RawURLEncoding.EncodeToString(raw)
	if len(id) > maxClientID {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_client_metadata", "the registration is too long"))
		return
	}
	// Only public clients: a requested secret method is replaced by none
	// (RFC 7591 §3.2.1 lets the server substitute).
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                name,
		"redirect_uris":              in.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

// checkRedirects accepts 1 to 8 absolute redirect addresses without a
// fragment: https, or http to a loopback host (a native client).
func checkRedirects(list []string) error {
	if len(list) == 0 || len(list) > maxRedirects {
		return fmt.Errorf("give 1 to %d redirect_uris", maxRedirects)
	}
	for _, v := range list {
		u, err := url.Parse(v)
		switch {
		case err != nil || len(v) > 512 || u.Host == "" || u.Fragment != "" || u.User != nil:
			return fmt.Errorf("redirect_uri %q is not an absolute URL without a fragment", v)
		case u.Scheme == "https":
		case u.Scheme == "http" && loopbackHost(u.Hostname()):
		default:
			return fmt.Errorf("redirect_uri %q must use https (http only to a loopback host)", v)
		}
	}
	return nil
}

func loopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

// cleanName is a client's display name: one line of at most 80 bytes of
// printable text.
func cleanName(v string) string {
	var b strings.Builder
	for _, c := range strings.TrimSpace(v) {
		if c < 0x20 || c == 0x7f || (c >= 0x80 && c < 0xa0) || c == ' ' || c == ' ' {
			continue
		}
		if b.Len()+len(string(c)) > maxName {
			break
		}
		b.WriteRune(c)
	}
	return b.String()
}

// resolveClient reads a client by its id: a registered one from the id
// itself, a metadata document's by fetching it.
func (s *Server) resolveClient(ctx context.Context, id string) (client, error) {
	switch {
	case len(id) > maxClientID || id == "":
		return client{}, errors.New("the client_id is not known")
	case strings.HasPrefix(id, dcrPrefix):
		raw, err := base64.RawURLEncoding.DecodeString(id[len(dcrPrefix):])
		var reg registration
		if err != nil || json.Unmarshal(raw, &reg) != nil || checkRedirects(reg.Redirects) != nil {
			return client{}, errors.New("the client_id is not one this server registered")
		}
		u, _ := url.Parse(reg.Redirects[0])
		c := client{ID: id, Name: cleanName(reg.Name), Host: u.Hostname(), Redirects: reg.Redirects}
		if c.Name == "" {
			c.Name = c.Host
		}
		return c, nil
	case strings.HasPrefix(id, "https://"):
		return s.clients.get(ctx, id, s.fetch)
	}
	return client{}, errors.New("the client_id is neither a registered id nor an https metadata document URL")
}

// clientCache keeps fetched metadata documents for cacheFor, and bounds
// the fetches that run at once.
type clientCache struct {
	mu    sync.Mutex
	docs  map[string]cachedClient
	slots chan struct{}
	once  sync.Once
}

type cachedClient struct {
	c       client
	fetched time.Time
}

func (cc *clientCache) get(ctx context.Context, id string, fetch func(context.Context, string) ([]byte, error)) (client, error) {
	cc.once.Do(func() { cc.slots = make(chan struct{}, maxFetches) })
	cc.mu.Lock()
	if v, ok := cc.docs[id]; ok && time.Since(v.fetched) < cacheFor {
		cc.mu.Unlock()
		return v.c, nil
	}
	cc.mu.Unlock()
	u, err := url.Parse(id)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path == "" || u.Path == "/" || u.Fragment != "" || u.User != nil ||
		slices.Contains(strings.Split(u.Path, "/"), "..") || slices.Contains(strings.Split(u.Path, "/"), ".") {
		return client{}, errors.New("a metadata document's client_id is an https URL with a path")
	}
	select {
	case cc.slots <- struct{}{}:
		defer func() { <-cc.slots }()
	default:
		return client{}, errors.New("too many client documents are being read; try again")
	}
	body, err := fetch(ctx, id)
	if err != nil {
		return client{}, fmt.Errorf("the client's metadata document could not be read: %w", err)
	}
	var doc struct {
		ClientID     string   `json:"client_id"`
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
		AuthMethods  []string `json:"token_endpoint_auth_methods_supported"`
	}
	switch {
	case json.Unmarshal(body, &doc) != nil:
		return client{}, errors.New("the client's metadata document is not a JSON object")
	case doc.ClientID != id:
		return client{}, errors.New("the client's metadata document names another client_id")
	case doc.AuthMethod != "" && doc.AuthMethod != "none" && !slices.Contains(doc.AuthMethods, "none"):
		// A client that also supports none uses it, as none is all this
		// server advertises.
		return client{}, errors.New("the client's metadata document asks for client authentication; this server serves public clients only")
	}
	if err := checkRedirects(doc.RedirectURIs); err != nil {
		return client{}, err
	}
	c := client{ID: id, Name: cleanName(doc.ClientName), Host: u.Hostname(), Redirects: doc.RedirectURIs}
	if c.Name == "" {
		c.Name = c.Host
	}
	cc.mu.Lock()
	if cc.docs == nil || len(cc.docs) >= maxCached {
		cc.docs = map[string]cachedClient{}
	}
	cc.docs[id] = cachedClient{c: c, fetched: time.Now()}
	cc.mu.Unlock()
	return c, nil
}

// SafeFetch reads an https document of at most 64 KiB within 5 s, with
// the checks of safehttp.
func SafeFetch(ctx context.Context, raw string) ([]byte, error) {
	return safeFetch(ctx, raw, http.ProxyFromEnvironment, nil)
}

func safeFetch(ctx context.Context, raw string, proxy func(*http.Request) (*url.URL, error), roots *x509.CertPool) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return nil, errors.New("only https is fetched")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := safehttp.Client{Proxy: proxy, Roots: roots}.Do(req, fetchTimeout, maxDocument)
	var failed *safehttp.Error
	if errors.As(err, &failed) && failed.Class == safehttp.TooLarge {
		return nil, fmt.Errorf("the document exceeds %d bytes", maxDocument)
	}
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.Status)
	}
	return resp.Body, nil
}
