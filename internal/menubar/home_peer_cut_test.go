package menubar

import (
	"bytes"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// peerCutScenes are this Mac's Home canvas with a paired Mac whose view is
// built from the canvas's first three workspaces, their executors
// delegated by its session, through the real paths: service.FitStatus at
// 100 bytes under the view's encoded size (as the view route fits it),
// then shapeAt and shapeMachines. before: the whole view; canceled: task_m6
// canceled (its row gone, its chain link canceled); canceled-fit: that view
// fitted, which keeps the link and leaves an unrelated executor out;
// omit-fit: before fitted, which leaves a live executor out with nothing
// changed.
func peerCutScenes(t *testing.T, now time.Time) map[string]Model {
	t.Helper()
	base := homeCanvas(now)
	peer := func(cancel bool) service.Status {
		src := homeCanvas(now)
		r := src.Repositories[0]
		ws := append([]service.StatusWorkspace(nil), r.Workspaces[:3]...)
		lead := ws[0].Agents[0].Handle
		for i := range ws {
			ws[i].Agents = append([]service.StatusAgent(nil), ws[i].Agents...)
			ws[i].Chain = append([]service.StatusLink(nil), ws[i].Chain...)
			var kept []service.StatusAgent
			for _, a := range ws[i].Agents {
				if a.Kind == "executor" {
					a.Originator = lead
				}
				if cancel && a.Handle == "codex-review-000087" {
					continue
				}
				kept = append(kept, a)
			}
			ws[i].Agents = kept
			for j := range ws[i].Chain {
				if cancel && ws[i].Chain[j].TaskID == "task_m6" {
					ws[i].Chain[j].State = "canceled"
				}
			}
		}
		r.Workspaces = ws
		return service.Status{Complete: true, Repositories: []service.StatusRepository{r}}
	}
	fit := func(st service.Status) service.Status {
		size := func(x service.Status) int {
			var b bytes.Buffer
			if err := service.EncodeJSON(&b, x); err != nil {
				t.Fatal(err)
			}
			return b.Len()
		}
		if !service.FitStatus(&st, size, size(st)-100) || st.NotShown == nil {
			t.Fatalf("the fit left nothing out: %+v", st.NotShown)
		}
		return st
	}
	scene := func(view service.Status) Model {
		st := base
		st.Machines = []service.MachineView{{Name: "mbp", MachineID: "m_mbp", Reachable: true, View: &view}}
		m := shapeAt(plugins, st, now)
		m.Settings.MachineNames = map[string]string{"mch_self": "Mac mini", "m_mbp": "MacBook Pro"}
		shapeMachines(plugins, &m, "mch_self", now)
		return m
	}
	return map[string]Model{
		"before":       scene(peer(false)),
		"canceled":     scene(peer(true)),
		"canceled-fit": scene(fit(peer(true))),
		"omit-fit":     scene(fit(peer(false))),
	}
}

// A paired Mac's completeness reaches the menu bar's model unchanged: a
// view that the fit cut is not complete, also when it keeps a canceled
// link, and a whole view is.
func TestHomePeerCutIsNotComplete(t *testing.T) {
	t.Parallel()
	scenes := peerCutScenes(t, time.Now())
	link := func(m Model) bool {
		for _, r := range m.Machines[0].Tree.Repositories {
			for _, w := range r.Workspaces {
				if w.Card == nil {
					continue
				}
				for _, l := range w.Card.Chain {
					if l.TaskID == "task_m6" && l.Canceled {
						return true
					}
				}
			}
		}
		return false
	}
	for name, want := range map[string]bool{"before": true, "canceled": true, "canceled-fit": false, "omit-fit": false} {
		m := scenes[name]
		if len(m.Machines) != 1 || m.Machines[0].Tree == nil || m.Machines[0].Complete != want {
			t.Fatalf("%s: complete %v, want %v", name, m.Machines[0].Complete, want)
		}
	}
	if !link(scenes["canceled"]) || !link(scenes["canceled-fit"]) {
		t.Fatal("the canceled link is not in the shaped trees")
	}
	if !scenes["before"].Status.Complete {
		t.Fatal("this Mac's complete status is not complete in the model")
	}
}
