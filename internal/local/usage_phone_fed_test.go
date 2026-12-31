package local_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/usageview"
)

// On a real daemon, a paired device's `usage.view` on the native channel
// and `GET /v1/usage/view` on the owner socket give one document. The two
// reads are two moments, so the time of the read (`asOf`) is set equal;
// every other byte is equal in the encoder that both routes share.
func TestUsageViewOnThePhoneChannel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
		Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Adjust: host.Adjustments{Models: []string{"small"}}}
	d := startDirectWith(t, directConfig{set: func(o *local.Options) { o.Config = host.ProfilesConfig(plugins, []host.Profile{fake}) }})
	// One synthetic turn with tokens, now, so the view has figures.
	agent := local.NewClient(d.dir, service.Agent)
	defer agent.Close()
	off := false
	tk, err := agent.Delegate(ctx, service.DelegateRequest{Originator: "usage-fixture", Key: "k0", Profile: "fake", Cwd: d.dir, Brief: "synthetic only", Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	st, err := task.Open(filepath.Join(d.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c, err := st.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	st.SetIncarnation(ctx, c.SessionID, "inc_k0")
	a, err := st.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	count := func(n int64) harness.TokenCount { return harness.TokenCount{State: harness.TokensReported, Value: n} }
	u := &task.ObservedUsage{State: task.UsageReported, Provider: "fake", TurnUsage: harness.TurnUsage{Decoder: "fake.1", Source: harness.SourceModelUsage,
		Models: []harness.ModelUsage{{Model: "model-a", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn, Input: count(1200), Output: count(340), CacheRead: count(56000), CacheWrite: count(780), Reasoning: count(0)}}}}
	at := time.Now().UTC().Format(time.RFC3339)
	if err := st.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Seq: 1, Turn: 1, At: at}, {Kind: task.ObsTurnEnd, Seq: 2, Turn: 1, At: at, StopReason: "end_turn", Usage: u}}); err != nil {
		t.Fatal(err)
	}

	e, err := d.owner().EnrollDevice(ctx, service.EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := d.open(rc.ChannelPath, newX25519(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx, relay.CloseNormal)
	id := uint64(0)
	phone := func(op string, args any) relay.Reply {
		t.Helper()
		b, _ := json.Marshal(args)
		id++
		msg, err := relay.Call{ID: id, Op: op, Args: b}.Encode()
		if err != nil {
			t.Fatal(err)
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := conn.Send(cctx, msg); err != nil {
			t.Fatal(err)
		}
		raw, err := conn.Recv(cctx)
		if err != nil {
			t.Fatal(err)
		}
		m, err := relay.DecodeChannelFromMac(raw)
		r, ok := m.(relay.Reply)
		if err != nil || !ok || r.ID != id {
			t.Fatalf("%s: %+v %v", op, m, err)
		}
		return r
	}
	if r := phone("pair", map[string]string{"code": e.Code, "name": "phone"}); r.Status != 200 {
		t.Fatalf("pair = %d: %s", r.Status, r.Body)
	}
	// A zone a day away from UTC for a part of each day: the phone's
	// days are its own zone's, also on this Mac.
	for _, sel := range []usageview.Selection{
		{Period: usageview.PeriodToday, By: service.UsageByModel, Zone: "Pacific/Kiritimati"},
		{Period: usageview.Period7, By: service.UsageByHarness, Machine: "this", Zone: "Asia/Shanghai"},
		{Period: usageview.Period30, By: service.UsageByMachine, Zone: "America/Los_Angeles"},
	} {
		const seq = 41
		args := map[string]any{"period": sel.Period, "by": sel.By, "zone": sel.Zone, "seq": seq}
		if sel.Machine != "" {
			args["machine"] = sel.Machine
		}
		r := phone("usage.view", args)
		if r.Status != 200 {
			t.Fatalf("%+v = %d: %s", sel, r.Status, r.Body)
		}
		var got usageview.View
		if err := json.Unmarshal(r.Body, &got); err != nil {
			t.Fatal(err)
		}
		want, err := d.owner().UsageView(ctx, sel, seq)
		if err != nil {
			t.Fatal(err)
		}
		if got.Selection != sel || got.Seq != seq || got.Zone != sel.Zone || got.Empty || got.Figure.Exact != "58,320" || len(got.Groups) != 1 {
			t.Fatalf("%+v: %+v seq %d zone %q figure %+v groups %d", sel, got.Selection, got.Seq, got.Zone, got.Figure, len(got.Groups))
		}
		// The two reads can be on two sides of a second, and of the
		// zone's midnight: then the days differ, which is no difference
		// of the routes. That rare run proves nothing and is skipped.
		if got.Max != want.Max {
			t.Skipf("the zone's day changed between the two reads (%s, %s)", got.Max, want.Max)
		}
		got.AsOf = want.AsOf
		var g, w bytes.Buffer
		if err := service.EncodeJSON(&g, got); err != nil {
			t.Fatal(err)
		}
		if err := service.EncodeJSON(&w, want); err != nil {
			t.Fatal(err)
		}
		if g.String() != w.String() {
			t.Fatalf("%+v: the phone's document is not the owner socket's:\n%s\n%s", sel, g.String(), w.String())
		}
	}
}
