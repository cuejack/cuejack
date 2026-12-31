package task

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// finished delegates a task and runs it to a report, leaving a result notice.
func (f *fixture) finished(key string, edit ...func(*Delegate)) Task {
	f.t.Helper()
	tk := f.delegate(key, "brief "+key, edit...)
	session := f.session(tk)
	a := f.start(session)
	f.report(session, a, "succeeded", false)
	return tk
}

func TestClaimVersionsNoticeRouting(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.finished("k1")
	pending := f.notices()
	if len(pending) != 1 || pending[0].RouteVersion != 1 {
		t.Fatalf("notices = %+v", pending)
	}
	old := pending[0]

	claimed, err := f.s.Claim(f.ctx, "fork", []string{tk.ID})
	if err != nil || len(claimed) != 1 || claimed[0].RouteVersion != 2 || claimed[0].Moved != 1 {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	// The pending notice follows the new route, under the new version.
	if n := f.notices(); len(n) != 0 {
		t.Fatalf("old route still sees %+v", n)
	}
	moved, err := f.s.Notices(f.ctx, "fork", nil)
	if err != nil || len(moved) != 1 || moved[0].ID != old.ID || moved[0].RouteVersion != 2 {
		t.Fatalf("fork notices = %+v, %v", moved, err)
	}
	// A late acknowledgement from the old session is rejected, by owner and by
	// version, and acknowledges nothing.
	must(t, f.s.Ack(f.ctx, "orig", []NoticeRef{{ID: old.ID, RouteVersion: 1}}), ErrNotFound)
	must(t, f.s.Ack(f.ctx, "fork", []NoticeRef{{ID: old.ID, RouteVersion: 1}}), ErrRouteChanged)
	must(t, f.s.Ack(f.ctx, "fork", []NoticeRef{{ID: old.ID, RouteVersion: 1}}), ErrConflict)

	// Claiming it back bumps the version again, so an acknowledgement carrying
	// the first version cannot slip through after the round trip.
	if c, err := f.s.Claim(f.ctx, "orig", []string{tk.ID}); err != nil || c[0].RouteVersion != 3 {
		t.Fatalf("claim back = %+v, %v", c, err)
	}
	must(t, f.s.Ack(f.ctx, "orig", []NoticeRef{{ID: old.ID, RouteVersion: 1}}), ErrRouteChanged)
	if err := f.s.Ack(f.ctx, "orig", []NoticeRef{{ID: old.ID, RouteVersion: 3}}); err != nil {
		t.Fatal(err)
	}

	// A repeated claim by the current route changes nothing.
	if c, err := f.s.Claim(f.ctx, "orig", []string{tk.ID}); err != nil || c[0].RouteVersion != 3 || c[0].Moved != 0 {
		t.Fatalf("repeat claim = %+v, %v", c, err)
	}
	// Claim moves the whole originator role: the claimer accepts, the former
	// holder no longer reads or controls the task.
	if _, err := f.s.Claim(f.ctx, "fork", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	if got := f.get(tk.ID); got.Originator != "fork" || got.Key != tk.Key {
		t.Fatalf("holder = %s, key %s", got.Originator, got.Key)
	}
	if _, _, err := f.s.Accept(f.ctx, "orig", tk.ID); err != ErrNotFound {
		t.Fatalf("former holder accepted the task: %v", err)
	}
	if _, _, err := f.s.Accept(f.ctx, "fork", tk.ID); err != nil {
		t.Fatalf("claimer cannot accept: %v", err)
	}
	if _, err := f.s.Claim(f.ctx, "fork", []string{"tsk_unknown"}); err != ErrNotFound {
		t.Fatalf("unknown task: %v", err)
	}
	if _, err := f.s.Claim(f.ctx, "fork", []string{tk.ID, tk.ID}); err != ErrInvalid {
		t.Fatalf("duplicate ids: %v", err)
	}
}

// A claim transfers task reads, message, cancel, approvals and follow-up
// delegation in the task's context; the request key keeps its namespace, so
// the former holder's retry of its own delegate returns the original task.
func TestClaimTransfersTheOriginatorRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	done := f.finished("k1")
	running := f.delegate("k2", "second", func(d *Delegate) { d.ContextID = done.ContextID; d.Profile, d.Cwd = "", "" })
	if _, err := f.s.Claim(f.ctx, "fork", []string{running.ID}); err != nil {
		t.Fatal(err)
	}
	// Lists and approvals follow the holder.
	list, _, err := f.s.List(f.ctx, TaskFilter{Originator: "fork"})
	if err != nil || len(list) != 1 || list[0].ID != running.ID {
		t.Fatalf("claimer's tasks = %+v, %v", list, err)
	}
	if list, _, _ := f.s.List(f.ctx, TaskFilter{Originator: "orig"}); len(list) != 1 || list[0].ID != done.ID {
		t.Fatalf("former holder's tasks = %+v", list)
	}
	// The context moved: the claimer delegates follow-up work in it,
	// referencing the claimed task, and the former holder no longer can.
	c, err := f.s.Context(f.ctx, running.ContextID)
	if err != nil || c.Originator != "fork" {
		t.Fatalf("context holder = %+v, %v", c, err)
	}
	follow := Delegate{Originator: "fork", Key: "f1", Brief: "follow", ContextID: c.ID, ReferenceTaskIDs: []string{running.ID}}
	if _, _, err := f.s.Delegate(f.ctx, follow); err != nil {
		t.Fatalf("claimer's follow-up: %v", err)
	}
	// A task it did not claim stays with its holder and cannot be referenced.
	follow.Key, follow.ReferenceTaskIDs = "f2", []string{done.ID}
	if _, _, err := f.s.Delegate(f.ctx, follow); err != ErrNotFound {
		t.Fatalf("referenced an unclaimed task: %v", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "o1", Brief: "x", ContextID: c.ID}); err != ErrNotFound {
		t.Fatalf("former holder delegated in the moved context: %v", err)
	}
	// Message and cancel follow the holder.
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: running.ID, Key: "m1", Text: "hi", WhenBusy: FollowUp}); err != ErrNotFound {
		t.Fatalf("former holder messaged: %v", err)
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "fork", TaskID: running.ID, Key: "m1", Text: "hi", WhenBusy: FollowUp}); err != nil {
		t.Fatalf("claimer cannot message: %v", err)
	}
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: running.ID, Reason: "x"}); err != ErrNotFound {
		t.Fatalf("former holder canceled: %v", err)
	}
	// The former holder's retry of its own request returns the original task,
	// never a second one.
	again, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k2", Brief: "second", ContextID: done.ContextID})
	if err != nil || again.ID != running.ID {
		t.Fatalf("retry after claim = %+v, %v", again, err)
	}
}

func TestClaimRoutesFutureNotices(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	session := f.session(tk)
	a := f.start(session)
	if _, err := f.s.Claim(f.ctx, "fork", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	f.report(session, a, "succeeded", false)
	if n := f.notices(); len(n) != 0 {
		t.Fatalf("original route got %+v", n)
	}
	n, err := f.s.Notices(f.ctx, "fork", nil)
	if err != nil || len(n) != 1 || n[0].Kind != NoticeResult || n[0].RouteVersion != 2 {
		t.Fatalf("fork notices = %+v, %v", n, err)
	}
}

func TestDigestDeliveryNeedsReceipt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	f.finished("k2")
	// One digest carries everything pending, and its id is deterministic.
	d, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 2 || d.Phase != DigestSending {
		t.Fatalf("digest = %+v, %v", d, err)
	}
	if d.ID != DigestID("orig", d.Notices) {
		t.Fatal("digest id is not deterministic")
	}
	// The send intent alone acknowledges nothing, and nothing new is pending.
	if n := f.notices(); len(n) != 2 {
		t.Fatalf("intent acknowledged notices: %+v", n)
	}
	if again, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{}); err != nil || again != nil {
		t.Fatalf("second digest of the same notices: %+v, %v", again, err)
	}
	if c, _ := f.s.PushCandidates(f.ctx, []string{"or"}); len(c) != 0 {
		t.Fatalf("candidates = %v", c)
	}
	// A later notice goes into a new digest; the open one is never resent.
	f.finished("k3")
	if c, _ := f.s.PushCandidates(f.ctx, []string{"or", "x"}); len(c) != 1 || c[0] != "orig" {
		t.Fatalf("candidates = %v", c)
	}
	d2, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || d2 == nil || len(d2.Notices) != 1 {
		t.Fatalf("second digest = %+v, %v", d2, err)
	}
	open, err := f.s.OpenDigests(f.ctx, []string{"orig"})
	if err != nil || len(open) != 2 {
		t.Fatalf("open = %+v, %v", open, err)
	}
	// Only the originator's confirmed receipt acknowledges, idempotently.
	if _, _, err := f.s.DeliverDigest(f.ctx, "other", d.ID, ""); err != ErrNotFound {
		t.Fatalf("foreign receipt: %v", err)
	}
	if acked, stale, err := f.s.DeliverDigest(f.ctx, "orig", d.ID, ""); err != nil || acked != 2 || stale != 0 {
		t.Fatalf("deliver = %d %d %v", acked, stale, err)
	}
	if acked, _, err := f.s.DeliverDigest(f.ctx, "orig", d.ID, ""); err != nil || acked != 0 {
		t.Fatalf("repeat deliver = %d %v", acked, err)
	}
	if n := f.notices(); len(n) != 1 {
		t.Fatalf("pending after receipt = %+v", n)
	}
	// An unconfirmed digest stays sending with its visible detail.
	if err := f.s.DigestDetail(f.ctx, d2.ID, d2.Sequence, "receipt not visible"); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.DigestByID(f.ctx, d2.ID)
	if err != nil || got.Phase != DigestSending || got.Detail != "receipt not visible" {
		t.Fatalf("d2 = %+v, %v", got, err)
	}
	// Once its notices are handled through the stream, it closes.
	if closed, err := f.s.CloseSettledDigest(f.ctx, d2.ID, "handled"); err != nil || closed {
		t.Fatalf("closed with pending notices: %v %v", closed, err)
	}
	if err := f.s.Ack(f.ctx, "orig", Refs([]string{d2.Notices[0].ID})); err != nil {
		t.Fatal(err)
	}
	if closed, err := f.s.CloseSettledDigest(f.ctx, d2.ID, "handled"); err != nil || !closed {
		t.Fatalf("not closed: %v %v", closed, err)
	}
}

func TestDigestReceiptAfterClaimIsStale(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	t1 := f.finished("k1")
	f.finished("k2")
	d, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 2 {
		t.Fatalf("digest = %+v, %v", d, err)
	}
	if _, err := f.s.Claim(f.ctx, "fork", []string{t1.ID}); err != nil {
		t.Fatal(err)
	}
	// The claimed task's notice is pending for its new route even though the
	// old route's digest carries it.
	if c, _ := f.s.PushCandidates(f.ctx, []string{"fork"}); len(c) != 1 {
		t.Fatalf("fork candidates = %v", c)
	}
	acked, stale, err := f.s.DeliverDigest(f.ctx, "orig", d.ID, "")
	if err != nil || acked != 1 || stale != 1 {
		t.Fatalf("deliver = %d %d %v", acked, stale, err)
	}
	n, _ := f.s.Notices(f.ctx, "fork", nil)
	if len(n) != 1 || n[0].TaskID != t1.ID || n[0].AckedAt != "" {
		t.Fatalf("fork notices = %+v", n)
	}
}

func TestDigestHeldBySettingsAndReleasedOnRejection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	set := func(p SettingsPatch) {
		t.Helper()
		cur, err := f.s.Settings(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		p.Revision = &cur.Revision
		if _, err := f.s.UpdateSettings(f.ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	set(SettingsPatch{Originators: map[string]bool{"fake": false}})
	if d, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{}); err != nil || d != nil {
		t.Fatalf("disabled digest = %+v, %v", d, err)
	}
	if d, err := f.s.BeginDigest(f.ctx, "orig", "other", DigestOptions{}); err != nil || d == nil {
		t.Fatalf("other plugin held: %+v, %v", d, err)
	} else if err := f.s.ReleaseDigest(f.ctx, d.ID, d.Sequence); err != nil {
		t.Fatal(err)
	}
	set(SettingsPatch{Originators: map[string]bool{"fake": true}})
	d, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || d == nil {
		t.Fatalf("enabled digest = %+v, %v", d, err)
	}
	// A proven rejection releases the notices into the next digest, which has
	// the same deterministic id.
	if err := f.s.ReleaseDigest(f.ctx, d.ID, d.Sequence); err != nil {
		t.Fatal(err)
	}
	again, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || again == nil || again.ID != d.ID {
		t.Fatalf("after release = %+v, %v", again, err)
	}
	if _, _, err := f.s.DeliverDigest(f.ctx, "orig", again.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ReleaseDigest(f.ctx, again.ID, again.Sequence); err != ErrConflict {
		t.Fatalf("released a delivered digest: %v", err)
	}
}

// A digest whose receipt never showed stays sending until the owner releases
// it; the release is an event on each task it carried, and its still-pending
// notices go into the next digest under the same id.
func TestOwnerReleasesUnconfirmedDigest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	t1 := f.finished("k1")
	t2 := f.finished("k2")
	d, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 2 {
		t.Fatalf("digest = %+v, %v", d, err)
	}
	if again, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{}); err != nil || again != nil {
		t.Fatalf("stuck digest re-begun: %+v, %v", again, err)
	}
	for _, reason := range []string{"", "  ", string(make([]byte, 4097))} {
		if _, err := f.s.OwnerReleaseDigest(f.ctx, d.ID, reason); err != ErrInvalid {
			t.Fatalf("reason %q: %v", reason, err)
		}
	}
	if _, err := f.s.OwnerReleaseDigest(f.ctx, "dgt_missing", "checked"); err != ErrNotFound {
		t.Fatalf("missing digest: %v", err)
	}
	// One notice is handled by pull meanwhile; only the other is sent again.
	must(t, f.s.Ack(f.ctx, "orig", Refs([]string{d.Notices[0].ID})), nil)
	released, err := f.s.OwnerReleaseDigest(f.ctx, d.ID, "the thread history has no digest turn")
	if err != nil || released.ID != d.ID || released.Originator != "orig" || len(released.Notices) != 2 {
		t.Fatalf("release = %+v, %v", released, err)
	}
	if _, err := f.s.DigestByID(f.ctx, d.ID); err != ErrNotFound {
		t.Fatalf("released digest still recorded: %v", err)
	}
	for _, tk := range []Task{t1, t2} {
		events, err := f.s.Events(f.ctx, tk.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		last := events[len(events)-1]
		if last.Kind != "digest.released" || last.Detail != "digest "+d.ID+" released by the owner: the thread history has no digest turn" {
			t.Fatalf("%s events = %+v", tk.ID, events)
		}
	}
	if c, _ := f.s.PushCandidates(f.ctx, []string{"orig"}); len(c) != 1 {
		t.Fatalf("candidates after release = %v", c)
	}
	next, err := f.s.BeginDigest(f.ctx, "orig", "fake", DigestOptions{})
	if err != nil || next == nil || len(next.Notices) != 1 || next.Notices[0].ID != d.Notices[1].ID {
		t.Fatalf("next digest = %+v, %v", next, err)
	}
	// Only a sending digest can be released.
	if _, _, err := f.s.DeliverDigest(f.ctx, "orig", next.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.OwnerReleaseDigest(f.ctx, next.ID, "checked"); err != ErrConflict {
		t.Fatalf("released a delivered digest: %v", err)
	}
}

func TestOriginatorRegistration(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.RegisterOriginator(f.ctx, "codex:t1", json.RawMessage(`[1]`)); err != ErrInvalid {
		t.Fatalf("array address: %v", err)
	}
	o, err := f.s.RegisterOriginator(f.ctx, "codex:t1", json.RawMessage(`{ "codexHome": "/h" }`))
	if err != nil || string(o.Address) != `{"codexHome":"/h"}` {
		t.Fatalf("register = %+v, %v", o, err)
	}
	if err := f.s.SetOriginatorStatus(f.ctx, "codex:t1", "thread not loaded"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetOriginatorStatus(f.ctx, "codex:t2", "no address registered"); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.Originators(f.ctx, "codex:", "")
	if err != nil || len(list) != 2 || list[0].Status != "thread not loaded" || string(list[1].Address) != `{}` {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := f.s.OriginatorByID(f.ctx, "codex:none"); err != ErrNotFound {
		t.Fatal(err)
	}
}

// A waiter registers, polls and releases; the newest registration wins, and
// only a waiter seen within WaiterTimeout is live.
func TestWaiterLiveness(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	o, err := f.s.RegisterWaiter(f.ctx, "claude:s1", "w1", nil)
	if err != nil || o.Waiter != "w1" || !o.Live(time.Now()) {
		t.Fatalf("register = %+v, %v", o, err)
	}
	if o.Live(time.Now().Add(WaiterTimeout)) {
		t.Fatal("a waiter silent for WaiterTimeout is live")
	}
	must(t, f.s.TouchWaiter(f.ctx, "claude:other", "w1"), ErrNotFound)
	if err := f.s.TouchWaiter(f.ctx, "claude:s1", "w1"); err != nil {
		t.Fatal(err)
	}
	// A newer load takes over; the older one is told it was superseded and
	// its release changes nothing.
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:s1", "w2", nil); err != nil {
		t.Fatal(err)
	}
	must(t, f.s.TouchWaiter(f.ctx, "claude:s1", "w1"), ErrSuperseded)
	if released, err := f.s.ReleaseWaiter(f.ctx, "claude:s1", "w1"); err != nil || released {
		t.Fatalf("superseded release = %v, %v", released, err)
	}
	if o, _ := f.s.OriginatorByID(f.ctx, "claude:s1"); !o.Live(time.Now()) {
		t.Fatal("a superseded waiter's release ended the session")
	}
	if released, err := f.s.ReleaseWaiter(f.ctx, "claude:s1", "w2"); err != nil || !released {
		t.Fatalf("release = %v, %v", released, err)
	}
	if o, _ := f.s.OriginatorByID(f.ctx, "claude:s1"); o.Live(time.Now()) || o.ReleasedAt == "" {
		t.Fatalf("released originator = %+v", o)
	}
	must(t, f.s.TouchWaiter(f.ctx, "claude:s1", "w2"), ErrNotFound)
	// Registering again (claude --resume <id>) makes it live again.
	if o, err := f.s.RegisterWaiter(f.ctx, "claude:s1", "w3", nil); err != nil || !o.Live(time.Now()) || o.ReleasedAt != "" {
		t.Fatalf("re-register = %+v, %v", o, err)
	}
}

// Offers name tasks of the plugin's other sessions that have no live waiter
// and are still running or have unacknowledged notices, each at most once
// per claimer.
func TestOfferCandidatesAndAtMostOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	as := func(who string) func(*Delegate) { return func(d *Delegate) { d.Originator = who } }
	running := f.delegate("r", "running", as("claude:old"))
	finished := f.finished("n", as("claude:old")) // a result notice is pending
	acked := f.finished("a", as("claude:old"))
	n, err := f.s.Notices(f.ctx, "claude:old", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range n {
		if x.TaskID == acked.ID {
			must(t, f.s.Ack(f.ctx, "claude:old", []NoticeRef{{ID: x.ID}}), nil)
		}
	}
	live := f.delegate("l", "live", as("claude:live"))
	f.delegate("c", "codex", as("codex:t1"))
	f.delegate("m", "mine", as("claude:fork"))
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:live", "w", nil); err != nil {
		t.Fatal(err)
	}
	// The old session released its waiter, so it is not live.
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:old", "w", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:old", "w"); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"claude:fork", "claude:fork2"} {
		if _, err := f.s.RegisterWaiter(f.ctx, id, "w", nil); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.s.Offer(f.ctx, "claude:fork", "w", "claude:")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, o := range got {
		ids[o.TaskID] = true
	}
	if len(got) != 2 || !ids[running.ID] || !ids[finished.ID] {
		t.Fatalf("offers = %+v (want running %s and finished %s; not acked, live, codex or own)", got, running.ID, finished.ID)
	}
	if again, err := f.s.Offer(f.ctx, "claude:fork", "w", "claude:"); err != nil || len(again) != 0 {
		t.Fatalf("second offer = %+v, %v", again, err)
	}
	// Another fork is offered the same tasks once, not the first fork's own
	// (its waiter is live); a live session's tasks
	// become candidates when its waiter goes silent.
	if other, err := f.s.Offer(f.ctx, "claude:fork2", "w", "claude:"); err != nil || len(other) != 2 {
		t.Fatalf("other fork offers = %+v, %v", other, err)
	}
	if _, err := f.s.write(`UPDATE originators SET seen_at=? WHERE id='claude:live'`, time.Now().Add(-WaiterTimeout).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if late, err := f.s.Offer(f.ctx, "claude:fork", "w", "claude:"); err != nil || len(late) != 1 || late[0].TaskID != live.ID {
		t.Fatalf("silent waiter's task = %+v, %v", late, err)
	}
}

// A replaced or released waiter gets no offer and uses none up: the current
// waiter still gets the task's only one.
func TestOfferNeedsTheCurrentWaiter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("r", "running", func(d *Delegate) { d.Originator = "claude:old" })
	for _, w := range []string{"w1", "w2"} {
		if _, err := f.s.RegisterWaiter(f.ctx, "claude:fork", w, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := f.s.Offer(f.ctx, "claude:fork", "w1", "claude:"); !errors.Is(err, ErrSuperseded) || len(got) != 0 {
		t.Fatalf("the replaced waiter's offer = %+v, %v", got, err)
	}
	if got, err := f.s.Offer(f.ctx, "claude:fork", "w2", "claude:"); err != nil || len(got) != 1 || got[0].TaskID != tk.ID {
		t.Fatalf("the current waiter's offer = %+v, %v", got, err)
	}
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:fork", "w2"); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.Offer(f.ctx, "claude:fork", "w2", "claude:"); !errors.Is(err, ErrNotFound) || len(got) != 0 {
		t.Fatalf("the released waiter's offer = %+v, %v", got, err)
	}
}

// A claim since the submission leaves one unavailable line, as a fresh
// delegate would be refused.
func TestReferencesExpandWithTheHolderNow(t *testing.T) {
	t.Parallel()
	for _, claim := range []string{"", "worker", "reviewer"} {
		t.Run("claim="+claim, func(t *testing.T) {
			f := newFixture(t)
			w := f.delegate("w", "work")
			r := f.delegate("r", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{w.ID} })
			moved := map[string]string{"worker": w.ID, "reviewer": r.ID}[claim]
			if moved != "" {
				if _, err := f.s.Claim(f.ctx, "fork", []string{moved}); err != nil {
					t.Fatal(err)
				}
			}
			ws := f.session(w)
			f.report(ws, f.start(ws), "succeeded", false)
			f.state(w.ID, Completed)
			var got []Reference
			if _, err := f.s.NextAttempt(f.ctx, f.session(r), func(fr Framing) string { got = fr.References; return compose(fr) }); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].TaskID != w.ID {
				t.Fatalf("references = %+v", got)
			}
			if claim == "" {
				if got[0].Unavailable || got[0].State != Completed || got[0].Result == nil || got[0].Result.Summary == "" {
					t.Fatalf("reference = %+v", got[0])
				}
				return
			}
			if !got[0].Unavailable || got[0].ContextID != "" || got[0].State != "" || got[0].Result != nil {
				t.Fatalf("reference = %+v", got[0])
			}
			// The same reference is refused to the reviewer's holder now.
			holder := map[string]string{"worker": "orig", "reviewer": "fork"}[claim]
			_, _, err := f.s.Delegate(f.ctx, Delegate{Originator: holder, Key: "again", Profile: "fake", Brief: "again", Cwd: "/work", ReferenceTaskIDs: []string{w.ID}})
			must(t, err, ErrNotFound)
		})
	}
}

func TestDiscoveredOriginatorPrecedence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := f.ctx
	found := json.RawMessage(`{"home":"enumerated"}`)
	call := json.RawMessage(`{"home":"call"}`)
	for _, id := range []string{"missing", "status-only"} {
		if id == "status-only" {
			if err := f.s.SetOriginatorStatus(ctx, id, "no address"); err != nil {
				t.Fatal(err)
			}
		}
		o, err := f.s.DiscoverOriginator(ctx, id, found)
		if err != nil || string(o.Address) != string(found) {
			t.Fatalf("discovery: %+v, %v", o, err)
		}
		// Discovery cannot replace an earlier discovery either.
		o, err = f.s.DiscoverOriginator(ctx, id, json.RawMessage(`{"home":"another"}`))
		if err != nil || string(o.Address) != string(found) {
			t.Fatalf("second discovery: %+v, %v", o, err)
		}
		if _, err := f.s.RegisterOriginator(ctx, id, call); err != nil {
			t.Fatal(err)
		}
		o, err = f.s.DiscoverOriginator(ctx, id, found)
		if err != nil || string(o.Address) != string(call) {
			t.Fatalf("call lost precedence: %+v, %v", o, err)
		}
	}
}

func TestOriginatorOfWaiter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	must(t, func() error { _, err := f.s.OriginatorOfWaiter(f.ctx, "mcp-1"); return err }(), ErrNotFound)
	if _, err := f.s.RegisterWaiter(f.ctx, "codex:t1", "mcp-1", nil); err != nil {
		t.Fatal(err)
	}
	if id, err := f.s.OriginatorOfWaiter(f.ctx, "mcp-1"); err != nil || id != "codex:t1" {
		t.Fatal(id, err)
	}
	if _, err := f.s.ReleaseWaiter(f.ctx, "codex:t1", "mcp-1"); err != nil {
		t.Fatal(err)
	}
	if id, err := f.s.OriginatorOfWaiter(f.ctx, "mcp-1"); err != nil || id != "codex:t1" {
		t.Fatal("a released waiter is not found", id, err)
	}
	must(t, func() error { _, err := f.s.OriginatorOfWaiter(f.ctx, ""); return err }(), ErrInvalid)
}

func TestRegistrationFence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old, err := f.s.RegisterWaiter(f.ctx, "codex:t1", "mcp-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	at := Observed{Waiter: "mcp-1", Incarnation: old.Incarnation}
	if err := f.s.ObserveRegistration(f.ctx, "codex:t1", at, 1, json.RawMessage(`{"state":"idle"}`)); err != nil {
		t.Fatal(err)
	}
	if err := f.s.TouchRegistration(f.ctx, "codex:t1", at); err != nil {
		t.Fatal(err)
	}
	newer, err := f.s.RegisterWaiter(f.ctx, "codex:t1", "mcp-1", nil)
	if err != nil || newer.Incarnation == old.Incarnation {
		t.Fatal(newer, err)
	}
	must(t, f.s.ObserveRegistration(f.ctx, "codex:t1", at, 2, json.RawMessage(`{"state":"old"}`)), ErrSuperseded)
	must(t, f.s.TouchRegistration(f.ctx, "codex:t1", at), ErrSuperseded)
	if released, err := f.s.ReleaseObserved(f.ctx, "codex:t1", at); err != nil || released {
		t.Fatal("the old registration released the newer one", released, err)
	}
	if o, _ := f.s.OriginatorByID(f.ctx, "codex:t1"); !o.Live(time.Now()) || o.Incarnation != newer.Incarnation {
		t.Fatalf("%+v", o)
	}
}
