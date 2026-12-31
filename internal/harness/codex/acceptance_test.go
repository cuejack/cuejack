package codex

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// pausedAcceptanceWithdrawal holds cleanup before it takes the real queue
// gate, so a newer notice can ring between the settled check and deletion.
type pausedAcceptanceWithdrawal struct {
	Plugin
	entered chan struct{}
	resume  chan struct{}
}

func (p pausedAcceptanceWithdrawal) Withdraw(ctx context.Context, target harness.Target) error {
	close(p.entered)
	select {
	case <-p.resume:
	case <-ctx.Done():
		return ctx.Err()
	}
	return p.Plugin.Withdraw(ctx, target)
}

// Holding the queue list proves that the reply does not wait for cleanup.
func TestServiceAcceptanceWithdrawsDoorbell(t *testing.T) {
	for _, path := range []string{"single", "batch", "race"} {
		t.Run(path, func(t *testing.T) {
			app, plugin, target, cause := outside(t)
			store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			var registered harness.Plugin = plugin
			paused := pausedAcceptanceWithdrawal{Plugin: plugin, entered: make(chan struct{}), resume: make(chan struct{})}
			defer func() {
				select {
				case <-paused.resume:
				default:
					close(paused.resume)
				}
			}()
			if path == "race" {
				registered = paused
			}
			reg, err := harness.NewRegistry(registered)
			if err != nil {
				t.Fatal(err)
			}
			svc := service.New(store, host.Config{}, reg)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			me := target.Originator
			if _, err := store.RegisterOriginator(ctx, me, target.Address); err != nil {
				t.Fatal(err)
			}
			finish := func(key string) task.Task {
				t.Helper()
				tk, _, err := store.Delegate(ctx, task.Delegate{Originator: me, Key: key, Profile: "p", Cwd: t.TempDir(), Brief: key})
				if err != nil {
					t.Fatal(err)
				}
				c, err := store.Context(ctx, tk.ContextID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.SetIncarnation(ctx, c.SessionID, "synthetic"); err != nil {
					t.Fatal(err)
				}
				a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
				if err != nil || a == nil {
					t.Fatal(a, err)
				}
				if err := store.Import(ctx, c.SessionID, 0, 3, []task.Observation{
					{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
					{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
					{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"},
				}); err != nil {
					t.Fatal(err)
				}
				return tk
			}
			first := finish("first")
			newest, err := store.NewestUnsent(ctx, me)
			if err != nil || newest == 0 {
				t.Fatal(newest, err)
			}
			ringFor(t, plugin, target, cause, app, newest, "queued a wake-up message", 1)
			hold, listed := make(chan struct{}), make(chan struct{})
			defer func() {
				select {
				case <-hold:
				default:
					close(hold)
				}
			}()
			app.set(func(s *appServer) {
				if path != "race" {
					s.listHold, s.listed = hold, listed
				}
				// The owner's item has the same fixed text but another client id.
				s.queued = append(s.queued, map[string]any{"id": "owner", "clientUserMessageId": "owner", "input": []any{map[string]any{"type": "text", "text": Doorbell}}})
			})
			switch path {
			case "single", "race":
				_, err = svc.Accept(ctx, service.Agent, first.ID, service.OriginatorRequest{Originator: me})
			case "batch":
				var out service.Acceptances
				out, err = svc.AcceptTasks(ctx, service.Agent, service.AcceptRequest{Originator: me, TaskIDs: []string{first.ID, "missing", first.ID}})
				if err == nil && (out.Tasks[0].Outcome != service.Accepted || out.Tasks[1].Error == nil || out.Tasks[2].Outcome != service.AlreadyAccepted) {
					t.Fatalf("batch = %+v", out)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if path == "race" {
				select {
				case <-paused.entered:
				case <-ctx.Done():
					t.Fatal("acceptance did not start cleanup")
				}
				finish("newer") // after the settled check, before the queue deletion
				newest, err = store.NewestUnsent(ctx, me)
				if err != nil || newest == 0 {
					t.Fatal(newest, err)
				}
				// The existing wake now covers the newer notice too.
				ringFor(t, plugin, target, cause, app, newest, "waits in the thread's queue", 1)
				app.set(func(s *appServer) { s.listHold, s.listed = hold, listed })
				close(paused.resume)
			}
			select {
			case <-listed:
			case <-ctx.Done():
				t.Fatal("acceptance did not withdraw the queued wake")
			}
			accepted, err := store.Get(ctx, first.ID)
			if err != nil || accepted.Result == nil || accepted.Result.AcceptedAt == "" {
				t.Fatalf("not durable: %+v %v", accepted.Result, err)
			}
			close(hold)
			// This gate is the actual queue-operation boundary; it waits for the
			// observed withdrawal rather than guessing completion from elapsed time.
			release, err := plugin.bells.acquire(ctx, me)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if len(app.deleted()) != 1 {
				t.Fatalf("deletes = %v", app.deleted())
			}
			app.mu.Lock()
			remaining := len(app.queued)
			var owner any
			if remaining > 0 {
				owner = app.queued[0]["id"]
			}
			app.mu.Unlock()
			if remaining != 1 || owner != "owner" {
				t.Fatalf("queue after cleanup = %d, %v", remaining, owner)
			}
			if path == "race" {
				ringFor(t, plugin, target, cause, app, newest, "queued a wake-up message", 2)
				ns, err := store.Notices(ctx, me, nil)
				if err != nil || len(ns) != 1 || ns[0].TaskID == first.ID {
					t.Fatalf("new notice lost or accepted notice repeated: %+v %v", ns, err)
				}
			}
		})
	}
}
