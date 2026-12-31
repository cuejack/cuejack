package local

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

// tableClock is the tables' wall clock that the test moves.
type tableClock struct {
	mu   sync.Mutex
	skew time.Duration
}

func (c *tableClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.skew)
}

func (c *tableClock) add(d time.Duration) {
	c.mu.Lock()
	c.skew += d
	c.mu.Unlock()
}

// TestTablesThroughTheDaemon runs two daemons and a local relay: the
// host keeps its tables' rooms open at the relay, the player reaches the
// host through them; join, messages both ways, the host away, kick,
// expiry and close.
// Serial: its machines call each other.
func TestTablesThroughTheDaemon(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	relayURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	clock := &tableClock{}
	host, player := newFedDaemon(t), newFedDaemon(t)
	// Neither daemon has settings: tables use the relay setting's
	// default, here the local relay.
	for _, d := range []*fedDaemon{host, player} {
		d.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
		d.opts.TableNow = clock.now
		d.opts.DefaultRelay = relayURL
		d.relay = ""
		d.start()
	}
	owner, p := host.owner(), player.owner()
	created, err := owner.CreateTable(ctx, table.CreateRequest{Name: "pair", As: "Robin"})
	if err != nil || created.Link == nil || !created.Link.Connected {
		t.Fatalf("create %+v %v", created, err)
	}
	list, _ := owner.Tables(ctx)
	if list.Identity.Relay != relayURL {
		t.Fatalf("identity %+v", list.Identity)
	}
	inv, err := owner.InviteTable(ctx, "pair", service.TableInviteRequest{Reusable: true})
	if err != nil || !strings.HasPrefix(inv.Code, table.CodePrefix) {
		t.Fatalf("invite %+v %v", inv, err)
	}

	// The agent socket has no table operation.
	agent := NewClient(player.dir, service.Agent)
	defer agent.Close()
	if _, err := agent.JoinTable(ctx, table.JoinRequest{Code: inv.Code, As: "Alice"}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("agent join: %v", err)
	}
	if _, err := agent.Tables(ctx); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("agent list: %v", err)
	}

	// The player dials the room that the code names.
	preview, err := p.PreviewTable(ctx, inv.Code)
	if err != nil || preview.Name != "pair" || preview.Host.Fingerprint != list.Identity.Fingerprint {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if got, _ := p.Tables(ctx); len(got.Tables) != 0 {
		t.Fatalf("a preview joined: %+v", got.Tables)
	}
	if _, err := p.JoinTable(ctx, table.JoinRequest{Code: inv.Code, As: "Alice"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the host sees Alice connected", func() bool {
		v, err := owner.ShowTable(ctx, created.ID)
		return err == nil && len(v.Players) == 1 && v.Players[0].Connected
	})

	// Seats are the owner's; the agents tool with scope table lists the
	// seated teammates with presence only; send reaches one, through the
	// host, both ways, and a keyless retry is the same message.
	hs := host.session(t, "claude:hs", "/tmp/cj-table-host")
	ps := player.session(t, "claude:ps", "/tmp/cj-table-player")
	if _, err := agent.SeatTable(ctx, "pair", ps); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("agent seat: %v", err)
	}
	if _, err := owner.SeatTable(ctx, "pair", hs); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SeatTable(ctx, "pair", ps); err != nil {
		t.Fatal(err)
	}
	mate := table.Qualified(hs, created.ID)
	waitFor(t, "the player's session lists the host's", func() bool {
		l, err := player.agent().Agents(ctx, service.AgentsRequest{Originator: "claude:ps", Scope: service.ScopeTable})
		return err == nil && len(l.Agents) == 1 && l.Agents[0].Handle == mate && l.Agents[0].Person == "Robin" && l.Agents[0].Cwd == ""
	})
	if l, err := host.agent().Agents(ctx, service.AgentsRequest{Originator: "claude:other", Scope: service.ScopeTable}); err == nil && len(l.Agents) != 0 {
		t.Fatalf("an unseated caller lists %+v", l.Agents)
	}
	sent, err := player.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:ps", To: mate, Text: "hello host", Delivery: "queue"})
	if err != nil || sent.Status != "delivered" {
		t.Fatalf("send %+v %v", sent, err)
	}
	again, err := player.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:ps", To: mate, Text: "hello host", Delivery: "queue"})
	if err != nil || again.MessageID != sent.MessageID || !again.Deduplicated {
		t.Fatalf("retry %+v %v", again, err)
	}
	n, err := host.agent().Notices(ctx, service.NoticesRequest{Originator: "claude:hs"}, 0)
	if err != nil || len(n.Notices) != 1 || n.Notices[0].Message == nil || n.Notices[0].Message.Metadata.Table == nil || n.Notices[0].Message.Metadata.Table.Person != "Alice" {
		t.Fatalf("host notices %+v %v", n, err)
	}
	var back string
	waitFor(t, "the host's session lists the player's", func() bool {
		l, err := host.agent().Agents(ctx, service.AgentsRequest{Originator: "claude:hs", Scope: service.ScopeTable})
		if err != nil || len(l.Agents) != 1 {
			return false
		}
		back = l.Agents[0].Handle
		return true
	})
	reply, err := host.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:hs", To: back, Text: "hello player", Delivery: "queue"})
	if err != nil || reply.Status != "delivered" {
		t.Fatalf("reply %+v %v", reply, err)
	}
	n, err = player.agent().Notices(ctx, service.NoticesRequest{Originator: "claude:ps"}, 0)
	if err != nil || len(n.Notices) != 1 || n.Notices[0].Message == nil || n.Notices[0].Message.Metadata.Table == nil || n.Notices[0].Message.Metadata.Table.Person != "Robin" {
		t.Fatalf("player notices %+v %v", n, err)
	}
	if v, err := owner.ShowTable(ctx, "pair"); err != nil || len(v.Seats) != 2 || len(v.Messages) != 2 {
		t.Fatalf("show %+v %v", v, err)
	}

	// The host away: the relay refuses the player with the reason, and
	// the player's link says it; the host's return reopens the room and
	// the link reconnects.
	host.halt()
	waitFor(t, "the player sees the host away", func() bool {
		v, err := p.ShowTable(ctx, created.ID)
		return err == nil && v.Link != nil && !v.Link.Connected && strings.Contains(v.Link.Error, "the host is away")
	})
	host.start()
	waitFor(t, "the player reconnects", func() bool {
		v, err := p.ShowTable(ctx, created.ID)
		return err == nil && v.Link != nil && v.Link.Connected
	})

	// Kick: the player's copy goes.
	if _, err := owner.KickTable(ctx, "pair", "Alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the kicked player's copy is deleted", func() bool {
		got, err := p.Tables(ctx)
		return err == nil && len(got.Tables) == 0
	})

	// Expiry: a temporary table ends at its end on both sides.
	brief, err := owner.CreateTable(ctx, table.CreateRequest{Name: "brief", As: "Robin", ExpiresSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	binv, err := owner.InviteTable(ctx, "brief", service.TableInviteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.JoinTable(ctx, table.JoinRequest{Code: binv.Code, As: "Alice"}); err != nil {
		t.Fatal(err)
	}
	clock.add(time.Hour)
	// The sweeps may sleep up to 30 s, longer than waitFor.
	waitWithin(t, 45*time.Second, "the temporary table ends on both sides", func() bool {
		hl, herr := owner.Tables(ctx)
		pl, perr := p.Tables(ctx)
		for _, v := range hl.Tables {
			if v.ID == brief.ID {
				return false
			}
		}
		return herr == nil && perr == nil && len(pl.Tables) == 0
	})

	// Close: the player's copy goes.
	cinv, err := owner.InviteTable(ctx, "pair", service.TableInviteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.JoinTable(ctx, table.JoinRequest{Code: cinv.Code, As: "Bob"}); !strings.Contains(errText(err), "you were removed from this table") {
		t.Fatalf("the kicked key rejoins: %v", err)
	}
	if _, err := owner.CloseTable(ctx, "pair"); err != nil {
		t.Fatal(err)
	}
	if got, _ := owner.Tables(ctx); len(got.Tables) != 0 {
		t.Fatalf("host tables after close: %+v", got.Tables)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	waitWithin(t, 15*time.Second, what, ok)
}

func waitWithin(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting: %s", what)
}
