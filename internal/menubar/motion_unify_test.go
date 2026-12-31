package menubar

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// unifyModel is a complete, good read of this Mac. Each row is
// "id:kind[:flags]" with flags q (queued), s=PARENT (a swarm member),
// o=HANDLE (its executor's caller, default orch); canceled lists the
// read's canceled tasks.
func unifyModel(canceled []string, rows ...string) Model {
	m := Model{StatusRead: true, Online: true, Status: service.Status{Complete: true}}
	w := ownerview.WorkspacePresentation{Agents: []ownerview.AgentPresentation{
		{StatusAgent: service.StatusAgent{Handle: "orch", Harness: "claude"}},
		{StatusAgent: service.StatusAgent{Handle: "other", Harness: "gemini"}},
	}, Card: &ownerview.BranchCard{}}
	for _, r := range rows {
		f := strings.Split(r, ":")
		caller, exec := "orch", "x-"+f[0]
		row := ownerview.TaskRow{TaskID: f[0], Handle: exec, Harness: "codex", Kind: f[1]}
		for _, flag := range f[2:] {
			switch {
			case flag == "q":
				row.Queued = true
			case strings.HasPrefix(flag, "s="):
				row.Swarm = flag[2:]
			case flag == "fin":
				row.Finalizer = true
			case strings.HasPrefix(flag, "o="):
				caller = flag[2:]
			}
		}
		w.Agents = append(w.Agents, ownerview.AgentPresentation{StatusAgent: service.StatusAgent{Handle: exec, Harness: "codex", Originator: caller}, HarnessName: "Codex"})
		if row.Swarm != "" {
			w.SwarmRows = append(w.SwarmRows, row)
		} else {
			w.Card.Rows = append(w.Card.Rows, row)
		}
	}
	m.Presentation.Repositories = []ownerview.RepositoryPresentation{{Workspaces: []ownerview.WorkspacePresentation{w}}}
	m.Presentation.Canceled = canceled
	return m
}

func tasks(cs []MotionCard) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Task)
	}
	return out
}

func only(t *testing.T, name string, got []MotionEvent, kind string) MotionEvent {
	t.Helper()
	if len(got) != 1 || got[0].Kind != kind {
		t.Fatalf("%s: want one %s, got %+v", name, kind, got)
	}
	return got[0]
}

// A row that leaves burns only when its read lists the task as canceled
// (Presentation.Canceled, which only a complete read fills); a row that
// leaves otherwise, or a listed task that never had a row, plays nothing.
func TestMotionWatchCancelOnTheListedEvidence(t *testing.T) {
	var w MotionWatch
	w.Next(unifyModel(nil, "a:working", "b:working", "c:waits:q:s=sw"))
	e := only(t, "canceled", w.Next(unifyModel([]string{"a", "c", "z"})), MotionCancel)
	if !slices.Equal(tasks(e.Cards), []string{"/a", "/c"}) || e.Count != 2 || !e.Cards[1].Queued || e.Cards[1].Swarm != "/sw" || e.Caller != "claude" {
		t.Fatalf("cancel %+v", e)
	}
	w = MotionWatch{}
	w.Next(unifyModel(nil, "a:working"))
	if got := w.Next(unifyModel(nil)); got != nil {
		t.Fatalf("a row that left without the evidence: %+v", got)
	}
	w = MotionWatch{}
	w.Next(unifyModel(nil, "a:working"))
	cut := unifyModel([]string{"a"})
	cut.Status.Complete = false
	if got := w.Next(cut); got != nil {
		t.Fatalf("a cut read: %+v", got)
	}
}

// rawStatus is a complete or cut service status of this Mac: one
// executor of orch's with tasks "id=state", "id=state/reason" or
// "id=state@wait", raw service states, before the display words.
func rawStatus(complete bool, tasks ...string) service.Status {
	s := peerStatus(complete)
	exec := &s.Repositories[0].Workspaces[0].Agents[1]
	for _, spec := range tasks {
		id, state, _ := strings.Cut(spec, "=")
		state, wait, _ := strings.Cut(state, "@")
		state, reason, _ := strings.Cut(state, "/")
		exec.Tasks = append(exec.Tasks, service.StatusTask{TaskID: id, State: state, Reason: reason, Wait: wait})
	}
	return s
}

// A task whose service state was submitted (a workspace wait included)
// plays a start once when it leaves the queue and still lives: working, or
// waiting while its session starts. One that reports, stays submitted or
// turns unknown does not; the queued bit comes from the service state
// through shapeAt, never from the row's words.
func TestMotionWatchStartLeavesTheQueue(t *testing.T) {
	var w MotionWatch
	w.Next(shapeAt(plugins, rawStatus(true, "a=submitted", "b=submitted", "c=submitted", "d=submitted", "e=submitted@workspace", "u=submitted"), peerNow))
	got := w.Next(shapeAt(plugins, rawStatus(true, "a=working", "b=working@starting", "c=completed", "d=submitted", "e=working", "u=input-required/owner-resolution"), peerNow))
	eventsAre(t, "leaving the queue", got, "report1", "start3")
	if e := got[1]; !slices.Equal(tasks(e.Cards), []string{"/a", "/b", "/e"}) || !slices.Equal(tasks(e.Held), []string{"/d"}) || !e.Held[0].Queued {
		t.Fatalf("started %v, held %+v", tasks(e.Cards), e.Held)
	}
	got = w.Next(shapeAt(plugins, rawStatus(true, "a=working", "b=working", "c=completed", "d=submitted", "e=working", "u=input-required/owner-resolution"), peerNow))
	eventsAre(t, "a start once", got)
}

// The queued bit is the service's submitted state, read before the
// display words: a state that only reads like a queue word is not queued.
func TestMotionQueuedIsTheServiceState(t *testing.T) {
	for _, state := range []string{"submitted", "queued-bad", "queued", ""} {
		var w MotionWatch
		w.Next(shapeAt(plugins, rawStatus(true, "a="+state), peerNow))
		started := slices.ContainsFunc(w.Next(shapeAt(plugins, rawStatus(true, "a=working"), peerNow)), func(e MotionEvent) bool { return e.Kind == MotionStart })
		if started != (state == "submitted") {
			t.Errorf("state %q, then working: start %v", state, started)
		}
	}
	m := shapeAt(plugins, rawStatus(true, "q=submitted@workspace", "w=working"), peerNow)
	for _, r := range m.Presentation.Repositories[0].Workspaces[0].Card.Rows {
		if r.Queued != (r.TaskID == "q") {
			t.Fatalf("row %s queued %v", r.TaskID, r.Queued)
		}
	}
}

// A state that only reads like a queue word is not queued in either
// read, on this Mac and through a paired Mac: the row's kind and the
// start come from the one typed fact, so the icon plays no start while
// Home shows the task queued.
func TestMotionQueueWordIsNoStartInEitherRead(t *testing.T) {
	local := func(state string) Model { return shapeAt(plugins, rawStatus(true, "a="+state), peerNow) }
	paired := func(state string) Model {
		v := freshPeer("mini", "a")
		v.View.Repositories[0].Workspaces[0].Agents[1].Tasks[0].State = state
		raw, err := json.Marshal(v.View)
		if err != nil {
			t.Fatal(err)
		}
		var view service.Status
		if err := json.Unmarshal(raw, &view); err != nil {
			t.Fatal(err)
		}
		v.View = &view
		return shaped(nil, v)
	}
	// Home's queue row is the typed bit: an unknown queue word is no
	// queue row.
	for _, r := range local("queued-bad").Presentation.Repositories[0].Workspaces[0].Card.Rows {
		if r.Kind == ownerview.RowWaits && !r.Queued {
			t.Errorf("row %s waits in the queue without the queued bit", r.TaskID)
		}
	}
	for name, read := range map[string]func(string) Model{"this Mac": local, "paired Mac": paired} {
		for _, pair := range [][2]string{
			{"submitted", "queued-bad"}, {"queued-bad", "working"},
			{"submitted", "queued"}, {"queued", "working"},
			{"submitted", "working"},
		} {
			var w MotionWatch
			w.Next(read(pair[0]))
			label := name + ": " + pair[0] + " then " + pair[1]
			started := slices.ContainsFunc(w.Next(read(pair[1])), func(e MotionEvent) bool { return e.Kind == MotionStart })
			if started != (pair == [2]string{"submitted", "working"}) {
				t.Errorf("%s: start %v", label, started)
			}
		}
	}
}

// A start and a burn compare two complete observations of their source:
// after a cut read of this Mac, or a paired Mac's return from a gap or a
// cut, the read is only their baseline, with no backlog of burns; two
// complete reads in a row play both.
func TestMotionWatchCuesNeedTwoCompleteReads(t *testing.T) {
	for _, complete := range []bool{true, false} {
		var w MotionWatch
		w.Next(shapeAt(plugins, rawStatus(complete, "a=submitted", "b=working"), peerNow))
		second := rawStatus(true, "a=working")
		second.Repositories[0].Workspaces[0].Chain = []service.StatusLink{{TaskID: "b", State: "canceled"}}
		if complete {
			eventsAre(t, "two complete reads", w.Next(shapeAt(plugins, second, peerNow)), "cancel1", "start1")
		} else {
			eventsAre(t, "after a cut read", w.Next(shapeAt(plugins, second, peerNow)))
		}
	}
	// A cut read between two complete ones: the complete read after it is
	// only the baseline.
	{
		var w MotionWatch
		w.Next(shapeAt(plugins, rawStatus(true, "a=submitted", "b=working"), peerNow))
		eventsAre(t, "the cut read", w.Next(shapeAt(plugins, rawStatus(false, "a=submitted", "b=working"), peerNow)))
		second := rawStatus(true, "a=working")
		second.Repositories[0].Workspaces[0].Chain = []service.StatusLink{{TaskID: "b", State: "canceled"}}
		eventsAre(t, "after the cut read", w.Next(shapeAt(plugins, second, peerNow)))
	}
	ids := []string{"a", "b", "c", "d", "e", "f", "g"}
	for _, mode := range []string{"normal", "gap", "cut", "unpair"} {
		var w MotionWatch
		w.Next(shaped(nil, freshPeer("p", ids...)))
		switch mode {
		case "gap":
			eventsAre(t, "in the gap", w.Next(shaped(nil, peer("p", time.Second, true, ids...))))
		case "cut":
			eventsAre(t, "a cut view", w.Next(shaped(nil, peer("p", 0, false))))
		case "unpair":
			w.Next(shaped(nil))
		}
		v := freshPeer("p", "new")
		ws := &v.View.Repositories[0].Workspaces[0]
		for _, id := range ids {
			ws.Chain = append(ws.Chain, service.StatusLink{TaskID: id, State: "canceled"})
		}
		if mode == "normal" {
			eventsAre(t, mode, w.Next(shaped(nil, v)), "deal1", "cancel7")
		} else {
			eventsAre(t, mode+": the return is the baseline", w.Next(shaped(nil, v)))
		}
	}
	// A paired Mac's start and burn come from its complete reads in a row;
	// within or past the display grace a gap plays nothing, then or after.
	for _, gap := range []time.Duration{0, time.Second, time.Hour} {
		var w MotionWatch
		first := freshPeer("mini", "a", "b", "c")
		first.View.Repositories[0].Workspaces[0].Agents[1].Tasks[0].State = task.Submitted
		w.Next(shaped([]string{"b"}, first))
		next := peer("mini", gap, true, "a")
		next.View.Repositories[0].Workspaces[0].Chain = []service.StatusLink{{TaskID: "b", State: "canceled"}}
		m := shaped(nil, next)
		got := w.Next(m)
		if gap == 0 {
			eventsAre(t, "complete", got, "cancel1", "start1")
			if got[0].Cards[0].Task != "mini/b" {
				t.Fatalf("the burn's task %+v", got[0])
			}
		} else {
			eventsAre(t, "gap", got)
		}
		eventsAre(t, "repeat", w.Next(m))
	}
}

// A deal carries its caller's hand on the table: the caller's other live
// rows of the same read, the newest six by arrival, oldest first, and the
// count of all; another caller's rows and reported rows are not in it.
func TestMotionWatchHandOnTheTable(t *testing.T) {
	var w MotionWatch
	w.Next(unifyModel(nil, "h1:working", "h2:waits:q", "r:reported", "x:working:o=other"))
	e := only(t, "deal", w.Next(unifyModel(nil, "h1:working", "h2:waits:q", "r:reported", "x:working:o=other", "n:waits:q")), MotionDeal)
	if !slices.Equal(tasks(e.Cards), []string{"/n"}) || !e.Cards[0].Queued || e.CallerKey != "/orch" || !slices.Equal(tasks(e.Held), []string{"/h1", "/h2"}) || !e.Held[1].Queued {
		t.Fatalf("deal %+v", e)
	}
	// Eight on the table, oldest first by arrival, not by row order.
	w = MotionWatch{}
	var rows []string
	for _, id := range []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7"} {
		rows = append(rows, id+":working")
		w.Next(unifyModel(nil, rows...))
	}
	// t0 arrives last but is first in row order.
	rows = append([]string{"t0:working"}, rows...)
	w.Next(unifyModel(nil, rows...))
	e = only(t, "eight", w.Next(unifyModel(nil, append(rows, "n:working")...)), MotionDeal)
	if !slices.Equal(tasks(e.Held), []string{"/t1", "/t2", "/t3", "/t4", "/t5", "/t6", "/t7", "/t0"}) {
		t.Fatalf("held %v", tasks(e.Held))
	}
	// Seven new members of a swarm: none of them is in the hand, shown or
	// not.
	w = MotionWatch{}
	w.Next(unifyModel(nil, "h:working"))
	members := []string{"h:working"}
	for _, id := range []string{"m1", "m2", "m3", "m4", "m5", "m6", "m7"} {
		members = append(members, id+":working:s=sw")
	}
	e = only(t, "seven", w.Next(unifyModel(nil, members...)), MotionDeal)
	if e.Count != 7 || len(e.Cards) != MotionCards || len(e.Tasks) != 7 || !slices.Equal(tasks(e.Held), []string{"/h"}) {
		t.Fatalf("seven members: %d cards of %d, tasks %v, held %v", len(e.Cards), e.Count, e.Tasks, tasks(e.Held))
	}
}

// A swarm's member cards carry their swarm, keyed by source, and the event
// names each swarm once: the play fans them into one hand.
func TestMotionWatchSwarmCards(t *testing.T) {
	var w MotionWatch
	w.Next(unifyModel(nil, "a:working"))
	e := only(t, "swarm", w.Next(unifyModel(nil, "a:working", "m1:working:s=p", "m2:working:s=p:fin", "b:working")), MotionDeal)
	if !slices.Equal(e.Swarms, []string{"/p"}) || e.Count != 3 {
		t.Fatalf("swarm deal %+v", e)
	}
	swarm, fin := 0, 0
	for _, c := range e.Cards {
		if c.Swarm == "/p" {
			swarm++
		}
		if c.Finalizer {
			fin++
		}
	}
	if swarm != 2 || fin != 1 {
		t.Fatalf("cards %+v", e.Cards)
	}
}
