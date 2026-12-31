package menubar

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// A paired Mac's view carries its done count.
func TestMachineDoneToday(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	view := service.Status{DoneToday: 4}
	m := shapeAt(plugins, service.Status{Machines: []service.MachineView{{MachineID: "m_1", Name: "Laptop", Reachable: true, View: &view}}}, now)
	shapeMachines(plugins, &m, "", now)
	if len(m.Machines) != 1 || m.Machines[0].DoneToday != 4 {
		t.Fatalf("machines = %+v", m.Machines)
	}
}

// Stop on a swarm's parent asks to stop the whole swarm; Accept reads the
// parent again and accepts only its report, after the owner confirms.
func TestSwarmStopAndAccept(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var posts []string
	accepted := ""
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			posts = append(posts, r.URL.Path)
			json.NewEncoder(w).Encode(service.Task{})
			return
		}
		switch r.URL.Path {
		case "/v1/tasks/task_p":
			json.NewEncoder(w).Encode(service.TaskDetail{Task: service.Task{ID: "task_p", Title: "Checkout page", State: "completed", Generation: 3, AttemptID: "att_p",
				Report:  &service.Report{Summary: "Done", AcceptedAt: accepted},
				Members: []service.SwarmMember{{Name: "a"}, {Name: "b"}, {Name: "c"}}}})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	do := func(raw string) error { return c.Handle(context.Background(), []byte(raw), ui) }
	if err := do(`{"action":"task-stop","id":"task_p","generation":3}`); err == nil || !strings.Contains(err.Error(), "ended") {
		t.Fatal("a stop of an ended swarm", err)
	}
	if err := do(`{"action":"accept","id":"task_p","generation":2}`); err == nil || len(posts) != 0 {
		t.Fatal("a stale accept", err, posts)
	}
	if err := do(`{"action":"accept","id":"task_p","generation":3}`); err != nil || len(posts) != 0 || !strings.Contains(ui.body, "This closes its 3 member contexts.") {
		t.Fatal("an unconfirmed accept", err, posts, ui.body)
	}
	ui.confirmed = true
	if err := do(`{"action":"accept","id":"task_p","generation":3}`); err != nil || len(posts) != 1 || posts[0] != "/v1/tasks/task_p/accept" {
		t.Fatal("a confirmed accept", err, posts)
	}
	mu.Lock()
	accepted = "2026-12-16T10:00:00Z"
	mu.Unlock()
	if err := do(`{"action":"accept","id":"task_p","generation":3}`); err == nil || len(posts) != 1 {
		t.Fatal("an accepted report again", err, posts)
	}
}

// Stop on an open parent names the swarm and its members.
func TestSwarmStopWording(t *testing.T) {
	t.Parallel()
	var posts []string
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts = append(posts, r.URL.Path)
			json.NewEncoder(w).Encode(service.Task{})
			return
		}
		json.NewEncoder(w).Encode(service.TaskDetail{Task: service.Task{ID: "task_p", Title: "Checkout page", State: "working", Generation: 1, AttemptID: "att_p",
			Members: []service.SwarmMember{{Name: "a"}, {Name: "b"}}}})
	}), Plugins: plugins}

	ui := &fakeUI{confirmed: true}
	if err := c.Handle(context.Background(), []byte(`{"action":"task-stop","id":"task_p","generation":1}`), ui); err != nil || len(posts) != 1 || posts[0] != "/v1/tasks/task_p/cancel" {
		t.Fatal(err, posts)
	}
	if !strings.Contains(ui.body, `Stop all 2 members of “Checkout page”?`) {
		t.Fatal(ui.body)
	}
}
