package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type noTokens struct{}

func (noTokens) Authenticate(context.Context, string) (Principal, error) {
	return Principal{}, errors.New("no")
}

// A 401 names the resource's metadata once an authorization server serves
// the endpoint (RFC 9728 §5.1); without one it is the plain challenge.
func TestResourceMetadataChallenge(t *testing.T) {
	t.Parallel()
	rm := NewRemote(nil, noTokens{}, nil, "test", nil, 7420)
	for _, c := range []struct{ meta, token, want string }{
		{"", "", `Bearer realm="cuejack"`},
		{"", "cja_x", `Bearer realm="cuejack", error="invalid_token"`},
		{"https://r.example/.well-known/oauth-protected-resource/o/x/mcp", "", `Bearer realm="cuejack", resource_metadata="https://r.example/.well-known/oauth-protected-resource/o/x/mcp"`},
		{"https://r.example/.well-known/oauth-protected-resource/o/x/mcp", "cja_x", `Bearer realm="cuejack", resource_metadata="https://r.example/.well-known/oauth-protected-resource/o/x/mcp", error="invalid_token"`},
	} {
		rm.SetResourceMetadata(c.meta)
		req := httptest.NewRequest("POST", "http://127.0.0.1:7420/mcp", nil)
		req.Host = "127.0.0.1:7420"
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		w := httptest.NewRecorder()
		rm.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != c.want {
			t.Fatalf("%+v: %d %q", c, w.Code, w.Header().Get("WWW-Authenticate"))
		}
	}
}
