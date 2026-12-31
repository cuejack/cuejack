package menubar

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A task's page draws its own detail: a report's card, never one at work over
// it, and what the task still waits for beside it.
func TestTaskPageCard(t *testing.T) {
	report := func(verdict string) *service.Report {
		return &service.Report{Typed: outputs.Typed{Verdict: verdict}}
	}
	for _, c := range []struct {
		name          string
		state, reason string
		report        *service.Report
		wait          service.TaskWait
		phase         string
		face, need    string
	}{
		{"works", task.Working, "", nil, service.TaskWait{}, "", ownerview.FaceWorking, ""},
		{"starts", task.Working, "", nil, service.TaskWait{}, task.PhasePending, ownerview.FaceResting, ""},
		{"waits for the owner", task.InputRequired, task.ReasonApproval, nil, service.TaskWait{For: service.WaitOwner, Reason: task.ReasonApproval}, "", ownerview.FaceApproval, "needs your approval"},
		{"waits for its caller", task.InputRequired, task.ReasonQuestion, nil, service.TaskWait{For: service.WaitCaller, Reason: task.ReasonQuestion}, "", ownerview.FaceQuery, "asks a question, its caller decides"},
		{"waits for nobody known", task.InputRequired, task.ReasonApproval, nil, service.TaskWait{For: service.WaitUnknown, Reason: task.ReasonApproval}, "", ownerview.FaceResting, "needs an approval"},
		{"NOGO", task.Completed, "", report("NOGO"), service.TaskWait{}, "", ownerview.FaceNogo, ""},
		{"failed", task.Failed, "", nil, service.TaskWait{}, "", ownerview.FaceFail, ""},
		{"canceled", task.Canceled, "", nil, service.TaskWait{}, "", ownerview.FaceCanceled, ""},
		{"a report on a task that still works", task.Working, "", report(""), service.TaskWait{}, "", ownerview.FaceOK, ""},
		{"a report and an owner need", task.Completed, "", report("GO"), service.TaskWait{For: service.WaitOwner, Reason: task.ReasonQuestion}, "", ownerview.FaceGo, "asks you a question"},
		{"a report and a request of nobody known", task.Completed, "", report("GO"), service.TaskWait{For: service.WaitUnknown, Reason: task.ReasonApproval}, "", ownerview.FaceGo, "needs an approval"},
	} {
		d := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: "t", AttemptID: "a", Reason: c.reason, Provider: "codex", Report: c.report}, Attempts: []service.Attempt{{ID: "a", Phase: c.phase}},
			Page: &service.PageFacts{Waits: map[string]service.TaskWait{"t": c.wait}}}, RawState: c.state}
		d.decide(plugins)
		if d.Card.Face != c.face || d.Card.Harness != "codex" || d.Card.Silent != nil || d.Swarm != nil {
			t.Errorf("%s: %+v", c.name, d.Card)
		}
		if need := d.Need; (need != nil) != (c.need != "") || need != nil && !strings.HasSuffix(need.Card.Label, "task, "+c.need) {
			t.Errorf("%s: need %+v", c.name, need)
		}
		if (d.Link.State == ownerview.CardLive) != (d.Card.State == ownerview.CardLive) || c.report != nil && d.Link.Face != c.face {
			t.Errorf("%s: link %+v", c.name, d.Link)
		}
	}
	// The phone's page has the same card, from the same read.
	if c := ownerview.PageOf(plugins, service.TaskDetail{Task: service.Task{ID: "t", State: task.Completed, Report: report("NOGO")}}).Card; c.Face != ownerview.FaceNogo || c.Result != ownerview.VerdictNogo {
		t.Errorf("the phone's page: %+v", c)
	}
	// A brief without a title gives the page the title that the list shows.
	untitled := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: "p", Brief: "Build level 1\nWith care."}, Page: &service.PageFacts{Swarm: &service.SwarmRoster{}}}, RawState: task.Working}
	if untitled.decide(plugins); untitled.Swarm.Title != "Build level 1" || untitled.Title != "Build level 1" {
		t.Errorf("the title of an untitled swarm: %q, %q", untitled.Swarm.Title, untitled.Title)
	}
	// The silent deadline is the detail's typed last activity, whatever its
	// Now lines say.
	d := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: "t"}, Page: &service.PageFacts{ActivityAt: map[string]string{"t": "2026-11-03T10:05:00Z"}}}, RawState: task.Working,
		Now: []service.StatusLine{{At: "2026-11-03T10:00:00Z", Text: "An older message"}}}
	d.decide(plugins)
	if d.Card.Silent == nil || d.Card.Silent.At != "2026-11-03T10:15:00Z" {
		t.Errorf("the page's silent deadline: %+v", d.Card.Silent)
	}
}

// A page keeps its last read when a later one fails, also when its task has
// left the list and the chain, and says so until a read succeeds.
func TestPageKeepsItsLastReadWhenOneFails(t *testing.T) {
	var step atomic.Int64
	now := time.Now()
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		n := step.Load()
		switch r.URL.Path {
		case "/v1/status":
			s := ownerviewtest.Home(now)
			ws := &s.Repositories[0].Workspaces[0]
			if n == 1 {
				ws.Agents[0].Tasks[0].State, ws.Agents[0].Tasks[0].Verdict = task.Failed, "NOGO"
			}
			if n >= 2 {
				ws.Agents[0].Tasks, ws.Chain, ws.ChainMore = nil, nil, 24
			}
			json.NewEncoder(w).Encode(s)
		case "/v1/tasks/t5/now":
			json.NewEncoder(w).Encode([]service.StatusLine{})
		case "/v1/tasks/t5":
			if n == 1 || n == 2 {
				w.WriteHeader(http.StatusInternalServerError)
				return true
			}
			d := service.TaskDetail{Task: service.Task{ID: "t5", State: task.Working}}
			if n == 3 {
				d.State, d.Report = task.Failed, &service.Report{Typed: outputs.Typed{Verdict: "NOGO"}}
			}
			json.NewEncoder(w).Encode(d)
		case "/v1/questions/q_1": // homeStatus's question: its card's own read
			json.NewEncoder(w).Encode(service.Question{ID: "q_1", State: "pending", Mode: "form"})
		default:
			return false
		}
		return true
	})
	if err := c.Handle(context.Background(), []byte(`{"action":"task","id":"t5"}`), &fakeUI{}); err != nil {
		t.Fatal(err)
	}
	read := c.Model.Detail.(TaskPage).ReadAt
	for n, want := range []struct {
		face, state string
		unread      bool
	}{{ownerview.FaceWorking, "working", false}, {ownerview.FaceWorking, "working", true}, {ownerview.FaceWorking, "working", true}, {ownerview.FaceNogo, "failed", false}} {
		step.Store(int64(n))
		m, _ := c.Poll(context.Background(), true)
		d := m.Detail.(TaskPage)
		if d.Card.Face != want.face || d.Link.Face != want.face || d.State != want.state || d.Unread != want.unread || d.ReadAt < read {
			t.Fatalf("read %d: %+v, %q, unread %t of %s", n, d.Card, d.State, d.Unread, d.ReadAt)
		}
	}
	// A read that a waiting click skips has not failed.
	if m, _ := c.pollVisible(context.Background(), func() bool { return true }, skipAfterStatus()); m.Detail.(TaskPage).Unread {
		t.Fatal("a skipped read marks the page")
	}
}

// skipAfterStatus lets a poll start its status read, then says a click waits.
func skipAfterStatus() func() bool {
	calls := 0
	return func() bool { calls++; return calls > 1 }
}

// A published swarm's verdict is its finalizer's in every place, also when
// the finalizer's own task has no row any more, and on the parent's page; a
// need the finalizer still has stands in its card there, not in the page's.
func TestPublishedSwarmCards(t *testing.T) {
	now := time.Now()
	s := ownerviewtest.Swarms(now)
	w := &s.Repositories[0].Workspaces[4]
	w.Swarms[0].Verdict = "NOGO"
	w.Agents = nil
	list := shapeAt(plugins, s, now).Presentation
	swarm := list.Repositories[0].Workspaces[4].Swarms[0]
	if c := swarm.Members[0].Card; c.Face != ownerview.FaceNogo || !c.Finalizer || !strings.HasSuffix(c.Label, "verdict NOGO") || swarm.Members[1].Card.Face != ownerview.FaceCanceled {
		t.Fatalf("the finalizer's card %+v, another's %+v", c, swarm.Members[1].Card)
	}
	raw, err := json.Marshal(swarm)
	if err != nil || strings.Count(string(raw), `"members"`) != 1 || !strings.Contains(string(raw), `"card":{"face":"nogo"`) {
		t.Fatalf("on the wire: %s %v", raw, err)
	}
	own := *w
	own.Swarms[0].Members[0].Wait = service.WaitOwner
	page := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: "p", Report: &service.Report{Typed: outputs.Typed{Verdict: "NOGO"}}}, Page: swarmFacts(s, own.Swarms[0])}, RawState: task.Completed}
	page.decide(plugins)
	if page.Card.Face != ownerview.FaceNogo || !page.Card.Finalizer || !page.Swarm.Report || page.Swarm.Members[0].Card.State != ownerview.CardNeeds || page.Swarm.Members[0].Card.Result != "NOGO" || page.Link.Face != ownerview.FaceNogo {
		t.Fatalf("the parent's page: %+v, %+v", page.Card, page.Swarm)
	}
}
