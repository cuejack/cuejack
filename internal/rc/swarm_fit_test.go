package rc

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// keptNeeds fails unless the owner waits of the kept swarm rows are the
// view's needs.
func keptNeeds(t *testing.T, v View, room int) int {
	t.Helper()
	if n := len(encodeBody(v)); n > room {
		t.Fatalf("body %d over %d", n, room)
	}
	rows, needs := 0, 0
	for _, r := range v.Repos {
		for _, w := range r.Workspaces {
			for _, sw := range w.Swarms {
				rows++
				needs += sw.Needs
			}
		}
	}
	if needs != len(v.Needs) {
		t.Fatalf("rows %d: owner waits %d, view needs %d, not shown %+v", rows, needs, len(v.Needs), v.NotShown)
	}
	return rows
}

// The phone keeps with a swarm row the resolution tasks of the members it
// names as waiting for the owner, so the kept rosters and the needs agree
// .
func TestPhoneSwarmRowKeepsItsResolutions(t *testing.T) {
	t.Parallel()
	s := viewServer()
	var w service.StatusWorkspace
	w.Kind, w.ID, w.Path = service.WorkspaceWorktree, "wsp_x", "/r/w"
	sw := service.StatusSwarm{TaskID: "parent", Title: strings.Repeat("名字<&", 40), State: task.Working, SwarmRoster: service.SwarmRoster{Needs: 2, Ending: true}}
	for _, h := range []string{"a", "b"} {
		tk := service.StatusTask{TaskID: h, Swarm: "parent", Title: "task", State: task.InputRequired, Reason: task.ReasonOwnerResolution, Unresolved: true}
		w.Agents = append(w.Agents, service.StatusAgent{Handle: h, Kind: task.KindExecutor, Status: task.StatusUnverifiable, Tasks: []service.StatusTask{tk}})
		sw.Members = append(sw.Members, service.SwarmMember{Name: h, TaskID: h, Handle: h, Wait: service.WaitOwner, State: tk.State, Reason: tk.Reason})
	}
	w.Swarms = []service.StatusSwarm{sw}
	st := service.Status{Repositories: []service.StatusRepository{{Repository: "/r", Workspaces: []service.StatusWorkspace{w}}}}
	full := s.view(service.Device{}, st, nil, 1<<20)
	if len(full.Needs) != 2 {
		t.Fatal("full", full.Needs)
	}
	room := len(encodeBody(full)) - 1
	keptNeeds(t, s.view(service.Device{}, st, nil, room), room)
}

// At the phone's real bound, 15 swarms of 32 members that all wait for
// owner resolution: every kept row's owner waits are the view's needs, and
// the cut rows are counted.
func TestPhoneSwarmRowsAtTheMessageBound(t *testing.T) {
	t.Parallel()
	s := viewServer()
	repo := service.StatusRepository{Repository: "/repo/.git"}
	title := strings.Repeat("𝄞", 160)
	for i := range 15 {
		id := fmt.Sprintf("task_%032x", i+1)
		path := "/repo/" + strings.Repeat("w", 100) + fmt.Sprint(i)
		w := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: fmt.Sprintf("wsp_%032x", i+1), Path: path, Title: title}
		sw := service.StatusSwarm{TaskID: id, Title: title, State: task.Working, SwarmRoster: service.SwarmRoster{Needs: 32, Finalizer: "reviewer-1"}}
		for j := range 32 {
			n := 32*i + j + 100
			h := fmt.Sprintf("fake-impl-%06d", n)
			name := fmt.Sprintf("reviewer-%d", j+1)
			stamp := task.Stamp(time.Unix(1700000000+int64(n), 0))
			cid := fmt.Sprintf("ctx_%032x", n)
			tk := service.StatusTask{TaskID: fmt.Sprintf("task_%032x", n), Swarm: id, Member: name, SwarmTitle: title, Title: title, State: task.InputRequired, Reason: task.ReasonOwnerResolution, Unresolved: true, CreatedAt: stamp, UpdatedAt: stamp}
			w.Agents = append(w.Agents, service.StatusAgent{Handle: h, Cwd: path, ContextID: cid, Kind: task.KindExecutor, Harness: "fake", Profile: "fake-impl", Status: task.StatusUnverifiable, Tasks: []service.StatusTask{tk}})
			sw.Members = append(sw.Members, service.SwarmMember{Name: name, Role: strings.Repeat("长", 80), Finalizer: j == 0, UpdatedAt: stamp, Harness: "fake", Status: task.StatusUnverifiable, ContextID: cid, TaskID: tk.TaskID, Handle: h, Wait: service.WaitOwner, State: tk.State, Reason: tk.Reason})
		}
		w.Swarms = []service.StatusSwarm{sw}
		repo.Workspaces = append(repo.Workspaces, w)
	}
	room := relay.MaxMessage - replyHeader
	st := service.Status{Repositories: []service.StatusRepository{repo}}
	v := s.view(service.Device{}, st, nil, room)
	if v.NotShown == nil {
		t.Fatal("nothing cut")
	}
	rows := keptNeeds(t, v, room)
	if rows == 0 || rows+v.NotShown.Swarms != 15 {
		t.Fatalf("rows %d, not shown %+v", rows, v.NotShown)
	}
	t.Logf("kept %d of 15 rows in %d of %d bytes", rows, len(encodeBody(v)), room)
}

// The phone's view carries the snapshot's done today for the done
// pile, and leaves it out at 0.
func TestPhoneViewCarriesDoneToday(t *testing.T) {
	t.Parallel()
	s := viewServer()
	v := s.view(service.Device{}, service.Status{DoneToday: 3}, nil, 1<<20)
	if v.DoneToday != 3 || !strings.Contains(string(encodeBody(v)), `"doneToday":3`) {
		t.Fatalf("done today: %d", v.DoneToday)
	}
	if body := string(encodeBody(s.view(service.Device{}, service.Status{}, nil, 1<<20))); strings.Contains(body, "doneToday") {
		t.Fatal("done today at 0 is sent")
	}
}
