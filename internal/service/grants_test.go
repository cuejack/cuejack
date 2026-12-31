package service

import (
	"context"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// A grant's token is 256 random bits behind a recognisable prefix, shown
// once and stored only as its SHA-256; it authenticates until the grant is
// revoked, and a listing never carries it. The endpoint's port is 0 (off)
// or a port from 1024.
func TestGrantTokens(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: " chatgpt-work "})
	if err != nil || g.Name != "chatgpt-work" || !strings.HasPrefix(g.Token, TokenPrefix) || len(g.Token) != len(TokenPrefix)+43 {
		t.Fatalf("%+v %v", g, err)
	}
	for _, bad := range []string{"", "two\nlines", strings.Repeat("x", 129)} {
		if _, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: bad}); CodeOf(err) != InvalidArgument {
			t.Fatalf("name %q: %v", bad, err)
		}
	}
	if got, err := store.GrantByToken(ctx, task.TokenHash(g.Token)); err != nil || got.ID != g.ID {
		t.Fatalf("the token's hash does not find the grant: %v", err)
	}
	if p, err := svc.Authenticate(ctx, g.Token); err != nil || p.ID != g.ID || p.UsedAt == "" {
		t.Fatalf("authenticate: %+v %v", p, err)
	}
	for _, bad := range []string{"", g.Token + "x", strings.TrimPrefix(g.Token, TokenPrefix), TokenPrefix + "nope"} {
		if _, err := svc.Authenticate(ctx, bad); err != ErrUnauthenticated {
			t.Fatalf("token %q: %v", bad, err)
		}
	}
	list, err := svc.Grants(ctx, Owner)
	if err != nil || len(list.Grants) != 1 || list.Grants[0].UsedAt == "" {
		t.Fatalf("%+v %v", list, err)
	}
	if r, err := svc.RevokeGrant(ctx, Owner, g.ID); err != nil || r.RevokedAt == "" {
		t.Fatalf("revoke: %+v %v", r, err)
	}
	if _, err := svc.Authenticate(ctx, g.Token); err != ErrUnauthenticated {
		t.Fatalf("a revoked token: %v", err)
	}
	if _, err := svc.RevokeGrant(ctx, Owner, "grant_missing"); CodeOf(err) != NotFound {
		t.Fatal(err)
	}

	s, _ := svc.Settings(ctx, Owner)
	for _, port := range []int{-1, 1, 1023, 65536} {
		if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &s.Revision, RemoteMCPPort: &port}); CodeOf(err) != InvalidArgument {
			t.Fatalf("port %d: %v", port, err)
		}
	}
	port := 7420
	if s, err = svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &s.Revision, RemoteMCPPort: &port}); err != nil || s.RemoteMCPPort != 7420 {
		t.Fatalf("%+v %v", s, err)
	}
	off := 0
	if s, err = svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &s.Revision, RemoteMCPPort: &off}); err != nil || s.RemoteMCPPort != 0 {
		t.Fatalf("%+v %v", s, err)
	}
}
