package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

// swarmService answers delegate with the request it got, as a swarm parent
// with its roster.
type swarmService struct {
	Service
	got *service.DelegateRequest
}

func (s swarmService) Resolve(_ context.Context, who string) (string, error) { return who, nil }
func (s swarmService) Delegate(_ context.Context, in service.DelegateRequest) (service.Task, error) {
	*s.got = in
	return service.Task{ID: "task_p", State: "submitted", Members: []service.SwarmMember{{Name: "a", Handle: "fake-1", Finalizer: true}}}, nil
}

// delegate takes members and finalizer: each member's fields reach the
// service as given (strictly decoded), and the answer names the roster.
func TestDelegateTakesMembers(t *testing.T) {
	t.Parallel()
	var got service.DelegateRequest
	var tool Tool
	for _, x := range OriginatorTools(swarmService{got: &got}, Explicit("me")) {
		if x.Name == "delegate" {
			tool = x
		}
	}
	call := func(args string) Result {
		return tool.Call(context.Background(), Call{Arguments: json.RawMessage(args)})
	}
	r := call(`{"brief":"b","cwd":"/w","members":[{"name":"a","provider":"codex","role":"r","count":2}],"finalizer":"a-1"}`)
	if r.IsError || !got.Members.Set || len(got.Members.Members) != 1 || got.Members.Members[0].Count.V != 2 ||
		got.Members.Members[0].Provider.V != "codex" || got.Finalizer.V != "a-1" {
		t.Fatalf("result %+v, request %+v", r, got)
	}
	var out struct {
		Members []service.SwarmMember `json:"members"`
	}
	if err := json.Unmarshal([]byte(r.Text), &out); err != nil || len(out.Members) != 1 || out.Members[0].Handle != "fake-1" {
		t.Fatalf("answer %s %v", r.Text, err)
	}
	if r := call(`{"brief":"b","cwd":"/w","members":[{"name":"a","provider":"codex","colour":"red"}]}`); !r.IsError || !strings.Contains(r.Text, "colour") {
		t.Fatalf("an unknown member field: %+v", r)
	}
}
