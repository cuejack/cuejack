package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// machineService answers delegate, providers and task as a daemon with a
// paired machine b would; the task is on b, so its watch is not_found.
type machineService struct {
	Service
	delegated service.DelegateRequest
	machine   string
	reads     int
	version   func(read int) int64
}

func (m *machineService) Delegate(_ context.Context, in service.DelegateRequest) (service.Task, error) {
	m.delegated = in
	return service.Task{ID: "task_b", ContextID: "ctx_b", Machine: in.Machine, Note: "The task is committed."}, nil
}

func (m *machineService) Providers(_ context.Context, machine string) (service.ProviderList, error) {
	m.machine = machine
	return service.ProviderList{Machine: machine, Projects: []string{"/w"},
		Providers: []service.ProviderView{{Name: "claude", Adapter: service.AdapterCatalog{Source: service.SourceSeed}}}}, nil
}

func (m *machineService) Watch(context.Context, service.WatchRequest) (service.WatchPage, error) {
	return service.WatchPage{}, &service.Error{Code: service.NotFound, Message: "no such task"}
}

func (m *machineService) Task(_ context.Context, id string, _ service.TaskQuery) (service.TaskDetail, error) {
	m.reads++
	return service.TaskDetail{Task: service.Task{ID: id, State: "working", Machine: "b", Version: m.version(m.reads)}}, nil
}

func machineCall(t *testing.T, c Service, name, args string) Result {
	t.Helper()
	for _, tool := range OriginatorTools(c, Explicit("me")) {
		if tool.Name == name {
			return tool.Call(context.Background(), Call{Arguments: json.RawMessage(args)})
		}
	}
	t.Fatalf("no tool %s", name)
	return Result{}
}

// delegate and providers take machine; task with waitSeconds on a task
// another machine runs reads it again until its version moves.
func TestMachineArguments(t *testing.T) {
	t.Parallel()
	m := &machineService{version: func(read int) int64 { return int64(1 + read/3) }}
	r := machineCall(t, m, "delegate", `{"machine":"b","profile":"fake","cwd":"/w","brief":"x"}`)
	if r.IsError || m.delegated.Machine != "b" || !strings.Contains(r.Text, `"machine":"b"`) || !strings.Contains(r.Text, `"note":"The task is committed."`) {
		t.Fatalf("delegate: %+v %+v", r, m.delegated)
	}
	if r := machineCall(t, m, "providers", `{"machine":"b"}`); r.IsError || m.machine != "b" || !strings.Contains(r.Text, `"projects":["/w"]`) {
		t.Fatalf("providers: %+v", r)
	}
	// provider composes with machine: that machine's full entry.
	if r := machineCall(t, m, "providers", `{"machine":"b","provider":"claude"}`); r.IsError || m.machine != "b" ||
		!strings.Contains(r.Text, `"adapter":{"source":"seed"`) || !strings.Contains(r.Text, `"projects":["/w"]`) {
		t.Fatalf("providers claude: %+v", r)
	}
	if r := machineCall(t, m, "providers", `{"machine":"b","provider":"codex"}`); !r.IsError || !strings.Contains(r.Text, "unknown provider codex. Providers: claude.") {
		t.Fatalf("providers codex: %+v", r)
	}
	start := time.Now()
	r = machineCall(t, m, "task", `{"taskId":"task_b","waitSeconds":30}`)
	if r.IsError || m.reads != 4 || time.Since(start) < remotePoll || !strings.Contains(r.Text, `"version":2`) {
		t.Fatalf("task wait: %d reads in %v: %+v", m.reads, time.Since(start), r)
	}
}

// Resolve passes the caller as it is.
func (*machineService) Resolve(_ context.Context, originator string) (string, error) {
	return originator, nil
}

// CheckCaller accepts every originator.
func (*machineService) CheckCaller(context.Context, string) error { return nil }
