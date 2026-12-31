package ownerview

import (
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

func TestShapeCountsOnlyKnownLiveAgents(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
		{Status: "working"}, {Status: "idle"}, {Status: "waiting-on-user"}, {Status: "unverifiable"}, {Status: ""}, {Status: "unknown"}, {Status: "gone"},
	}}}}}}
	m := Shape(plugins, s)
	if m.Agents != 3 || len(m.Status.Repositories[0].Workspaces[0].Agents) != 7 {
		t.Fatal(m)
	}
}

func TestShapeNamesTheEndingTurn(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{{Status: "working",
		Tasks: []service.StatusTask{{TaskID: "task_done", State: "completed", Turn: "reported; the turn is ending"}, {TaskID: "task_signed", State: "completed", Accepted: true}}}}}}}}}
	tasks := Shape(plugins, s).Status.Repositories[0].Workspaces[0].Agents[0].Tasks
	if tasks[0].State != "delivered · reported; the turn is ending" || tasks[1].State != "signed" {
		t.Fatalf("%+v", tasks)
	}
}
