package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// canary stands for a token that Codex can print or send back.
const canary = "canary-Zr8w-token"

// exitingCodex is a codex binary that reads the first request, prints the
// canary on stderr and exits with status 3.
func exitingCodex(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	script := fmt.Sprintf("#!/bin/sh\nread line\necho 'mcp_servers.x.env TOKEN=%s' >&2\nexit 3\n", canary)
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestStdioExitKeepsNoOutput(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "cj-exit-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	ctx := context.Background()
	bin := exitingCodex(t)
	p := Plugin{bells: newBells(func() (string, error) { return bin, nil }, os.Environ)}
	got := p.Ring(ctx, target(home, "thr-9"), Probe(ctx, home, "thr-9"), 1)
	if strings.Contains(got, canary) || !strings.Contains(got, "exited before it answered (exit status 3)") {
		t.Fatalf("status = %q", got)
	}
}

func TestTransportErrorKeepsNoCloseReason(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.readCloseReason = canary })
	err := Probe(context.Background(), s.home, "thr-1")
	if err == nil || strings.Contains(err.Error(), canary) || !strings.Contains(err.Error(), "thread/read: the read failed: closed (code 1008)") {
		t.Fatalf("err = %v", err)
	}
}

func TestDispatcherStatusKeepsNoCodexText(t *testing.T) {
	for _, c := range []struct {
		name, want string
		shared     bool
	}{
		{"close reason", "closed (code 1008)", true},
		{"stdio exit", "exit status 3", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var home string
			if c.shared {
				s := newAppServer(t, "thr-1")
				s.set(func(s *appServer) { s.readCloseReason = canary })
				home = s.home
			} else {
				dir, err := os.MkdirTemp("/tmp", "cj-exit-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(dir) })
				home = dir
			}
			bin := exitingCodex(t)
			ctx, cancel := context.WithCancel(context.Background())
			store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
			if err != nil {
				t.Fatal(err)
			}
			reg, _ := harness.NewRegistry(Plugin{bells: newBells(func() (string, error) { return bin, nil }, os.Environ)})
			log := &syncBuffer{}
			done := make(chan struct{})
			go func() {
				defer close(done)
				delivery.Run(ctx, store, reg, delivery.Options{Interval: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond, Log: log})
			}()
			stop := sync.OnceFunc(func() { cancel(); <-done; store.Close() })
			defer stop()
			me := "codex:thr-1"
			addr, _ := json.Marshal(Address{CodexHome: home})
			if _, err := store.RegisterOriginator(ctx, me, addr); err != nil {
				t.Fatal(err)
			}
			tk, _, err := store.Delegate(ctx, task.Delegate{Originator: me, Key: "k1", Profile: "p", Brief: "b", Cwd: "/w"})
			if err != nil {
				t.Fatal(err)
			}
			ctxRow, _ := store.Context(ctx, tk.ContextID)
			store.SetIncarnation(ctx, ctxRow.SessionID, "inc")
			a, err := store.NextAttempt(ctx, ctxRow.SessionID, func(task.Framing) string { return "go" })
			if err != nil || a == nil {
				t.Fatal(a, err)
			}
			if err := store.Import(ctx, ctxRow.SessionID, 0, 2, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
				{Seq: 2, Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}}); err != nil {
				t.Fatal(err)
			}
			status := func() string { o, _ := store.OriginatorByID(ctx, me); return o.Status }
			for deadline := time.Now().Add(5 * time.Second); !strings.Contains(status(), c.want); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("status %q, log %q", status(), log.String())
				}
			}
			last := status()
			stop()
			if strings.Contains(last, canary) || strings.Contains(log.String(), canary) || !strings.Contains(log.String(), c.want) {
				t.Fatalf("status %q, log %q", last, log.String())
			}
		})
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestReadyKeepsNoStatusText(t *testing.T) {
	for _, c := range []struct {
		name, status, want string
		flags              []string
	}{
		{"status", canary, "the Codex thread cannot take a turn (an unknown status)", nil},
		{"system error", "systemError", "the Codex thread cannot take a turn (a system error)", nil},
		{"flag", "active", "the Codex thread waits on its user (an unknown wait)", []string{canary}},
		{"approval", "active", "the Codex thread waits on its user (an approval)", []string{"waitingOnApproval"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newAppServer(t, "thr-1")
			s.set(func(s *appServer) { s.status, s.flags = c.status, c.flags })
			ctx, cancel := context.WithCancel(context.Background())
			store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
			if err != nil {
				t.Fatal(err)
			}
			reg, _ := harness.NewRegistry(Plugin{})
			log := &syncBuffer{}
			done := make(chan struct{})
			go func() {
				defer close(done)
				delivery.Run(ctx, store, reg, delivery.Options{Interval: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond, Log: log})
			}()
			stop := sync.OnceFunc(func() { cancel(); <-done; store.Close() })
			defer stop()
			me := "codex:thr-1"
			addr, _ := json.Marshal(Address{CodexHome: s.home})
			if _, err := store.RegisterOriginator(ctx, me, addr); err != nil {
				t.Fatal(err)
			}
			finishTask(t, store, me)
			status := func() string { o, _ := store.OriginatorByID(ctx, me); return o.Status }
			for deadline := time.Now().Add(5 * time.Second); status() == ""; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no status")
				}
			}
			last := status()
			stop()
			if last != c.want || strings.Contains(log.String(), canary) || !strings.Contains(log.String(), c.want) {
				t.Fatalf("status %q, log %q", last, log.String())
			}
			if n := s.startCount(); n != 0 {
				t.Fatalf("a digest went to a thread that cannot take it: %d", n)
			}
		})
	}
}

// finishTask gives me a completed task, so a notice waits for it.
func finishTask(t *testing.T, store *task.Store, me string) {
	t.Helper()
	ctx := context.Background()
	tk, _, err := store.Delegate(ctx, task.Delegate{Originator: me, Key: "k1", Profile: "p", Brief: "b", Cwd: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	row, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, row.SessionID, "inc")
	a, err := store.NextAttempt(ctx, row.SessionID, func(task.Framing) string { return "go" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := store.Import(ctx, row.SessionID, 0, 2, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Seq: 2, Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}}); err != nil {
		t.Fatal(err)
	}
}
