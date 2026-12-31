package menubar

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The counted needs are named in Home's order: this Mac's needs, its
// connections, then each paired Mac's. The first is where the ear opens Home.
func TestCountedNeedsInHomesOrder(t *testing.T) {
	far := freshPeer("mini", "x")
	far.View.Approvals = []service.StatusApproval{{ID: "far", TaskID: "x", Summary: "Run make", OwnerOnly: true}}
	far.View.Connections = []service.Connection{{Code: "THERE"}} // that Mac's own popover has it
	s := service.Status{Complete: true, Machines: []service.MachineView{far},
		Approvals:   []service.StatusApproval{{ID: "near", TaskID: "y", Summary: "Run make", OwnerOnly: true}, {ID: "agent", TaskID: "y", Summary: "Run make", AgentAnswers: true}},
		Connections: []service.Connection{{Code: "K7"}},
		RelayKeys:   []service.RelayKeyRequest{{ID: "req_1"}}}
	m := shapeAt(plugins, s, peerNow)
	shapeMachines(plugins, &m, "", peerNow)
	want := []NeedRef{{Kind: "approval", ID: "near"}, {Kind: "connection", ID: "K7"}, {Source: far.MachineID, Kind: "approval", ID: "far"}}
	if !slices.Equal(m.Counted, want) || m.NeedCount != 2 {
		t.Errorf("%+v, here %d", m.Counted, m.NeedCount)
	}
}

// A form that left the list and keeps its card, and a relay key, are not
// counted.
func TestKeptCardsAreNotCounted(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	check := func(what string, want ...NeedRef) Model {
		t.Helper()
		m, _ := c.pollVisible(t.Context(), open, closed)
		if !slices.Equal(m.Counted, want) {
			t.Errorf("%s: %+v", what, m.Counted)
		}
		return m
	}
	d.wait("a")
	check("a form", NeedRef{Kind: "question", ID: "a"})
	d.wait()
	d.status.Connections = []service.Connection{{Code: "K7", Client: "ChatGPT"}}
	d.fails = true
	if m := check("its last read failed", NeedRef{Kind: "connection", ID: "K7"}); questionOf(m, "a").State != QuestionUnread {
		t.Error("the form has no card")
	}
	d.status.Connections = nil
	d.status.RelayKeys = []service.RelayKeyRequest{{ID: "req_1"}}
	check("a relay key alone")
}

// A task page that is read as the popover closes and opens again still comes,
// and a dismissal is refused until the poll after it is out: the page has to
// wait with it (questions-render.cjs has the page's side).
func TestDismissalWaitsForALatePage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var visible atomic.Bool
	visible.Store(true)
	held, release := make(chan struct{}, 3), make(chan struct{}, 3)
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v1/tasks/task_x":
			held <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return true
			}
			json.NewEncoder(w).Encode(service.TaskDetail{Task: service.Task{ID: "task_x", State: "working"}})
			return true
		case "/v1/tasks/task_x/now":
			json.NewEncoder(w).Encode([]service.StatusLine{})
			return true
		}
		return false
	})
	w := StartWorker(ctx, c, NewUIQueue(ctx, visible.Load))
	next := func() Update { return <-w.Updates }
	for next().Model.Reading {
	}
	if err := w.Submit([]byte(`{"action":"task","id":"task_x"}`)); err != nil {
		t.Fatal(err)
	}
	<-held
	visible.Store(false)
	visible.Store(true)
	release <- struct{}{}
	if u := next(); !u.Busy || u.Model.Detail == nil {
		t.Fatalf("the late page: busy %v, %v", u.Busy, u.Model.Detail)
	}
	<-held
	dismiss := []byte(`{"action":"dismiss"}`)
	if w.Submit(dismiss) == nil {
		t.Fatal("a second action was taken")
	}
	release <- struct{}{}
	if u := next(); u.Busy || u.Model.Detail == nil {
		t.Fatalf("the poll after it: busy %v, %v", u.Busy, u.Model.Detail)
	}
	for w.Submit(dismiss) != nil {
		time.Sleep(time.Millisecond)
	}
	for next().Model.Detail != nil {
	}
}

// answered is what the menu bar shows of the needs, for one that ended here.
type answered struct {
	counted []NeedRef
	here    int
	icon    string
}

func answeredOf(m Model) answered { return answered{m.Counted, m.NeedCount, m.Icon} }

// An answer that is recorded ends its need at once, in the result of the action
// and through status reads that fail, as a good one then says. The form's
// receipt stays, until the good one. One that is not confirmed still waits.
func TestRecordedAnswerEndsTheNeed(t *testing.T) {
	k7 := []service.Connection{{Code: "K7", Client: "ChatGPT"}}
	form, connection := NeedRef{Kind: "question", ID: "a"}, NeedRef{Kind: "connection", ID: "K7"}
	recorded := func(w http.ResponseWriter, in service.AnswerRequest) {
		json.NewEncoder(w).Encode(service.Question{Action: "decline", AnsweredBy: "owner", Reason: in.Reason})
	}
	elsewhere := func(w http.ResponseWriter, in service.AnswerRequest) {
		json.NewEncoder(w).Encode(service.Question{Action: "accept", AnsweredBy: "owner", Reason: in.Reason, DeviceID: "dev_1"})
	}
	for name, c := range map[string]struct {
		others []service.Connection
		answer func(http.ResponseWriter, service.AnswerRequest)
		state  string
		want   answered
	}{
		"a connection waits":  {k7, recorded, QuestionSent, answered{[]NeedRef{connection}, 1, "needs-you"}},
		"the last need":       {nil, recorded, QuestionSent, answered{nil, 0, "idle"}},
		"answered on a phone": {k7, elsewhere, QuestionEnded, answered{[]NeedRef{connection}, 1, "needs-you"}},
		"not confirmed":       {k7, drop, QuestionUnconfirmed, answered{[]NeedRef{form, connection}, 2, "needs-you"}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := newQuestionDaemon()
			d.wait("a")
			d.status.Connections, d.answer = c.others, c.answer
			var fails atomic.Bool
			w := StartWorker(ctx, pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
				if fails.Load() && r.URL.Path == "/v1/status" {
					w.WriteHeader(http.StatusInternalServerError)
					return true
				}
				if r.URL.Path == "/v1/health" {
					w.Write([]byte("{}"))
					return true
				}
				return d.serve(w, r)
			}), NewUIQueue(ctx, open))
			// until reads updates to the end of a poll; result is the first one
			// with the form's outcome.
			until := func() (result, last Model) {
				t.Helper()
				for {
					u := <-w.Updates
					if u.Error != nil {
						t.Fatal(u.Error)
					}
					if result.Icon == "" && questionOf(u.Model, "a").State == c.state {
						result = u.Model
					}
					if !u.Busy && !u.Model.Reading {
						return result, u.Model
					}
				}
			}
			act := func(raw string) (result, last Model) {
				t.Helper()
				for w.Submit([]byte(raw)) != nil {
					time.Sleep(time.Millisecond)
				}
				return until()
			}
			if _, m := until(); m.Counted[0] != form || len(m.Counted) != 1+len(c.others) {
				t.Fatalf("at first: %+v", m.Counted)
			}
			fails.Store(true)
			result, failed := act(`{"action":"question-decline","id":"a"}`)
			_, again := act(`{"action":"refresh"}`)
			for what, m := range map[string]Model{"the result": result, "a failed read": failed, "the next one": again} {
				if got := answeredOf(m); !reflect.DeepEqual(got, c.want) || questionOf(m, "a").State != c.state {
					t.Errorf("%s: %+v, the form is %q; want %+v", what, got, questionOf(m, "a").State, c.want)
				}
			}
			if !again.Stale {
				t.Error("the reads did not fail")
			}
			if c.state != QuestionUnconfirmed {
				d.wait()
			}
			fails.Store(false)
			if _, m := act(`{"action":"refresh"}`); !reflect.DeepEqual(answeredOf(m), c.want) || m.Stale {
				t.Errorf("a good read: %+v, want %+v", answeredOf(m), c.want)
			}
		})
	}
}

// So do a decided approval, a connection, a link question and a resolution; a
// refused or canceled one still waits. An agent at work then turns the icon.
func TestEveryRecordedDecisionEndsItsNeed(t *testing.T) {
	yes := `[{"optionId":"yes","kind":"allow_once"}]`
	generation := int64(1)
	status := service.Status{
		Approvals:   []service.StatusApproval{{ID: "apr_1", TaskID: "t1", OwnerOnly: true}},
		Questions:   []service.StatusQuestion{{ID: "q_1", TaskID: "t2", Mode: "url", URL: "https://example.com", Escalated: true}},
		Connections: []service.Connection{{Code: "K7", State: service.ConnectionWaiting}},
		Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{{Handle: "x", Kind: task.KindExecutor, Status: "working",
			Tasks: []service.StatusTask{{TaskID: "t3", State: "working", Reason: "uncertain", Unresolved: true}}}}}}}},
	}
	var fails, refuses atomic.Bool
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		var body any
		switch {
		case r.Method == "POST" && refuses.Load():
			w.WriteHeader(http.StatusConflict)
			body = service.Error{Code: service.Conflict, Message: "no"}
		case r.URL.Path == "/v1/status" && fails.Load():
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/v1/status":
			body = status
		case strings.HasPrefix(r.URL.Path, "/v1/approvals/"):
			body = service.Approval{ID: "apr_1", State: "pending", Options: json.RawMessage(yes)}
		case strings.HasPrefix(r.URL.Path, "/v1/questions/"):
			body = service.Question{ID: "q_1", State: "pending", Mode: "url", URL: "https://example.com"}
		case r.URL.Path == "/v1/connections":
			body = service.ConnectionList{Connections: status.Connections}
		case strings.HasPrefix(r.URL.Path, "/v1/tasks/"):
			body = service.TaskDetail{Task: service.Task{ID: "t3", Generation: generation, AttemptID: "att_1"}, Attempts: []service.Attempt{{ID: "att_1", Phase: task.PhaseUncertain}}}
		default:
			if r.Method != "POST" && r.URL.Path != "/v1/health" {
				return false
			}
		}
		json.NewEncoder(w).Encode(body)
		return true
	})
	m, _ := c.pollVisible(t.Context(), open, closed)
	want := []NeedRef{{Kind: "approval", ID: "apr_1"}, {Kind: "question", ID: "q_1"}, {Kind: "resolve", ID: "t3"}, {Kind: "connection", ID: "K7"}}
	if !slices.Equal(m.Counted, want) {
		t.Fatalf("at first %+v", m.Counted)
	}
	fails.Store(true)
	for _, raw := range []string{`{"action":"approve","id":"apr_1","option":"yes"}`, `{"action":"question-decline","id":"q_1"}`,
		`{"action":"resolve","id":"t3","generation":1,"reason":"it ended","confirmStopped":true}`, `{"action":"connection-decide","id":"K7","value":false}`} {
		refuses.Store(true)
		if err := c.Handle(t.Context(), []byte(raw), &fakeUI{confirmed: true}); err == nil || !slices.Equal(c.Model.Counted, want) {
			t.Errorf("%s, refused: %v, %+v", raw, err, c.Model.Counted)
		}
		refuses.Store(false)
		before := c.Model
		if err := c.Handle(t.Context(), []byte(raw), &fakeUI{confirmed: true}); err != nil {
			t.Fatal(raw, err)
		}
		if !slices.Equal(before.Counted, want) || len(before.Needs)+len(before.Status.Connections) != len(want) {
			t.Errorf("%s changed the model that was shown", raw)
		}
		want = want[1:]
		icon := "needs-you"
		if len(want) == 0 {
			icon = "working"
		}
		m, _ := c.pollVisible(t.Context(), open, closed)
		for what, m := range map[string]Model{"the result": c.Model, "a failed read": m} {
			if !slices.Equal(m.Counted, want) || m.NeedCount != len(want) || m.Icon != icon {
				t.Errorf("%s, %s: %+v, here %d, icon %s", raw, what, m.Counted, m.NeedCount, m.Icon)
			}
		}
	}
}
