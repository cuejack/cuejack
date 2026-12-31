package menubar

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// valueCell is one task as its places show it. The popover and the phone read
// the same cells and must both show what Want says.
type valueCell struct {
	Name string `json:"name"`
	// Row and Member are the task's on Home, Cut the member once the status
	// left out its row and kept its request, Page its page's own read.
	Row    ownerview.TaskRow            `json:"row"`
	Member ownerview.MemberPresentation `json:"member"`
	Cut    ownerview.MemberPresentation `json:"cut"`
	Page   ownerview.PageValue          `json:"page"`
	Want   valueWant                    `json:"want"`
	// Peer: the task was given to another session, so it is no swarm's.
	Peer bool `json:"peer,omitempty"`
}

// valueWant is what a cell shows: the face of the list's card and of the
// page's, the need's face beside a report, the words of the need as a list and
// as the page say them, the result's word beside it and its button.
type valueWant struct {
	Face     string `json:"face"`
	PageFace string `json:"pageFace"`
	NeedFace string `json:"needFace,omitempty"`
	Words    string `json:"words"`
	PageSays string `json:"pageSays,omitempty"`
	Chip     string `json:"chip,omitempty"`
	Action   string `json:"action,omitempty"`
	Item     string `json:"item,omitempty"`
	Command  string `json:"command,omitempty"`
}

const valueTable = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/task-values.json"

// What a task gave and what it waits for are one value on its row, its
// member, that member in a cut status and its page. The phone's fixture is
// these cells (CUEJACK_TASK_VALUES=write), and the popover draws them.
func TestTaskValuesAreOneEverywhere(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute).Format(time.RFC3339Nano)
	reasons := map[string]string{"approval": task.ReasonApproval, "question": task.ReasonQuestion, "resolve": task.ReasonOwnerResolution}
	var cells []valueCell
	models := map[string]any{}
	for _, c := range []struct {
		name, kind, whom string
		reported         bool
		want             valueWant
	}{
		{"working", "", "", false, valueWant{Face: "working", PageFace: "working", Words: "Working"}},
		{"working, its caller decides", "approval", service.WaitCaller, false, valueWant{"ask", "ask", "", "Approval · npm test", "Caller decides · Approval · npm test", "", "Review", "a/r_t", ""}},
		{"working, the owner decides", "approval", service.WaitOwner, false, valueWant{"approval", "approval", "", "Approval · npm test", "Needs you · Approval · npm test", "", "Review", "a/r_t", ""}},
		{"working, nobody known decides", "approval", service.WaitUnknown, false, valueWant{"resting", "resting", "", "Approval", "Approval", "", "", "", ""}},
		{"reported", "", "", true, valueWant{Face: "ok", PageFace: "ok", Words: "Succeeded"}},
		{"reported, its caller decides", "question", service.WaitCaller, true, valueWant{"query", "ok", "query", "Question · Which port?", "Caller decides · Question · Which port?", "Succeeded", "Answer", "q/r_t", ""}},
		{"reported, the owner decides", "approval", service.WaitOwner, true, valueWant{"approval", "ok", "approval", "Approval · npm test", "Needs you · Approval · npm test", "Succeeded", "Review", "a/r_t", ""}},
		{"reported, nobody known decides", "approval", service.WaitUnknown, true, valueWant{"ok", "ok", "resting", "Approval", "Approval", "Succeeded", "", "", ""}},
		{"reported, its end is not known", "resolve", service.WaitOwner, true, valueWant{"uncertain", "ok", "uncertain", "Status unknown", "Needs you · Status unknown", "Succeeded", "Resolve", "t/t", ""}},
		{"its end is not known", "resolve", service.WaitOwner, false, valueWant{"uncertain", "uncertain", "", "Status unknown", "Needs you · Status unknown", "", "Resolve", "t/t", ""}},
		{"peer: its delivery is not known", "resolve", service.WaitOwner, false, valueWant{"uncertain", "uncertain", "", "Delivery unknown", "Needs you · Delivery unknown", "", "Show", "t/t", "cuejack session close ctx_t"}},
	} {
		peer := strings.HasPrefix(c.name, "peer")
		// The same task as a row of its own (t) and as a swarm's finalizer (m).
		st := service.Status{Complete: true}
		tasks := map[string]service.StatusTask{}
		details := map[string]service.TaskDetail{}
		for _, id := range []string{"t", "m"} {
			x := service.StatusTask{TaskID: id, Title: "Fix", State: task.Working, CreatedAt: at, UpdatedAt: at}
			switch {
			case c.reported:
				x.State, x.Unresolved = task.Completed, c.kind == "resolve"
			case c.kind != "":
				x.State, x.Reason, x.Unresolved = task.InputRequired, reasons[c.kind], c.kind == "resolve"
			}
			if id == "m" && !peer {
				x.Swarm = "p"
			}
			if peer {
				x.Close = "ctx_" + id
			}
			owner, caller := c.whom == service.WaitOwner, c.whom == service.WaitCaller
			if c.kind == "approval" && (owner || caller) {
				st.Approvals = append(st.Approvals, service.StatusApproval{ID: "r_" + id, TaskID: id, Summary: "npm test", OwnerOnly: owner, AgentAnswers: caller, CreatedAt: at, Options: []service.StatusOption{{ID: "yes", Kind: "allow_once"}}})
			}
			if c.kind == "question" {
				st.Questions = append(st.Questions, service.StatusQuestion{ID: "r_" + id, TaskID: id, Mode: "form", Summary: "Which port?", Escalated: owner, CreatedAt: at})
			}
			tasks[id] = x
			d := service.TaskDetail{Task: service.Task{ID: id, Title: "Fix", State: x.State, Reason: x.Reason, Provider: "codex"}}
			if c.reported {
				d.Report = &service.Report{Summary: "Done."}
			}
			details[id] = d
		}
		member := service.SwarmMember{Name: "builder", Finalizer: true, Handle: "h_m", Harness: "codex", TaskID: "m", State: tasks["m"].State, Reason: reasons[c.kind], Status: "working", Wait: c.whom}
		roster := service.SwarmRoster{Finalizer: "builder", Report: c.reported, Members: []service.SwarmMember{member}}
		agent := func(id string) service.StatusAgent {
			return service.StatusAgent{Handle: "h_" + id, Name: "Vega", Kind: task.KindExecutor, Harness: "codex", Status: "working", Tasks: []service.StatusTask{tasks[id]}}
		}
		ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "w", Name: "shop", Path: "/r/w", Agents: []service.StatusAgent{agent("t"), agent("m")},
			Swarms: []service.StatusSwarm{{TaskID: "p", Title: "Checkout", State: tasks["m"].State, CreatedAt: at, UpdatedAt: at, SwarmRoster: roster}}}
		shape := func(ws service.StatusWorkspace) Model {
			st := st
			st.Repositories = []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{ws}}}
			m := shapeAt(plugins, st, now)
			m.Online, m.StatusRead = true, true
			return m
		}
		whole := shape(ws)
		cutWS := ws
		cutWS.Agents = ws.Agents[:1]
		cut := shape(cutWS)
		page := func(id string) TaskPage {
			read := st
			read.Repositories = []service.StatusRepository{{Workspaces: []service.StatusWorkspace{ws}}}
			d := details[id]
			d.Page = &service.PageFacts{Waits: read.TaskWaits()}
			if c.whom == service.WaitUnknown {
				d.Page.Waits[id] = service.TaskWait{For: c.whom, Reason: reasons[c.kind]}
			}
			p := TaskPage{TaskDetail: d, RawState: d.State, ReadAt: at, Now: []service.StatusLine{}}
			p.decide(plugins)
			return p
		}
		w := whole.Presentation.Repositories[0].Workspaces[0]
		cell := valueCell{Name: c.name, Member: w.Swarms[0].Members[0], Cut: cut.Presentation.Repositories[0].Workspaces[0].Swarms[0].Members[0], Page: page("t").PageValue, Want: c.want, Peer: peer}
		for _, r := range w.Card.Rows {
			if r.TaskID == "t" {
				cell.Row = r
			}
		}
		// A list knows a report's request only when it has it.
		rowFace, listed := c.want.Face, !c.reported || c.whom != service.WaitUnknown
		if !listed {
			rowFace = c.want.PageFace
		}
		for place, got := range map[string]struct {
			card ownerview.TaskCard
			need *ownerview.TaskNeed
			face string
		}{"row": {*cell.Row.Card, cell.Row.Need, rowFace}, "member": {cell.Member.Card, cell.Member.Need, c.want.Face}, "cut": {cell.Cut.Card, cell.Cut.Need, c.want.Face}, "page": {cell.Page.Card, cell.Page.Need, c.want.PageFace}} {
			if peer && (place == "member" || place == "cut") {
				continue
			}
			n := got.need
			if got.card.Face != got.face || (n != nil) != (c.kind != "" && (listed || place != "row")) || c.reported != (got.card.Result != "") {
				t.Errorf("%s, %s: card %+v, need %+v", c.name, place, got.card, n)
			}
			if n != nil && (n.For != c.whom || n.Kind != c.kind || n.Action != c.want.Action || n.Command != c.want.Command || n.Word+strings.TrimSuffix(" · "+n.Line, " · ") != c.want.Words || c.want.NeedFace != "" && n.Card.Face != c.want.NeedFace) {
				t.Errorf("%s, %s: need %+v", c.name, place, n)
			}
		}
		// The branch counts each owner need of its rows and its rosters once,
		// also of the member whose row the status left out.
		if needs := map[bool]int{true: 2}[c.whom == service.WaitOwner]; !peer && (w.Card.Needs != needs || cut.Presentation.Repositories[0].Workspaces[0].Card.Needs != needs) {
			t.Errorf("%s: the branch counts %d, cut %d, want %d", c.name, w.Card.Needs, cut.Presentation.Repositories[0].Workspaces[0].Card.Needs, needs)
		}
		cells = append(cells, cell)
		models[c.name] = map[string]any{"home": whole, "cut": cut, "page": page("t")}
	}
	raw, err := json.MarshalIndent(cells, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if testenv.FixtureOption(t, "CUEJACK_TASK_VALUES") == "write" {
		if err := os.WriteFile(valueTable, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("phone", func(t *testing.T) {
		testenv.PhoneApp(t, valueTable)
		if was, err := os.ReadFile(valueTable); err != nil || string(was) != string(raw) {
			t.Errorf("the phone's cells differ from these (%v): write them with CUEJACK_TASK_VALUES=write", err)
		}
	})
	drawn, err := json.Marshal(map[string]any{"cells": cells, "models": models})
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/values.json"
	if err := os.WriteFile(path, drawn, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(webNode(t), "web/values.test.cjs", path).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
