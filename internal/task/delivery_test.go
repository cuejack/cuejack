package task

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A repeated request key returns the original task; a changed request with
// the same key conflicts. Contexts belong to their originator.
func TestDelegateIsIdempotent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := f.delegate("k1", "brief one")
	if first.State != Submitted || first.ContextID == "" || first.Generation != 0 {
		t.Fatalf("delegate = %+v", first)
	}
	if again := f.delegate("k1", "brief one"); again.ID != first.ID {
		t.Fatal("a repeated key created a second task")
	}
	_, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k1", Profile: "fake", Brief: "changed", Cwd: "/work"})
	must(t, err, ErrConflict)
	// The same key is independent per originator.
	other, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "other", Key: "k1", Profile: "fake", Brief: "brief one", Cwd: "/work"})
	if err != nil || other.ID == first.ID {
		t.Fatal("keys are scoped to the originator", err)
	}
	_, _, err = f.s.Delegate(f.ctx, Delegate{Originator: "other", Key: "k2", Brief: "b", ContextID: first.ContextID})
	must(t, err, ErrNotFound)
	_, _, err = f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k3", Brief: "b", ContextID: first.ContextID, Profile: "another", Cwd: "/elsewhere"})
	must(t, err, ErrInvalid)
	// Each broken field is a typed cause.
	if got, want := CausesOf(err), []Cause{{Field: "profile", Rule: RuleContextDiffers, Given: "another", Has: "fake"},
		{Field: "cwd", Rule: RuleContextDiffers, Given: "/elsewhere", Has: "/work"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("causes = %+v, want %+v", got, want)
	}
	_, _, err = f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k4", Brief: "b", Profile: "fake", Cwd: "relative"})
	must(t, err, ErrInvalid)
	_, _, err = f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k4"})
	if got, want := CausesOf(err), []Cause{{Field: "brief", Rule: RuleMissing}, {Field: "provider", Rule: RuleMissing},
		{Field: "cwd", Rule: RuleMissing}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("causes = %+v, want %+v", got, want)
	}
	_, _, err = f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k5", Brief: "b", Profile: "fake", Cwd: "/work", ReferenceTaskIDs: []string{other.ID}})
	must(t, err, ErrNotFound)
}

// Provider and options are part of a delegation: the same key with other
// options conflicts, a keyless repeat with other options is new work, and a
// continued context takes only its own. A request without them keeps the
// digest it had before they existed. The snapshot is recorded with a new
// context, which may name a harness instead of a profile.
func TestDelegateOptionsAreRequestContent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	snap := &Snapshot{Provider: "claude", Config: []byte(`{"name":"claude"}`)}
	in := Delegate{Originator: "orig", Key: "k1", Recent: time.Hour, Provider: "claude", Options: Options{Model: "opus", Effort: "high"},
		Brief: "b", Cwd: "/work", Snapshot: snap}
	first, _, err := f.s.Delegate(f.ctx, in)
	if err != nil || first.Profile != "" || first.Provider != "claude" || first.Options != in.Options || string(first.Config) != `{"name":"claude"}` || first.Launch != nil {
		t.Fatalf("delegate = %+v %v", first, err)
	}
	if again, _, err := f.s.Delegate(f.ctx, in); err != nil || again.ID != first.ID {
		t.Fatalf("repeat = %+v %v", again, err)
	}
	changed := in
	changed.Options.Model = "sonnet"
	_, _, err = f.s.Delegate(f.ctx, changed)
	must(t, err, ErrConflict)
	changed.Key = "k2" // keyless (minted) with other options: new work
	if out, outcome, err := f.s.Delegate(f.ctx, changed); err != nil || outcome != DelegateCreated || out.ID == first.ID {
		t.Fatalf("keyless with other options = %+v %v %v", out, outcome, err)
	}
	// A continued context keeps its call's options; the task records its own,
	// and those the service resolved as differing from the context's targets
	// become the context's adjustment, with the task.
	cont := Delegate{Originator: "orig", Key: "k3", Brief: "next", ContextID: first.ContextID, Options: Options{Model: "opus"}}
	if next, _, err := f.s.Delegate(f.ctx, cont); err != nil || next.ContextID != first.ContextID || next.Options != in.Options ||
		next.Call != cont.Options || next.Adjust != (Adjustment{Model: "opus", By: AdjustBy{Model: next.ID}}) {
		t.Fatalf("continue = %+v %v", next, err)
	}
	other := cont
	other.Key, other.Options = "k3b", Options{Model: "sonnet"}
	if next, _, err := f.s.Delegate(f.ctx, other); err != nil || next.Call.Model != "sonnet" || next.Adjust.Model != "sonnet" {
		t.Fatalf("continue with another model = %+v %v", next, err)
	}
	if c, err := f.s.Context(f.ctx, first.ContextID); err != nil || c.AdjustRevision != 2 || c.AdjustPending.Model != "sonnet" {
		t.Fatalf("context = %+v %v", c, err)
	}
	if again, _, err := f.s.Delegate(f.ctx, other); err != nil || again.ContextID != first.ContextID {
		t.Fatalf("repeat = %+v %v", again, err)
	} else if c, _ := f.s.Context(f.ctx, first.ContextID); c.AdjustRevision != 2 {
		t.Fatalf("a repeat adjusted again: %+v", c)
	}
	newContext := in
	newContext.Key, newContext.Targets = "k3c", &Adjustment{Model: "sonnet"}
	_, _, err = f.s.Delegate(f.ctx, newContext)
	must(t, err, ErrInvalid) // a new context's options are its snapshot
	for _, edit := range []func(*Delegate){
		func(d *Delegate) { d.Key, d.Provider = "k6", "codex" },
		func(d *Delegate) { d.Key, d.Snapshot = "k7", snap },
	} {
		d := cont
		edit(&d)
		_, _, err := f.s.Delegate(f.ctx, d)
		must(t, err, ErrInvalid)
	}
	_, _, err = f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k8", Brief: "b", Cwd: "/work"})
	must(t, err, ErrInvalid) // neither profile nor harness
	// The digest of a request without harness or options is unchanged.
	old := digest(struct {
		Profile, Brief, Cwd, ContextID string
		Refs                           []string
	}{"fake", "brief", "/work", "", nil})
	plain := f.delegate("k9", "brief")
	var sum string
	if err := f.s.db.QueryRow(`SELECT request_digest FROM tasks WHERE id=?`, plain.ID).Scan(&sum); err != nil || sum != old {
		t.Fatalf("digest changed for a request without options: %s %v", sum, err)
	}
}

// The first setup a session journals is its context's launch: the settings
// in effect, and what the setup changed besides its targets. A failed setup
// records its unmet targets and is replaced by a later success; a success
// is never replaced, by a later setup or a failure.
func TestLaunchRecordedFromTheSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "brief")
	ses := f.session(tk)
	f.observe(ses, Observation{Kind: ObsConfig, Launch: &ObservedLaunch{Before: map[string]string{"model": "a", "thought_level": "low"},
		Applied: map[string]string{"model": "a", "thought_level": "low"}, Targets: map[string]string{"model": "z"}, Unmet: []string{"model"}, Error: "not offered"}})
	if l := f.get(tk.ID).Launch; l == nil || l.Error != "not offered" || strings.Join(l.Unmet, ",") != "model" || l.Effective["model"] != "a" {
		t.Fatalf("failed launch = %+v", l)
	}
	f.observe(ses, Observation{Kind: ObsConfig, Launch: &ObservedLaunch{Before: map[string]string{"model": "a", "thought_level": "low"},
		Applied: map[string]string{"model": "b", "thought_level": "high"}, Targets: map[string]string{"model": "b"}}})
	l := f.get(tk.ID).Launch
	if l == nil || l.Error != "" || l.Effective["model"] != "b" || l.SideEffects["thought_level"] != "model" || l.At == "" {
		t.Fatalf("launch = %+v", l)
	}
	f.observe(ses, Observation{Kind: ObsConfig, Launch: &ObservedLaunch{Applied: map[string]string{"model": "c"}, Error: "later"}})
	f.observe(ses, Observation{Kind: ObsConfig, Launch: &ObservedLaunch{Applied: map[string]string{"model": "c"}}})
	if again := f.get(tk.ID).Launch; again.Effective["model"] != "b" || again.Error != "" {
		t.Fatalf("launch replaced: %+v", again)
	}
}

// A request sent without a caller's key (Recent set) returns an identical one
// of the originator recorded within the window, also after the ledger was
// reopened; outside the window, with a new key or changed content it is new
// work.
func TestKeylessRepeatWithinWindow(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := Delegate{Originator: "orig", Key: "minted-1", Recent: time.Hour, Profile: "fake", Brief: "once", Cwd: "/work"}
	first, outcome, err := s.Delegate(ctx, in)
	if err != nil || outcome != DelegateCreated {
		t.Fatal(err, outcome)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	in.Key = "minted-2"
	again, outcome, err := s.Delegate(ctx, in)
	if err != nil || outcome != DelegateFoundRecent || again.ID != first.ID || again.Key != "minted-1" {
		t.Fatalf("keyless repeat = %+v %v %v", again, outcome, err)
	}
	// A caller's key (no Recent) is always new work; so is other content or
	// another originator.
	for _, edit := range []func(*Delegate){
		func(d *Delegate) { d.Key, d.Recent = "callers-key", 0 },
		func(d *Delegate) { d.Key, d.Brief = "minted-3", "twice" },
		func(d *Delegate) { d.Key, d.Originator = "minted-4", "other" },
	} {
		d := in
		edit(&d)
		if out, outcome, err := s.Delegate(ctx, d); err != nil || outcome != DelegateCreated || out.ID == first.ID {
			t.Fatalf("%+v deduplicated to %+v %v", d, out, err)
		}
	}
	// Outside the window the same request is new work.
	in.Key, in.Recent = "minted-5", time.Nanosecond
	if out, outcome, err := s.Delegate(ctx, in); err != nil || outcome != DelegateCreated || out.ID == first.ID {
		t.Fatalf("outside the window: %+v %v %v", out, outcome, err)
	}

	m := MessageIn{Originator: "orig", TaskID: first.ID, Key: "m-1", Recent: time.Hour, Text: "more"}
	sent, dedup, err := s.Message(ctx, m)
	if err != nil || dedup {
		t.Fatal(err, dedup)
	}
	m.Key = "m-2"
	if again, dedup, err := s.Message(ctx, m); err != nil || !dedup || again.ID != sent.ID || again.Key != "m-1" {
		t.Fatalf("keyless message repeat = %+v %v %v", again, dedup, err)
	}
	m.Key, m.WhenBusy = "m-2b", Steer // an omitted whenBusy is steer
	if again, dedup, err := s.Message(ctx, m); err != nil || !dedup || again.ID != sent.ID {
		t.Fatalf("explicit steer repeat = %+v %v %v", again, dedup, err)
	}
	m.Key, m.Text = "m-3", "other text"
	if other, dedup, err := s.Message(ctx, m); err != nil || dedup || other.ID == sent.ID {
		t.Fatalf("changed text = %+v %v %v", other, dedup, err)
	}
	// The same text with another whenBusy is a different request: never
	// answered with the queued one (reject is refused on this busy,
	// submitted task; followUp is new work).
	m.Text = "more"
	m.Key, m.WhenBusy = "m-4", Reject
	if out, dedup, err := s.Message(ctx, m); dedup || out.ID == sent.ID || err == nil {
		t.Fatalf("reject matched the queued steer: %+v %v %v", out, dedup, err)
	}
	m.Key, m.WhenBusy = "m-5", FollowUp
	if out, dedup, err := s.Message(ctx, m); dedup || out.ID == sent.ID || err != nil {
		t.Fatalf("followUp matched the queued steer: %+v %v %v", out, dedup, err)
	}
}

func TestFindMessageMatchesCommittedRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "first task")
	other := f.delegate("k2", "other task")
	in := MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m1", Text: "more"}
	first, _, err := f.s.Message(f.ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		edit  func(*MessageIn)
		want  error
		dedup bool
	}{
		{"key", func(*MessageIn) {}, nil, false},
		{"explicit steer", func(m *MessageIn) { m.WhenBusy = Steer }, nil, false},
		{"other text", func(m *MessageIn) { m.Text = "different" }, ErrKeyReused, false},
		{"other mode", func(m *MessageIn) { m.WhenBusy = FollowUp }, ErrKeyReused, false},
		{"other task", func(m *MessageIn) { m.TaskID = other.ID }, ErrKeyReused, false},
		{"other originator", func(m *MessageIn) { m.Originator = "other" }, ErrNotFound, false},
		{"recent", func(m *MessageIn) { m.Key, m.Recent = "minted", time.Hour }, nil, true},
		{"outside window", func(m *MessageIn) { m.Key, m.Recent = "minted", time.Nanosecond }, ErrNotFound, false},
		{"new key", func(m *MessageIn) { m.Key = "m2" }, ErrNotFound, false},
		{"invalid mode", func(m *MessageIn) { m.WhenBusy = "invalid" }, ErrInvalid, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := in
			c.edit(&req)
			got, dedup, err := f.s.FindMessage(f.ctx, req)
			must(t, err, c.want)
			if dedup != c.dedup || (err == nil && (got.ID != first.ID || got.Key != first.Key)) || (err != nil && got.ID != "") {
				t.Fatal(got, dedup, err)
			}
		})
	}
	if ms, err := f.s.Messages(f.ctx, tk.ID); err != nil || len(ms) != 1 || ms[0].ID != first.ID {
		t.Fatal("lookup changed messages", ms, err)
	}
}

// Retry after a terminal state is a new task in the same context and executor
// session, referencing the old one. A repeated retry returns the same task.
func TestRetryIsANewTaskInTheContext(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old := f.delegate("k1", "build it")
	ses := f.session(old)
	a := f.start(ses)
	f.report(ses, a, "failed", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a)})
	old = f.state(old.ID, Failed)
	retry := func() Task {
		return f.delegate("retry-1", "build it again", func(d *Delegate) {
			d.ContextID, d.Profile, d.Cwd, d.ReferenceTaskIDs = old.ContextID, "", "", []string{old.ID}
		})
	}
	next := retry()
	if next.ID == old.ID || next.ContextID != old.ContextID || len(next.ReferenceTaskIDs) != 1 || next.ReferenceTaskIDs[0] != old.ID {
		t.Fatalf("retry = %+v", next)
	}
	if again := retry(); again.ID != next.ID {
		t.Fatal("a repeated retry created another task")
	}
	if a2 := f.start(ses); a2 == nil || a2.TaskID != next.ID || a2.SessionID != ses {
		t.Fatalf("retry ran elsewhere: %+v", a2)
	}
	if kept := f.get(old.ID); kept.State != Failed || kept.Result == nil || kept.Result.AttemptID != a.ID {
		t.Fatalf("old task changed: %+v", kept)
	}
	// The old terminal task accepts no message.
	_, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: old.ID, Key: "m", Text: "fix it"})
	must(t, err, ErrConflict)
}

// followUp waits durably while the session is busy and becomes the next turn
// of the same task after the turn ends; reject is refused while busy, and a
// steer to an adapter that does not advertise steering is queued with a note.
func TestMessagesQueueAcrossTurns(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	msg := func(key, mode string) (Message, error) {
		m, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: task.ID, Key: key, Text: "more " + key, WhenBusy: mode})
		return m, err
	}
	steer, err := msg("s", "")
	if err != nil || steer.WhenBusy != Steer || steer.Delivery != DeliveryQueue || steer.DeliveryNote != unsupportedNote || steer.Steer != "" {
		t.Fatalf("steer without the capability = %+v %v", steer, err)
	}
	_, err = msg("r", Reject)
	must(t, err, ErrBusy)
	queued, err := msg("f", FollowUp)
	if err != nil || queued.State != "queued" || queued.WhenBusy != FollowUp || queued.Delivery != DeliveryQueue {
		t.Fatalf("followUp = %+v %v", queued, err)
	}
	if again, err := msg("f", FollowUp); err != nil || again.ID != queued.ID {
		t.Fatal("a repeated message key queued twice", err)
	}
	_, _, err = f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: task.ID, Key: "f", Text: "changed"})
	must(t, err, ErrConflict)
	if next, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || next != nil {
		t.Fatalf("a message started while the turn runs: %+v %v", next, err)
	}
	// The end of the turn frees the session for the queued messages.
	f.idle(ses, a)
	f.state(task.ID, InputRequired+"/"+ReasonNoReport)
	b := f.start(ses)
	if b == nil || b.TaskID != task.ID || b.MessageID != steer.ID || b.Text != "message: more s | more f" {
		t.Fatalf("follow-up turn = %+v", b)
	}
	f.state(task.ID, Working)
	ms, _ := f.s.Messages(f.ctx, task.ID)
	if len(ms) != 2 || ms[0].State != "sent" || ms[0].AttemptID != b.ID || ms[1].AttemptID != b.ID {
		t.Fatalf("messages = %+v", ms)
	}
	// Queued messages of a task that ends are dropped, never sent.
	if _, err := msg("late", FollowUp); err != nil {
		t.Fatal(err)
	}
	f.report(ses, b, "succeeded", false)
	f.state(task.ID, Completed)
	ms, _ = f.s.Messages(f.ctx, task.ID)
	if ms[2].State != "dropped" {
		t.Fatalf("queued message after the end = %+v", ms[2])
	}
}

// Notices stay pending until acknowledged, so a lost reply loses nothing. A
// read may acknowledge the previous batch, never the one it returns.
func TestNoticeAckAfterLostReply(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.report(ses, a, "succeeded", false)
	first := f.notices()
	if len(first) != 1 || first[0].Kind != NoticeResult || first[0].Outcome != "succeeded" || first[0].TaskID != task.ID {
		t.Fatalf("notices = %+v", first)
	}
	// The reply was lost: reading again returns the same notice.
	if again := f.notices(); len(again) != 1 || again[0].ID != first[0].ID {
		t.Fatalf("notices after a lost reply = %+v", again)
	}
	if _, err := f.s.Notices(f.ctx, "other", Refs([]string{first[0].ID})); err == nil {
		t.Fatal("another originator acknowledged the notice")
	}
	if n, err := f.s.Notices(f.ctx, "orig", Refs([]string{first[0].ID})); err != nil || len(n) != 0 {
		t.Fatalf("ack with read = %+v %v", n, err)
	}
	if err := f.s.Ack(f.ctx, "orig", Refs([]string{first[0].ID})); err != nil {
		t.Fatal("repeated ack", err)
	}
	must(t, f.s.Ack(f.ctx, "orig", Refs([]string{"ntc_unknown"})), ErrNotFound)
	// Acceptance is separate from receipt and does not change the outcome.
	accepted, _, err := f.s.Accept(f.ctx, "orig", task.ID)
	if err != nil || accepted.Result.AcceptedAt == "" || accepted.State != Completed {
		t.Fatalf("accept = %+v %v", accepted, err)
	}
	if _, _, err := f.s.Accept(f.ctx, "other", task.ID); err == nil {
		t.Fatal("another originator accepted")
	}
}

// A report after an idle notice the originator already saw arrives as an
// update; one before it supersedes the unseen idle notice. A report for an
// attempt that no longer governs its task changes no state.
func TestLateReportAfterIdle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	seen := f.delegate("k1", "seen")
	ses := f.session(seen)
	a := f.start(ses)
	f.idle(ses, a)
	idle := f.notices()
	if kinds(idle) != "idle " {
		t.Fatalf("notices = %s", kinds(idle))
	}
	if err := f.s.Ack(f.ctx, "orig", Refs([]string{idle[0].ID})); err != nil {
		t.Fatal(err)
	}
	f.report(ses, a, "succeeded", true)
	f.state(seen.ID, Completed)
	if n := f.notices(); kinds(n) != "update " || n[0].Outcome != "succeeded" {
		t.Fatalf("late report notices = %s", kinds(n))
	}
	f.s.Notices(f.ctx, "orig", Refs([]string{f.notices()[0].ID}))

	unseen := f.delegate("k2", "unseen", func(d *Delegate) { d.ContextID, d.Profile, d.Cwd = seen.ContextID, "", "" })
	b := f.start(ses)
	f.idle(ses, b)
	f.report(ses, b, "failed", true)
	f.state(unseen.ID, Failed)
	if n := f.notices(); kinds(n) != "result " {
		t.Fatalf("an unseen idle notice was not superseded: %s", kinds(n))
	}
	f.s.Notices(f.ctx, "orig", Refs([]string{f.notices()[0].ID}))

	// A message moved the task on to a new attempt; the old attempt's report
	// is kept as an update and leaves the task working.
	moved := f.delegate("k3", "moved", func(d *Delegate) { d.ContextID, d.Profile, d.Cwd = seen.ContextID, "", "" })
	c := f.start(ses)
	f.idle(ses, c)
	f.s.Notices(f.ctx, "orig", Refs([]string{f.notices()[0].ID}))
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: moved.ID, Key: "go", Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	d := f.start(ses)
	f.report(ses, c, "succeeded", true)
	if got := f.state(moved.ID, Working); got.AttemptID != d.ID || got.Result != nil {
		t.Fatalf("a late report changed the task: %+v", got)
	}
	if n := f.notices(); kinds(n) != "update " || n[0].AttemptID != c.ID {
		t.Fatalf("notices = %s", kinds(n))
	}
	// Importing the same report again adds nothing.
	f.report(ses, c, "succeeded", true)
	if n := f.notices(); len(n) != 1 {
		t.Fatalf("repeated report added notices: %s", kinds(n))
	}
}

func TestReportAfterIdleCancel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	f.s.Notices(f.ctx, "orig", Refs([]string{f.notices()[0].ID}))
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	f.state(tk.ID, Canceled)
	if n := f.notices(); len(n) > 0 {
		f.s.Notices(f.ctx, "orig", Refs([]string{n[len(n)-1].ID}))
	}
	f.report(ses, a, "succeeded", true)
	if got := f.state(tk.ID, Canceled); got.AttemptID != a.ID || got.Result != nil {
		t.Fatalf("a report after the cancel changed the task: %s %+v", got.State, got.Result)
	}
	if n := f.notices(); kinds(n) != "update " || n[0].AttemptID != a.ID || n[0].Outcome != "succeeded" {
		t.Fatalf("notices = %s", kinds(n))
	}
	_, _, err := f.s.Accept(f.ctx, "orig", tk.ID)
	must(t, err, ErrConflict)
	if got, err := resultOf(f.ctx, f.s.db, a.ID); err != nil || got.AcceptedAt != "" {
		t.Fatalf("result = %+v %v", got, err)
	}
	st, _, err := f.s.ScopeStatuses(f.ctx, Scope{TaskID: tk.ID}, 5)
	if err != nil || len(st) != 1 || st[0].Outcome != "" || st[0].Summary != "" {
		t.Fatalf("scope statuses = %+v %v", st, err)
	}
	if c, open, err := f.s.CloseIfSettled(f.ctx, "orig", tk.ContextID); err != nil || !c.Closed || len(open) != 0 {
		t.Fatalf("a report after the cancel held the context open: %v %v", open, err)
	}
}

func TestEndedTaskStateNeverChanges(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	write := regexp.MustCompile("(?s)UPDATE tasks SET[^`]*?\\bstate=[^`]*`")
	writes := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range write.FindAllIndex(src, -1) {
			writes++
			if !strings.HasPrefix(string(src[at[1]:]), "+notEnded") {
				t.Errorf("%s: a write of a task's state without notEnded: %s", name, src[at[0]:at[1]])
			}
		}
	}
	if writes < 3 {
		t.Fatalf("found %d writes of a task's state; the scan no longer sees them", writes)
	}
	f := newFixture(t)
	for _, ended := range []string{Completed, Failed, Canceled, Rejected} {
		tk := f.delegate("k-"+ended, "work")
		if _, err := f.s.exec(f.ctx, `UPDATE tasks SET state=?,reason=NULL WHERE id=?`, ended, tk.ID); err != nil {
			t.Fatal(err)
		}
		before := f.get(tk.ID)
		for _, to := range []struct{ state, reason string }{{Working, ""}, {InputRequired, ReasonNoReport}, {Completed, ""}, {Canceled, ""}} {
			err := f.s.inTx(f.ctx, func(tx *sql.Tx) error { return setState(f.ctx, tx, tk.ID, to.state, to.reason) })
			if !errors.Is(err, errTerminal) {
				t.Fatalf("%s to %s: err = %v", ended, to.state, err)
			}
		}
		if got := f.get(tk.ID); got.State != ended || got.Version != before.Version {
			t.Fatalf("%s changed: %s version %d, was %d", ended, got.State, got.Version, before.Version)
		}
	}
}

func TestReportBeforeTheTurnEnds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	done := f.delegate("k1", "work")
	ses := f.session(done)
	a := f.start(ses)
	f.delegate("k2", "next", func(d *Delegate) { d.ContextID, d.Profile, d.Cwd = done.ContextID, "", "" })
	f.report(ses, a, "succeeded", false)
	if f.state(done.ID, Completed).Turn != TurnEnding {
		t.Fatal("the reported turn that still runs is not named (task.R90)")
	}
	got, err := attemptByID(f.ctx, f.s.db, a.ID)
	if err != nil || got.Phase != PhaseRunning || got.EndedAt != "" {
		t.Fatalf("attempt after the report = %+v, %v", got, err)
	}
	if next, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || next != nil {
		t.Fatalf("a next turn while the reported one runs: %+v, %v", next, err)
	}
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	got, err = attemptByID(f.ctx, f.s.db, a.ID)
	if err != nil || got.Phase != PhaseEnded || got.StopReason != "end_turn" || got.EndedAt == "" {
		t.Fatalf("attempt after the turn end = %+v, %v", got, err)
	}
	if got := f.state(done.ID, Completed); got.Result == nil || got.Turn != "" {
		t.Fatalf("after the turn end: result %v, turn %q", got.Result, got.Turn)
	}
	events, err := f.s.Events(f.ctx, done.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	ended := 0
	for _, e := range events {
		if e.Kind == "attempt.ended" && e.AttemptID == a.ID {
			ended++
		}
	}
	if ended != 1 {
		t.Fatalf("attempt.ended events = %d", ended)
	}
	if next := f.start(ses); next == nil {
		t.Fatal("no next turn after the reported turn ended")
	}
}

// The approval payload is kept verbatim; review records a decision for the
// daemon to relay, escalation leaves the decision to the owner, and the host's
// own decision closes the request.
func TestApprovalRoundTrip(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	request := raw(map[string]any{"toolCall": map[string]any{"rawInput": map[string]string{"command": "rm -rf build"}}})
	options := raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "rule", "kind": "allow_always"},
		{"optionId": "reject", "kind": "reject_once"}})
	ask := func(hostID string) {
		f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: hostID,
			ToolCall: raw(map[string]string{"toolCallId": "c1", "name": "Bash"}), Options: options, Request: request}})
	}
	ask("apr_1")
	ask("apr_1") // replayed journal record
	f.state(task.ID, InputRequired+"/"+ReasonApproval)
	n := f.notices()
	if kinds(n) != "approval " {
		t.Fatalf("notices = %s", kinds(n))
	}
	ap, err := f.s.Approval(f.ctx, "orig", n[0].ApprovalID)
	if err != nil || !strings.Contains(string(ap.Request), "rm -rf build") || ap.State != "pending" {
		t.Fatalf("approval = %+v %v", ap, err)
	}
	decide := func(d Decision) (Approval, error) { d.ID = ap.ID; return f.s.Decide(f.ctx, d) }
	_, err = decide(Decision{Originator: "orig", Option: "always", Reason: "ok"})
	must(t, err, ErrInvalid)
	_, err = decide(Decision{Originator: "other", Option: "allow", Reason: "ok"})
	must(t, err, ErrNotFound)
	_, err = decide(Decision{Originator: "orig", Option: "rule", Reason: "persist it"})
	must(t, err, ErrOwnerOnly)
	if _, err := decide(Decision{Originator: "orig", Escalate: true, Reason: "needs a human"}); err != nil {
		t.Fatal(err)
	}
	if again, err := decide(Decision{Originator: "orig", Escalate: true}); err != nil || again.EscalationReason != "needs a human" {
		t.Fatal("escalated again without the reason", again.EscalationReason, err)
	}
	_, err = decide(Decision{Originator: "orig", Option: "allow", Reason: "ok"})
	must(t, err, ErrDenied)
	got, err := decide(Decision{Owner: true, Option: "allow", Reason: "human says yes"})
	if err != nil || got.Decision != "allow" || got.DecidedBy != "owner" {
		t.Fatalf("owner decision = %+v %v", got, err)
	}
	if again, err := decide(Decision{Owner: true, Option: "allow", Reason: "human says yes"}); err != nil || again.ID != got.ID {
		t.Fatal("repeated decision", err)
	}
	// A repeat may leave its reason out; another reason is another decision.
	if again, err := decide(Decision{Owner: true, Option: "allow"}); err != nil || again.Reason != "human says yes" {
		t.Fatal("repeated without the reason", again.Reason, err)
	}
	_, err = decide(Decision{Owner: true, Option: "allow", Reason: "other"})
	must(t, err, ErrConflict)
	_, err = decide(Decision{Owner: true, Option: "reject", Reason: "changed my mind"})
	must(t, err, ErrConflict)
	f.state(task.ID, Working)
	c, _ := f.s.Controls(f.ctx, ses)
	if len(c.Decisions) != 1 || c.Decisions[0].HostID != "apr_1" {
		t.Fatalf("controls = %+v", c)
	}
	f.observe(ses, Observation{Kind: ObsApprovalDecided, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1", Outcome: "selected", OptionID: "allow", By: "link"}})
	if c, _ := f.s.Controls(f.ctx, ses); len(c.Decisions) != 0 {
		t.Fatal("a decision the host holds is relayed again")
	}
	// A request the host answers itself (cancel, policy) needs no review.
	ask("apr_2")
	f.state(task.ID, InputRequired+"/"+ReasonApproval)
	f.observe(ses, Observation{Kind: ObsApprovalDecided, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_2", Outcome: "cancelled", By: "cancel"}})
	f.state(task.ID, Working)
	if pending, _, _ := f.s.Approvals(f.ctx, "orig", 0, false); len(pending) != 0 {
		t.Fatalf("pending approvals = %+v", pending)
	}
}

// Cancel of a running turn completes only with the host's stop evidence; a
// task with no turn running is canceled at once.
func TestCancelNeedsStopEvidence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	queued := f.delegate("k0", "never started", func(d *Delegate) { d.Cwd = "/other" })
	if got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: queued.ID, Reason: "not needed"}); err != nil || got.State != Canceled {
		t.Fatalf("cancel of a submitted task = %+v %v", got, err)
	}
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: task.ID, Reason: "stop"})
	if err != nil || got.State != Working || !got.CancelRequested {
		t.Fatalf("cancel = %+v %v", got, err)
	}
	if c, _ := f.s.Controls(f.ctx, ses); c.Cancel == nil || c.Cancel.ID != a.ID {
		t.Fatalf("controls = %+v", c)
	}
	turn := f.turnOf(a)
	f.observe(ses, Observation{Kind: ObsCancel, Turn: turn}, Observation{Kind: ObsTurnEnd, Turn: turn, StopReason: "cancelled"})
	// A forced cancelled stop reason is not termination evidence.
	f.state(task.ID, Working)
	if next, _ := f.s.NextAttempt(f.ctx, ses, compose); next != nil {
		t.Fatal("the session ran on before stop evidence")
	}
	f.observe(ses, Observation{Kind: ObsStopEvidence, Turn: turn})
	f.state(task.ID, Canceled)
	if n := f.notices(); kinds(n) != "canceled " {
		t.Fatalf("notices = %s", kinds(n))
	}
	if again, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: task.ID, Reason: "stop"}); err != nil || again.State != Canceled {
		t.Fatal("repeated cancel", err)
	}
}

// An uncertain turn waits for the owner. A message cannot clear it. Owner
// resolution is only a request until the host confirms it; then the task waits
// for an explicit message in a new generation, and nothing re-runs by itself.
func TestUncertainNeedsOwnerResolution(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsActivity, Turn: f.turnOf(a), Line: "partial work"},
		Observation{Kind: ObsRecovery, Turn: f.turnOf(a), Verdict: PhaseUncertain})
	f.state(task.ID, InputRequired+"/"+ReasonOwnerResolution)
	if n := f.notices(); kinds(n) != "uncertain " {
		t.Fatalf("notices = %s", kinds(n))
	}
	_, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: task.ID, Key: "m", Text: "carry on"})
	must(t, err, ErrConflict)
	_, err = f.s.Resolve(f.ctx, task.ID, 1, "checked", false)
	must(t, err, ErrConflict)
	for i := 0; i < 2; i++ {
		if got, err := f.s.Resolve(f.ctx, task.ID, 0, "owner checked ps", false); err != nil || got.Reason != ReasonOwnerResolution {
			t.Fatalf("resolve request %d = %+v %v", i, got, err)
		}
	}
	_, err = f.s.Resolve(f.ctx, task.ID, 0, "another reason", false)
	must(t, err, ErrConflict)
	if c, _ := f.s.Controls(f.ctx, ses); c.Resolve == nil || c.Resolve.ID != a.ID {
		t.Fatalf("controls = %+v", c)
	}
	// The host refuses: execution is still running. Occupancy stays.
	if err := f.s.RejectResolution(f.ctx, a.ID, "adapter group still running"); err != nil {
		t.Fatal(err)
	}
	if done, refused, _ := f.s.ResolutionOutcome(f.ctx, task.ID, 0); done || refused == "" {
		t.Fatal("the refusal is not visible")
	}
	if c, _ := f.s.Controls(f.ctx, ses); c.Resolve != nil {
		t.Fatal("a refused resolution is relayed again")
	}
	f.state(task.ID, InputRequired+"/"+ReasonOwnerResolution)
	// The owner asserts the stop for what the host could not observe.
	if _, err := f.s.Resolve(f.ctx, task.ID, 0, "owner killed the group", true); err != nil {
		t.Fatal("resolve after a refusal", err)
	}
	if c, _ := f.s.Controls(f.ctx, ses); c.Resolve == nil || !c.Resolve.ResolutionAsserted {
		t.Fatalf("the assertion is not relayed: %+v", c.Resolve)
	}
	_, err = f.s.Resolve(f.ctx, task.ID, 0, "owner killed the group", false)
	must(t, err, ErrConflict)
	if next, _ := f.s.NextAttempt(f.ctx, ses, compose); next != nil {
		t.Fatal("the session ran before the host confirmed the resolution")
	}
	f.observe(ses, Observation{Kind: ObsResolved, Turn: f.turnOf(a), Basis: "owner-asserted"})
	got := f.state(task.ID, InputRequired+"/"+ReasonNoReport)
	if as, _ := f.s.Attempts(f.ctx, task.ID); as[0].ResolutionBasis != "owner-asserted" || !as[0].ResolutionAsserted {
		t.Fatalf("resolution evidence = %+v", as[0])
	}
	if got.Generation != 1 {
		t.Fatalf("generation = %d", got.Generation)
	}
	if n := f.notices(); kinds(n) != "resolved " {
		t.Fatalf("notices = %s", kinds(n))
	}
	if lines, _ := f.s.ActivityAfter(f.ctx, Scope{TaskID: task.ID}, 0, 20); len(lines) != 1 || lines[0].Text != "partial work" {
		t.Fatalf("partial activity = %v", lines)
	}
	if next := f.start(ses); next != nil {
		t.Fatalf("the brief re-ran by itself: %+v", next)
	}
	// Continuing takes an explicit message, in the new generation.
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: task.ID, Key: "go", Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	b := f.start(ses)
	if b == nil || b.Generation != 1 || b.Text != "message: continue" {
		t.Fatalf("attempt after resolution = %+v", b)
	}
	if n := f.notices(); len(n) != 0 {
		t.Fatalf("the new turn left stale notices: %s", kinds(n))
	}
	// Cancel first, then resolve: the task ends canceled once the host confirms.
	f.observe(ses, Observation{Kind: ObsRecovery, Turn: f.turnOf(b), Verdict: PhaseUncertain})
	if got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: task.ID, Reason: "give up"}); err != nil || !got.CancelRequested || got.Reason != ReasonOwnerResolution {
		t.Fatalf("cancel of an uncertain task = %+v %v", got, err)
	}
	if _, err := f.s.Resolve(f.ctx, task.ID, 1, "stopped", false); err != nil {
		t.Fatal(err)
	}
	f.observe(ses, Observation{Kind: ObsResolved, Turn: f.turnOf(b)})
	f.state(task.ID, Canceled)
}

// An attempt committed, then cancelled before the host ever
// recorded its intent. The attempt is never resent; the host's cancellation
// evidence ends the task canceled without the work starting.
func TestCancelPendingAttemptNeverSends(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if got, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: task.ID, Reason: "stop"}); err != nil || got.State != Working || !got.CancelRequested {
		t.Fatalf("cancel = %+v %v", got, err)
	}
	if again, _ := f.s.NextAttempt(f.ctx, ses, compose); again != nil {
		t.Fatal("a cancelled pending attempt would be sent")
	}
	if c, _ := f.s.Controls(f.ctx, ses); c.Cancel == nil || c.Cancel.ID != a.ID {
		t.Fatalf("controls = %+v", c)
	}
	f.observe(ses, Observation{Kind: ObsPromptCancelled, AttemptID: a.ID})
	got := f.state(task.ID, Canceled)
	if got.Result != nil {
		t.Fatalf("result = %+v", got.Result)
	}
	if as, _ := f.s.Attempts(f.ctx, task.ID); as[0].Phase != PhaseCancelled || as[0].HostTurn != 0 {
		t.Fatalf("attempt = %+v", as[0])
	}
	if n := f.notices(); kinds(n) != "canceled " {
		t.Fatalf("notices = %s", kinds(n))
	}
}

// A new turn supersedes the waits it invalidates, and a late report clears the
// notice of its own attempt.
func TestStaleNoticesAreSuperseded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.idle(ses, a)
	if n := f.notices(); kinds(n) != "idle " {
		t.Fatalf("notices = %s", kinds(n))
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: task.ID, Key: "m", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	b := f.start(ses)
	if n := f.notices(); len(n) != 0 {
		t.Fatalf("a new turn left the idle notice pending: %s", kinds(n))
	}
	f.idle(ses, b)
	// The task is canceled while idle; the old attempt's late report then
	// arrives as an update and clears that attempt's idle notice.
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: task.ID, Reason: "enough"}); err != nil {
		t.Fatal(err)
	}
	if n := f.notices(); kinds(n) != "idle " || n[0].AttemptID != b.ID {
		t.Fatalf("notices = %s", kinds(n))
	}
	f.report(ses, b, "succeeded", true)
	f.state(task.ID, Canceled)
	if n := f.notices(); kinds(n) != "update " || n[0].AttemptID != b.ID {
		t.Fatalf("notices after the late report = %s", kinds(n))
	}
}

// A disabled profile holds new turns; tasks stay submitted.
func TestDisabledProfileKeepsTasksSubmitted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	settings, _ := f.s.Settings(f.ctx)
	settings, err := f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &settings.Revision, Profiles: map[string]bool{"fake": false}})
	if err != nil {
		t.Fatal(err)
	}
	if a := f.start(ses); a != nil {
		t.Fatal("disabled profile started a turn")
	}
	f.state(task.ID, Submitted)
	stale := settings.Revision - 1
	_, err = f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &stale, Profiles: map[string]bool{"fake": true}})
	must(t, err, ErrConflict)
	f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &settings.Revision, Profiles: map[string]bool{"fake": true}})
	if a := f.start(ses); a == nil {
		t.Fatal("enabled profile did not start")
	}
}

// A host refusal before the prompt intent fails the task explicitly; nothing
// retries it.
func TestUnsentAttemptFailsTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if again, _ := f.s.NextAttempt(f.ctx, ses, compose); again == nil || again.Nonce != a.Nonce {
		t.Fatal("a pending attempt is not resent with its nonce")
	}
	if err := f.s.MarkUnsent(f.ctx, a.ID, "adapter unavailable"); err != nil {
		t.Fatal(err)
	}
	got := f.state(task.ID, Failed)
	if got.Result == nil || got.Result.Source != "daemon" || !strings.Contains(got.Result.Summary, "adapter unavailable") {
		t.Fatalf("result = %+v", got.Result)
	}
	if next, _ := f.s.NextAttempt(f.ctx, ses, compose); next != nil {
		t.Fatal("an unsent attempt was retried")
	}
}

// A journal page applies once: a stale cursor conflicts, and records for
// turns this ledger never started are skipped.
func TestImportIsExactlyOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	must(t, f.s.Import(f.ctx, ses, 0, 5, nil), ErrConflict)
	f.observe(ses, Observation{Kind: ObsActivity, Turn: 99, Line: "foreign"}, Observation{Kind: ObsActivity, Turn: f.turnOf(a), Line: "mine"})
	lines, _ := f.s.ActivityAfter(f.ctx, Scope{TaskID: task.ID}, 0, 20)
	if len(lines) != 1 || lines[0].Text != "mine" {
		t.Fatalf("activity = %v", lines)
	}
}

// Every way a task ends drops its queued messages in the same transaction
// and tells each sender: the originator gets a dropped notice naming its
// message with the start of its text; a sibling executor's originator gets
// a sibling notice on the sending task.
func TestEveryEndDropsQueuedMessagesAndTellsTheSender(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"report succeeded", "report failed", "cancel at once", "cancel after stop evidence", "unsent", "resolved canceled"} {
		t.Run(end, func(t *testing.T) {
			f := newFixture(t)
			f.peer("lead")
			mine := func(d *Delegate) { d.Originator = "claude:lead" }
			a := f.delegate("a", "work a", mine)
			b := f.delegate("b", "work b", mine)
			hb := f.executor(b.ContextID)
			sa, sb := f.session(a), f.session(b)
			att := f.start(sa)
			var bt *Attempt
			if end == "unsent" {
				var err error
				if bt, err = f.s.NextAttempt(f.ctx, sb, compose); err != nil || bt == nil {
					t.Fatal(bt, err)
				}
			} else {
				bt = f.start(sb)
			}
			f.observe(sa, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: "s1", To: hb, Text: "from a sibling"}})
			if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "claude:lead", TaskID: b.ID, Key: "m", Text: "from the originator"}); err != nil {
				t.Fatal(err)
			}
			turn := f.turnOf(bt)
			switch end {
			case "report succeeded":
				f.report(sb, bt, "succeeded", false)
			case "report failed":
				f.report(sb, bt, "failed", false)
			case "cancel at once":
				f.idle(sb, bt)
				if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: b.ID, Reason: "stop"}); err != nil {
					t.Fatal(err)
				}
			case "cancel after stop evidence":
				if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: b.ID, Reason: "stop"}); err != nil {
					t.Fatal(err)
				}
				f.observe(sb, Observation{Kind: ObsCancel, Turn: turn}, Observation{Kind: ObsTurnEnd, Turn: turn, StopReason: "cancelled"},
					Observation{Kind: ObsStopEvidence, Turn: turn})
			case "unsent":
				if err := f.s.MarkUnsent(f.ctx, bt.ID, "refused"); err != nil {
					t.Fatal(err)
				}
			case "resolved canceled":
				f.observe(sb, Observation{Kind: ObsRecovery, Turn: turn, Verdict: PhaseUncertain})
				if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: b.ID, Reason: "stop"}); err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.Resolve(f.ctx, b.ID, 0, "checked", false); err != nil {
					t.Fatal(err)
				}
				f.observe(sb, Observation{Kind: ObsResolved, Turn: turn})
			}
			if got := f.get(b.ID); !Terminal(got.State) {
				t.Fatal(got.State, got.Reason)
			}
			ms, _ := f.s.Messages(f.ctx, b.ID)
			if len(ms) != 2 || ms[0].State != "dropped" || ms[1].State != "dropped" {
				t.Fatalf("messages = %+v", ms)
			}
			n, _ := f.s.Notices(f.ctx, "claude:lead", nil)
			var sibling, dropped []Notice
			for _, x := range n {
				switch x.Kind {
				case NoticeSibling:
					sibling = append(sibling, x)
				case NoticeDropped:
					dropped = append(dropped, x)
				}
			}
			if len(sibling) != 1 || sibling[0].TaskID != a.ID || !strings.Contains(sibling[0].Detail, "task "+b.ID+" ended") ||
				!strings.Contains(sibling[0].Detail, "Its text: from a sibling") {
				t.Fatalf("sibling notices = %+v", sibling)
			}
			// The originator continues with one call.
			if len(dropped) != 1 || dropped[0].TaskID != b.ID || dropped[0].Text != "from the originator" || !strings.Contains(dropped[0].Detail, ms[1].ID) ||
				!strings.Contains(dropped[0].Detail, "from the originator") ||
				!strings.Contains(dropped[0].Detail, "To continue, call delegate with contextId "+b.ContextID+" and the message as the brief.") {
				t.Fatalf("dropped notices = %+v", dropped)
			}
		})
	}
}

func TestCancelFence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.EnrollDevice(f.ctx, "phone", hashOf("code"), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	phone, _, err := f.s.PairDevice(f.ctx, hashOf("code"), "", testKey())
	if err != nil {
		t.Fatal(err)
	}
	task := f.delegate("k1", "work")
	gen := func(n int64) *int64 { return &n }
	ses := f.session(task)
	a := f.start(ses)
	// "" names the task before its first attempt: an earlier one now.
	stale := CancelRequest{TaskID: task.ID, Reason: "stop", Generation: gen(0), DeviceID: phone.ID}
	unchanged := func() {
		t.Helper()
		got, err := f.s.Get(f.ctx, task.ID)
		if err != nil || got.CancelRequested || Terminal(got.State) {
			t.Fatalf("a refused cancel changed the task: %+v %v", got, err)
		}
		events, _ := f.s.Events(f.ctx, task.ID, 0)
		for _, e := range events {
			if strings.HasPrefix(e.Kind, "task.cancel") || e.Kind == "task.canceled" {
				t.Fatalf("a refused cancel left an event: %+v", e)
			}
		}
	}
	_, err = f.s.Cancel(f.ctx, stale)
	must(t, err, ErrMovedOn)
	unchanged()

	// Owner resolution raises the generation; the attempt stays the same.
	f.observe(ses, Observation{Kind: ObsRecovery, Turn: f.turnOf(a), Verdict: PhaseUncertain})
	if _, err := f.s.Resolve(f.ctx, task.ID, 0, "checked", false); err != nil {
		t.Fatal(err)
	}
	f.observe(ses, Observation{Kind: ObsResolved, Turn: f.turnOf(a)})
	moved := f.state(task.ID, InputRequired+"/"+ReasonNoReport)
	if moved.AttemptID != a.ID || moved.Generation != 1 {
		t.Fatalf("after resolution = %s/%d", moved.AttemptID, moved.Generation)
	}
	_, err = f.s.Cancel(f.ctx, CancelRequest{TaskID: task.ID, Reason: "stop", AttemptID: a.ID, Generation: gen(0), DeviceID: phone.ID})
	must(t, err, ErrMovedOn)
	unchanged()

	// The current attempt and generation cancel; a repeat finds it done.
	now := CancelRequest{TaskID: task.ID, Reason: "stop", AttemptID: a.ID, Generation: gen(1), DeviceID: phone.ID}
	for i := 0; i < 2; i++ {
		if got, err := f.s.Cancel(f.ctx, now); err != nil || got.State != Canceled {
			t.Fatalf("cancel %d = %+v %v", i, got, err)
		}
	}
	events, _ := f.s.Events(f.ctx, task.ID, 0)
	n := 0
	for _, e := range events {
		if e.Kind == "task.cancel.requested" {
			n++
			if e.DeviceID != phone.ID {
				t.Fatalf("the cancel event names no device: %+v", e)
			}
		}
	}
	if n != 1 {
		t.Fatalf("cancel events = %d", n)
	}
	// A stale fence on the ended task is still refused.
	_, err = f.s.Cancel(f.ctx, CancelRequest{TaskID: task.ID, Reason: "stop", Generation: gen(0)})
	must(t, err, ErrMovedOn)
}

func TestDelegateOutcomeSaysWhatHappened(t *testing.T) {
	f := newFixture(t)
	b := f.peer("sb")
	in := Delegate{Originator: "claude:o", Key: "k1", Profile: "fake", Brief: "x", Cwd: "/w"}
	for _, c := range []struct {
		edit func(*Delegate)
		want DelegateOutcome
	}{
		{func(*Delegate) {}, DelegateCreated},
		{func(*Delegate) {}, DelegateFoundByKey},
		{func(d *Delegate) { d.Key, d.Recent = "k2", time.Hour }, DelegateFoundRecent},
		{func(d *Delegate) { d.Key, d.Recent = "k3", 0 }, DelegateCreated},
	} {
		c.edit(&in)
		if _, got, err := f.s.Delegate(f.ctx, in); err != nil || got != c.want {
			t.Fatalf("%+v: %v %v, want %v", in, got, err, c.want)
		}
	}
	if _, got, err := f.s.Existing(f.ctx, in); err != nil || got != DelegateFoundByKey {
		t.Fatal(got, err)
	}
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/w"}, View: true})
	for _, want := range []DelegateOutcome{DelegateCreated, DelegateFoundByReceipt} {
		if _, got, err := f.s.Delegate(f.ctx, linkPeerTask(grant, epoch, "fwd_1", b)); err != nil || got != want {
			t.Fatal(got, err, want)
		}
	}
}
