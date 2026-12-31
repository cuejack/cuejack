package rc

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// motionViews is the file of the phone's views that the iOS app's motion
// tests read (BurnTests).
const motionViews = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/motion-views.json"

// motionStatus is a Mac's status: a session lead in the main checkout; a
// worktree whose chain has task_a and task_b, each with its executor; an
// older worktree with one executor and no task. Every executor is lead's.
// cancel cancels task_b: its executor is gone and its chain link says
// canceled.
func motionStatus(cancel bool) service.Status {
	at := "2026-12-16T12:00:00Z"
	exec := func(handle, id string) service.StatusAgent {
		a := service.StatusAgent{Handle: handle, Kind: "executor", Harness: "codex", Profile: "worker", Status: "working", Originator: "lead"}
		if id != "" {
			a.Tasks = []service.StatusTask{{TaskID: id, Title: "Work " + id, State: "working", CreatedAt: at, UpdatedAt: at}}
		}
		return a
	}
	b := service.StatusLink{TaskID: "task_b", Title: "Work task_b", Profile: "worker", State: "working", CreatedAt: at, UpdatedAt: at}
	agents := []service.StatusAgent{exec("exec-a", "task_a"), exec("exec-b", "task_b")}
	if cancel {
		b.State, agents = "canceled", agents[:1]
	}
	return service.Status{Complete: true, Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
		{Kind: service.WorkspaceLocal, Path: "/r", Branch: "main", InMain: ".", Agents: []service.StatusAgent{{Handle: "lead", Kind: "session", Harness: "claude", Status: "working"}}},
		{Kind: service.WorkspaceWorktree, ID: "wsp_w", Name: "w", Seq: 2, Path: "/w/w", Branch: "w",
			Chain:  []service.StatusLink{{TaskID: "task_a", Title: "Work task_a", Profile: "worker", State: "working", CreatedAt: at, UpdatedAt: at}, b},
			Agents: agents},
		{Kind: service.WorkspaceWorktree, ID: "wsp_old", Name: "old", Seq: 1, Path: "/w/old", Branch: "old", Agents: []service.StatusAgent{exec("exec-old", "")}},
	}}}}
}

// The phone's views of motionStatus through Server.view, the real path:
// before and canceled are whole (complete); canceled-tasks is canceled
// with a task the Mac left out (TasksLeftOut, so the service gives it no
// complete); canceled-fit is canceled fitted to its message less 100
// bytes, which keeps the canceled link and leaves exec-old out; omit-fit
// is before fitted the same way, a live executor left out with nothing
// changed; left is before without exec-old, whole. The committed file
// must be what the view gives now (CUEJACK_MOTION_VIEWS=write writes it);
// the Swift tests read it.
func TestPhoneMotionViews(t *testing.T) {
	t.Parallel()
	s := viewServer()
	d := service.Device{Name: "phone", ID: "dev_phone"}
	view := func(st service.Status, cut int) View {
		room := relay.MaxMessage - replyHeader
		if cut > 0 {
			room = len(encodeBody(s.view(d, st, nil, room))) - cut
		}
		v := s.view(d, st, nil, room)
		v.GeneratedAt = "2026-12-16T12:00:00Z"
		return v
	}
	tasks := motionStatus(true)
	tasks.TasksLeftOut, tasks.Complete = 1, false
	left := motionStatus(false)
	left.Repositories[0].Workspaces = left.Repositories[0].Workspaces[:2]
	views := map[string]View{
		"before":         view(motionStatus(false), 0),
		"canceled":       view(motionStatus(true), 0),
		"canceled-tasks": view(tasks, 0),
		"canceled-fit":   view(motionStatus(true), 100),
		"omit-fit":       view(motionStatus(false), 100),
		"left":           view(left, 0),
	}
	canceledLink := func(v View) bool {
		for _, r := range v.Repos {
			for _, w := range r.Workspaces {
				if w.Card == nil {
					continue
				}
				for _, l := range w.Card.Chain {
					if l.TaskID == "task_b" && l.Canceled {
						return true
					}
				}
			}
		}
		return false
	}
	for name, want := range map[string]bool{"before": true, "canceled": true, "canceled-tasks": false, "canceled-fit": false, "omit-fit": false, "left": true} {
		if views[name].Complete != want {
			t.Fatalf("%s: complete %v, want %v", name, views[name].Complete, want)
		}
	}
	for _, name := range []string{"canceled-fit", "omit-fit"} {
		if views[name].NotShown == nil || views[name].NotShown.Agents == 0 {
			t.Fatalf("%s: the fit left no agent out: %+v", name, views[name].NotShown)
		}
	}
	if !canceledLink(views["canceled-fit"]) || !canceledLink(views["canceled-tasks"]) {
		t.Fatal("a cut view lost the canceled link")
	}
	got, err := json.MarshalIndent(views, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	testenv.PhoneApp(t, motionViews)
	if testenv.FixtureOption(t, "CUEJACK_MOTION_VIEWS") == "write" {
		if err := os.WriteFile(motionViews, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(motionViews)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not the views of motionStatus: write it again with CUEJACK_MOTION_VIEWS=write", motionViews)
	}
}
