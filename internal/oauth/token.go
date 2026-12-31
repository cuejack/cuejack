package oauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

func oauthError(code, why string) map[string]string {
	return map[string]string{"error": code, "error_description": why}
}

// token is the token endpoint: an authorization code with its PKCE
// verifier makes the grant; a refresh token rotates. Every answer has
// Cache-Control: no-store.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, oauthError("invalid_request", "POST only"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_request", "the body must be application/x-www-form-urlencoded"))
		return
	}
	f := r.PostForm
	if f.Get("resource") != "" && f.Get("resource") != s.resource {
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_target", "resource must be "+s.resource))
		return
	}
	switch f.Get("grant_type") {
	case "authorization_code":
		s.redeem(w, r, f.Get("code"), f.Get("code_verifier"), f.Get("client_id"), f.Get("redirect_uri"))
	case "refresh_token":
		s.refresh(w, r, f.Get("refresh_token"), f.Get("client_id"))
	default:
		writeJSON(w, http.StatusBadRequest, oauthError("unsupported_grant_type", "grant_type is authorization_code or refresh_token"))
	}
}

// redeem turns a code into the grant and its first tokens. A code is good
// once, for one minute, for its client and redirect address, with the
// verifier of its challenge; a second use is refused.
func (s *Server) redeem(w http.ResponseWriter, r *http.Request, code, verifier, clientID, redirect string) {
	invalid := func(why string) { writeJSON(w, http.StatusBadRequest, oauthError("invalid_grant", why)) }
	s.mu.Lock()
	c, ok := s.codes[hash(code)]
	usable := ok && !c.used && time.Now().Before(c.expires)
	if usable {
		c.used = true
	}
	s.mu.Unlock()
	switch {
	case !usable:
		invalid("the code is not valid, expired or was used")
		return
	case c.client.ID != clientID:
		invalid("the code was issued to another client")
		return
	case redirect != "" && redirect != c.redirect || redirect == "" && len(c.client.Redirects) > 1:
		invalid("redirect_uri does not match the authorization request")
		return
	case !pkce(verifier, c.challenge):
		invalid("code_verifier does not match the code_challenge")
		return
	}
	refresh := refreshPrefix + random(32)
	name := c.client.Name
	if len(name) > 128 {
		name = name[:128]
	}
	g, err := s.svc.CreateConsentGrant(r.Context(), task.OAuthGrant{Name: name, ClientID: c.client.ID, Resource: s.resource,
		Scope: task.GrantScope{AllMacs: c.scope.AllMacs, Risky: c.scope.Risky}, RefreshHash: task.TokenHash(refresh), RefreshExpires: time.Now().Add(RefreshTTL)})
	if err != nil {
		fmt.Fprintf(s.log, "oauth: the grant for %s was not recorded: %v\n", c.client.Host, err)
		writeJSON(w, http.StatusInternalServerError, oauthError("server_error", "the grant was not recorded"))
		return
	}
	s.issue(w, g.ID, refresh)
}

// refresh rotates a refresh token: the old one is spent in the same ledger
// transaction that records the new one.
func (s *Server) refresh(w http.ResponseWriter, r *http.Request, token, clientID string) {
	refresh := refreshPrefix + random(32)
	g, err := s.svc.RefreshConsentGrant(r.Context(), task.TokenHash(token), clientID, s.resource, task.TokenHash(refresh), time.Now().Add(RefreshTTL))
	switch {
	case errors.Is(err, task.ErrNotFound), errors.Is(err, task.ErrGrantRevoked), errors.Is(err, task.ErrInvalid):
		writeJSON(w, http.StatusBadRequest, oauthError("invalid_grant", "the refresh token is not valid, expired, was used, or its grant was revoked"))
		return
	case err != nil:
		fmt.Fprintf(s.log, "oauth: a refresh failed: %v\n", err)
		writeJSON(w, http.StatusInternalServerError, oauthError("server_error", "the refresh was not recorded"))
		return
	}
	s.issue(w, g.ID, refresh)
}

func (s *Server) issue(w http.ResponseWriter, grant, refresh string) {
	access := accessPrefix + random(32)
	now := time.Now()
	s.mu.Lock()
	s.sweep(now)
	s.access[hash(access)] = accessToken{grant: grant, expires: now.Add(AccessTTL)}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(AccessTTL / time.Second),
		"refresh_token": refresh,
	})
}

// pkce checks a verifier against its S256 challenge (RFC 7636 §4.6).
func pkce(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}
