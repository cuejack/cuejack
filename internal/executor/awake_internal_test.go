package executor

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// HelloFailureCase sets up a context with no work wanted and a recorded
// background reason, whose host socket accepts but closes before hello (or,
// with dial, has no listener at all). It runs one real step and returns the
// store, the sleepers and the context id.
func HelloFailureCase(t *testing.T, dial bool) (*task.Store, *Sleepers, string) {
	ctx := context.Background()
	root, err := os.MkdirTemp("/tmp", "ar-") // short: a Unix socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "ar", Profile: "fake", Cwd: "/work", Brief: "work"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err = s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Cancel(ctx, task.CancelRequest{Originator: "orig", TaskID: tk.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	ses, _ := s.Session(ctx, c.SessionID)
	sl := NewSleepers()
	d := driver{store: s, opt: Options{Root: root, Plugins: plugins, Sleepers: sl}}
	// The reason comes through the real hibernate path first.
	_, err = d.hibernate(ctx, ses, func(_ time.Duration, _ string, _ any, r any) error {
		*r.(*host.SleepResult) = host.SleepResult{Refused: "diagnostic", Awake: &host.AwakeReason{Kind: host.AwakeBackground, Count: 1}}
		return nil
	}, host.Hello{Adapter: host.AdapterRunning, QuietSince: time.Now().Add(-time.Hour)})
	if err != nil || sl.Awake(c.ID) == nil {
		t.Fatalf("setup: %v %+v", err, sl.Awake(c.ID))
	}
	dir, _ := host.Dir(root, ses.ID)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !dial {
		ln, err := net.Listen("unix", filepath.Join(dir, host.SocketFile))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				conn.Close()
			}
		}()
	}
	_, err = d.step(ctx, ses)
	if !dial && (err == nil || !strings.Contains(err.Error(), "hello:")) {
		t.Fatalf("expected a failed hello: %v", err)
	}
	return s, sl, c.ID
}
