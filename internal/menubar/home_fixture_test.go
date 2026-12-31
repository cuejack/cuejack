package menubar

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/display"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// homeCanvas is the synthetic snapshot of the Home canvas: this Mac with two branches,
// a paired machine with a silent branch and an approval, a Lobby row and
// a connected agent. No real daemon, harness or state.
func homeCanvas(now time.Time) service.Status {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	line := func(d time.Duration, text string) *service.StatusLine {
		return &service.StatusLine{At: at(d), Text: text}
	}
	exec := func(handle, profile, harness, model string, tasks ...service.StatusTask) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: "executor", Harness: harness, Profile: profile, Model: model, Status: "working", Tasks: tasks}
	}
	link := func(id, title, profile, state string, reported bool, verdict string, d time.Duration) service.StatusLink {
		return service.StatusLink{TaskID: id, Title: title, Profile: profile, State: state, Reported: reported, Verdict: verdict, CreatedAt: at(d + time.Hour), UpdatedAt: at(d)}
	}
	session := func(handle, name, harness, status string) service.StatusAgent {
		return service.StatusAgent{Handle: handle, RecordedName: task.RecordedName{Name: name, Source: "user"}, Kind: "session", Harness: harness, Status: status}
	}
	orchestrator := session("claude-cli-000474", "cuejack-orchestrator", "claude", "working")
	orchestrator.Step = "Drawing the Home canvas"
	return service.Status{
		Complete: true,
		Repositories: []service.StatusRepository{{Repository: "/Users/owner/cuejack/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
			{Kind: service.WorkspaceLocal, Path: "/Users/owner/cuejack", Branch: "main", InMain: ".", Agents: []service.StatusAgent{orchestrator}},
			{Kind: service.WorkspaceWorktree, ID: "wsp_role", Name: "light-switch", Seq: 2, Path: "/w/light-switch", Branch: "cuejack/light-switch",
				Chain: []service.StatusLink{link("task_rb", "Light switch", "worker", "working", false, "", 0)},
				Agents: []service.StatusAgent{exec("claude-impl-000026", "worker", "claude", "claude-opus-5-5",
					service.StatusTask{TaskID: "task_rb", Title: "Light switch", State: "working", CreatedAt: at(18 * time.Minute), UpdatedAt: at(time.Minute),
						Activity: line(time.Minute, "tool: go test"), Now: line(time.Minute, "Entry 2: the switch answers twice")})}},
			{Kind: service.WorkspaceWorktree, ID: "wsp_mod", Name: "form-keeps-its-draft", Seq: 1, Path: "/w/form-keeps-its-draft", Branch: "cuejack/form-keeps-its-draft", Rounds: 2,
				Chain: []service.StatusLink{link("task_m1", "Form keeps its draft", "worker", "completed", true, "", 4*time.Hour),
					link("task_m2", "Review", "reviewer", "completed", true, "NOGO", 3*time.Hour),
					link("task_m3", "Check every field before the submit", "worker", "completed", true, "", 2*time.Hour),
					link("task_m4", "Re-review round 2", "reviewer", "completed", true, "NOGO", time.Hour),
					link("task_m5", "Save only what the server confirmed", "worker", "working", false, "", 0),
					link("task_m6", "Re-review round 3", "reviewer", "submitted", false, "", 0)},
				Agents: []service.StatusAgent{
					exec("claude-impl-000127", "worker", "claude", "claude-opus-5-5", service.StatusTask{TaskID: "task_m5", Title: "Save only what the server confirmed", State: "working",
						CreatedAt: at(14 * time.Minute), UpdatedAt: at(20 * time.Second), Activity: line(20*time.Second, "message: x"), Now: line(20*time.Second, "Runs the form tests against both browsers")}),
					exec("codex-review-000087", "reviewer", "codex", "gpt-6.1-sol", service.StatusTask{TaskID: "task_m6", Title: "Re-review round 3", State: "submitted",
						CreatedAt: at(14 * time.Minute), UpdatedAt: at(14 * time.Minute), Wait: service.WaitWorkspace, WaitKind: "report", WaitOn: "task_m5"}),
				}},
			// A scratch directory outside every repository, in its
			// orchestrator's project and named by its directory. A long-lived
			// context: 41 tasks, the chain's newest 24 and 17 left out; the
			// card counts them and shows the last three dots.
			{Kind: service.WorkspaceDirectory, ID: "wsp_poc", Name: "demo16", Title: "c7-odd-tile", Seq: 3, Path: "/private/tmp/claude-501/-Users-owner-cuejack/3813/scratchpad/demos/c7-odd-tile",
				Chain: append(longChain(23, func(i int) service.StatusLink {
					return link(fmt.Sprintf("task_poc%d", i), "Earlier demo step", "worker", "completed", true, "", time.Duration(24-i)*time.Hour)
				}), link("task_poc", "Probe the odd tile", "worker", "working", false, "", 0)), ChainMore: 17,
				Agents: []service.StatusAgent{exec("claude-impl-5d5d5d", "worker", "claude", "claude-opus-5-5", service.StatusTask{TaskID: "task_poc", Title: "Probe the odd tile", State: "working",
					CreatedAt: at(9 * time.Minute), UpdatedAt: at(2 * time.Minute), Activity: line(2*time.Minute, "message: x"), Now: line(2*time.Minute, "The tile fails at the third read")})}},
			// Two directory workspaces on one folder with one title: the
			// cards show their names; the first, its only task cancelled and
			// its executor idle, is at rest.
			{Kind: service.WorkspaceDirectory, ID: "wsp_audit", Name: "audit-r4", Title: "audit-r4", Seq: 5, State: "ready", AtRest: true, Path: "/Users/owner/vision-demo/audit-r4",
				Chain: []service.StatusLink{link("task_au1", "Audit a trial of 40 runs", "review", "canceled", false, "", 20*time.Minute)},
				Agents: []service.StatusAgent{func() service.StatusAgent {
					a := exec("codex-review-000112", "review", "codex", "gpt-6.2-sol", service.StatusTask{TaskID: "task_au1", Title: "Audit a trial of 40 runs", State: "canceled",
						CreatedAt: at(23 * time.Minute), UpdatedAt: at(20 * time.Minute)})
					a.Status = "idle"
					return a
				}()}},
			{Kind: service.WorkspaceDirectory, ID: "wsp_audit_b", Name: "audit-r4-b", Title: "audit-r4", Seq: 6, State: "ready", Path: "/Users/owner/vision-demo/audit-r4",
				Chain: []service.StatusLink{link("task_au2", "Complete the audit of the trial", "review", "working", false, "", 0)},
				Agents: []service.StatusAgent{exec("codex-review-4e4e4e", "review", "codex", "gpt-6.2-sol", service.StatusTask{TaskID: "task_au2", Title: "Complete the audit of the trial", State: "working",
					CreatedAt: at(4 * time.Minute), UpdatedAt: at(10 * time.Second), Activity: line(10*time.Second, "message: x"), Now: line(10*time.Second, "Warning: the shell tool is off, so some commands are not available")})}},
		}}, {Repository: "", Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceLocal, Agents: []service.StatusAgent{
			{Handle: "AbCdEfGh01", RecordedName: task.RecordedName{Name: "AbCdEfGh01"}, Kind: "joined", Harness: "chatgpt", Status: "connected", LastSeen: at(72 * time.Hour)}}}}}},
		Machines: []service.MachineView{{Name: "mbp", MachineID: "m_mbp", Reachable: true, View: &service.Status{Complete: true,
			Repositories: []service.StatusRepository{
				{Repository: "/Users/owner/storefront/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
					{Kind: service.WorkspaceLocal, Path: "/Users/owner/storefront", Branch: "master", InMain: ".", Agents: []service.StatusAgent{session("claude-cli-0c0c0c", "store-orchestrator", "claude", "idle")}},
					{Kind: service.WorkspaceWorktree, ID: "wsp_s2", Name: "shop-12-s2", Seq: 4, Path: "/w/shop-12-s2",
						Chain: []service.StatusLink{link("task_s2", "SHOP-12 S2: gift cards", "worker", "working", false, "", 0)},
						Agents: []service.StatusAgent{exec("claude-impl-9a9a9a", "worker", "claude", "claude-opus-5-5", service.StatusTask{TaskID: "task_s2", Title: "SHOP-12 S2: gift cards",
							State: "working", CreatedAt: at(41 * time.Minute), UpdatedAt: at(12 * time.Minute), Activity: line(12*time.Minute, "message: x"), Now: line(12*time.Minute, "Backend tests for card balances")})}},
					{Kind: service.WorkspaceWorktree, ID: "wsp_s3", Name: "shop-12-s3", Seq: 3, Path: "/w/shop-12-s3",
						Chain: []service.StatusLink{link("task_s3a", "SHOP-12 S3 frontend", "worker", "completed", true, "", 20*time.Minute),
							link("task_s3", "Review SHOP-12 S3 frontend", "reviewer", "input-required", false, "", 0)},
						Agents: []service.StatusAgent{exec("codex-review-3b3b3b", "reviewer", "codex", "gpt-6.1-sol", service.StatusTask{TaskID: "task_s3", Title: "Review SHOP-12 S3 frontend",
							State: "input-required", Reason: "approval", CreatedAt: at(6 * time.Minute), UpdatedAt: at(time.Minute)})}},
				}},
				{Repository: "", Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceLocal, Lobby: true, Path: "/Users/owner/.claude", Agents: []service.StatusAgent{
					func() service.StatusAgent {
						a := session("claude-cli-1d1d1d", "General", "claude", "idle")
						a.LastActive = at(26 * time.Hour)
						return a
					}(),
					session("claude-cli-2e2e2e", "Earlier chat", "claude", "stopped"),
				}}}},
			},
			Approvals: []service.StatusApproval{{ID: "apr_s3", TaskID: "task_s3", Summary: "Run npm install in web-store?", Escalated: true,
				Options: []service.StatusOption{{ID: "allow", Name: "Allow", Kind: "allow_once"}, {ID: "deny", Name: "Deny", Kind: "reject_once"}}}},
		}}},
	}
}

// questionPages is Home with a form question of the owner's or of its caller's,
// on a task that waits or that reported, each with the task's own page.
func questionPages(now time.Time) map[string]Model {
	out := map[string]Model{}
	for name, c := range map[string]struct{ owner, reported bool }{"owner": {owner: true}, "owner-reported": {true, true}, "caller": {}, "caller-reported": {reported: true}} {
		st := homeCanvas(now)
		w := &st.Repositories[0].Workspaces[2]
		tk := &w.Agents[0].Tasks[0]
		tk.State, tk.Reason = task.InputRequired, task.ReasonQuestion
		detail := service.Task{ID: tk.TaskID, Title: tk.Title, Provider: "claude", Generation: 1}
		if c.reported {
			tk.State, tk.Reason = task.Completed, ""
			detail.Report = &service.Report{Summary: "The path is fenced. 14 tests added, make check passes."}
		}
		detail.State, detail.Reason = tk.State, tk.Reason
		w.Chain[4].State, w.Chain[4].Reported = tk.State, c.reported
		st.Questions = []service.StatusQuestion{{ID: "db", TaskID: tk.TaskID, Mode: "form", Summary: "Which database should the demo use?", Escalated: c.owner, CreatedAt: now.Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)}}
		m := shapeAt(plugins, st, now)
		page := TaskPage{TaskDetail: service.TaskDetail{Task: detail, Page: &service.PageFacts{Waits: st.TaskWaits()}}, RawState: detail.State, ReadAt: now.UTC().Format(time.RFC3339), Now: []service.StatusLine{}}
		page.State = display.TaskState(detail.State, detail.Reason, false)
		page.decide(plugins)
		m.Detail = page
		out[name] = m
	}
	return out
}

// TestHomeFixture writes the shaped Home canvas and the row-states model
// for the render scripts (home-render.cjs) and the iOS screenshots when
// CUEJACK_HOME_FIXTURE names a directory. It always checks that the
// canvas shapes into the design's cards.
func TestHomeFixture(t *testing.T) {
	now := time.Now()
	m := shapeAt(plugins, homeCanvas(now), now)
	m.Settings.MachineNames = map[string]string{"mch_self": "Mac mini", "m_mbp": "MacBook Pro"}
	shapeMachines(plugins, &m, "mch_self", now)
	cards := homeCards(t, m)
	if c := cards["wsp_mod"]; c == nil || c.Round != "R3" || len(c.Rows) != 2 {
		t.Fatalf("mod-claims card %+v", c)
	}
	if c := cards["wsp_poc"]; c == nil || len(c.Rows) != 1 || c.Tasks != 41 {
		t.Fatalf("scratch directory card %+v", c)
	}
	if a, b := cards["wsp_audit"], cards["wsp_audit_b"]; a == nil || b == nil || a.Title != "audit-r4" || b.Title != "audit-r4-b" || !a.Dim || b.Dim {
		t.Fatalf("audit cards %+v / %+v", a, b)
	}
	for _, r := range m.Presentation.Repositories {
		for _, w := range r.Workspaces {
			if w.ID == "wsp_poc" && (r.Name != "cuejack" || w.Label != "c7-odd-tile") {
				t.Fatalf("scratch directory card in %q as %q", r.Name, w.Label)
			}
		}
	}
	if len(m.Machines) != 1 || m.Machines[0].Tree == nil {
		t.Fatalf("machines %+v", m.Machines)
	}
	dir := testenv.FixtureOption(t, "CUEJACK_HOME_FIXTURE")
	if dir == "" {
		return
	}
	states := shapeAt(plugins, ownerviewtest.Home(now), now)
	page := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: "task_m5", Title: "Save only what the server confirmed", State: "working", Provider: "claude", Generation: 1,
		LatestPlan: &plan.Snapshot{Total: 6, Completed: 4, InProgress: 1, Entries: []plan.Item{
			{Content: "Read the review findings", Status: "completed"}, {Content: "Fence the submit path", Status: "completed"},
			{Content: "Add the empty-field probe", Status: "completed"}, {Content: "Write the regressions", Status: "completed"},
			{Content: "Run the negative controls", Status: "in_progress"}, {Content: "Report", Status: "pending"}}}}},
		RawState: "working", Now: []service.StatusLine{
			{At: now.Add(-20 * time.Second).UTC().Format(time.RFC3339), Text: "Runs the form tests against both browsers"},
			{At: now.Add(-3 * time.Minute).UTC().Format(time.RFC3339), Text: "All 120 pass."},
			{At: now.Add(-5 * time.Minute).UTC().Format(time.RFC3339), Text: "Now the new tests, from the reviewer's empty-field probe"}}}
	page.State = "working"
	page.ReadAt = now.UTC().Format(time.RFC3339)
	page.decide(plugins)
	asked := questionPages(now)
	pages, err := json.Marshal(asked)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/question-pages.json", pages, 0o600); err != nil {
		t.Fatal(err)
	}
	// The iOS app's synthetic preview (ListsPreview): each machine's view
	// as rc.View has it, from the same shaping.
	view := func(p *ownerview.Presentation, st service.Status) map[string]any {
		approvals := st.Approvals
		if approvals == nil {
			approvals = []service.StatusApproval{}
		}
		questions := append([]service.StatusQuestion{}, st.Questions...)
		needs := []map[string]string{}
		for _, n := range attention.Needs(st) {
			needs = append(needs, map[string]string{"kind": n.Kind, "id": n.ID, "face": n.Face()})
		}
		return map[string]any{"epoch": "e", "revision": "r", "generatedAt": now.UTC().Format(time.RFC3339), "device": "Synthetic phone", "deviceId": "dev",
			"agentCount": p.AgentCount, "attention": st.Attention, "approvals": approvals, "needs": needs, "questions": questions, "devices": []any{}, "notCovered": []string{},
			"repositories": p.Repositories, "other": p.Other, "connected": p.Connected, "connectedHidden": 0, "tables": []any{}, "connections": []any{}, "complete": st.Complete}
	}
	remote := *homeCanvas(now).Machines[0].View
	ios := map[string]any{"machines": []map[string]any{{"name": "Mac mini", "view": view(&m.Presentation, m.Status)}, {"name": "MacBook Pro", "view": view(m.Machines[0].Tree, remote)}}}
	// The card with the most tasks, with a long CJK title and a silent
	// row, for the iPhone capture home-cards-cjk.
	cjk := homeCanvas(now)
	for i, w := range cjk.Repositories[0].Workspaces {
		if w.ID == "wsp_poc" {
			w.Title = "审计第三步实验的记录证据与结论是否一致"
			a := &w.Agents[0].Tasks[0]
			a.Activity.At = now.Add(-15 * time.Minute).UTC().Format(time.RFC3339Nano)
			a.Now = &service.StatusLine{At: a.Activity.At, Text: a.Now.Text}
			cjk.Repositories[0].Workspaces[i] = w
		}
	}
	cjkShaped := shapeAt(plugins, cjk, now)
	iosCJK := map[string]any{"machines": []map[string]any{{"name": "Mac mini", "view": view(&cjkShaped.Presentation, cjk)}}}
	iosStates := map[string]any{"machines": []map[string]any{{"name": "Mac mini", "view": view(&states.Presentation, ownerviewtest.Home(now))}}}
	// The orbit: this Mac's executors were delegated by
	// its orchestrator, so they circle its logo; one was delegated by a
	// session without a directory. Each of the two lists also has a row
	// without an orbit, so home-render.cjs can check that they line up.
	orbit := homeCanvas(now)
	for _, w := range orbit.Repositories[0].Workspaces {
		for i := range w.Agents {
			if w.Agents[i].Kind == "executor" {
				w.Agents[i].Originator = "claude-cli-000474"
				if w.Agents[i].Handle == "codex-review-4e4e4e" {
					w.Agents[i].Originator = "claude-cli-3f3f3f"
				}
			}
		}
	}
	main, loose := &orbit.Repositories[0].Workspaces[0], &orbit.Repositories[1].Workspaces[0]
	main.Agents = append(main.Agents, service.StatusAgent{Handle: "claude-cli-4a4a4a", RecordedName: task.RecordedName{Name: "docs-chat", Source: "user"}, Kind: "session", Harness: "claude", Status: "idle"})
	loose.Agents = append([]service.StatusAgent{{Handle: "claude-cli-3f3f3f", RecordedName: task.RecordedName{Name: "audit-lead", Source: "user"}, Kind: "session", Harness: "codex", Status: "idle"}}, loose.Agents...)
	orbitShaped := shapeAt(plugins, orbit, now)
	orbitShaped.Settings.MachineNames = m.Settings.MachineNames
	shapeMachines(plugins, &orbitShaped, "mch_self", now)
	taskView := map[string]any{"taskId": page.ID, "title": page.Title, "state": "working", "attemptId": "att", "generation": 1, "activity": []string{}, "now": page.Now, "latestPlan": page.LatestPlan, "page": ownerview.PageOf(plugins, page.TaskDetail)}
	// The models' times are ages from now; the render pins its page clock
	// to the same instant (clock.json), so an age does not depend on when
	// the page runs.
	clock := map[string]any{"now": now.UTC().Format(time.RFC3339Nano)}
	// A task that reported and still asks the owner: Home and its page.
	reported := asked["owner-reported"]
	d := reported.Detail.(TaskPage)
	iosReported := map[string]any{"machines": []map[string]any{{"name": "Mac mini", "view": view(&reported.Presentation, reported.Status)}}}
	reportedView := map[string]any{"taskId": d.ID, "title": d.Title, "state": d.RawState, "attemptId": "att", "generation": 1, "activity": []string{}, "report": d.Report, "page": ownerview.PageOf(plugins, d.TaskDetail)}
	files := map[string]any{"ios-reported.json": iosReported, "ios-task-reported.json": reportedView, "home.json": m, "states.json": states, "task.json": page, "ios-home.json": ios, "ios-states.json": iosStates, "ios-home-cjk.json": iosCJK, "ios-task.json": taskView, "clock.json": clock, "orbit.json": orbitShaped}
	for name, v := range peerCutScenes(t, now) {
		files["peer-"+name+".json"] = v
	}
	for name, v := range files {
		raw, err := json.MarshalIndent(v, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/"+name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// longChain is n chain links made by link, oldest first.
func longChain(n int, link func(i int) service.StatusLink) []service.StatusLink {
	out := make([]service.StatusLink, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, link(i))
	}
	return out
}

func homeCards(t *testing.T, m Model) map[string]*ownerview.BranchCard {
	t.Helper()
	out := map[string]*ownerview.BranchCard{}
	for _, r := range m.Presentation.Repositories {
		for _, w := range r.Workspaces {
			out[w.ID] = w.Card
		}
	}
	return out
}
