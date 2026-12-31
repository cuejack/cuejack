package task

import (
	"context"
	"errors"
	"testing"
)

// Step 20: a grant keeps only its token's hash, and a revoked grant stays
// listed with its handles attributed. A joined handle belongs to the grant
// that joined it: the fence, a bind and a rebind of another grant (or of a
// local caller) fail, and a revoked grant fails every fenced write.
func TestGrantsFenceJoinedHandles(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	const token = "cjk_secret"
	g, err := s.CreateGrant(ctx, "dot", TokenHash(token))
	if err != nil {
		t.Fatal(err)
	}
	var leaked int
	if err := s.db.QueryRow(`SELECT count(*) FROM grants WHERE token_hash=? OR name=? OR id=?`, token, token, token).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("a token is stored: %d %v", leaked, err)
	}
	conn := "grant:" + g.ID
	a, _, err := s.JoinAgent(ctx, JoinIn{Client: "dot", Surface: "generic", Connection: conn, Key: "k", Grant: g.ID})
	if err != nil || a.Grant != g.ID {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := s.BindJoined(ctx, a.Handle, conn, g.ID, false, true); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []string{"", "grant_other"} {
		if _, err := s.BindJoined(ctx, a.Handle, conn, grant, true, true); !errors.Is(err, ErrOtherGrant) && !errors.Is(err, ErrGrantRevoked) {
			t.Fatalf("rebind from grant %q: %v", grant, err)
		}
		if _, err := s.LeaveAgent(ctx, a.Handle, conn, grant); !errors.Is(err, ErrOtherGrant) && !errors.Is(err, ErrGrantRevoked) {
			t.Fatalf("leave from grant %q: %v", grant, err)
		}
	}
	if err := s.CheckFence(WithFence(ctx, Fence{Handle: a.Handle, Connection: conn})); !errors.Is(err, ErrOtherGrant) {
		t.Fatalf("a local fence on a grant's handle: %v", err)
	}
	fenced := WithFence(ctx, Fence{Handle: a.Handle, Connection: conn, Grant: g.ID})
	if err := s.CheckFence(fenced); err != nil {
		t.Fatal(err)
	}
	// The same key under another connection (grant) is another conversation.
	if b, _, err := s.JoinAgent(ctx, JoinIn{Client: "dot", Surface: "generic", Connection: "mcp-0123456789abcdef", Key: "k"}); err != nil || b.Handle == a.Handle || b.Grant != "" {
		t.Fatalf("%+v %v", b, err)
	}
	if _, left, err := s.RevokeGrant(ctx, g.ID); err != nil || left != 1 {
		t.Fatalf("revoke: %d %v", left, err)
	}
	if err := s.CheckFence(fenced); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("fence after revoke: %v", err)
	}
	if _, err := s.GrantByToken(ctx, TokenHash(token)); !errors.Is(err, ErrGrantRevoked) {
		t.Fatal(err)
	}
	if _, _, err := s.JoinAgent(ctx, JoinIn{Client: "dot", Surface: "generic", Connection: conn, Key: "new", Grant: g.ID}); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("join after revoke: %v", err)
	}
	if left, err := s.AgentByHandle(ctx, a.Handle); err != nil || left.State != AgentLeft || left.Grant != g.ID {
		t.Fatalf("%+v %v", left, err)
	}
	if list, err := s.Grants(ctx); err != nil || len(list) != 1 || list[0].RevokedAt == "" {
		t.Fatalf("%+v %v", list, err)
	}
}
