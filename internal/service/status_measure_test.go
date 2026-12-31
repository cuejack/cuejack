package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/pprof"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// labelFake counts its observation passes by the caller's profile label: one
// for each status or roster read.
type labelFake struct {
	pullFake
	mu   *sync.Mutex
	seen map[string]int
}

func (p labelFake) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	caller, _ := pprof.Label(ctx, "caller")
	p.mu.Lock()
	p.seen[caller]++
	p.mu.Unlock()
	return p.pullFake.Observe(ctx, pass, targets, activity)
}

// TestMeasureStatusWaiters measures what the daemon's standing status readers
// cost on a synthetic ledger (STATUS_MEASURE_CONTEXTS closed contexts, 200 by
// default, of two tasks each; four idle executors and four idle sessions that poll): the
// push worker, two paired machines and the menu bar's poll, which reads its lists
// again only for another status, after a commit or a minute. Each part, idle and with two tasks that stream, has its
// own ledger and takes STATUS_MEASURE_SECONDS (60), so two processes can run them. It
// runs only with STATUS_MEASURE_OUT, a prefix for its CPU profiles, whose label
// "caller" names the reader.
func TestMeasureStatusWaiters(t *testing.T) {
	t.Run("idle", func(t *testing.T) { measureStatusWaiters(t, "idle", 0) })
	t.Run("running", func(t *testing.T) { measureStatusWaiters(t, "running", 2) })
}

func measureStatusWaiters(t *testing.T, name string, running int) {
	out := os.Getenv("STATUS_MEASURE_OUT")
	if out == "" {
		t.Skip("set STATUS_MEASURE_OUT to measure")
	}
	number := func(name string, or int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return or
	}
	closed, length := number("STATUS_MEASURE_CONTEXTS", 200), time.Duration(number("STATUS_MEASURE_SECONDS", 60))*time.Second
	plugin := labelFake{pullFake{names: &sync.Map{}}, &sync.Mutex{}, map[string]int{}}
	svc, store := openRoster(t, plugin)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cwd := t.TempDir()
	type run struct {
		session, attempt string
		seq              int64
	}
	seqs := map[string]int64{}
	start := func(key, contextID string) (Task, run) {
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s0", Key: key, Profile: "fake", Brief: "fixture " + key, Cwd: cwd, Worktree: new(bool), ContextID: contextID})
		must(err)
		c, err := store.Context(ctx, tk.ContextID)
		must(err)
		if contextID == "" {
			_, err := store.SetIncarnation(ctx, c.SessionID, "inc_test")
			must(err)
		}
		a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
		must(err)
		if a == nil {
			t.Fatal("no attempt for " + key)
		}
		return tk, run{session: c.SessionID, attempt: a.ID}
	}
	record := func(r run, obs ...task.Observation) {
		from := seqs[r.session]
		for i := range obs {
			obs[i].Seq = from + int64(i) + 1
			obs[i].AttemptID = r.attempt
		}
		errs, err := store.ImportShared(ctx, []task.SessionPage{{SessionID: r.session, From: from, Next: from + int64(len(obs)), Obs: obs}})
		must(errors.Join(append(errs, err)...))
		seqs[r.session] = from + int64(len(obs))
	}
	for i := range 4 {
		id, w := fmt.Sprintf("pull:s%d", i), fmt.Sprintf("w%d", i)
		_, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: id, Waiter: w, Cwd: cwd})
		must(err)
		_, err = svc.Observe(ctx, Agent, ObserveRequest{Originator: id, Waiter: w, Seq: 1, Activity: json.RawMessage(`{"running":false}`)})
		must(err)
	}
	turns := map[string]int{}
	finish := func(r run) {
		turns[r.session]++
		n := turns[r.session]
		obs := []task.Observation{{Kind: task.ObsPrompt, Turn: n}}
		for j := range 20 {
			obs = append(obs, task.Observation{Kind: task.ObsActivity, Line: fmt.Sprintf("message: part %d", j)})
		}
		record(r, append(obs, task.Observation{Kind: task.ObsReport, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}, task.Observation{Kind: task.ObsTurnEnd, Turn: n, StopReason: "end_turn"})...)
	}
	for i := range closed + 4 {
		tk, r := start(fmt.Sprintf("k%d", i), "")
		finish(r)
		_, r = start(fmt.Sprintf("k%d-2", i), tk.ContextID)
		finish(r)
		if i < closed {
			_, err := svc.Close(ctx, Owner, tk.ContextID, OriginatorRequest{})
			must(err)
		}
	}

	measure := func() {
		f, err := os.Create(out + "-" + name + ".pb.gz")
		must(err)
		defer f.Close()
		cpu := func() time.Duration {
			var u syscall.Rusage
			_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
			return time.Duration(u.Utime.Nano() + u.Stime.Nano())
		}
		must(pprof.StartCPUProfile(f))
		before := cpu()
		run, stop := context.WithTimeout(ctx, length)
		defer stop()
		var wg sync.WaitGroup
		as := func(caller string, delay time.Duration, loop func(ctx context.Context)) {
			wg.Go(func() {
				time.Sleep(delay)
				pprof.Do(run, pprof.Labels("caller", caller), func(ctx context.Context) {
					for ctx.Err() == nil {
						loop(ctx)
					}
				})
			})
		}
		since := ""
		as("push", 0, func(ctx context.Context) {
			if st, err := svc.Status(ctx, Owner, StatusRequest{Since: since, Wait: MaxStatusWait}); err == nil {
				since = st.Revision
			}
		})
		for i := range 2 {
			at := ""
			as("mac", time.Duration(i+1)*1300*time.Millisecond, func(ctx context.Context) {
				if v, err := svc.LinkView(ctx, MachineGrant{ID: "g", Scopes: federation.Scopes{View: true}}, at, viewWait); err == nil {
					at = v.Revision
				}
			})
		}
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for i := range 4 { // the stamp of each idle session's poll
			as("polls", 0, func(ctx context.Context) {
				must(store.TouchWaiter(context.WithoutCancel(ctx), fmt.Sprintf("pull:s%d", i), fmt.Sprintf("w%d", i)))
				select {
				case <-time.After(10 * time.Second):
				case <-ctx.Done():
				}
			})
		}
		listed, commits, listedAt := "", int64(0), time.Time{}
		as("menubar", 700*time.Millisecond, func(ctx context.Context) {
			st, err := svc.Status(ctx, Owner, StatusRequest{Usage: true})
			if err == nil {
				_ = EncodeJSON(io.Discard, st)
			}
			pprof.Do(ctx, pprof.Labels("caller", "lists"), func(ctx context.Context) {
				if st.Revision == listed && st.Commits == commits && time.Since(listedAt) < time.Minute {
					return
				}
				listed, commits, listedAt = st.Revision, st.Commits, time.Now()
				for cursor := ""; ; {
					page, err := svc.Tasks(ctx, Owner, TasksQuery{Cursor: cursor})
					_ = EncodeJSON(io.Discard, page)
					if cursor = page.NextCursor; err != nil || cursor == "" {
						break
					}
				}
				list, _ := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine, Gone: true})
				_ = EncodeJSON(io.Discard, list)
			})
			select {
			case <-tick.C:
			case <-ctx.Done():
			}
		})
		wg.Wait()
		pprof.StopCPUProfile()
		plugin.mu.Lock()
		defer plugin.mu.Unlock()
		t.Logf("%s: %.2f %% of a core; builds in %s by caller: %v", name, 100*(cpu()-before).Seconds()/length.Seconds(), length, plugin.seen)
	}
	var streams []run
	for i := range running {
		_, r := start(fmt.Sprintf("live%d", i), "")
		record(r, task.Observation{Kind: task.ObsPrompt, Turn: 1})
		streams = append(streams, r)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for n := 0; running > 0; n++ {
			select {
			case <-done:
				return
			case <-time.After(500 * time.Millisecond):
			}
			for _, r := range streams {
				record(r, task.Observation{Kind: task.ObsActivity, Line: fmt.Sprintf("message: part %d", n)})
			}
			if n%20 == 0 { // a change that the status shows, every 10 s
				if _, err := svc.RecordMCP(ctx, Agent, MCPRequest{Originator: "pull:s1", Era: []string{EraModern, EraLegacy}[n/20%2]}); err != nil {
					t.Error(err)
				}
			}
		}
	})
	measure()
	close(done)
	wg.Wait()
}
