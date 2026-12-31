package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// linking is a pull plugin that can find continuations (none here).
type linking struct{}

func (linking) Name() string                       { return "lnk" }
func (linking) Kind() harness.Kind                 { return harness.Pull }
func (linking) CheckAddress(json.RawMessage) error { return nil }
func (linking) ContinuedFrom(context.Context, harness.Target) (string, bool, error) {
	return "", false, nil
}

func TestMCPCallEntryResolves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := harness.NewRegistry(linking{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.ProfilesConfig(plugins, nil), reg)
	agent := func(native string) task.AgentRegistration {
		return task.AgentRegistration{Harness: "lnk", Surface: "cli", NativeKey: native}
	}
	a := agent("a")
	if _, err := store.RegisterWaiter(ctx, "lnk:a", "wa", &a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.LinkWaiter(ctx, "lnk:a", "lnk:b", "wb", agent("b")); err != nil {
		t.Fatal(err)
	}
	call := func(who string) Result {
		for _, tool := range OriginatorTools(AgentService(svc), Explicit(who)) {
			if tool.Name == "tasks" {
				return tool.Call(ctx, Call{Arguments: json.RawMessage(`{}`)})
			}
		}
		t.Fatal("no tasks tool")
		return Result{}
	}
	if r := call("lnk:b"); r.IsError {
		t.Fatal("the bound session's call was refused", r)
	}
	if r := call("lnk:a"); !r.IsError {
		t.Fatal("a retired session's call was served", r)
	}
}

// The explicit mode checks its originator at each call. A session key that
// never registered is refused before the tool runs, so no call of it can
// resolve before the key's first registration and commit after a link; a key
// the explicit mode accepts has its registration record, so it is never
// linked.
func TestMCPExplicitModeNeedsTheFirstRegistration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := harness.NewRegistry(linking{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.ProfilesConfig(plugins, nil), reg)
	c := AgentService(svc)
	agent := func(native string) task.AgentRegistration {
		return task.AgentRegistration{Harness: "lnk", Surface: "cli", NativeKey: native}
	}
	call := func(who string) Result {
		for _, tool := range OriginatorTools(c, Checked{Inner: Explicit(who), Check: c.CheckCaller}) {
			if tool.Name == "delegate" {
				return tool.Call(ctx, Call{Arguments: json.RawMessage(`{"provider":"x","brief":"b","cwd":"/tmp"}`)})
			}
		}
		t.Fatal("no delegate tool")
		return Result{}
	}
	a := agent("a")
	if _, err := store.RegisterWaiter(ctx, "lnk:a", "wa", &a); err != nil {
		t.Fatal(err)
	}
	if r := call("lnk:b"); !r.IsError || !strings.Contains(r.Text, "invalid_argument") || !strings.Contains(r.Text, "only after that session registered") {
		t.Fatal(r)
	}
	if page, err := svc.Tasks(ctx, service.Owner, service.TasksQuery{Originator: "lnk:b"}); err != nil || len(page.Tasks) != 0 {
		t.Fatal(page, err)
	}
	// The first registration still links: nothing was created under B.
	if _, _, err := store.LinkWaiter(ctx, "lnk:a", "lnk:b", "wb", agent("b")); err != nil {
		t.Fatal(err)
	}
	// D registered as its own role: the explicit mode accepts it (the
	// tool itself then runs), and a link of D is refused.
	d := agent("d")
	if _, err := store.RegisterWaiter(ctx, "lnk:d", "wd", &d); err != nil {
		t.Fatal(err)
	}
	if r := call("lnk:d"); strings.Contains(r.Text, "only after that session registered") {
		t.Fatal(r)
	}
	if _, _, err := store.LinkWaiter(ctx, "lnk:b", "lnk:d", "wd2", agent("d")); !errors.Is(err, task.ErrConflict) {
		t.Fatal(err)
	}
}
