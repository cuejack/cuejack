// Package oauth is the daemon's OAuth 2.1 authorization server for the
// remote MCP endpoint's public route (remote-oauth.md; decision
// "Cloud agents use Cuejack fully"). An agent outside this Mac finds it
// through the endpoint's Protected Resource Metadata (RFC 9728), registers
// (a Client ID Metadata Document or RFC 7591), sends the owner's browser
// to its authorization page, and redeems the code with PKCE S256. The
// owner approves the request by its short code in the menu bar, the app or
// the CLI. One approval is one app grant. Standard library only; nothing
// here is specific to one client.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/service"
)

const (
	// AccessTTL is an access token's life: a leaked one is short-lived,
	// and the client refreshes it without the owner noticing.
	AccessTTL = 15 * time.Minute
	// RefreshTTL is a refresh token's life from its last rotation.
	RefreshTTL = 30 * 24 * time.Hour
	// codeTTL is an authorization code's life.
	codeTTL = time.Minute
	// Token prefixes, so a token found in a log is known as Cuejack's and
	// a refresh token is never taken for an access token.
	accessPrefix  = "cja_"
	refreshPrefix = "cjr_"
	// maxForm bounds a token or registration request body.
	maxForm = 64 << 10
)

// Paths, after the public route's /o/<id> prefix.
const (
	PathResourceMetadata = "/.well-known/oauth-protected-resource"
	PathServerMetadata   = "/.well-known/oauth-authorization-server"
	PathOpenIDMetadata   = "/.well-known/openid-configuration"
	PathAuthorize        = "/authorize"
	PathToken            = "/token"
	PathRegister         = "/register"
)

// Config sets up a Server.
type Config struct {
	// Base is the public base URL, https://<relay host>/o/<id>: the issuer.
	// The resource is Base + /mcp.
	Base string
	// Service holds the grants and the connection requests.
	Service *service.Service
	// RelayOperator names who runs the relay, for the consent page ("" says
	// nothing of who).
	RelayOperator string
	// Fetch reads a Client ID Metadata Document; nil is SafeFetch.
	Fetch func(ctx context.Context, url string) ([]byte, error)
	Log   io.Writer
}

// Server serves the authorization server's routes and checks the access
// tokens it issued (mcp.Tokens).
type Server struct {
	base, resource string
	svc            *service.Service
	operator       string
	relayHost      string
	fetch          func(ctx context.Context, url string) ([]byte, error)
	log            io.Writer
	clients        clientCache

	mu sync.Mutex
	// pending are the authorization requests that wait for the owner, by
	// the browser's request id.
	pending map[string]*pendingAuth
	codes   map[string]*authCode
	access  map[string]accessToken
}

type pendingAuth struct {
	client    client
	redirect  string
	challenge string
	state     string
	expires   time.Time
}

type authCode struct {
	client    client
	redirect  string
	challenge string
	scope     service.Connection
	expires   time.Time
	used      bool
}

// accessToken is an issued access token, kept in memory by the server of
// one resource: a token is good only there (its audience), and a daemon
// restart or a new public base ends it; the client then refreshes.
type accessToken struct {
	grant   string
	expires time.Time
}

// New returns a server for cfg.Base.
func New(cfg Config) (*Server, error) {
	u, err := url.Parse(cfg.Base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(u.Path, "/") {
		return nil, fmt.Errorf("the public base %q is not an absolute URL without a trailing slash", cfg.Base)
	}
	if cfg.Service == nil {
		return nil, errors.New("oauth needs the service")
	}
	s := &Server{base: cfg.Base, resource: cfg.Base + mcp.RemotePath, svc: cfg.Service, operator: cfg.RelayOperator, relayHost: u.Host,
		fetch: cfg.Fetch, log: cfg.Log, pending: map[string]*pendingAuth{}, codes: map[string]*authCode{}, access: map[string]accessToken{}}
	if s.fetch == nil {
		s.fetch = SafeFetch
	}
	if s.log == nil {
		s.log = io.Discard
	}
	return s, nil
}

// Resource is the resource its tokens are bound to: Base + /mcp.
func (s *Server) Resource() string { return s.resource }

// ResourceMetadataURL is where a client reads the resource's metadata
// (RFC 9728 §3.1: the well-known path inserted before the resource's
// path); a 401 from the resource names it.
func (s *Server) ResourceMetadataURL() string {
	u, _ := url.Parse(s.resource)
	return u.Scheme + "://" + u.Host + PathResourceMetadata + u.Path
}

// Handler serves the authorization server's routes, and resource at
// mcp.RemotePath.
func (s *Server) Handler(resource http.Handler) http.Handler {
	mux := http.NewServeMux()
	meta := func(w http.ResponseWriter, r *http.Request) { s.serverMetadata(w, r) }
	mux.Handle(mcp.RemotePath, resource)
	// The well-known paths come both inserted before the route's path (the
	// relay maps them to these) and under it, as some clients ask.
	mux.HandleFunc(PathResourceMetadata, s.resourceMetadata)
	mux.HandleFunc(PathResourceMetadata+mcp.RemotePath, s.resourceMetadata)
	mux.HandleFunc(PathServerMetadata, meta)
	mux.HandleFunc(PathOpenIDMetadata, meta)
	mux.HandleFunc(PathAuthorize, s.authorize)
	mux.HandleFunc(PathToken, s.token)
	mux.HandleFunc(PathRegister, s.register)
	return mux
}

func (s *Server) resourceMetadata(w http.ResponseWriter, r *http.Request) {
	if !getOnly(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.resource,
		"authorization_servers":    []string{s.base},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Cuejack",
	})
}

func (s *Server) serverMetadata(w http.ResponseWriter, r *http.Request) {
	if !getOnly(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.base,
		"authorization_endpoint":                         s.base + PathAuthorize,
		"token_endpoint":                                 s.base + PathToken,
		"registration_endpoint":                          s.base + PathRegister,
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

func getOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "invalid_request", "error_description": "GET only"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// random is n random bytes, base64url.
func random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hash(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:])
}

// sweep forgets what expired. Hold mu.
func (s *Server) sweep(now time.Time) {
	for k, p := range s.pending {
		if now.After(p.expires.Add(service.ConnectionTTL)) {
			delete(s.pending, k)
		}
	}
	for k, c := range s.codes {
		if now.After(c.expires) {
			delete(s.codes, k)
		}
	}
	for k, a := range s.access {
		if now.After(a.expires) {
			delete(s.access, k)
		}
	}
}

// Authenticate checks a bearer token for the resource (mcp.Tokens): an
// access token this server issued, unexpired, whose grant is active; else
// an owner-issued cjk_ token.
func (s *Server) Authenticate(ctx context.Context, token string) (mcp.Principal, error) {
	if !strings.HasPrefix(token, accessPrefix) {
		g, err := s.svc.Authenticate(ctx, token)
		return mcp.Principal{Grant: g.ID}, err
	}
	s.mu.Lock()
	a, ok := s.access[hash(token)]
	s.mu.Unlock()
	if !ok || !time.Now().Before(a.expires) {
		return mcp.Principal{}, service.ErrUnauthenticated
	}
	g, err := s.svc.ActiveGrant(ctx, a.grant)
	if err != nil {
		return mcp.Principal{}, err
	}
	return mcp.Principal{Grant: g.ID}, nil
}

// Ingress is the handler of the public route at base: this
// authorization server for base, and at mcp.RemotePath the remote MCP
// endpoint that remote builds with the server as its token check, whose
// 401 names the resource's metadata. The status shows the connector URL
// (service.Status.CloudURL) while it serves.
func Ingress(cfg Config, remote func(tokens mcp.Tokens) *mcp.Remote) (http.Handler, error) {
	s, err := New(cfg)
	if err != nil {
		return nil, err
	}
	rm := remote(s)
	rm.SetResourceMetadata(s.ResourceMetadataURL())
	cfg.Service.SetCloudURL(s.Resource())
	return s.Handler(rm), nil
}
