package oauth

import (
	"html/template"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// authorize serves the consent page. A new request (response_type and the
// rest) is checked and recorded as a connection request that waits for the
// owner; the page then shows its code and reloads itself every 2 seconds
// at ?request=<id> until the owner answers: approved sends the browser back
// to the client with the code, state and iss (RFC 9207), denied and expired
// say so. The page needs no cookie and no script: the relay serves every
// owner's pages from one origin, sandboxed.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	if !getOnly(w, r) {
		return
	}
	q := r.URL.Query()
	if id := q.Get("request"); id != "" && len(q) == 1 {
		s.follow(w, r, id)
		return
	}
	c, err := s.resolveClient(r.Context(), q.Get("client_id"))
	if err != nil {
		s.page(w, http.StatusBadRequest, pageData{Title: "This connection cannot start", Text: err.Error() + "."})
		return
	}
	redirect := q.Get("redirect_uri")
	if redirect == "" && len(c.Redirects) == 1 {
		redirect = c.Redirects[0]
	}
	if !registered(c.Redirects, redirect) {
		s.page(w, http.StatusBadRequest, pageData{Title: "This connection cannot start", Text: "The redirect_uri is not one the client registered."})
		return
	}
	// From here an error goes back to the client (RFC 6749 §4.1.2.1).
	back := func(code, why string) {
		http.Redirect(w, r, s.backURL(redirect, q.Get("state"), url.Values{"error": {code}, "error_description": {why}}), http.StatusFound)
	}
	switch {
	case q.Get("response_type") != "code":
		back("unsupported_response_type", "response_type must be code")
		return
	case q.Get("code_challenge_method") != "S256" || !validChallenge(q.Get("code_challenge")):
		back("invalid_request", "PKCE with code_challenge_method S256 is required")
		return
	case q.Get("resource") != "" && q.Get("resource") != s.resource:
		back("invalid_target", "resource must be "+s.resource)
		return
	}
	request, conn, err := s.svc.OpenConnection(service.ConnectionRequest{Client: c.Name, ClientHost: answerTo(redirect).Hostname()})
	if err != nil {
		s.page(w, http.StatusTooManyRequests, pageData{Title: "Too many requests wait", Text: "Several connection requests already wait for the owner. Try again in a few minutes."})
		return
	}
	s.mu.Lock()
	s.sweep(time.Now())
	s.pending[request] = &pendingAuth{client: c, redirect: redirect, challenge: q.Get("code_challenge"), state: q.Get("state"),
		expires: time.Now().Add(service.ConnectionTTL)}
	s.mu.Unlock()
	s.page(w, http.StatusOK, s.waiting(c.Name, conn.Code, request, redirect))
}

// registered reports whether asked is one of the client's registered
// redirect addresses: the same string, or, for a program on the browser's
// computer, the same http address on loopback at any port (RFC 9700
// §4.1.3, RFC 8252 §7.3): such a program takes a free port each time.
func registered(list []string, asked string) bool {
	if slices.Contains(list, asked) {
		return true
	}
	a, ok := loopbackAddress(asked)
	if !ok {
		return false
	}
	for _, v := range list {
		if r, ok := loopbackAddress(v); ok && r == a {
			return true
		}
	}
	return false
}

// loopbackAddress is v parsed, without its port, when it is an http address
// on localhost, 127.0.0.1 or [::1] with no user info and no fragment. Two of
// them are equal when everything but the port is.
func loopbackAddress(v string) (url.URL, bool) {
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "http" || u.User != nil || strings.Contains(v, "#") {
		return url.URL{}, false
	}
	u.Host = u.Hostname()
	return *u, slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Host)
}

// answerTo is where the browser takes the answer: a redirect address that
// registered accepted, so it parses.
func answerTo(redirect string) *url.URL {
	u, err := url.Parse(redirect)
	if err != nil {
		return &url.URL{}
	}
	return u
}

// follow answers the page's reload of a request.
func (s *Server) follow(w http.ResponseWriter, r *http.Request, request string) {
	s.mu.Lock()
	p, ok := s.pending[request]
	s.mu.Unlock()
	conn, known := s.svc.ConnectionState(request)
	if !ok || !known {
		s.page(w, http.StatusNotFound, pageData{Title: "This request expired", Text: "Start the connection again in the app that asked."})
		return
	}
	switch conn.State {
	case service.ConnectionWaiting:
		s.page(w, http.StatusOK, s.waiting(p.client.Name, conn.Code, request, p.redirect))
	case service.ConnectionApproved:
		conn, _ = s.svc.RedeemConnection(request)
		if conn.State != service.ConnectionApproved {
			s.page(w, http.StatusOK, pageData{Title: "Connected", Text: "You can close this page."})
			return
		}
		code := random(32)
		s.mu.Lock()
		s.codes[hash(code)] = &authCode{client: p.client, redirect: p.redirect, challenge: p.challenge, scope: conn, expires: time.Now().Add(codeTTL)}
		s.mu.Unlock()
		http.Redirect(w, r, s.backURL(p.redirect, p.state, url.Values{"code": {code}}), http.StatusFound)
	case service.ConnectionDenied:
		s.page(w, http.StatusOK, pageData{Title: "Denied", Text: p.client.Name + " was not connected to your Cuejack.",
			Link:     s.backURL(p.redirect, p.state, url.Values{"error": {"access_denied"}, "error_description": {"the owner denied the request"}}),
			LinkText: "Return to " + p.client.Name})
	case service.ConnectionDone:
		s.page(w, http.StatusOK, pageData{Title: "Connected", Text: "You can close this page."})
	default:
		s.page(w, http.StatusOK, pageData{Title: "This request expired", Text: "Nobody approved it within 10 minutes. Start the connection again in the app that asked."})
	}
}

// backURL is the client's redirect address with the answer, state and
// iss (RFC 9207) added to its query.
func (s *Server) backURL(redirect, state string, v url.Values) string {
	u, _ := url.Parse(redirect)
	q := u.Query()
	for k, list := range v {
		q[k] = list
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", s.base)
	u.RawQuery = q.Encode()
	return u.String()
}

// validChallenge: a S256 challenge is 43 base64url characters.
func validChallenge(v string) bool {
	if len(v) != 43 {
		return false
	}
	for _, c := range v {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

type pageData struct {
	Title, Text    string
	Client, Code   string
	Answer         string
	Refresh        string
	Note           string
	Link, LinkText string
}

func (s *Server) waiting(name, code, request, redirect string) pageData {
	to := answerTo(redirect)
	answer := "The answer goes to " + to.Host + "."
	if loopbackHost(to.Hostname()) {
		answer = "The answer goes to a program on this computer (" + to.Host + "). Any program can call itself " + name + ": approve only if you started this sign-in here."
	}
	note := "This connection passes the relay " + s.relayHost
	if s.operator != "" {
		note += " (run by " + s.operator + ")"
	}
	note += ". It can see the requests. Your computer issues and checks every key."
	return pageData{Title: name + " wants to use your Cuejack", Client: name, Code: code, Answer: answer,
		Text:    approveIn(runtime.GOOS == "darwin", service.PhoneApp, code),
		Refresh: "2;url=" + "?" + url.Values{"request": {request}}.Encode(), Note: note}
}

// approveIn says where the owner answers the request. Only a Mac has the menu
// bar; elsewhere it is the command.
func approveIn(mac, phoneApp bool, code string) string {
	command := "in a terminal on the computer that runs Cuejack, only if you started this sign-in: cuejack remote approve " + code
	switch {
	case mac && phoneApp:
		return "Approve it on your iPhone or in the Mac menu bar. Check that this code is the same there."
	case mac:
		return "Approve it in the Mac menu bar. Check that this code is the same there."
	case phoneApp:
		return "Approve it on your iPhone, if this code is the same there, or " + command
	}
	return "Approve it " + command
}

func (s *Server) page(w http.ResponseWriter, status int, d pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(status)
	_ = consentPage.Execute(w, d)
}

var consentPage = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="{{.Refresh}}">{{end}}
<title>{{.Title}}</title>
<style>
body{margin:0;font-family:-apple-system,system-ui,sans-serif;background:#fff;color:#111;display:flex;flex-direction:column;min-height:100vh}
main{flex:1;display:flex;flex-direction:column;align-items:center;padding:56px 28px 24px;gap:18px;text-align:center}
.logos{display:flex;align-items:center;gap:10px}
.logo{width:44px;height:44px;border-radius:12px;display:flex;align-items:center;justify-content:center;font-weight:700}
h1{font-size:24px;margin:0}
p{font-size:15px;color:#555;line-height:1.45;margin:0;max-width:30em}
.code{font:700 38px ui-monospace,Menlo,monospace;letter-spacing:6px;padding:14px 22px;border-radius:14px;background:#f1f1f1}
.wait{display:flex;align-items:center;gap:8px;font-size:14px;color:#777}
.dot{width:8px;height:8px;border-radius:4px;background:#f0a020}
footer{padding:0 28px 40px;font-size:12px;color:#999;line-height:1.5;text-align:center}
a{color:#0a84ff}
</style></head>
<body><main>
<div class="logos"><span class="logo" style="background:#111;color:#fff">AI</span><span style="font-size:22px;color:#999">→</span><span class="logo" style="background:#14171c;color:#e26141;font-family:ui-monospace,Menlo,monospace;font-size:13px">CJ</span></div>
<h1>{{.Title}}</h1>
<p>{{.Text}}</p>
{{if .Code}}<span class="code">{{.Code}}</span>
<span class="wait"><span class="dot"></span>Waiting for your approval…</span>
<p>{{.Answer}}</p>{{end}}
{{if .Link}}<p><a href="{{.Link}}">{{.LinkText}}</a></p>{{end}}
</main>
{{if .Note}}<footer>{{.Note}}</footer>{{end}}
</body></html>
`))
