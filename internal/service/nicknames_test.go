package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func TestTableCardShowsTheShownName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": ""})
	names.Store("s2", harness.Name{}) // the live read succeeds with no name
	cards := svc.Describe(ctx, []string{h["s1"], h["s2"]})
	if got := cards[h["s1"]].Name; got != (task.RecordedName{Name: "lead", Source: task.NameUser}) {
		t.Fatalf("user name card: %+v", got)
	}
	if got := cards[h["s2"]].Name; got != (task.RecordedName{}) {
		t.Fatalf("unnamed card: %+v", got)
	}
}

func TestRefusalsUseTheShownName(t *testing.T) {
	t.Parallel()
	exec := task.Agent{Handle: "claude-impl-000048", Kind: task.KindExecutor, Name: task.RecordedName{Name: "Fix tests", Source: task.NameTask}}
	owner := task.Agent{Handle: "claude-impl-000048", Kind: task.KindExecutor, Name: task.RecordedName{Name: "Owner title", Source: task.NameOwner}}
	for _, f := range []func(error, task.Agent) error{sendError, peerError} {
		if err := f(task.ErrNotTarget, exec); !strings.Contains(err.Error(), "claude-impl-000048 (Calypso · Fix tests)") {
			t.Fatal(err)
		}
		if err := f(task.ErrNotTarget, owner); !strings.Contains(err.Error(), "claude-impl-000048 (Owner title)") {
			t.Fatal(err)
		}
	}
}

// An older peer's detail (the handle as name, no source) reads as the list line
// of the same snapshot reads: both show the nickname.
func TestLinkAgentSendsTheRecordedName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": ""})
	names.Store("s2", harness.Name{})
	g := MachineGrant{ID: "grant_a", Scopes: federation.Scopes{View: true}}
	for native, want := range map[string]task.RecordedName{"s1": {Name: "lead", Source: task.NameUser}, "s2": {}} {
		d, err := svc.LinkAgent(ctx, g, h[native])
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(d)
		var wire struct {
			Name   string `json:"name"`
			Source string `json:"nameSource"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil || (task.RecordedName{Name: wire.Name, Source: wire.Source}) != want ||
			strings.Contains(string(raw), task.Nickname(h[native])) {
			t.Fatalf("%s on the wire: %s", native, raw)
		}
		// This build's reader shows the name it makes from it.
		got, err := readLinkDetail(raw, "b", h[native])
		shown, source := task.Shown(want, h[native])
		if err != nil || got.Name != shown || got.NameSource != source || got.Handle != h[native]+"@b" {
			t.Fatalf("%s read: %+v %v", native, got.AgentView, err)
		}
	}
	// An older peer: list line and live detail agree.
	m := pairedB(t, s, true)
	old := "claude-cli-aaaaaa"
	seeB(svc, m, bSession(old, old))
	l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeAll})
	if err != nil {
		t.Fatal(err)
	}
	var line AgentView
	for _, a := range l.Agents {
		if a.Handle == old+"@b" {
			line = a
		}
	}
	d, err := readLinkDetail([]byte(`{"handle":"`+old+`","name":"`+old+`","status":"idle","kind":"session","tasks":[]}`), "b", old)
	if err != nil || line.Name != task.ShownName(task.Nickname(old)) || d.Name != line.Name || d.NameSource != line.NameSource {
		t.Fatalf("list %q %q, detail %q %q, %v", line.Name, line.NameSource, d.Name, d.NameSource, err)
	}
}

func TestHandleValuedNameKeepsItsSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openRoster(t, pullFake{names: &sync.Map{}})
	m := pairedB(t, s, true)
	sources := []string{task.NameOwner, task.NameUser, task.NameAuto, task.NamePreview}
	var agents []StatusAgent
	for i, source := range sources {
		h := fmt.Sprintf("claude-cli-%06d", i)
		a := bSession(h, h)
		a.Source = source
		agents = append(agents, a)
	}
	seeB(svc, m, agents...)
	l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeAll})
	if err != nil || len(l.Agents) != len(sources) {
		t.Fatal(l, err)
	}
	for _, v := range l.Agents {
		bare := strings.TrimSuffix(v.Handle, "@b")
		if string(v.Name) != bare || v.NameSource == "" || v.NameSource == task.NameNickname {
			t.Fatalf("list: %+v", v)
		}
	}
	for _, source := range sources {
		h := "claude-cli-ffffff"
		d, err := readLinkDetail([]byte(`{"handle":"`+h+`","name":"`+h+`","nameSource":"`+source+`","status":"idle","kind":"session","tasks":[]}`), "b", h)
		if err != nil || string(d.Name) != h || d.NameSource != source {
			t.Fatalf("%s detail: %q %q %v", source, d.Name, d.NameSource, err)
		}
	}
}

func TestForwardNamesComeFromTheMessageRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": ""})
	names.Store("s2", harness.Name{})
	for _, c := range []struct{ from, to, want string }{{"s1", h["s2"], ""}, {"s2", h["s1"], "lead"}} {
		r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:" + c.from, To: c.to, Text: "x"})
		if err != nil {
			t.Fatal(err)
		}
		out, err := svc.receipt(ctx, MachineGrant{}, task.Receipt{Outcome: task.ReceiptCommitted, Kind: task.ReceiptSend, MessageID: r.MessageID})
		if err != nil || out.Sent == nil || out.Sent.ToName != c.want {
			t.Fatalf("receipt to %s: %+v %v", c.to, out.Sent, err)
		}
		req, err := svc.queuedSend(ctx, task.Forward{MessageID: r.MessageID})
		sender := map[string]string{"s1": "lead", "s2": ""}[c.from]
		if err != nil || req.FromName != sender {
			t.Fatalf("queued from %s: %+v %v", c.from, req, err)
		}
	}
	missing := "msg_" + strings.Repeat("0", 32)
	if _, err := svc.receipt(ctx, MachineGrant{}, task.Receipt{Outcome: task.ReceiptCommitted, Kind: task.ReceiptSend, MessageID: missing}); err == nil {
		t.Fatal("a failed message read gave a receipt")
	}
	if _, err := svc.queuedSend(ctx, task.Forward{MessageID: missing}); err == nil {
		t.Fatal("a failed message read gave a request")
	}
}
