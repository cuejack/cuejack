package ownerview

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The menu bar's and the phone's workspace presentation embeds the status
// workspace, so a swarm row reaches both ends as the status has it
// .
func TestPresentationCarriesSwarms(t *testing.T) {
	t.Parallel()
	st := service.Status{Repositories: []service.StatusRepository{{Repository: "/r", Workspaces: []service.StatusWorkspace{{
		Kind: service.WorkspaceWorktree, ID: "wsp_1", Path: "/r/w", Title: "w",
		Agents: []service.StatusAgent{{Handle: "a-1", Kind: task.KindExecutor, Status: task.StatusWorking, Tasks: []service.StatusTask{}}},
		Swarms: []service.StatusSwarm{{TaskID: "task_p", Title: "Checkout page", State: task.Working,
			SwarmRoster: service.SwarmRoster{Finalizer: "a", Working: 1, Members: []service.SwarmMember{{Name: "a", Handle: "a-1", Wait: service.WaitOwner}}}}},
	}}}}}
	b, err := json.Marshal(Shape(plugins, st).Presentation.Repositories)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"swarms":[{"taskId":"task_p","contextId":"","title":"Checkout page","state":"working"`) ||
		!strings.Contains(string(b), `"wait":"owner"`) {
		t.Fatalf("presentation = %s", b)
	}
}

// swarmStatus is one worktree with a swarm of two members, a sibling task,
// and a chain where the members' tasks sit between the sibling's.
func swarmStatus(now time.Time) service.Status {
	at := now.Add(-time.Hour).Format(time.RFC3339Nano)
	link := func(id, ctx, state string) service.StatusLink {
		return service.StatusLink{TaskID: id, ContextID: ctx, Title: id, State: state, CreatedAt: at, UpdatedAt: at}
	}
	exec := func(handle, taskID, swarm string) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: task.KindExecutor, Status: task.StatusWorking, Harness: "codex",
			Tasks: []service.StatusTask{{TaskID: taskID, State: "working", CreatedAt: at, UpdatedAt: at, Swarm: swarm}}}
	}
	return service.Status{Repositories: []service.StatusRepository{{Repository: "/r", Workspaces: []service.StatusWorkspace{{
		Kind: service.WorkspaceWorktree, ID: "wsp_1", Path: "/r/w", Title: "w",
		Chain:  []service.StatusLink{link("task_old", "ctx_old", "completed"), link("task_m1", "ctx_m1", "working"), link("task_m2", "ctx_m2", "working"), link("task_sib", "ctx_sib", "working")},
		Agents: []service.StatusAgent{exec("codex-a-1", "task_m1", "task_p"), exec("codex-b-2", "task_m2", "task_p"), exec("codex-c-3", "task_sib", "")},
		Swarms: []service.StatusSwarm{{TaskID: "task_p", ContextID: "ctx_p", Title: "Checkout page", State: "working", CreatedAt: at, UpdatedAt: at,
			SwarmRoster: service.SwarmRoster{Finalizer: "a", Working: 2, Members: []service.SwarmMember{
				{Name: "a", Finalizer: true, Handle: "codex-a-1", ContextID: "ctx_m1", TaskID: "task_m1"},
				{Name: "b", Handle: "codex-b-2", ContextID: "ctx_m2", TaskID: "task_m2"}}}}},
	}}}}}
}

// A swarm's members are no rows of its card: their rows are the
// workspace's swarm rows, and whether one needs the owner is its wait (the
// status's needs selection), not the task's own flag; the card's badge
// counts those; another task in the worktree stays a card row; the
// members' executors need the owner by their wait too. The finalizer's row
// carries its bit (the island card's corner squares).
func TestSwarmRowsFollowTheirWaits(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	st := swarmStatus(now)
	st.Approvals = []service.StatusApproval{{ID: "apr_1", TaskID: "task_m1", AgentAnswers: true}, {ID: "apr_2", TaskID: "task_m2"}} // the second's delivery is held
	m := ShapeAt(plugins, st, true, now)
	wp := m.Presentation.Repositories[0].Workspaces[0]
	c := wp.Card
	if len(c.Rows) != 1 || c.Rows[0].TaskID != "task_sib" || c.Needs != 1 {
		t.Fatalf("card rows %+v, needs %d", c.Rows, c.Needs)
	}
	needs := map[string]bool{}
	for _, r := range wp.SwarmRows {
		needs[r.TaskID] = r.NeedsOwner()
		if r.Finalizer != (r.TaskID == "task_m1") {
			t.Fatalf("finalizer bit %+v", r)
		}
		if r.Swarm != "task_p" {
			t.Fatalf("swarm row %+v", r)
		}
	}
	if len(needs) != 2 || needs["task_m1"] || !needs["task_m2"] {
		t.Fatalf("swarm rows' needs = %v", needs)
	}
	agents := map[string]bool{}
	for _, a := range wp.Agents {
		agents[a.Handle] = a.NeedsYou
	}
	if agents["codex-a-1"] || !agents["codex-b-2"] {
		t.Fatalf("member executors' needs = %v", agents)
	}
}
