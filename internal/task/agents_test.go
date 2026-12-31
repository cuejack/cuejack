package task

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func claudeAgent(session, cwd string) *AgentRegistration {
	r := &AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: session}
	if cwd != "" {
		r.Cwd, r.Repository = cwd, cwd
	}
	return r
}

// A session keeps its handle across a Mod reload, a release and resume, and
// a daemon restart. A new native id (/clear, a fork) gets a new handle and
// inherits nothing; the old one is gone only on its release.
func TestAgentIdentityAcrossClearResumeAndRestart(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w1", claudeAgent("s1", "/work")); err != nil {
		t.Fatal(err)
	}
	first, err := s.AgentsOf(ctx, "claude:s1")
	if err != nil || len(first) != 1 || !regexp.MustCompile(`^claude-cli-[0-9a-f]{6}$`).MatchString(first[0].Handle) ||
		first[0].Kind != KindSession || first[0].State != AgentActive || first[0].Cwd != "/work" {
		t.Fatal(first, err)
	}
	h := first[0].Handle
	same := func(s *Store, want string) {
		t.Helper()
		list, err := s.AgentsOf(ctx, "claude:s1")
		if err != nil || len(list) != 1 || list[0].Handle != h || list[0].State != want {
			t.Fatal(list, err)
		}
	}
	// A Mod reload registers a new waiter for the same session.
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w2", claudeAgent("s1", "")); err != nil {
		t.Fatal(err)
	}
	same(s, AgentActive)
	// /clear: the old id is released (gone), the new id gets a new handle.
	if released, err := s.ReleaseWaiter(ctx, "claude:s1", "w2"); err != nil || !released {
		t.Fatal(released, err)
	}
	same(s, AgentGone)
	if _, err := s.RegisterWaiter(ctx, "claude:s2", "w3", claudeAgent("s2", "/work")); err != nil {
		t.Fatal(err)
	}
	cleared, _ := s.AgentsOf(ctx, "claude:s2")
	if len(cleared) != 1 || cleared[0].Handle == h || cleared[0].Observation != nil {
		t.Fatal("the new session id must get its own handle", cleared)
	}
	// A daemon restart, then a resume of the first session.
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	same(s, AgentGone)
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w4", claudeAgent("s1", "/work")); err != nil {
		t.Fatal(err)
	}
	same(s, AgentActive)
	// A Codex reconnect registers the thread again under the same handle.
	a, err := s.RegisterAgent(ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "thr-1"})
	if err != nil || !regexp.MustCompile(`^codex-cli-[0-9a-f]{6}$`).MatchString(a.Handle) || a.Cwd != "" {
		t.Fatal(a, err)
	}
	b, err := s.RegisterAgent(ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "thr-1", Cwd: "/w", Repository: "/w"})
	if err != nil || b.Handle != a.Handle || b.Cwd != "/w" {
		t.Fatal(b, err)
	}
	for _, bad := range []AgentRegistration{{Harness: "Codex", Surface: "cli", NativeKey: "x"}, {Harness: "codex", Surface: "Cli", NativeKey: "x"},
		{Harness: "codex", Surface: "cli", NativeKey: "x", Cwd: "rel", Repository: "/w"}, {Harness: "codex", Surface: "cli", NativeKey: "x", Cwd: "/w"}} {
		if _, err := s.RegisterAgent(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(bad, err)
		}
	}
}

// Only the newest waiter's report is recorded, and a replaced waiter's
// release changes nothing: an old connection never overrides a newer one.
// A waiter that went silent is not live, but the session stays on the
// roster, active: absence is not death.
func TestOldWaiterNeverOverridesNewConnection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:s1", "old", claudeAgent("s1", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:s1", "new", claudeAgent("s1", "")); err != nil {
		t.Fatal(err)
	}
	running := json.RawMessage(`{"turnId":"t1","running":true}`)
	if _, _, err := f.s.ObserveSession(f.ctx, "claude:s1", "old", 1, running, false); !errors.Is(err, ErrSuperseded) {
		t.Fatal("an old waiter's report was accepted", err)
	}
	if _, _, err := f.s.ObserveSession(f.ctx, "claude:s1", "new", 1, running, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.ObserveSession(f.ctx, "claude:s1", "old", 2, json.RawMessage(`{"running":false}`), false); !errors.Is(err, ErrSuperseded) {
		t.Fatal(err)
	}
	if released, err := f.s.ReleaseWaiter(f.ctx, "claude:s1", "old"); err != nil || released {
		t.Fatal("an old waiter released the session", released, err)
	}
	list, _ := f.s.AgentsOf(f.ctx, "claude:s1")
	a := list[0]
	if a.State != AgentActive || a.Generation != "new" || a.Waiter != "new" || string(a.Observation) != string(running) || !a.WaiterLive(time.Now()) {
		t.Fatal(a)
	}
	if a.WaiterLive(time.Now().Add(WaiterTimeout + time.Second)) {
		t.Fatal("a silent waiter is live")
	}
	if a.State != AgentActive {
		t.Fatal("silence ended the session")
	}
	if _, _, err := f.s.ObserveSession(f.ctx, "claude:nobody", "w", 1, running, false); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

// A new context's executor joins the roster with the profile's handle
// prefix and the session's cwd; its status follows the journal, and closing
// the context makes it gone.
func TestExecutorOnTheRoster(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k", "brief", func(d *Delegate) { d.Provider, d.RosterRepository = "claude", "/repo/.git" })
	list, _, err := f.s.Agents(f.ctx, false)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	a := list[0]
	if !regexp.MustCompile(`^fake-[0-9a-f]{6}$`).MatchString(a.Handle) || a.Kind != KindExecutor || a.NativeKey != tk.ContextID ||
		a.Harness != "claude" || a.Repository != "/repo/.git" || a.Cwd != "/work" || a.Originator != "" {
		t.Fatal(a)
	}
	if status, _ := a.ExecutorStatus(); status != StatusIdle {
		t.Fatal(status)
	}
	// A follow-up task in the context adds no entry.
	f.delegate("k2", "again", func(d *Delegate) { d.Profile, d.Cwd, d.ContextID = "", "", tk.ContextID })
	if list, _, _ := f.s.Agents(f.ctx, false); len(list) != 1 {
		t.Fatal(list)
	}
	session := f.session(tk)
	att := f.start(session)
	status := func() string {
		got, err := f.s.AgentByHandle(f.ctx, a.Handle)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := got.ExecutorStatus()
		return s
	}
	if got := status(); got != StatusWorking {
		t.Fatal(got)
	}
	tasks, err := f.s.AgentTasks(f.ctx, a)
	if err != nil || len(tasks) != 2 || tasks[0].ID != tk.ID || tasks[0].Holder != "orig" {
		t.Fatal(tasks, err)
	}
	f.report(session, att, "succeeded", false)
	f.idle(session, att)
	if got := status(); got != StatusIdle {
		t.Fatal(got)
	}
	second := f.start(session)
	f.report(session, second, "succeeded", false)
	f.idle(session, second)
	if _, err := f.s.CloseContext(f.ctx, "orig", tk.ContextID); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != StatusGone {
		t.Fatal(got)
	}
	if list, _, _ := f.s.Agents(f.ctx, false); len(list) != 0 {
		t.Fatal("a closed context's executor is listed", list)
	}
	if list, _, _ := f.s.Agents(f.ctx, true); len(list) != 1 || list[0].State != AgentGone {
		t.Fatal(list)
	}
}

// A sighting is kept for every entry of the binding until the next waiter
// registration, which may be a new process (step 49).
func TestSightingIsClearedByAWaiterRegistration(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w1", claudeAgent("s1", "/work")); err != nil {
		t.Fatal(err)
	}
	observed := func() Observed {
		a, err := s.AgentsOf(ctx, "claude:s1")
		if err != nil {
			t.Fatal(err)
		}
		return a[0].Observed()
	}
	at1 := observed()
	if ok, err := s.RecordSighting(ctx, "claude:s1", at1, json.RawMessage(`{"pid": 7}`)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if a, err := s.AgentsOf(ctx, "claude:s1"); err != nil || string(a[0].Sighting) != `{"pid":7}` {
		t.Fatal(a, err)
	}
	if _, err := s.RecordSighting(ctx, "claude:s1", at1, json.RawMessage(`{"x":"`+strings.Repeat("a", MaxSighting)+`"}`)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w2", claudeAgent("s1", "")); err != nil {
		t.Fatal(err)
	}
	if a, err := s.AgentsOf(ctx, "claude:s1"); err != nil || a[0].Sighting != nil {
		t.Fatal("a new load kept the old sighting", a, err)
	}
	// An observation made under the old load does not land under the new
	// one, nor after a release.
	if ok, err := s.RecordSighting(ctx, "claude:s1", at1, json.RawMessage(`{"pid":7}`)); err != nil || ok {
		t.Fatal("a stale sighting was recorded", ok, err)
	}
	// The same waiter registering again (one Mod load) is a new
	// registration: an observation of the one before does not land.
	at2 := observed()
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w2", claudeAgent("s1", "")); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RecordSighting(ctx, "claude:s1", at2, json.RawMessage(`{"pid":7}`)); err != nil || ok {
		t.Fatal("a sighting of an earlier same-waiter registration was recorded", ok, err)
	}
	at3 := observed()
	if _, err := s.ReleaseWaiter(ctx, "claude:s1", "w2"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RecordSighting(ctx, "claude:s1", at3, json.RawMessage(`{"pid":7}`)); err != nil || ok {
		t.Fatal("a sighting was recorded after the release", ok, err)
	}
	if a, err := s.AgentsOf(ctx, "claude:s1"); err != nil || a[0].Sighting != nil {
		t.Fatal(a, err)
	}
}

// A name read during an observation lands only while that observation's
// waiter and kept report are current.
func TestObservedNameIsFencedByWaiterAndReport(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w1", claudeAgent("s1", "/work")); err != nil {
		t.Fatal(err)
	}
	read := func() Agent {
		a, err := s.AgentsOf(ctx, "claude:s1")
		if err != nil {
			t.Fatal(err)
		}
		return a[0]
	}
	before := read() // no report yet: generation "", seq 0
	if ok, err := s.SetObservedName(ctx, before.Handle, "First", NameAuto, before.Observed(), before.Generation, before.ReportSeq); err != nil || !ok || read().Name.Name != "First" {
		t.Fatal(ok, err, read())
	}
	if _, _, err := s.ObserveSession(ctx, "claude:s1", "w1", 1, json.RawMessage(`{"name":"Old"}`), false); err != nil {
		t.Fatal(err)
	}
	old := read()
	if _, _, err := s.ObserveSession(ctx, "claude:s1", "w1", 2, json.RawMessage(`{"name":"New"}`), false); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetObservedName(ctx, old.Handle, "Old", NameUser, old.Observed(), old.Generation, old.ReportSeq); err != nil || ok || read().Name.Name != "First" {
		t.Fatal("an older report's name was written", ok, err, read())
	}
	cur := read()
	if ok, err := s.SetObservedName(ctx, cur.Handle, "New", NameUser, cur.Observed(), cur.Generation, cur.ReportSeq); err != nil || !ok || read().Name.Name != "New" {
		t.Fatal(ok, err, read())
	}
	// A newer load: a read under w1 no longer lands.
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w2", claudeAgent("s1", "")); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetObservedName(ctx, cur.Handle, "Stale", NameUser, cur.Observed(), cur.Generation, cur.ReportSeq); err != nil || ok || read().Name.Name != "New" {
		t.Fatal("a read under an older waiter was written", ok, err, read())
	}
	// The same waiter registering again is a new registration too.
	again := read()
	if _, err := s.RegisterWaiter(ctx, "claude:s1", "w2", claudeAgent("s1", "")); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetObservedName(ctx, again.Handle, "Stale", NameUser, again.Observed(), again.Generation, again.ReportSeq); err != nil || ok || read().Name.Name != "New" {
		t.Fatal("a read under an earlier same-waiter registration was written", ok, err, read())
	}
	// Owner names keep their precedence.
	if err := s.SetAgentName(ctx, cur.Handle, "Owner's", NameOwner); err != nil {
		t.Fatal(err)
	}
	now := read()
	if _, err := s.SetObservedName(ctx, now.Handle, "Later", NameUser, now.Observed(), now.Generation, now.ReportSeq); err != nil || read().Name.Name != "Owner's" {
		t.Fatal(err, read())
	}
	// Released: nothing lands.
	if _, err := s.ReleaseWaiter(ctx, "claude:s1", "w2"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.SetObservedName(ctx, now.Handle, "Gone", NameUser, now.Observed(), now.Generation, now.ReportSeq); ok {
		t.Fatal("a released waiter's read was written")
	}
}

// End evidence releases only the registration it observed: one Mod load
// that was released and registered again with the same waiter is a new
// registration.
func TestReleaseObservedNeedsTheObservedRegistration(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	register := func() Observed {
		if _, err := s.RegisterWaiter(ctx, "claude:s1", "load", claudeAgent("s1", "/work")); err != nil {
			t.Fatal(err)
		}
		a, err := s.AgentsOf(ctx, "claude:s1")
		if err != nil {
			t.Fatal(err)
		}
		return a[0].Observed()
	}
	old := register()
	if ok, err := s.ReleaseWaiter(ctx, "claude:s1", "load"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	cur := register()
	if cur.Waiter != old.Waiter || cur.Incarnation == old.Incarnation {
		t.Fatal("a registration again did not count a new incarnation", old, cur)
	}
	if ok, err := s.ReleaseObserved(ctx, "claude:s1", old); err != nil || ok {
		t.Fatal("an observation of the earlier registration released the resumed one", ok, err)
	}
	if a, _ := s.AgentsOf(ctx, "claude:s1"); a[0].State != AgentActive || a[0].ReleasedAt != "" {
		t.Fatal(a)
	}
	if ok, err := s.ReleaseObserved(ctx, "claude:s1", cur); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if a, _ := s.AgentsOf(ctx, "claude:s1"); a[0].State != AgentGone {
		t.Fatal(a)
	}
}

func TestStoppedSessionWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	if _, err := f.s.RegisterWaiter(ctx, "claude:stopped", "w", claudeAgent("stopped", "/work")); err != nil {
		t.Fatal(err)
	}
	a, _ := f.s.AgentsOf(ctx, "claude:stopped")
	h := a[0].Handle
	if _, err := f.s.ReleaseWaiter(ctx, "claude:stopped", "w"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.AgentByHandle(ctx, h)
	end, err := time.Parse(time.RFC3339Nano, got.ReleasedAt)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ShowStopped(end.Add(24*time.Hour-time.Nanosecond)) || got.ShowStopped(end.Add(24*time.Hour)) {
		t.Fatal("24 hour boundary", got)
	}
	list, _, err := f.s.Agents(ctx, false)
	if err != nil || len(list) != 1 || !list[0].Stopped() {
		t.Fatal(list, err)
	}
	if _, err := f.s.ForgetAgent(ctx, h, "owner forgot stopped session"); err != nil {
		t.Fatal(err)
	}
	if list, _, err = f.s.Agents(ctx, false); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if _, err := f.s.RegisterWaiter(ctx, "claude:stopped", "w2", claudeAgent("stopped", "/work")); err != nil {
		t.Fatal(err)
	}
	got, _ = f.s.AgentByHandle(ctx, h)
	if got.Stopped() || got.Forgotten || got.State != AgentActive {
		t.Fatal(got)
	}
}

// The discovery snapshot can predate a registration and its end evidence.
// The transaction finds that identity without overwriting its recorded state.
func TestEnumerationFindsEndedIdentity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	r := claudeAgent("enumerated", "/work")
	r.Enumerated = true
	discovered, err := f.s.RegisterAgent(ctx, *r)
	if err != nil {
		t.Fatal(err)
	}
	r.Enumerated = false
	if _, err := f.s.RegisterWaiter(ctx, "claude:enumerated", "w", r); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReleaseWaiter(ctx, "claude:enumerated", "w"); err != nil {
		t.Fatal(err)
	}
	before, err := f.s.AgentByHandle(ctx, discovered.Handle)
	if err != nil {
		t.Fatal(err)
	}
	r.Enumerated, r.Cwd, r.Repository = true, "/other", "/other"
	after, err := f.s.RegisterAgent(ctx, *r)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatal("discovery overwrote an existing identity", before, after, err)
	}
	read := func() int64 {
		t.Helper()
		known, err := f.s.AgentOriginators(ctx)
		ended, ok := known["claude:enumerated"]
		if err != nil || !ok {
			t.Fatal(known, err)
		}
		return ended
	}
	list := func(want string) Agent {
		t.Helper()
		a, err := f.s.RegisterAgent(ctx, *r)
		if err != nil || a.Handle != before.Handle || a.State != want {
			t.Fatal(a, want, err)
		}
		return a
	}
	// Read as ended, then a new load came and ended before the list was
	// recorded: that end is newer.
	r.Ended = read()
	bind := *r
	bind.Enumerated = false
	if _, err := f.s.RegisterWaiter(ctx, "claude:enumerated", "w2", &bind); err != nil {
		t.Fatal(err)
	}
	if read() != 0 {
		t.Fatal("an active session reads as ended")
	}
	if _, err := f.s.ReleaseWaiter(ctx, "claude:enumerated", "w2"); err != nil {
		t.Fatal(err)
	}
	list(AgentGone)
	// Read as ended, then listed as loaded: it came back, with no waiter, and
	// its release stays as the mark. It ends again once, by what was observed.
	r.Ended = read()
	back := list(AgentActive)
	if back.Waiter != "" || back.ReleasedAt == "" || back.Cwd != "/other" || read() != 0 {
		t.Fatal(back)
	}
	for _, want := range []bool{true, false} {
		if ended, err := f.s.ReleaseRead(ctx, back); err != nil || ended != want {
			t.Fatal(ended, want, err)
		}
	}
	list(AgentGone)
	// Another home that lists the same session does not take it.
	r.Ended = read()
	if _, err := f.s.RegisterOriginator(ctx, "claude:enumerated", json.RawMessage(`{"home":"a"}`)); err != nil {
		t.Fatal(err)
	}
	r.Address = json.RawMessage(`{"home":"b"}`)
	list(AgentGone)
	r.Address = json.RawMessage(`{"home":"a"}`)
	list(AgentActive)
	// The owner's forget wins over the list.
	if _, err := f.s.ForgetAgent(ctx, before.Handle, "done"); err != nil {
		t.Fatal(err)
	}
	if a := list(AgentGone); !a.Forgotten || read() != 0 {
		t.Fatal(a)
	}
	r.Enumerated, r.Ended = false, 0
	if _, err := f.s.RegisterWaiter(ctx, "claude:enumerated", "resumed", r); err != nil {
		t.Fatal(err)
	}
	after, err = f.s.AgentByHandle(ctx, discovered.Handle)
	if err != nil || after.State != AgentActive || after.ReleasedAt != "" {
		t.Fatal(after, err)
	}
}
