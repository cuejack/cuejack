package oauth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/oauth"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// End to end against a local devrelay and a daemon in temporary state: a
// synthetic OAuth client discovers, registers, gets the owner's approval
// on the owner socket, redeems with PKCE, calls MCP and refreshes.
func TestPublicRouteEndToEnd(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	relayURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dir, err := os.MkdirTemp("/tmp", "cj-oauth-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	freshPath(t, filepath.Join(dir, "tasks.db"))
	var reached atomic.Int64
	serve := func() func() error {
		opts := local.Options{Config: host.ProfilesConfig(nil, []host.Profile{{Name: "fake", Purpose: "fixture", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}}),
			Ingress: func(svc *service.Service, base string) http.Handler {
				h, err := oauth.Ingress(oauth.Config{Base: base, Service: svc, RelayOperator: "Robin"}, func(tokens mcp.Tokens) *mcp.Remote {
					return mcp.NewIngress(mcp.AgentService(svc), tokens, nil, "test", io.Discard, base)
				})
				if err != nil {
					t.Fatal(err)
				}
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1); h.ServeHTTP(w, r) })
			}}
		return testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return local.ServeWithOptions(ctx, dir, ready, opts) })
	}
	setting := func(on bool) {
		t.Helper()
		st, err := task.Open(filepath.Join(dir, "tasks.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		cur, _ := st.Settings(ctx)
		if _, err := st.UpdateSettings(ctx, task.SettingsPatch{Revision: &cur.Revision, RelayURL: &relayURL, CloudIngress: &on}); err != nil {
			t.Fatal(err)
		}
	}
	key, err := relay.LoadOrCreateMacKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	base := local.IngressBase(relayURL, key)
	u, _ := url.Parse(base)
	origin, path := u.Scheme+"://"+u.Host, u.Path
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second}

	// Off (the default): every public path is 404 or 503, and the daemon's
	// handler sees nothing.
	setting(false)
	stop := serve()
	for _, p := range []string{base + "/mcp", base + "/authorize", base + "/.well-known/oauth-authorization-server",
		origin + "/.well-known/oauth-protected-resource" + path + "/mcp"} {
		resp, err := noRedirect.Get(p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("off: %s = %d", p, resp.StatusCode)
		}
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("off: the handler saw %d requests", n)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	// On: the connector URL is the status's, and the route opens.
	setting(true)
	serve()
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	resource := base + "/mcp"
	st, err := owner.Status(ctx, service.StatusRequest{})
	if err != nil || st.CloudURL != resource {
		t.Fatalf("connector URL %q, want %q (%v)", st.CloudURL, resource, err)
	}
	var challenge string
	testenv.Eventually(t, "the route opens", 10*time.Second, func() bool {
		req, _ := http.NewRequest("POST", resource, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := noRedirect.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		challenge = resp.Header.Get("WWW-Authenticate")
		return resp.StatusCode == http.StatusUnauthorized
	})
	// Discovery from the 401: the resource's metadata (the root form the
	// relay maps), then the authorization server's.
	m := regexp.MustCompile(`resource_metadata="([^"]+)"`).FindStringSubmatch(challenge)
	if m == nil || m[1] != origin+"/.well-known/oauth-protected-resource"+path+"/mcp" {
		t.Fatalf("challenge %q", challenge)
	}
	var prm struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
	}
	getJSON(t, noRedirect, m[1], &prm)
	if prm.Resource != resource || len(prm.Servers) != 1 || prm.Servers[0] != base {
		t.Fatalf("PRM %+v", prm)
	}
	var as struct {
		Issuer, AuthorizationEndpoint, TokenEndpoint, RegistrationEndpoint string
	}
	var raw map[string]any
	getJSON(t, noRedirect, origin+"/.well-known/oauth-authorization-server"+path, &raw)
	as.Issuer, _ = raw["issuer"].(string)
	as.AuthorizationEndpoint, _ = raw["authorization_endpoint"].(string)
	as.TokenEndpoint, _ = raw["token_endpoint"].(string)
	as.RegistrationEndpoint, _ = raw["registration_endpoint"].(string)
	if as.Issuer != base || as.TokenEndpoint != base+"/token" {
		t.Fatalf("AS metadata %v", raw)
	}

	// Registration and consent.
	const redirect = "https://client.example/callback"
	resp, err := noRedirect.Post(as.RegistrationEndpoint, "application/json", strings.NewReader(`{"client_name":"ChatGPT","redirect_uris":["`+redirect+`"]}`))
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&reg)
	resp.Body.Close()
	clientID, _ := reg["client_id"].(string)
	if resp.StatusCode != http.StatusCreated || clientID == "" {
		t.Fatalf("register %d %v", resp.StatusCode, reg)
	}
	verifier, pkceChallenge := pkcePair()
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "state": {"s1"},
		"code_challenge": {pkceChallenge}, "code_challenge_method": {"S256"}, "resource": {resource}}
	resp, err = noRedirect.Get(as.AuthorizationEndpoint + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	page := readAll(resp)
	code, request := codeRe.FindStringSubmatch(page), requestRe.FindStringSubmatch(page)
	if resp.StatusCode != http.StatusOK || code == nil || request == nil || !strings.Contains(page, "ChatGPT wants to use your Cuejack") {
		t.Fatalf("consent page %d %s", resp.StatusCode, page)
	}
	waiting, err := owner.Connections(ctx)
	if err != nil || len(waiting.Connections) != 1 || waiting.Connections[0].Code != code[1] {
		t.Fatalf("the owner's view %+v %v", waiting, err)
	}
	if _, err := owner.DecideConnection(ctx, code[1], service.ConnectionDecision{Approve: true, Risky: task.RiskyAsk}); err != nil {
		t.Fatal(err)
	}
	resp, err = noRedirect.Get(as.AuthorizationEndpoint + "?request=" + request[1])
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	back, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || back == nil || back.Query().Get("iss") != base || back.Query().Get("state") != "s1" {
		t.Fatalf("back to the client: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	tokens := postForm(t, noRedirect, as.TokenEndpoint, url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")},
		"client_id": {clientID}, "redirect_uri": {redirect}, "code_verifier": {verifier}, "resource": {resource}})
	access, refresh := tokens["access_token"].(string), tokens["refresh_token"].(string)
	if access == "" || refresh == "" {
		t.Fatalf("tokens %v", tokens)
	}

	// MCP with the access token: discovery (the 2026-07-28 era's
	// handshake), then a tool.
	call := func(token, method string, params map[string]any) (int, map[string]json.RawMessage) {
		t.Helper()
		params["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28",
			"io.modelcontextprotocol/clientCapabilities": map[string]any{}, "io.modelcontextprotocol/clientInfo": map[string]string{"name": "chatgpt", "version": "1"}}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req, _ := http.NewRequest("POST", resource, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("MCP-Protocol-Version", "2026-07-28")
		req.Header.Set("Mcp-Method", method)
		if name, ok := params["name"].(string); ok {
			req.Header.Set("Mcp-Name", name)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]json.RawMessage
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		return resp.StatusCode, out
	}
	if status, out := call(access, "server/discover", map[string]any{}); status != http.StatusOK || out["result"] == nil {
		t.Fatalf("server/discover %d %s", status, out["error"])
	}
	status, out := call(access, "tools/call", map[string]any{"name": "join", "arguments": map[string]any{"key": "chat-1", "name": "chat-1"}})
	if status != http.StatusOK || !strings.Contains(string(out["result"]), "handle") || strings.Contains(string(out["result"]), `"isError":true`) {
		t.Fatalf("join %d %s %s", status, out["result"], out["error"])
	}
	// Refresh: a new pair works, the old refresh token is spent.
	again := postForm(t, noRedirect, as.TokenEndpoint, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}})
	if again["access_token"] == nil || again["refresh_token"] == refresh {
		t.Fatalf("refresh %v", again)
	}
	if status, _ := call(again["access_token"].(string), "tools/list", map[string]any{}); status != http.StatusOK {
		t.Fatalf("tools/list after refresh %d", status)
	}
	if st, _ := owner.Grants(ctx); len(st.Grants) != 1 || st.Grants[0].Name != "ChatGPT" || st.Grants[0].Risky != task.RiskyAsk {
		t.Fatalf("grants %+v", st)
	}
}

func getJSON(t *testing.T, c *http.Client, u string, v any) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(v) != nil {
		t.Fatalf("GET %s = %d", u, resp.StatusCode)
	}
}

func postForm(t *testing.T, c *http.Client, u string, v url.Values) map[string]any {
	t.Helper()
	resp, err := c.PostForm(u, v)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d %v", u, resp.StatusCode, out)
	}
	return out
}

func readAll(resp *http.Response) string {
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}
