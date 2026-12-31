package local

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

// The Tables gap (remote-oauth.md): a connected agent's handle that the
// owner seats at a table obeys its grant on the table paths too. While
// the grant is active it lists its teammates (agents with scope table)
// and sends to a qualified handle; once revoked its seat goes, and a call
// under its fence is refused on both paths.
// Serial: its machines call each other.
func TestSeatedGrantObeysItsGrant(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	host, player := newFedDaemon(t), newFedDaemon(t)
	for _, d := range []*fedDaemon{host, player} {
		d.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
		d.opts.DefaultRelay = "ws" + strings.TrimPrefix(srv.URL, "http")
		d.start()
	}
	owner, p := host.owner(), player.owner()
	created, err := owner.CreateTable(ctx, table.CreateRequest{Name: "pair", As: "Robin"})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := owner.InviteTable(ctx, "pair", service.TableInviteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.JoinTable(ctx, table.JoinRequest{Code: inv.Code, As: "Alice"}); err != nil {
		t.Fatal(err)
	}
	hs := host.session(t, "claude:hs", "/tmp/cj-grant-table-host")
	if _, err := owner.SeatTable(ctx, "pair", hs); err != nil {
		t.Fatal(err)
	}

	// The player's connected agent, seated by its owner.
	svc := player.svc.Load()
	g, err := p.CreateGrant(ctx, service.GrantRequest{Name: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	connection := "grant:" + g.ID
	j, err := svc.Join(ctx, service.Agent, service.JoinRequest{Client: "tool", Surface: service.SurfaceGeneric, Connection: connection, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.SeatTable(ctx, "pair", j.Handle); err != nil {
		t.Fatal(err)
	}
	fenced := service.WithJoined(ctx, service.BindRequest{Handle: j.Handle, Connection: connection, Grant: g.ID})
	mate := table.Qualified(hs, created.ID)
	waitFor(t, "the seated agent lists the host's session", func() bool {
		l, err := svc.Agents(fenced, service.Agent, service.AgentsRequest{Originator: j.Originator, Scope: service.ScopeTable})
		return err == nil && len(l.Agents) == 1 && l.Agents[0].Handle == mate
	})
	sent, err := svc.Send(fenced, service.Agent, service.SendRequest{Originator: j.Originator, To: mate, Text: "hello", Delivery: "queue"})
	if err != nil || sent.Status != "delivered" {
		t.Fatalf("send %+v %v", sent, err)
	}

	// Revoked: its seat goes, and both paths refuse a call under its fence.
	if _, err := p.RevokeGrant(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the revoked grant's handle leaves its seat on both sides", func() bool {
		for _, c := range []*Client{p, owner} {
			v, err := c.ShowTable(ctx, created.ID)
			if err != nil {
				return false
			}
			for _, s := range v.Seats {
				if strings.HasPrefix(s.Handle, j.Handle) {
					return false
				}
			}
		}
		return true
	})
	if _, err := svc.Agents(fenced, service.Agent, service.AgentsRequest{Originator: j.Originator, Scope: service.ScopeTable}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("agents after revoke: %v", err)
	}
	if _, err := svc.Send(fenced, service.Agent, service.SendRequest{Originator: j.Originator, To: mate, Text: "late", Delivery: "queue"}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("send after revoke: %v", err)
	}
}
