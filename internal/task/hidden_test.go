package task

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// connectedAgent joins a handle of a new app grant with key and returns
// it with its connection.
func (f *fixture) connectedAgent(name, key string) (Agent, string) {
	f.t.Helper()
	g, err := f.s.CreateGrant(f.ctx, name, TokenHash("cjk_"+name))
	if err != nil {
		f.t.Fatal(err)
	}
	conn := "grant:" + g.ID
	a, _, err := f.s.JoinAgent(f.ctx, JoinIn{Client: name, Surface: "generic", Connection: conn, Key: key, Grant: g.ID})
	if err != nil {
		f.t.Fatal(err)
	}
	return a, conn
}

func (f *fixture) agent(handle string) Agent {
	f.t.Helper()
	a, err := f.s.AgentByHandle(f.ctx, handle)
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

func (f *fixture) listed(handle string) bool {
	f.t.Helper()
	list, _, err := f.s.Agents(f.ctx, false)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, a := range list {
		if a.Handle == handle {
			return true
		}
	}
	return false
}

func TestHiddenHandleStaysValidAndReturnsOnCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, conn := f.connectedAgent("dot", "k")
	sender := f.peer("sa")
	fenced := WithFence(f.ctx, Fence{Handle: a.Handle, Connection: conn, Grant: a.Grant})
	if _, err := f.s.Subscribe(fenced, Subscription{ID: "sub_0123456789", Grant: a.Grant, Originator: a.Originator,
		Target: json.RawMessage(`{}`), ExpiresAt: Stamp(time.Now().Add(time.Hour))}); err != nil {
		t.Fatal(err)
	}
	// Contact before the hide does not count.
	if _, err := f.s.BindJoined(f.ctx, a.Handle, conn, a.Grant, false, true); err != nil {
		t.Fatal(err)
	}
	h, err := f.s.ForgetAgent(f.ctx, a.Handle, "Removed.")
	if err != nil || !h.Hidden() || h.State != AgentActive || h.ForgotAt == "" {
		t.Fatalf("%+v %v", h, err)
	}
	again, err := f.s.ForgetAgent(f.ctx, a.Handle, "Again.")
	if err != nil || again.ForgotAt != h.ForgotAt || again.ForgetReason != "Removed." {
		t.Fatalf("a repeat keeps the first hide: %+v %v", again, err)
	}
	if f.listed(a.Handle) {
		t.Fatal("a hidden handle is listed")
	}
	if n, err := f.s.HiddenCount(f.ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := f.s.CheckFence(fenced); err != nil {
		t.Fatal("the fence holds while hidden:", err)
	}
	m, _ := f.send(SendIn{Sender: sender, Recipient: a.Handle, Key: "1", Body: "while hidden"})
	if got, _ := f.s.Notices(f.ctx, a.Originator, nil); len(got) != 1 || got[0].Message.ID != m.ID {
		t.Fatal("the message is kept for the hidden handle", got)
	}
	if sub, err := f.s.GrantSubscription(f.ctx, a.Grant, "sub_0123456789"); err != nil || sub.Originator != a.Originator {
		t.Fatal("the subscription stays", sub, err)
	}
	// A fenced write or a channel check is no contact.
	if err := f.s.CheckFence(fenced); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.BindJoined(f.ctx, a.Handle, conn, a.Grant, false, false); err != nil || !f.agent(a.Handle).Hidden() {
		t.Fatal("a channel check shows the handle", err)
	}
	b, err := f.s.BindJoined(f.ctx, a.Handle, conn, a.Grant, false, true)
	if err != nil || b.Hidden() || b.Handle != a.Handle || !f.listed(a.Handle) || f.agent(a.Handle).Hidden() {
		t.Fatalf("the next call shows it again: %+v %v", b, err)
	}
	if pm, _ := f.s.PeerMessageByID(f.ctx, m.ID); pm.State != MessageQueued {
		t.Fatal(pm.State)
	}
	// The owner's unhide shows a hidden handle again; a repeat is no change.
	if _, err := f.s.ForgetAgent(f.ctx, a.Handle, "Removed."); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if u, err := f.s.UnhideAgent(f.ctx, a.Handle); err != nil || u.Hidden() || !f.listed(a.Handle) {
			t.Fatalf("unhide: %+v %v", u, err)
		}
	}
	local, _, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "pi", Surface: "generic", Connection: "mcp-0123456789abcdef", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ForgetAgent(f.ctx, local.Handle, "x"); !errors.Is(err, ErrNotTarget) {
		t.Fatal("a local joined handle is hidden:", err)
	}
	if _, err := f.s.UnhideAgent(f.ctx, local.Handle); !errors.Is(err, ErrNotTarget) {
		t.Fatal(err)
	}
}

func TestHiddenHandleReturnsOnSameKeyJoin(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, conn := f.connectedAgent("dot", "k")
	if _, err := f.s.ForgetAgent(f.ctx, a.Handle, "Removed."); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "dot", Surface: "generic", Connection: conn, Key: "k", Name: "other", Grant: a.Grant}); !errors.Is(err, ErrJoinKeyReused) {
		t.Fatal(err)
	}
	if !f.agent(a.Handle).Hidden() {
		t.Fatal("a refused join shows the handle")
	}
	b, created, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "dot", Surface: "generic", Connection: conn, Key: "k", Grant: a.Grant})
	if err != nil || created || b.Handle != a.Handle || b.Hidden() || !f.listed(a.Handle) {
		t.Fatalf("%+v %v %v", b, created, err)
	}
}

func TestSweepHidesIdleUnsubscribedHandles(t *testing.T) {
	f := newFixture(t)
	idle, conn := f.connectedAgent("idle", "k")
	sibling, _, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "idle", Surface: "generic", Connection: conn, Key: "sibling", Grant: idle.Grant})
	if err != nil {
		t.Fatal(err)
	}
	subscribed, subConn := f.connectedAgent("subscribed", "k")
	recent, _ := f.connectedAgent("recent", "k")
	contact := func(handle string, ago time.Duration) {
		t.Helper()
		if _, err := f.s.write(`UPDATE agents SET contact_at=? WHERE handle=?`, Stamp(time.Now().Add(-ago)), handle); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []string{idle.Handle, subscribed.Handle} {
		contact(h, 8*24*time.Hour)
	}
	contact(recent.Handle, time.Hour)
	// The sibling is in use now: its grant's last request is now.
	if _, err := f.s.write(`UPDATE grants SET used_at=? WHERE id=?`, now(), idle.Grant); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.BindJoined(f.ctx, sibling.Handle, conn, idle.Grant, false, true); err != nil {
		t.Fatal(err)
	}
	fenced := WithFence(f.ctx, Fence{Handle: subscribed.Handle, Connection: subConn, Grant: subscribed.Grant})
	if _, err := f.s.Subscribe(fenced, Subscription{ID: "sub_0123456789", Grant: subscribed.Grant, Originator: subscribed.Originator,
		Target: json.RawMessage(`{}`), ExpiresAt: Stamp(time.Now().Add(time.Hour))}); err != nil {
		t.Fatal(err)
	}
	hidden, ended, err := f.s.SweepHidden(f.ctx, time.Now())
	if err != nil || len(hidden) != 1 || hidden[0] != idle.Handle || len(ended) != 0 {
		t.Fatal(hidden, ended, err)
	}
	if a := f.agent(idle.Handle); !a.Hidden() || a.ForgetReason != IdleReason {
		t.Fatalf("%+v", a)
	}
	if f.agent(sibling.Handle).Hidden() || f.agent(subscribed.Handle).Hidden() || f.agent(recent.Handle).Hidden() {
		t.Fatal("a sibling, subscribed or recent handle hid")
	}
	if hidden, _, _ := f.s.SweepHidden(f.ctx, time.Now()); len(hidden) != 0 {
		t.Fatal("a second sweep hides again", hidden)
	}
	b, err := f.s.BindJoined(f.ctx, idle.Handle, conn, idle.Grant, false, true)
	if err != nil || f.agent(idle.Handle).Hidden() || time.Since(parse(t, b.ContactAt)) > time.Minute {
		t.Fatal("a call after the sweep shows it again and is its contact", b.ContactAt, err)
	}
	// The owner's unhide restarts the idle time, so the next sweep keeps it.
	contact(idle.Handle, 8*24*time.Hour)
	if _, err := f.s.ForgetAgent(f.ctx, idle.Handle, "Removed."); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UnhideAgent(f.ctx, idle.Handle); err != nil {
		t.Fatal(err)
	}
	if hidden, _, _ := f.s.SweepHidden(f.ctx, time.Now()); len(hidden) != 0 {
		t.Fatal("an unhidden handle hid at the next sweep", hidden)
	}
}

func parse(t *testing.T, raw string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatal(raw, err)
	}
	return at
}

func TestContactWriteRate(t *testing.T) {
	f := newFixture(t)
	a, conn := f.connectedAgent("dot", "k")
	if time.Since(parse(t, a.ContactAt)) > time.Minute {
		t.Fatal("a join stamps its contact", a.ContactAt)
	}
	set := func(at string) {
		t.Helper()
		if _, err := f.s.write(`UPDATE agents SET contact_at=? WHERE handle=?`, at, a.Handle); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		ago     time.Duration
		contact bool
		written bool
	}{{30 * time.Second, true, false}, {2 * time.Minute, false, false}, {2 * time.Minute, true, true}} {
		before := Stamp(time.Now().Add(-c.ago))
		set(before)
		if _, err := f.s.BindJoined(f.ctx, a.Handle, conn, a.Grant, false, c.contact); err != nil {
			t.Fatal(err)
		}
		if got := f.agent(a.Handle).ContactAt; (got != before) != c.written {
			t.Fatalf("%+v: contact %s, was %s", c, got, before)
		}
	}
	set(Stamp(time.Now().Add(-time.Hour)))
	if b, _, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "dot", Surface: "generic", Connection: conn, Key: "k", Grant: a.Grant}); err != nil || time.Since(parse(t, b.ContactAt)) > time.Minute {
		t.Fatal("a repeated join is contact", b.ContactAt, err)
	}
}

func TestHiddenHandleEndsAfter30Days(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, conn := f.connectedAgent("dot", "k")
	shown, _ := f.connectedAgent("shown", "k")
	sender := f.peer("sa")
	fenced := WithFence(f.ctx, Fence{Handle: a.Handle, Connection: conn, Grant: a.Grant})
	if _, err := f.s.Subscribe(fenced, Subscription{ID: "sub_0123456789", Grant: a.Grant, Originator: a.Originator,
		Target: json.RawMessage(`{}`), ExpiresAt: Stamp(time.Now().Add(60 * 24 * time.Hour))}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ForgetAgent(f.ctx, a.Handle, "Removed."); err != nil {
		t.Fatal(err)
	}
	m, _ := f.send(SendIn{Sender: sender, Recipient: a.Handle, Key: "1", Body: "never read"})
	if _, ended, err := f.s.SweepHidden(f.ctx, time.Now().Add(29*24*time.Hour)); err != nil || len(ended) != 0 {
		t.Fatal("ended before 30 days", ended, err)
	}
	_, ended, err := f.s.SweepHidden(f.ctx, time.Now().Add(31*24*time.Hour))
	if err != nil || len(ended) != 1 || ended[0] != a.Handle {
		t.Fatal(ended, err)
	}
	if got := f.agent(a.Handle); got.State != AgentLeft || got.Hidden() {
		t.Fatalf("%+v", got)
	}
	if got := f.agent(shown.Handle); got.State != AgentActive {
		t.Fatal("a shown handle ended")
	}
	if pm, _ := f.s.PeerMessageByID(f.ctx, m.ID); pm.State != MessageUndeliverable {
		t.Fatal(pm.State)
	}
	if told, _ := f.s.Notices(f.ctx, "claude:sa", nil); len(told) != 1 || told[0].Kind != NoticeUndeliverable {
		t.Fatal(kinds(told))
	}
	if _, err := f.s.GrantSubscription(f.ctx, a.Grant, "sub_0123456789"); !errors.Is(err, ErrNotFound) {
		t.Fatal("the subscription stays:", err)
	}
	if _, err := f.s.BindJoined(f.ctx, a.Handle, conn, a.Grant, false, true); !errors.Is(err, ErrLeft) {
		t.Fatal(err)
	}
	if _, err := f.s.UnhideAgent(f.ctx, a.Handle); !errors.Is(err, ErrLeft) {
		t.Fatal("an ended handle is shown again:", err)
	}
	if _, _, err := f.s.SweepHidden(f.ctx, time.Now().Add(32*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if told, _ := f.s.Notices(f.ctx, "claude:sa", nil); len(told) != 1 {
		t.Fatal("the sender is told again", kinds(told))
	}
	b, created, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "dot", Surface: "generic", Connection: conn, Grant: a.Grant})
	if err != nil || !created || b.Handle == a.Handle {
		t.Fatalf("%+v %v %v", b, created, err)
	}
}
