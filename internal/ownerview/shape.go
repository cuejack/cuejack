// Package ownerview shapes a status for the owner's screens: the values that
// the popover, the island and the phone draw. It owns no ledger or
// configuration and knows no screen.
package ownerview

import (
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/display"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

type Need struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	TaskID  string `json:"taskId"`
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
	// Mode is a question's: form (the popover's card is in its Model.Questions) or url.
	Mode    string                 `json:"mode,omitempty"`
	URL     string                 `json:"url,omitempty"`
	Options []service.StatusOption `json:"options,omitempty"`
}

// View is a status as the owner's screens show it.
type View struct {
	// Status is the status with its task states as display words.
	Status service.Status
	Needs  []Need
	// Selected is the selection itself (attention.Needs), with its records.
	Selected []attention.Need
	// NeedCount counts the Needs and the waiting connections.
	NeedCount int
	// Agents counts the live agents, ExecutorsWorking the working executors;
	// Working: an agent works.
	Agents           int
	ExecutorsWorking int
	Working          bool
	Presentation     Presentation
}

// Shape shapes the status s for the owner's screens; the harnesses are named
// by plugins.
func Shape(plugins *harness.Registry, s service.Status) View {
	return ShapeAt(plugins, s, true, time.Now())
}

// ShapeAt is Shape at now. live is false for the last answer of a paired
// machine that cannot be reached: what it saw then is not seen now.
func ShapeAt(plugins *harness.Registry, s service.Status, live bool, now time.Time) View {
	v := View{Status: s, Needs: []Need{}, Selected: attention.Needs(s)}
	// The needs are the shared selection (attention.Needs); each has a card
	// here but a session's prompt, which its own terminal shows, and all with
	// a card or a connection set the icon. The controller adds the
	// form questions' cards (readQuestions).
	connections := 0
	for _, n := range v.Selected {
		switch n.Kind {
		case attention.Approval:
			a := n.Approval
			v.Needs = append(v.Needs, Need{Kind: "approval", ID: a.ID, TaskID: a.TaskID, Summary: a.Summary, Detail: a.Detail, Options: a.Options})
		case attention.Question:
			q := n.Question
			need := Need{Kind: "question", ID: q.ID, TaskID: q.TaskID, Summary: q.Summary, Mode: q.Mode}
			if q.Mode == "url" {
				need.URL = q.URL
			}
			v.Needs = append(v.Needs, need)
		case attention.Resolve:
			v.Needs = append(v.Needs, Need{Kind: "resolve", ID: n.ID, TaskID: n.TaskID, Summary: n.Task.Title})
		case attention.Connection:
			connections++
		}
	}
	// Copy slices before applying display words: the wire snapshot is still A2A.
	// What the plays need of the states is read first (taskFactsOf).
	v.Status.Repositories = append([]service.StatusRepository(nil), s.Repositories...)
	for ri, r := range s.Repositories {
		v.Status.Repositories[ri].Workspaces = append([]service.StatusWorkspace(nil), r.Workspaces...)
		for wi, w := range r.Workspaces {
			v.Status.Repositories[ri].Workspaces[wi].Agents = append([]service.StatusAgent(nil), w.Agents...)
			for ai, a := range w.Agents {
				if a.Status == "working" || a.Status == "idle" || a.Status == "waiting-on-user" {
					v.Agents++
				}
				if a.Status == "working" {
					v.Working = true
					if a.Kind == task.KindExecutor {
						v.ExecutorsWorking++
					}
				}
				tasks := append([]service.StatusTask(nil), a.Tasks...)
				for ti, t := range a.Tasks {
					tasks[ti].State = display.WithTurn(display.TaskState(t.State, t.Reason, t.Accepted), t.Turn)
				}
				v.Status.Repositories[ri].Workspaces[wi].Agents[ai].Tasks = tasks
			}
		}
	}
	v.NeedCount = len(v.Needs) + connections
	v.Presentation = present(plugins, v.Status, taskFactsOf(s), v.Needs, v.Agents, live, now)
	v.Presentation.Tables = presentTables(s.Tables, v.Presentation.Repositories, now)
	return v
}
