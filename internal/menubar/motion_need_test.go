package menubar

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// needRead is a read of tasks a, b and c with the needs of spec: "q1:a" a
// question of task a that the owner answers, "q1:a:caller" one that its caller
// does, "end:a" an unknown end, "end:a:reported" one after the report.
func needRead(complete bool, spec ...string) Model {
	ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "ws", Name: "w", Path: "/r/w"}
	s := service.Status{Complete: complete}
	tasks := map[string]*service.StatusTask{}
	for _, id := range []string{"a", "b", "c"} {
		ws.Agents = append(ws.Agents, service.StatusAgent{Handle: "x" + id, RecordedName: task.RecordedName{Name: "Exec " + id}, Harness: "codex", Kind: "executor", Status: "working",
			Tasks: []service.StatusTask{{TaskID: id, Title: "Title " + id, State: "working"}}})
	}
	for i := range ws.Agents {
		tasks[ws.Agents[i].Tasks[0].TaskID] = &ws.Agents[i].Tasks[0]
	}
	for _, n := range spec {
		f := append(strings.Split(n, ":"), "")
		if f[0] == "end" {
			t := tasks[f[1]]
			t.State, t.Reason, t.Unresolved = task.InputRequired, task.ReasonOwnerResolution, true
			if f[2] == "reported" {
				t.State, t.Reason = task.Completed, ""
			}
			continue
		}
		s.Questions = append(s.Questions, service.StatusQuestion{ID: f[0], TaskID: f[1], Agent: "x" + f[1], Mode: "form", Summary: "SECRET?", Escalated: f[2] == ""})
	}
	s.Repositories = []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{ws}}}
	return Shape(plugins, s)
}

// needs are the facts of w's next read: "+id" one that waits, "id" one that
// does not, "?" after one that is no news.
func (w *MotionWatch) needs(m Model) string {
	w.Next(m)
	var out []string
	for _, f := range w.Needs {
		s := strings.TrimPrefix(f.ID, "/")
		if f.Waits {
			s = "+" + s
		}
		if f.Quiet {
			s += "?"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// The facts of the needs: a source's first read, and the first after a cut or
// a gap, is no news; a cut or a failed read has no need that waits, but forgets
// none; a question of the caller's is known; an unknown end after the report
// does not alert.
func TestNeedFacts(t *testing.T) {
	var w MotionWatch
	for i, step := range []struct {
		how, read, want string
	}{
		{"whole", "q0:a", "+question/q0?"},
		{"whole", "q0:a q1:b", "+question/q0 +question/q1"},
		{"whole", "q0:a q1:b:caller", "+question/q0 question/q1"},
		{"failed", "q0:a", "question/q0 question/q1"},
		{"whole", "end:a", "+resolve/a"},
		{"whole", "end:a:reported", "resolve/a"},
		{"cut", "q5:c", "resolve/a"},
		{"whole", "q5:c", "+question/q5?"},
		{"whole", "", ""},
	} {
		m := needRead(step.how != "cut", strings.Fields(step.read)...)
		m.Stale = step.how == "failed"
		if got := w.needs(m); got != step.want {
			t.Errorf("read %d (%s %s): %q, want %q", i, step.how, step.read, got, step.want)
		}
	}
	// A paired Mac's, while it answers and while it is away.
	asks := func(gap time.Duration) Model {
		v := peer("mini", gap, true, "a")
		v.View.Questions = []service.StatusQuestion{{ID: "q", TaskID: "a", Agent: "xa", Escalated: true, Mode: "form"}}
		return shaped(nil, v)
	}
	w = MotionWatch{}
	for i, step := range []struct {
		m    Model
		want string
	}{{asks(0), "+mini/question/q?"}, {asks(0), "+mini/question/q"}, {asks(time.Second), "mini/question/q"}, {asks(0), "+mini/question/q?"}, {shaped(nil), ""}} {
		if got := w.needs(step.m); got != step.want {
			t.Errorf("the paired Mac's read %d: %q, want %q", i, got, step.want)
		}
	}
}

// The row of needs is built from facts: the named ones that still wait, one card
// a task, at most six, all counted, and nothing of what is asked.
func TestNeedRow(t *testing.T) {
	var w MotionWatch
	w.Next(needRead(true, "q1:a", "q2:a", "end:b", "q3:c", "q4:c:caller"))
	e := NeedRow(w.Needs, []string{"/question/q2", "/question/q1", "/resolve/b", "/question/q4", "/question/gone"})
	if !slices.Equal(e.Tasks, []string{"/a", "/b"}) || e.Count != 2 || !e.Local || e.Peer ||
		e.Cards[0].Need != attention.FaceQuestion || e.Cards[1].Need != attention.FaceUncertain || e.Cards[1].Name != "Exec b" || e.Cards[1].Title != "Title b" {
		t.Errorf("%+v", e)
	}
	if strings.Contains(fmt.Sprintf("%+v", e), "SECRET") {
		t.Error("the row says what is asked")
	}
	var facts []NeedFact
	var ids []string
	for i := range 8 {
		ids = append(ids, fmt.Sprint(i))
		facts = append(facts, NeedFact{ID: ids[i], Card: MotionCard{Task: "mini/" + ids[i]}, Waits: i != 0})
	}
	if e := NeedRow(facts, ids); e.Count != 7 || len(e.Cards) != MotionCards || e.Cards[0].Task != "mini/1" || e.Local || !e.Peer {
		t.Errorf("many: %+v", e)
	}
}

// The ear has the icon's number and the evidence behind it: a failed read and
// a paired Mac that is away keep their needs without calling them fresh; one that
// has not answered since the daemon started has none, as on the badge.
func TestEarCountsTheIconsNeeds(t *testing.T) {
	asks := func(v service.MachineView) service.MachineView {
		if v.View != nil {
			v.View.Approvals = []service.StatusApproval{{ID: "apr", TaskID: "x", Summary: "Run make", OwnerOnly: true}}
		}
		return v
	}
	read := func(own int, peers ...service.MachineView) Model {
		s := service.Status{Complete: true, Machines: peers}
		for range own {
			s.Connections = append(s.Connections, service.Connection{Code: "C", State: service.ConnectionWaiting})
		}
		m := shapeAt(plugins, s, peerNow)
		shapeMachines(plugins, &m, "", peerNow)
		return m
	}
	check := func(what string, m Model, needs int, fresh bool) {
		t.Helper()
		if n, f := m.Ear(); n != needs || f != fresh || (m.Icon == "needs-you") != (needs > 0) {
			t.Errorf("%s: ear %d %v, icon %s, want %d %v", what, n, f, m.Icon, needs, fresh)
		}
	}
	silent := asks(freshPeer("mini", "x"))
	silent.Reachable, silent.Reconnecting, silent.View, silent.ObservedAt = false, true, nil, ""
	check("nothing read", Model{}, 0, false)
	both := read(1, asks(freshPeer("mini", "x")))
	check("both", both, 2, true)
	old := both
	old.StatusRead, old.Stale = false, true
	check("a failed read", old, 2, false)
	check("own need, the other away", read(1, asks(peer("mini", time.Hour, true, "x"))), 2, true)
	check("the other away", read(0, asks(peer("mini", time.Hour, true, "x"))), 1, false)
	check("the daemon started again", read(0, silent), 0, false)
}
