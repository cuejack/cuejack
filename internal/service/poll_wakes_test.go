package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// openPollRoster is openRoster with a pull plugin, returning the ledger's
// path for other writers.
func openPollRoster(t *testing.T) (*Service, *task.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	reg, err := newRegistry(pullFake{names: &sync.Map{}})
	if err != nil {
		t.Fatal(err)
	}
	p := fixtureProfile
	p.Provider, p.Path = "claude", "/bin/sh"
	svc := New(s, host.ProfilesConfig(reg, []host.Profile{p}), reg)
	svc.SetWorktreeRoot(t.TempDir())
	return svc, s, path
}

// pollWhile starts a long poll, runs act while it waits and returns what
// the poll returned and how long it took after act.
func pollWhile(t *testing.T, svc *Service, w WaiterRequest, act func()) (Poll, error, time.Duration) {
	t.Helper()
	type out struct {
		p   Poll
		err error
		at  time.Time
	}
	done := make(chan out, 1)
	// The poll subscribes to its wakes before its first read, so a change
	// after that read begins reaches it.
	var reads atomic.Int32
	svc.pollRead = func() { reads.Add(1) }
	go func() {
		p, err := svc.Poll(context.Background(), Agent, w, 20*time.Second)
		done <- out{p, err, time.Now()}
	}()
	testenv.Eventually(t, "the poll's first read", 10*time.Second, func() bool { return reads.Load() > 0 })
	time.Sleep(300 * time.Millisecond) // the poll stays waiting
	select {
	case o := <-done:
		t.Fatalf("the poll returned before the change: %+v %v", o.p, o.err)
	default:
	}
	at := time.Now()
	act()
	select {
	case o := <-done:
		return o.p, o.err, o.at.Sub(at)
	case <-time.After(10 * time.Second):
		t.Fatal("the poll did not wake")
	}
	return Poll{}, nil, 0
}

func TestPollStepsOnWakes(t *testing.T) {
	t.Parallel()
	svc, store, _ := openPollRoster(t)
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir(), Inputs: true, Stops: true}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:sender", Waiter: "ws", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	agents, err := store.AgentsOf(ctx, "pull:s1")
	if err != nil || len(agents) != 1 {
		t.Fatal(agents, err)
	}
	to := agents[0].Handle
	// A wake is immediate.
	fast := func(what string, took time.Duration) {
		t.Helper()
		if took > 2*time.Second {
			t.Fatalf("%s: the poll took %s", what, took)
		}
	}

	p, err, took := pollWhile(t, svc, w, func() {
		if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:sender", To: to, Text: "hello", Delivery: task.DeliveryQueue}); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil || len(p.Notices) != 1 {
		t.Fatal("a peer message", p, err)
	}
	fast("a peer message", took)
	refs := []task.NoticeRef{{ID: p.Notices[0].ID}}
	if err := store.Ack(ctx, "pull:s1", refs); err != nil {
		t.Fatal(err)
	}

	p, err, took = pollWhile(t, svc, w, func() {
		if _, _, err := store.RecordInput(ctx, task.OwnerInput{Key: "i1", To: to, Text: "x"}); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil || p.Input == nil {
		t.Fatal("an owner input", p, err)
	}
	fast("an owner input", took)
	if _, err := store.RefuseInput(ctx, p.Input.ID, "test"); err != nil {
		t.Fatal(err)
	}

	p, err, took = pollWhile(t, svc, w, func() {
		if _, _, err := store.RecordStop(ctx, task.OwnerStop{Key: "s1", To: to, TurnID: "t1"}); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil || p.Stop == nil {
		t.Fatal("an owner stop", p, err)
	}
	fast("an owner stop", took)
	if _, err := store.RefuseStop(ctx, p.Stop.ID, "test"); err != nil {
		t.Fatal(err)
	}

	p, err, took = pollWhile(t, svc, w, func() {
		a, err := store.AgentByHandle(ctx, to)
		if err != nil {
			t.Fatal(err)
		}
		go svc.freshReport(ctx, a, time.Second)
	})
	if err != nil || !p.Report {
		t.Fatal("a report request", p, err)
	}
	fast("a report request", took)

	rev := settingsRevision(t, svc)
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &rev, Originators: map[string]bool{"pull": false}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:sender", To: to, Text: "held", Delivery: task.DeliveryQueue}); err != nil {
		t.Fatal(err)
	}
	p, err, took = pollWhile(t, svc, w, func() {
		rev := settingsRevision(t, svc)
		if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &rev, Originators: map[string]bool{"pull": true}}); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil || len(p.Notices) != 1 {
		t.Fatal("the settings", p, err)
	}
	fast("the settings", took)
	if err := store.Ack(ctx, "pull:s1", []task.NoticeRef{{ID: p.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}

	p, err, took = pollWhile(t, svc, w, func() {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s1", Waiter: "w2", Cwd: w.Cwd}); err != nil {
			t.Fatal(err)
		}
	})
	if CodeOf(err) != Conflict {
		t.Fatal("a replaced waiter", p, err)
	}
	fast("a replaced waiter", took)
}

func TestWaitingPollTakesNoWriteLock(t *testing.T) {
	t.Parallel()
	svc, _, path := openPollRoster(t)
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir(), Inputs: true, Stops: true}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The poll's own touch writes before it waits; the lock comes after
	// the touch is seen.
	seen := func() string {
		var at string
		if err := conn.QueryRowContext(ctx, `SELECT COALESCE(seen_at,'') FROM originators WHERE id=?`, w.Originator).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	registered := seen()
	done := make(chan error, 1)
	go func() {
		_, err := svc.Poll(ctx, Agent, w, 1500*time.Millisecond)
		done <- err
	}()
	testenv.Eventually(t, "the poll's touch", 10*time.Second, func() bool { return seen() != registered })
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), `ROLLBACK`)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the waiting poll waited for the write lock")
	}
}

func settingsRevision(t *testing.T, svc *Service) int64 {
	t.Helper()
	s, err := svc.Settings(context.Background(), Owner)
	if err != nil {
		t.Fatal(err)
	}
	return s.Revision
}

// A wait of 2 s with two wakes that carry nothing reads four times: first,
// after each wake, at the deadline.
func TestWaitingPollReadsOnlyOnWakes(t *testing.T) {
	t.Parallel()
	svc, store, _ := openPollRoster(t)
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir(), Inputs: true, Stops: true}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	svc.pollRead = func() { reads.Add(1) }
	done := make(chan error, 1)
	go func() {
		_, err := svc.Poll(ctx, Agent, w, 2*time.Second)
		done <- err
	}()
	for n := range int32(2) {
		testenv.Eventually(t, "the poll's read", 5*time.Second, func() bool { return reads.Load() == n+1 })
		time.Sleep(300 * time.Millisecond) // a fixed tick would read meanwhile
		store.Signal(task.OriginatorWake(w.Originator))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := reads.Load(); n != 4 {
		t.Fatalf("the poll read %d times for 2 wakes, want 4", n)
	}
}

// A commit inside the last gap of a status wait is in its answer.
func TestStatusWaitSeesItsLastGap(t *testing.T) {
	t.Parallel()
	svc, _, _ := openPollRoster(t)
	ctx := context.Background()
	for try := 0; ; try++ {
		before, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		const wait = time.Second
		deadline := time.Now().Add(wait)
		committed := make(chan time.Time, 1)
		go func() {
			time.Sleep(wait * 80 / 100)
			svc.store.Signal(task.WakeCommit) // a read now: the next may come only after the end
			time.Sleep(wait * 5 / 100)
			_, _ = svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:gap" + string(rune('a'+try)), Waiter: "w", Cwd: t.TempDir()})
			committed <- time.Now()
		}()
		after, err := svc.Status(ctx, Owner, StatusRequest{Since: before.Revision, Wait: wait})
		if err != nil {
			t.Fatal(err)
		}
		if (<-committed).After(deadline) && try < 10 {
			continue // too slow to say anything
		}
		if after.Revision == before.Revision {
			t.Fatal("the status is from before a commit in the last gap")
		}
		return
	}
}

// A report is asked of the waiter that serves the session now, not of the one
// that the caller's snapshot names.
func TestFreshReportAsksTheWaiterThatServes(t *testing.T) {
	t.Parallel()
	svc, store, _ := openPollRoster(t)
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir()}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	old, err := store.AgentsOf(ctx, w.Originator)
	if err != nil || len(old) != 1 {
		t.Fatal(old, err)
	}
	w.Waiter = "w2"
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	poll, err, _ := pollWhile(t, svc, w, func() { go svc.freshReport(ctx, old[0], 5*time.Second) })
	if err != nil || !poll.Report {
		t.Fatal(poll, err)
	}
}

// Two reads ask one waiter; the newer one's end leaves the older one's ask, and
// an ask whose time passed reaches nobody.
func TestAReadLeavesTheOthersAsk(t *testing.T) {
	t.Parallel()
	svc, store, _ := openPollRoster(t)
	ctx := context.Background()
	w := WaiterRequest{Originator: "pull:s1", Waiter: "w1", Cwd: t.TempDir()}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentsOf(ctx, w.Originator)
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	svc.SetWaits(Waits{Report: time.Minute})
	older, end := context.WithCancel(ctx)
	defer end()
	go svc.freshReport(older, a[0], time.Minute)
	testenv.Eventually(t, "the older ask", 10*time.Second, func() bool { _, ok := svc.reports.Load(w.Originator); return ok })
	if _, err := svc.freshReport(ctx, a[0], time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || !p.Report {
		t.Fatal("the older read's ask is gone", p, err)
	}
	svc.reports.Store(w.Originator, &reportRequest{w.Waiter, time.Now()})
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || p.Report {
		t.Fatal("an ask whose time passed was given", p, err)
	}
}
