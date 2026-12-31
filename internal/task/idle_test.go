package task_test

import (
	"context"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// idleStatements bounds the statements that an idle daemon runs on its ledger
// in a minute, with a paired machine and each kind of wait: a loop that reads
// every second runs 60. The status rebuild, each 5 s by design, is set out of
// the way.
const idleStatements = 48

// Not parallel: CountStatements.
func TestAnIdleDaemonLeavesItsLedgerAlone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	relay := httptest.NewServer(&devrelay.Server{})
	t.Cleanup(relay.Close)
	plugins, err := harness.NewRegistry(claude.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	ran := map[string]int{}
	count := func(q string) {
		mu.Lock()
		defer mu.Unlock()
		ran[strings.Join(strings.Fields(q), " ")]++
	}
	daemon := func(counted bool) (string, *local.Client) {
		dir, err := os.MkdirTemp("/tmp", "cj-idle-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testenv.RemoveTree(dir) })
		if counted {
			task.CountStatements(t, dir, count)
		}
		testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
			return local.ServeWithOptions(ctx, dir, ready, local.Options{Harnesses: plugins, Waits: service.Waits{StatusRebuild: time.Hour},
				DefaultRelay: "ws://" + relay.Listener.Addr().String()})
		})
		c := local.NewClient(dir, service.Owner)
		t.Cleanup(c.Close)
		return dir, c
	}
	dir, quiet := daemon(true)
	other, peer := daemon(false)
	inv, err := quiet.InviteMachine(ctx, service.InviteRequest{Name: "peer", Projects: []string{other}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "quiet", Projects: []string{other}}); err != nil {
		t.Fatal(err)
	}
	reachable := func(c *local.Client) bool {
		st, err := c.Status(ctx, service.StatusRequest{})
		return err == nil && len(st.Machines) == 1 && st.Machines[0].View != nil
	}
	testenv.Eventually(t, "both machines' views", 20*time.Second, func() bool { return reachable(quiet) && reachable(peer) })

	agent := local.NewClient(dir, service.Agent)
	t.Cleanup(agent.Close)
	w := service.WaiterRequest{Originator: "claude:idle", Waiter: "w", Cwd: dir}
	if _, err := agent.RegisterWaiter(ctx, w); err != nil {
		t.Fatal(err)
	}
	st, err := quiet.Status(ctx, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, wait := range []func() error{
		func() error {
			_, err := quiet.Status(ctx, service.StatusRequest{Since: st.Revision, Wait: 30 * time.Second})
			return err
		},
		func() error { _, err := agent.Poll(ctx, w, 30*time.Second); return err },
		func() error {
			_, err := agent.Notices(ctx, service.NoticesRequest{Originator: w.Originator}, 30*time.Second)
			return err
		},
	} {
		go func() {
			if err := wait(); err != nil && ctx.Err() == nil {
				t.Error(err)
			}
		}()
	}
	const window = 5 * time.Second
	take := func() (all int, out map[string]int) {
		mu.Lock()
		defer mu.Unlock()
		out, ran = ran, map[string]int{}
		for _, n := range out {
			all += n
		}
		return all, out
	}
	time.Sleep(2 * time.Second) // what the waits start ends
	if all, _ := take(); all < 100 {
		t.Fatalf("the start ran %d statements: they are not counted", all)
	}
	// A loop reads in every window; a long poll that ends and is asked again
	// does not.
	for try := 1; ; try++ {
		time.Sleep(window)
		all, queries := take()
		if all*int(time.Minute/window) <= idleStatements {
			return
		}
		if try == 4 {
			for q, n := range queries {
				t.Logf("%4d  %.200s", n, q)
			}
			t.Fatalf("an idle daemon runs %d statements in %s, at most %d a minute", all, window, idleStatements)
		}
	}
}
