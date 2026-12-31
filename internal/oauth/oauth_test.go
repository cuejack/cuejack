package oauth_test

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/oauth"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A synthetic OAuth client against the authorization server, with a
// service on a temporary ledger and a stub resource that answers with the
// grant its bearer token names.

type fixture struct {
	t    *testing.T
	svc  *service.Service
	srv  *oauth.Server
	http *httptest.Server
	docs map[string]string
}

const redirect = "https://client.example/callback"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	f := &fixture{t: t, svc: service.New(store, host.Config{}, nil), docs: map[string]string{}}
	f.http = httptest.NewUnstartedServer(nil)
	f.http.Start()
	t.Cleanup(f.http.Close)
	f.srv = f.server(f.http.URL + "/o/abc")
	return f
}

// server makes a server for base and serves it at the fixture's address.
func (f *fixture) server(base string) *oauth.Server {
	s, err := oauth.New(oauth.Config{Base: base, Service: f.svc, RelayOperator: "Robin",
		Fetch: func(_ context.Context, u string) ([]byte, error) {
			if d, ok := f.docs[u]; ok {
				return []byte(d), nil
			}
			return nil, errors.New("HTTP 404")
		}})
	if err != nil {
		f.t.Fatal(err)
	}
	resource := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, p.Grant)
	})
	prefix := strings.TrimPrefix(base, f.http.URL)
	f.http.Config.Handler = http.StripPrefix(prefix, s.Handler(resource))
	return s
}

func (f *fixture) get(path string) *http.Response {
	f.t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(f.http.URL + "/o/abc" + path)
	if err != nil {
		f.t.Fatal(err)
	}
	return resp
}

func (f *fixture) postForm(v url.Values) (int, map[string]any) {
	f.t.Helper()
	resp, err := http.PostForm(f.http.URL+"/o/abc/token", v)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "no-store" {
		f.t.Fatalf("token answer without no-store: %v", resp.Header)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func body(t *testing.T, r *http.Response) string {
	t.Helper()
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func (f *fixture) register(name string) string {
	f.t.Helper()
	resp, err := http.Post(f.http.URL+"/o/abc/register", "application/json",
		strings.NewReader(`{"client_name":"`+name+`","redirect_uris":["`+redirect+`"],"token_endpoint_auth_method":"client_secret_post"}`))
	if err != nil {
		f.t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || out["token_endpoint_auth_method"] != "none" || out["client_id"] == "" {
		f.t.Fatalf("register: %d %v", resp.StatusCode, out)
	}
	return out["client_id"].(string)
}

var codeRe = regexp.MustCompile(`<span class="code">([A-Z0-9]{3}-[A-Z0-9]{3})</span>`)
var requestRe = regexp.MustCompile(`url=\?request=([0-9a-f]{32})`)

// start opens the authorization page and returns the code it shows and
// the request id its reload names.
func (f *fixture) start(clientID, challenge, extra string) (code, request string, page string) {
	f.t.Helper()
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "state": {"st8"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {f.srv.Resource()}}
	resp := f.get("/authorize?" + q.Encode() + extra)
	page = body(f.t, resp)
	m, r := codeRe.FindStringSubmatch(page), requestRe.FindStringSubmatch(page)
	if resp.StatusCode != http.StatusOK || m == nil || r == nil {
		f.t.Fatalf("authorize page: %d %s", resp.StatusCode, page)
	}
	return m[1], r[1], page
}

func pkcePair() (verifier, challenge string) {
	verifier = strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// approve answers the request as the owner and follows the page's reload
// to the client's redirect, returning its query.
func (f *fixture) approve(code, request string, d service.ConnectionDecision) url.Values {
	f.t.Helper()
	d.Approve = true
	if _, err := f.svc.DecideConnection(context.Background(), service.Owner, code, d); err != nil {
		f.t.Fatal(err)
	}
	resp := f.get("/authorize?request=" + request)
	resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || err != nil || !strings.HasPrefix(loc.String(), redirect+"?") {
		f.t.Fatalf("after approval: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	return loc.Query()
}

func TestMetadata(t *testing.T) {
	f := newFixture(t)
	base := f.http.URL + "/o/abc"
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		var prm map[string]any
		_ = json.Unmarshal([]byte(body(t, f.get(path))), &prm)
		if prm["resource"] != base+"/mcp" || prm["authorization_servers"].([]any)[0] != base {
			t.Fatalf("%s: %v", path, prm)
		}
	}
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		var as map[string]any
		_ = json.Unmarshal([]byte(body(t, f.get(path))), &as)
		if as["issuer"] != base || as["token_endpoint"] != base+"/token" || as["registration_endpoint"] != base+"/register" ||
			as["client_id_metadata_document_supported"] != true || as["authorization_response_iss_parameter_supported"] != true ||
			as["code_challenge_methods_supported"].([]any)[0] != "S256" || len(as["code_challenge_methods_supported"].([]any)) != 1 {
			t.Fatalf("%s: %v", path, as)
		}
	}
	if got := f.srv.ResourceMetadataURL(); got != f.http.URL+"/.well-known/oauth-protected-resource/o/abc/mcp" {
		t.Fatal(got)
	}
}

// TestDCRFlow: register, consent through the owner's approval, code with
// PKCE, the resource with the access token, refresh rotation, a replayed
// code and a spent refresh token.
func TestDCRFlow(t *testing.T) {
	f := newFixture(t)
	id := f.register("ChatGPT")
	verifier, challenge := pkcePair()
	code, request, page := f.start(id, challenge, "")
	if !strings.Contains(page, "ChatGPT wants to use your Cuejack") || !strings.Contains(page, "(run by Robin)") ||
		!strings.Contains(page, "passes the relay 127.0.0.1") {
		t.Fatal(page)
	}
	// The owner sees it waiting, with the same code and the client's host.
	list, _ := f.svc.Connections(context.Background(), service.Owner)
	if len(list.Connections) != 1 || list.Connections[0].Code != code || list.Connections[0].Client != "ChatGPT" || list.Connections[0].ClientHost != "client.example" {
		t.Fatalf("%+v", list)
	}
	if _, err := f.svc.Connections(context.Background(), service.Agent); service.CodeOf(err) != service.PermissionDenied {
		t.Fatal("an agent read connection requests")
	}
	// Still waiting: the page reloads itself.
	if p := body(t, f.get("/authorize?request="+request)); !strings.Contains(p, code) || !strings.Contains(p, "Waiting for your approval") {
		t.Fatal(p)
	}
	q := f.approve(strings.ToLower(strings.ReplaceAll(code, "-", "")), request, service.ConnectionDecision{})
	if q.Get("state") != "st8" || q.Get("iss") != f.http.URL+"/o/abc" || q.Get("code") == "" {
		t.Fatal(q)
	}
	// A wrong verifier is refused, and spends the code.
	if st, out := f.postForm(url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {id},
		"redirect_uri": {redirect}, "code_verifier": {strings.Repeat("w", 50)}}); st != 400 || out["error"] != "invalid_grant" {
		t.Fatal(st, out)
	}
	// Again, with a new consent; no scope given is the default: all Macs,
	// Let its agents decide.
	code, request, _ = f.start(id, challenge, "")
	q = f.approve(code, request, service.ConnectionDecision{})
	form := url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {id}, "redirect_uri": {redirect},
		"code_verifier": {verifier}, "resource": {f.srv.Resource()}}
	st, tok := f.postForm(form)
	if st != 200 || tok["token_type"] != "Bearer" || tok["expires_in"] != float64(900) ||
		!strings.HasPrefix(tok["access_token"].(string), "cja_") || !strings.HasPrefix(tok["refresh_token"].(string), "cjr_") {
		t.Fatal(st, tok)
	}
	// A replayed code is refused.
	if st, out := f.postForm(form); st != 400 || out["error"] != "invalid_grant" {
		t.Fatal("replayed code:", st, out)
	}
	grant := f.call(tok["access_token"].(string), 200)
	grants, _ := f.svc.Grants(context.Background(), service.Owner)
	if len(grants.Grants) != 1 || grants.Grants[0].ID != grant || grants.Grants[0].Name != "ChatGPT" || !grants.Grants[0].AllMacs ||
		grants.Grants[0].Risky != task.RiskyAgents {
		t.Fatalf("%+v", grants)
	}
	// A refresh token is not an access token.
	f.call(tok["refresh_token"].(string), 401)
	// Rotation: the new pair works, the old refresh token is spent.
	old := tok["refresh_token"].(string)
	rf := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old}, "client_id": {id}}
	st, tok2 := f.postForm(rf)
	if st != 200 || tok2["refresh_token"] == old {
		t.Fatal(st, tok2)
	}
	if f.call(tok2["access_token"].(string), 200) != grant {
		t.Fatal("refresh changed the grant")
	}
	if st, out := f.postForm(rf); st != 400 || out["error"] != "invalid_grant" {
		t.Fatal("spent refresh token:", st, out)
	}
	// Another client cannot use the refresh token.
	if st, _ := f.postForm(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2["refresh_token"].(string)}, "client_id": {f.register("Other")}}); st != 400 {
		t.Fatal("another client refreshed")
	}
	// Revocation stops the access token and the refresh token.
	if _, err := f.svc.RevokeGrant(context.Background(), service.Owner, grant); err != nil {
		t.Fatal(err)
	}
	f.call(tok2["access_token"].(string), 401)
	if st, _ := f.postForm(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2["refresh_token"].(string)}, "client_id": {id}}); st != 400 {
		t.Fatal("a revoked grant refreshed")
	}
}

// call sends a bearer token to the resource and returns the grant it
// answered with.
func (f *fixture) call(token string, want int) string {
	f.t.Helper()
	req, _ := http.NewRequest("POST", f.http.URL+"/o/abc/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	b := body(f.t, resp)
	if resp.StatusCode != want {
		f.t.Fatalf("resource: %d, want %d", resp.StatusCode, want)
	}
	return b
}

func TestCIMDFlow(t *testing.T) {
	f := newFixture(t)
	id := "https://client.example/oauth/client.json"
	f.docs[id] = `{"client_id":"` + id + `","client_name":"Claude","redirect_uris":["` + redirect + `"]}`
	verifier, challenge := pkcePair()
	code, request, page := f.start(id, challenge, "")
	if !strings.Contains(page, "Claude wants to use your Cuejack") || !strings.Contains(page, "The answer goes to client.example.") {
		t.Fatal(page)
	}
	q := f.approve(code, request, service.ConnectionDecision{})
	st, tok := f.postForm(url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {id},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
	if st != 200 {
		t.Fatal(st, tok)
	}
	grants, _ := f.svc.Grants(context.Background(), service.Owner)
	if g := grants.Grants[0]; !g.AllMacs || g.Risky != task.RiskyAgents {
		t.Fatalf("default scope: %+v", g)
	}
	// ChatGPT's document shape (chatgpt.com/oauth/client.json, 2026-10-29):
	// private_key_jwt preferred, none supported, so it is a public client.
	gpt := "https://chatgpt.com/oauth/client.json"
	f.docs[gpt] = `{"client_id":"` + gpt + `","client_name":"ChatGPT","redirect_uris":["` + redirect + `"],` +
		`"token_endpoint_auth_method":"private_key_jwt","token_endpoint_auth_methods_supported":["none","private_key_jwt"]}`
	code, request, page = f.start(gpt, challenge, "")
	if !strings.Contains(page, "ChatGPT wants to use your Cuejack") {
		t.Fatal(page)
	}
	q = f.approve(code, request, service.ConnectionDecision{})
	if st, tok := f.postForm(url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {gpt},
		"redirect_uri": {redirect}, "code_verifier": {verifier}}); st != 200 {
		t.Fatal(st, tok)
	}
	// A document that names another client, offers no none, or a
	// redirect it does not list, never reaches the owner.
	secret := "https://client.example/secret.json"
	f.docs[secret] = `{"client_id":"` + secret + `","redirect_uris":["` + redirect + `"],` +
		`"token_endpoint_auth_method":"private_key_jwt","token_endpoint_auth_methods_supported":["private_key_jwt"]}`
	bad := "https://client.example/other.json"
	f.docs[bad] = `{"client_id":"https://evil.example/x.json","redirect_uris":["` + redirect + `"]}`
	for _, cid := range []string{bad, secret, "https://client.example/missing.json", "http://client.example/x.json"} {
		resp := f.get("/authorize?" + url.Values{"response_type": {"code"}, "client_id": {cid}, "redirect_uri": {redirect},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}}.Encode())
		if p := body(t, resp); resp.StatusCode != 400 || !strings.Contains(p, "cannot start") {
			t.Fatal(cid, resp.StatusCode, p)
		}
	}
	resp := f.get("/authorize?" + url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {"https://evil.example/cb"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}.Encode())
	if resp.StatusCode != 400 || resp.Header.Get("Location") != "" {
		t.Fatal("an unregistered redirect was followed", resp.StatusCode)
	}
	if list, _ := f.svc.Connections(context.Background(), service.Owner); len(list.Connections) != 0 {
		t.Fatalf("refused requests reached the owner: %+v", list)
	}
}

// TestLoopbackRedirect: a program on the browser's computer takes a free
// port each time, so its registered http loopback address matches at any
// port and in nothing else; every other address matches exactly. The code
// then needs the asked address itself and the PKCE verifier.
func TestLoopbackRedirect(t *testing.T) {
	f := newFixture(t)
	doc, err := os.ReadFile("testdata/claude-code-client.json")
	if err != nil {
		t.Fatal(err)
	}
	claude := "https://claude.ai/oauth/claude-code-client-metadata"
	f.docs[claude] = string(doc)
	add := func(name, redirects string) string {
		id := "https://client.example/" + name + ".json"
		f.docs[id] = `{"client_id":"` + id + `","client_name":"App","redirect_uris":[` + redirects + `]}`
		return id
	}
	one := add("one", `"http://127.0.0.1/callback?a=1"`)
	six := add("six", `"http://[::1]:4000/callback"`)
	web := add("web", `"https://localhost/callback","https://client.example/callback"`)
	other := add("other", `"http://127.0.0.2/callback"`)
	exact := add("exact", `"http://127.0.0.2:51620/callback","https://localhost:51420/callback"`)
	verifier, challenge := pkcePair()
	ask := func(id, to string, edit url.Values) *http.Response {
		q := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {to}, "state": {"s"},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
		for k, v := range edit {
			q[k] = v
		}
		return f.get("/authorize?" + q.Encode())
	}
	for _, c := range []struct {
		id, to string
		ok     bool
	}{
		{claude, "http://localhost/callback", true},
		{claude, "http://localhost:53682/callback", true},
		{claude, "http://127.0.0.1:53682/callback", true},
		{six, "http://[::1]:53682/callback", true},
		{one, "http://127.0.0.1:53682/callback?a=1", true},
		{exact, "http://127.0.0.2:51620/callback", true},
		{exact, "https://localhost:51420/callback", true},
		{claude, "http://localhost:53682/other", false},
		{claude, "http://localhost:53682/callback/", false},
		{claude, "http://localhost:53682/%63allback", false},
		{claude, "http://localhost:53682/callback?a=1", false},
		{claude, "http://localhost:53682/callback?", false},
		{claude, "http://localhost:53682/callback#x", false},
		{claude, "http://localhost:53682/callback#", false},
		{claude, "https://localhost:53682/callback", false},
		{claude, "http://[::1]:53682/callback", false},
		{claude, "http://localhost.evil.example/callback", false},
		{claude, "http://localhost@evil.example/callback", false},
		{claude, "http://localhost:53682@evil.example/callback", false},
		{claude, "http://user@localhost:53682/callback", false},
		{claude, "http:localhost/callback", false},
		{one, "http://localhost:53682/callback?a=1", false},
		{one, "http://127.0.0.1:53682/callback", false},
		{web, "https://localhost:53682/callback", false},
		{web, "https://client.example:8443/callback", false},
		{other, "http://127.0.0.2:53682/callback", false},
		// Spellings that another parser could read as another place.
		{claude, `http://localhost\@evil.example/callback`, false},
		{claude, `http://localhost%2f@evil.example/callback`, false},
		{claude, `http://localhost:80@evil.example/callback`, false},
		{claude, `http://localhost:80\.evil.example/callback`, false},
		{claude, `http://localhost:80\@evil.example/callback`, false},
		{claude, `http:/localhost/callback`, false},
		{claude, `http:///callback`, false},
		{claude, `http://:53682/callback`, false},
		{claude, `http://[::1%25x]/callback`, false},
		{six, `http://[::1%25x]:53682/callback`, false},
		{six, `http://[0:0:0:0:0:0:0:1]:53682/callback`, false},
		{claude, `http://%6cocalhost/callback`, false},
		{claude, `http://localhost./callback`, false},
		{claude, `http://LOCALHOST/callback`, false},
		{claude, "http://local\thost/callback", false},
		{claude, "http://localhost\n/callback", false},
		{claude, "http://localhost:53682\t/callback", false},
		{claude, "http://localhost\n.evil.example/callback", false},
		{claude, "http://localhost:53682/call\nback", false},
		{claude, `http://localhost:53682/%2e%2e/callback`, false},
		{claude, `http://localhost:53682/x/%2e%2e/callback`, false},
		{claude, `http://localhost:53682/../callback`, false},
		{claude, `http://localhost:53682//callback`, false},
		{claude, `http://localhost:53682//evil.example/callback`, false},
		{claude, `http://localhost:53682\callback`, false},
		{claude, `http://localhost:53682/callback?next=http://evil.example`, false},
	} {
		resp := ask(c.id, c.to, nil)
		page := body(t, resp)
		if want := map[bool]int{true: 200, false: 400}[c.ok]; resp.StatusCode != want || resp.Header.Get("Location") != "" {
			t.Errorf("%s: %d, want %d: %s", c.to, resp.StatusCode, want, page)
		}
		// The owner sees where the answer goes, on the page and beside the
		// request; answering it keeps the waiting ones under their bound.
		list, _ := f.svc.Connections(context.Background(), service.Owner)
		if !c.ok {
			if len(list.Connections) != 0 {
				t.Fatalf("%s reached the owner", c.to)
			}
			continue
		}
		u, _ := url.Parse(c.to)
		warning := "The answer goes to a program on this computer (" + u.Host + "). Any program can call itself "
		again := ""
		if r := requestRe.FindStringSubmatch(page); r != nil {
			again = body(t, f.get("/authorize?request="+r[1]))
		}
		if !strings.Contains(page, warning) || !strings.Contains(again, warning) || len(list.Connections) != 1 || list.Connections[0].ClientHost != u.Hostname() {
			t.Fatalf("%s: %+v %s", c.to, list, page)
		}
		if _, err := f.svc.DecideConnection(context.Background(), service.Owner, list.Connections[0].Code, service.ConnectionDecision{}); err != nil {
			t.Fatal(err)
		}
	}

	// Without PKCE a loopback request is refused before the owner.
	to := "http://localhost:53682/callback"
	resp := ask(claude, to, url.Values{"code_challenge": {""}, "code_challenge_method": {""}})
	resp.Body.Close()
	if loc, _ := url.Parse(resp.Header.Get("Location")); resp.StatusCode != 302 || loc.Host != "localhost:53682" || loc.Query().Get("error") != "invalid_request" {
		t.Fatal("no PKCE", resp.StatusCode, loc)
	}
	// Each wrong redemption spends its code; the right one makes the grant.
	for name, c := range map[string]struct {
		redirect, verifier string
		status             int
	}{
		"another port":     {"http://localhost:53683/callback", verifier, 400},
		"registered form":  {"http://localhost/callback", verifier, 400},
		"no verifier":      {to, "", 400},
		"another verifier": {to, strings.Repeat("w", 50), 400},
		"as asked":         {to, verifier, 200},
	} {
		page := body(t, ask(claude, to, nil))
		m, r := codeRe.FindStringSubmatch(page), requestRe.FindStringSubmatch(page)
		if m == nil || r == nil {
			t.Fatal(page)
		}
		if _, err := f.svc.DecideConnection(context.Background(), service.Owner, m[1], service.ConnectionDecision{Approve: true}); err != nil {
			t.Fatal(err)
		}
		resp := f.get("/authorize?request=" + r[1])
		resp.Body.Close()
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if loc.Scheme != "http" || loc.Host != "localhost:53682" || loc.Path != "/callback" {
			t.Fatalf("%s: the answer went to %s", name, loc)
		}
		if st, out := f.postForm(url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "client_id": {claude},
			"redirect_uri": {c.redirect}, "code_verifier": {c.verifier}}); st != c.status {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
}

// TestRequestChecks: PKCE S256 only and the resource (RFC 8707) are
// checked before the owner sees anything; errors go back with iss.
func TestRequestChecks(t *testing.T) {
	f := newFixture(t)
	id := f.register("App")
	_, challenge := pkcePair()
	for name, c := range map[string]struct {
		edit url.Values
		want string
	}{
		"plain":    {url.Values{"code_challenge_method": {"plain"}}, "invalid_request"},
		"none":     {url.Values{"code_challenge": {""}}, "invalid_request"},
		"token":    {url.Values{"response_type": {"token"}}, "unsupported_response_type"},
		"audience": {url.Values{"resource": {"https://other.example/o/x/mcp"}}, "invalid_target"},
	} {
		q := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {redirect}, "state": {"s"},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
		for k, v := range c.edit {
			q[k] = v
		}
		resp := f.get("/authorize?" + q.Encode())
		resp.Body.Close()
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if resp.StatusCode != 302 || loc.Query().Get("error") != c.want || loc.Query().Get("iss") != f.http.URL+"/o/abc" || loc.Query().Get("state") != "s" {
			t.Fatal(name, resp.StatusCode, loc)
		}
	}
	if list, _ := f.svc.Connections(context.Background(), service.Owner); len(list.Connections) != 0 {
		t.Fatal("a refused request reached the owner")
	}
	if st, out := f.postForm(url.Values{"grant_type": {"authorization_code"}, "resource": {"https://other.example/mcp"}}); st != 400 || out["error"] != "invalid_target" {
		t.Fatal(st, out)
	}
}

// TestWrongAudience: tokens are bound to the resource of the base they
// were issued under. A new base (another relay or id) takes neither the
// access token nor the refresh token.
func TestWrongAudience(t *testing.T) {
	f := newFixture(t)
	id := f.register("App")
	verifier, challenge := pkcePair()
	code, request, _ := f.start(id, challenge, "")
	q := f.approve(code, request, service.ConnectionDecision{})
	_, tok := f.postForm(url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {id},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
	f.call(tok["access_token"].(string), 200)
	other, _ := oauth.New(oauth.Config{Base: "https://relay.example/o/other", Service: f.svc})
	if _, err := other.Authenticate(context.Background(), tok["access_token"].(string)); err == nil {
		t.Fatal("an access token was accepted for another resource")
	}
	// The same daemon under another base (the owner changed the relay).
	f.http.Config.Handler = http.StripPrefix("/o/abc", mustHandler(t, f.svc, "https://relay.example/o/other"))
	if st, out := f.postForm(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}, "client_id": {id}}); st != 400 || out["error"] != "invalid_grant" {
		t.Fatal("a refresh token was accepted for another resource:", st, out)
	}
}

func mustHandler(t *testing.T, svc *service.Service, base string) http.Handler {
	s, err := oauth.New(oauth.Config{Base: base, Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler(http.NotFoundHandler())
}

// TestDeniedAndExpired: the page says Denied, with a way back to the
// client; a request nobody answers expires after 10 minutes.
func TestDeniedAndExpired(t *testing.T) {
	f := newFixture(t)
	id := f.register("Grok")
	_, challenge := pkcePair()
	code, request, _ := f.start(id, challenge, "")
	if _, err := f.svc.DecideConnection(context.Background(), service.Owner, code, service.ConnectionDecision{}); err != nil {
		t.Fatal(err)
	}
	p := body(t, f.get("/authorize?request="+request))
	if !strings.Contains(p, "<h1>Denied</h1>") || !strings.Contains(p, "error=access_denied") {
		t.Fatal(p)
	}
	if _, err := f.svc.DecideConnection(context.Background(), service.Owner, code, service.ConnectionDecision{Approve: true}); service.CodeOf(err) != service.NotFound {
		t.Fatal("a denied request was approved", err)
	}
	now := time.Now()
	f.svc.SetClock(func() time.Time { return now })
	code, request, _ = f.start(id, challenge, "")
	now = now.Add(service.ConnectionTTL + time.Second)
	if p := body(t, f.get("/authorize?request="+request)); !strings.Contains(p, "expired") {
		t.Fatal(p)
	}
	if _, err := f.svc.DecideConnection(context.Background(), service.Owner, code, service.ConnectionDecision{Approve: true}); service.CodeOf(err) != service.NotFound {
		t.Fatal("an expired request was approved", err)
	}
	if p := body(t, f.get("/authorize?request=00000000000000000000000000000000")); !strings.Contains(p, "expired") {
		t.Fatal(p)
	}
}

// TestPendingBound: at most 8 requests wait, so an unknown caller cannot
// fill the owner's Need you.
func TestPendingBound(t *testing.T) {
	f := newFixture(t)
	id := f.register("App")
	_, challenge := pkcePair()
	for range 8 {
		f.start(id, challenge, "")
	}
	resp := f.get("/authorize?" + url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}.Encode())
	if resp.Body.Close(); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatal(resp.StatusCode)
	}
}

func TestPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "::1": false, "fc00::1": false, "fe80::1": false, "::ffff:127.0.0.1": false,
		"::ffff:10.0.0.1": false, "64:ff9b::a00:1": false, "224.0.0.1": false, "255.255.255.255": false, "2001:db8::1": false,
	} {
		if got := safehttp.Public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

// TestSafeFetchRefusesLoopback: the fetch checks the connected address,
// so a document on a loopback (or any private) address is never read,
// and http is not fetched at all.
func TestSafeFetchRefusesLoopback(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "{}") }))
	defer srv.Close()
	if _, err := oauth.SafeFetch(context.Background(), srv.URL+"/c.json"); err == nil || !strings.Contains(err.Error(), safehttp.InvalidDestination) {
		t.Fatal(err)
	}
	if _, err := oauth.SafeFetch(context.Background(), "http://example.com/c.json"); err == nil {
		t.Fatal("http was fetched")
	}
}

// TestSafeFetchProxy: with a proxy the fetch goes through it by name (the
// proxy may be on loopback); a private literal address or a local name is
// refused in both modes before any connection; a fake-IP answer of a TUN
// proxy is dialable, a private one is not.
func TestSafeFetchProxy(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"ok":1}`) }))
	defer srv.Close()
	var mu sync.Mutex
	var connects []string
	proxy := testenv.ConnectProxy(t, srv.Listener.Addr().String(), func(host string) {
		mu.Lock()
		defer mu.Unlock()
		connects = append(connects, host)
	})
	proxyURL, _ := url.Parse(proxy.URL)
	via := func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	direct := func(*http.Request) (*url.URL, error) { return nil, nil }
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())

	// The httptest certificate names example.com; the proxy resolves it.
	body, err := oauth.SafeFetchVia(context.Background(), "https://example.com/c.json", via, roots)
	if err != nil || string(body) != `{"ok":1}` {
		t.Fatal(string(body), err)
	}
	// A fully qualified name (one trailing dot) is still a public name.
	if _, err := oauth.SafeFetchVia(context.Background(), "https://Example.COM./c.json", via, roots); err != nil && strings.Contains(err.Error(), safehttp.InvalidDestination) {
		t.Fatal(err)
	}
	if mu.Lock(); len(connects) != 2 || connects[0] != "example.com:443" {
		t.Fatal(connects)
	}
	mu.Unlock()

	for _, raw := range []string{"https://127.0.0.1/c.json", "https://[::1]/c.json", "https://10.0.0.1/c.json",
		"https://198.18.0.67/c.json", "https://localhost/c.json", "https://a.localhost/c.json", "https://intranet/c.json",
		"https://printer.local/c.json", "https://metadata.google.internal./c.json",
		"https://10.0.0.1./c.json", "https://127.0.0.1./c.json", "https://198.18.0.1./c.json", "https://LOCALHOST./c.json",
		"https://localhost../c.json", "https://Printer.LOCAL./c.json", "https://127.1/c.json", "https://0x7f.0x1/c.json",
		"https://a.example.com../c.json",
		// Not ASCII: net/http would map these with IDNA to local names.
		"https://printer\uff0elocal/c.json", "https://printer\u3002local/c.json", "https://metadata.google\uff0einternal/c.json",
		"https://\uff4c\uff4f\uff43\uff41\uff4c\uff48\uff4f\uff53\uff54/c.json", "https://a.\uff4c\uff4f\uff43\uff41\uff4c/c.json",
		"https://printer%E3%80%82local/c.json", "https://b\u00fccher.example/c.json"} {
		for mode, proxy := range map[string]func(*http.Request) (*url.URL, error){"proxy": via, "direct": direct} {
			if _, err := oauth.SafeFetchVia(context.Background(), raw, proxy, roots); err == nil || !strings.Contains(err.Error(), safehttp.InvalidDestination) {
				t.Errorf("%s %s: %v", mode, raw, err)
			}
		}
	}
	if mu.Lock(); len(connects) != 2 {
		t.Fatal("a refused host reached the proxy:", connects)
	}
	mu.Unlock()

	for addr, want := range map[string]bool{"198.18.0.67": true, "198.19.255.1": true, "::ffff:198.18.0.1": true,
		"8.8.8.8": true, "127.0.0.1": false, "10.0.0.1": false, "198.20.0.1": true, "192.0.2.1": false} {
		if got := safehttp.Dialable(netip.MustParseAddr(addr)); got != want {
			t.Errorf("dialable %s: %v", addr, got)
		}
	}
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}
