package menubar

import (
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// named is unifyModel with shown names on the two callers' agent rows (the
// names `cuejack agents` shows, with their typed sources: a task-named
// one, a nickname).
func named(rows ...string) Model {
	m := unifyModel(nil, rows...)
	agents := m.Presentation.Repositories[0].Workspaces[0].Agents
	agents[0].Name, agents[0].NameSource = "Botein · cuejack-orchestrator", task.NameTask
	agents[0].RecordedName = task.RecordedName{Name: "cuejack-orchestrator", Source: task.NameTask}
	agents[1].Name, agents[1].NameSource = "Other", task.NameOwner
	return m
}

// A play's callers are its cards' distinct known callers in arrival order,
// each with its shown name, the name's typed source, its nickname and, for
// a task-named executor, its title (the recorded name, typed). One
// caller keeps the key (its name and hand show); a mixed read, also one
// with an unknown caller, has no key and no hand, whoever came first.
func TestMotionWatchCallerName(t *testing.T) {
	var w MotionWatch
	w.Next(named("a:working"))
	e := only(t, "one caller", w.Next(named("a:working", "b:working", "c:working")), MotionDeal)
	orch := MotionCaller{Key: "/orch", Harness: "claude", Name: "Botein · cuejack-orchestrator", NameSource: task.NameTask, Nick: task.Nickname("orch"), Title: "cuejack-orchestrator"}
	if e.CallerKey != "/orch" || len(e.Callers) != 1 || e.Callers[0] != orch || len(e.Held) != 1 {
		t.Fatalf("one caller: %q %+v held %v", e.CallerKey, e.Callers, e.Held)
	}
	e = only(t, "two callers", w.Next(named("a:working", "b:working", "c:working", "d:working:o=other", "f:working")), MotionDeal)
	other := MotionCaller{Key: "/other", Harness: "gemini", Name: "Other", NameSource: task.NameOwner, Nick: task.Nickname("other")}
	if e.CallerKey != "" || len(e.Held) != 0 || e.Caller != "gemini" || !slices.Equal(e.Callers, []MotionCaller{other, orch}) {
		t.Fatalf("two callers: %q %+v held %v", e.CallerKey, e.Callers, e.Held)
	}
	// A caller without an agent row in the read: a caller without a name.
	w = MotionWatch{}
	w.Next(named("a:working"))
	e = only(t, "unknown", w.Next(named("a:working", "g:working:o=gone")), MotionDeal)
	if len(e.Callers) != 1 || e.Callers[0].Name != "" || e.Callers[0].Harness != "" {
		t.Fatalf("unknown caller: %+v", e.Callers)
	}
}

// The caller set spans the sources: a paired Mac's deal by a caller with
// the same handle joining this Mac's is a mixed play, so the hand this
// Mac's read took goes; so does a read whose callers share one shown name.
func TestMotionWatchMixedAcrossSources(t *testing.T) {
	var w MotionWatch
	model := func(local, peer []string) Model {
		m := named(local...)
		p := named(peer...).Presentation
		m.Machines = []MachinePresentation{{MachineID: "peer", pairing: "peer", Tree: &p, Complete: true, live: true}}
		return m
	}
	w.Next(model([]string{"held:working"}, nil))
	e := w.Next(model([]string{"held:working", "a:working"}, []string{"a:working"}))[0]
	if len(e.Callers) != 2 || e.Callers[0].Key != "/orch" || e.Callers[1].Key != "peer/orch" || e.CallerKey != "" || len(e.Held) > 0 {
		t.Errorf("peer: %+v", e)
	}
	w = MotionWatch{}
	w.Next(named("held:working"))
	m := named("held:working", "a:working", "b:working:o=other", "c:working")
	a := m.Presentation.Repositories[0].Workspaces[0].Agents
	a[0].Name, a[1].Name = "Same", "Same"
	e = w.Next(m)[0]
	if len(e.Callers) != 2 || e.CallerKey != "" || len(e.Held) > 0 {
		t.Errorf("mixed: %+v", e)
	}
}

// attachedStatus is a status with an attached Claude Code session (a
// terminal session the owner named) in its directory workspace and the
// executor it delegated to in another workspace, working on tasks. With
// cli the executor's context came from `cuejack task submit
// --originator ID` with an id no session row has: the status names no
// originator.
func attachedStatus(cli bool, tasks ...string) service.Status {
	orch := service.StatusAgent{Handle: "claude-cli-000474", Kind: "session", Harness: "claude", Surface: "cli", Launcher: "Paseo", Status: "idle", RecordedName: task.RecordedName{Name: "cuejack-orchestrator", Source: task.NameUser}}
	exec := service.StatusAgent{Handle: "claude-208fee", Kind: "executor", Harness: "claude", Status: "working", Originator: orch.Handle, RecordedName: task.RecordedName{Name: "Island demo: one card", Source: task.NameTask}}
	if cli {
		exec.Originator = ""
	}
	for _, t := range tasks {
		exec.Tasks = append(exec.Tasks, service.StatusTask{TaskID: t, State: "working", Title: "Island demo"})
	}
	return service.Status{Complete: true, Repositories: []service.StatusRepository{
		{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceDirectory, ID: "wsp_a", Name: "cuejack", Path: "/r", Agents: []service.StatusAgent{orch}}}},
		{Repository: "/tmp/demo", Kind: service.RepositoryDirectory, Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceDirectory, ID: "wsp_b", Name: "demo", Path: "/tmp/demo", Agents: []service.StatusAgent{exec}}}},
	}}
}

// "Dealt 1" for a named caller: an attached session's
// executor deals under the session's shown name, on this Mac and from a
// paired Mac, through the shaping path. A task submitted with
// `--originator` and an id that no session row has names no caller: an
// unknown caller, "Dealt N" by R228.
func TestMotionWatchAttachedCaller(t *testing.T) {
	read := func(peer, cli bool, tasks ...string) Model {
		s := attachedStatus(cli, tasks...)
		if peer {
			view := s
			s = service.Status{Complete: true, Machines: []service.MachineView{{Name: "mini", MachineID: "mini", PairingID: "mini", Reachable: true, View: &view, ObservedAt: peerNow.Add(-time.Second).Format(time.RFC3339Nano)}}}
		}
		m := shapeAt(plugins, s, peerNow)
		shapeMachines(plugins, &m, "", peerNow)
		return m
	}
	for _, peer := range []bool{false, true} {
		var w MotionWatch
		w.Next(read(peer, false, "t0"))
		e := only(t, "attached", w.Next(read(peer, false, "t0", "t1")), MotionDeal)
		if e.CallerKey == "" || len(e.Callers) != 1 || e.Callers[0].Name != "cuejack-orchestrator" || e.Callers[0].Harness != "claude" || e.Callers[0].NameSource != task.NameUser {
			t.Fatalf("peer %t: callers %+v key %q", peer, e.Callers, e.CallerKey)
		}
		w = MotionWatch{}
		w.Next(read(peer, true, "t0"))
		e = only(t, "cli", w.Next(read(peer, true, "t0", "t1")), MotionDeal)
		if e.CallerKey != "" || len(e.Callers) != 0 {
			t.Fatalf("peer %t: a CLI originator is a caller %+v", peer, e.Callers)
		}
	}
}

// A failed task has no row: its row's end is a report with a failure, on
// the read's own list of failed tasks (Presentation.Failed), once, with its
// executor's name and its title; a review that failed with a NOGO counts as
// the NOGO. A row that leaves without the evidence, a row that had reported
// and a listed task that never had a row play nothing.
func TestMotionWatchFailedTask(t *testing.T) {
	model := func(failed []ownerview.FailedTask, rows ...string) Model {
		m := unifyModel(nil, rows...)
		w := &m.Presentation.Repositories[0].Workspaces[0]
		for i := range w.Card.Rows {
			w.Card.Rows[i].Title = "Title " + w.Card.Rows[i].TaskID
		}
		for i := range w.Agents {
			if w.Agents[i].Handle == "x-a" {
				w.Agents[i].Name, w.Agents[i].NameSource = "Botein · Title a", task.NameTask
			}
		}
		m.Presentation.Failed = failed
		return m
	}
	var w MotionWatch
	w.Next(model(nil, "a:working", "b:working:q", "c:reported", "d:working", "k:working"))
	ended := []ownerview.FailedTask{{TaskID: "a"}, {TaskID: "b", Verdict: ownerview.VerdictNogo}, {TaskID: "c"}, {TaskID: "z"}}
	e := only(t, "failed", w.Next(model(ended, "k:working")), MotionReport)
	if e.Count != 2 || e.Broken != 1 || e.Rejected != 1 || e.Passed != 0 || !e.Failed() || e.CallerKey != "/orch" {
		t.Fatalf("counts %+v", e)
	}
	a, b := e.Cards[0], e.Cards[1]
	if a.Task != "/a" || !a.Broken || !a.Failed() || a.Verdict != ownerview.VerdictNone || a.Name != task.Nickname("x-a") || a.Title != "Title a" {
		t.Fatalf("the failed task's card %+v", a)
	}
	if b.Task != "/b" || b.Verdict != ownerview.VerdictNogo || b.Queued || b.Name != "Codex" {
		t.Fatalf("the NOGO's card %+v", b)
	}
	if got := w.Next(model(ended, "k:working")); got != nil {
		t.Fatalf("again: %+v", got)
	}
}

// A task that ended while its branch's chain, cut to the newest links, no
// longer names it still plays once: the read has it under its agent. On this
// Mac and through a paired Mac; a failed one is a report, a canceled one a
// burn, one the read does not name at all nothing.
func TestMotionWatchEndPastTheChain(t *testing.T) {
	read := func(tasks ...string) service.Status {
		s := rawStatus(true, tasks...)
		s.Repositories[0].Workspaces[0].ChainMore = 1
		return s
	}
	first, second := read("a=working", "b=working", "k=working", "z=working"), read("a=failed", "b=canceled", "k=working")
	for name, of := range map[string]func(service.Status) Model{
		"this Mac": func(s service.Status) Model { return shapeAt(plugins, s, peerNow) },
		"a paired Mac": func(s service.Status) Model {
			v := freshPeer("mini")
			v.View = &s
			return shaped(nil, v)
		},
	} {
		var w MotionWatch
		w.Next(of(first))
		got := w.Next(of(second))
		eventsAre(t, name, got, "report1", "cancel1")
		if got[0].Broken != 1 || !got[0].Cards[0].Broken {
			t.Errorf("%s: %+v", name, got[0])
		}
		eventsAre(t, name+" again", w.Next(of(second)))
	}
}
