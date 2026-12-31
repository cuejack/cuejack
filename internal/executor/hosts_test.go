package executor_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestRuntimeHealthFollowsHosts(t *testing.T) {
	e := newEnv(t)
	hosts := func() service.RuntimeHealth {
		t.Helper()
		rt, err := e.svc.Runtime(e.ctx, service.Owner)
		if err != nil || rt.Hosts == nil {
			t.Fatalf("runtime = %+v %v", rt, err)
		}
		return rt
	}
	tk := e.delegate("fake:report please")
	e.wait(tk, "completed", state(task.Completed))
	e.eventually("the host linked", func() bool {
		h := hosts().Hosts
		return h.Linked == 1 && h.OpenSessions == 1 && h.Directories == 1
	})
	if rt := hosts(); len(rt.Mismatches) != 0 {
		t.Fatalf("mismatches with one open session: %q", rt.Mismatches)
	}
	view, session := executor.NewHosts(e.root), filepath.Base(e.hostDir(tk))
	if !view.Serving(e.ctx, session) {
		t.Fatal("the running host does not serve its link")
	}
	if _, err := e.svc.Accept(e.ctx, service.Agent, tk.ID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.waitClosed(tk)
	e.eventually("the closed host gone", func() bool {
		h := hosts().Hosts
		return h.Linked == 0 && h.OpenSessions == 0 && h.ServingClosed == 0 && h.Unknown == 0 && h.Directories == h.Closed
	})
	if view.Serving(e.ctx, session) {
		t.Fatal("the closed host still serves its link")
	}
	if err := os.MkdirAll(filepath.Join(e.root, "hosts", "ses_000000000000000000ff"), 0o700); err != nil {
		t.Fatal(err)
	}
	if rt := hosts(); rt.Hosts.Unknown != 1 || !slices.Equal(rt.Mismatches, []string{"1 host directory without a session in the ledger"}) {
		t.Fatalf("runtime with an unknown directory = %+v %q", *rt.Hosts, rt.Mismatches)
	}
}
