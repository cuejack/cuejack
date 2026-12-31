package ownerview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func homeCards(t *testing.T, m View) map[string]*BranchCard {
	t.Helper()
	out := map[string]*BranchCard{}
	for _, r := range m.Presentation.Repositories {
		for _, w := range r.Workspaces {
			out[w.ID] = w.Card
		}
	}
	return out
}

func TestHomeBranchCard(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	c := homeCards(t, ShapeAt(plugins, ownerviewtest.Home(now), true, now))["wsp_1"]
	if c == nil {
		t.Fatal("no card")
	}
	var faces, rounds []string
	for _, l := range c.Chain {
		faces, rounds = append(faces, l.Card.Face), append(rounds, l.Round)
	}
	if strings.Join(faces, ",") != "ok,nogo,ok,nogo,working,queued" || strings.Join(rounds, ",") != "R1,,R2,,R3," || c.Round != "R3" {
		t.Fatalf("chain %v rounds %v card round %q", faces, rounds, c.Round)
	}
	if len(c.Rows) != 2 || c.Rows[0].TaskID != "t5" || c.Rows[1].TaskID != "t6" {
		t.Fatalf("rows %+v", c.Rows)
	}
	// Times are timestamps: the clients run the clock.
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	work, wait := c.Rows[0], c.Rows[1]
	if work.Kind != RowWorking || work.Line != "Runs the form tests against both browsers" || work.Clock != ClockLive || work.ClockAt != at(time.Minute) ||
		work.StartedAt != at(14*time.Minute) || work.Role != "impl" || work.Model != "opus 5.5" {
		t.Fatalf("working row %+v", work)
	}
	if wait.Kind != RowWaits || wait.Line != "Starts when impl reports" || wait.Clock != ClockAge || wait.ClockAt != at(14*time.Minute) ||
		wait.StartedAt != "" || wait.Role != "review" {
		t.Fatalf("waiting row %+v", wait)
	}
	if c.Needs != 0 || c.Chain[0].At != at(4*time.Minute) || c.Chain[4].At != "" {
		t.Fatalf("card needs %d chain %+v", c.Needs, c.Chain)
	}
}

func TestHomeRowStates(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	c := homeCards(t, ShapeAt(plugins, ownerviewtest.Home(now), true, now))["wsp_2"]
	rows := map[string]TaskRow{}
	for _, r := range c.Rows {
		rows[r.TaskID] = r
	}
	if _, ok := rows["s7"]; ok || len(rows) != 8 {
		t.Fatalf("rows %+v", c.Rows)
	}
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	for id, want := range map[string]struct{ kind, line, clock, clockAt string }{
		"s1": {RowWorking, "Backend tests for card balances", ClockLive, at(12 * time.Minute)},
		"s2": {RowWaits, "Starting the session", ClockSeconds, at(8 * time.Second)},
		"s3": {RowNeedsYou, "Run npm install in web-store?", "", ""},
		"s4": {RowNeedsYou, "Keep claude.R60 text or replace it?", "", ""},
		"s5": {RowReported, "Report ready", ClockAge, at(2 * time.Minute)},
		"s6": {RowUnknown, "Status unknown", ClockAge, at(5 * time.Minute)},
		// An open ask is the row's wait, aged from askedAt.
		"s8": {RowWaits, "Asked", ClockAge, at(12 * time.Minute)},
		"s9": {RowWaits, "Turn ended without a report", ClockAge, at(3 * time.Minute)},
	} {
		r := rows[id]
		if r.Kind != want.kind || r.Line != want.line || r.Clock != want.clock || r.ClockAt != want.clockAt {
			t.Errorf("%s: %+v, want %+v", id, r, want)
		}
		face := map[string]string{"s1": FaceWorking, "s2": FaceResting, "s3": FaceApproval, "s4": FaceQuestion, "s5": FaceGo, "s6": FaceUncertain, "s8": FaceResting, "s9": FaceBack}[id]
		if r.Card == nil || r.Card.Face != face || r.Card.Harness != "claude" {
			t.Errorf("%s: card %+v, want %s", id, r.Card, face)
		}
	}
	if rows["s3"].Need.ID != "apr_1" || rows["s3"].Need.Action != "Review" || !rows["s3"].NeedsOwner() ||
		rows["s4"].Need.ID != "q_1" || rows["s4"].Need.Action != "Answer" || rows["s5"].Verdict != "GO" || rows["s6"].Need.Action != "Resolve" ||
		rows["s8"].LineAt != at(12*time.Minute) || rows["s8"].StartedAt != "" || rows["s8"].Need != nil || rows["s1"].LineAt != "" {
		t.Fatalf("row facts %+v", rows)
	}
	// A turn that ended with an open ask waits for the answer: no back.
	waits := service.StatusTask{TaskID: "a", State: "input-required", Reason: "no-report", AskedAt: at(time.Minute)}
	asked, _ := taskRow(service.StatusAgent{Kind: "executor"}, waits, homeFacts{})
	if card, _ := taskCard(plugins, service.StatusAgent{}, waits, waits.State, service.TaskWait{}); card.Face != FaceResting || asked.Line != "Asked" {
		t.Fatalf("an asked row %+v shows %+v", asked, card)
	}
	if c.Needs != 3 {
		t.Fatalf("card needs %d", c.Needs)
	}
	for _, r := range rows {
		if r.Role == "worker" || r.Role == "reviewer" {
			t.Fatalf("a built-in role word: %+v", r)
		}
	}
}

func TestHomeNoToolTitleFallback(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Workspaces: []service.StatusWorkspace{{
		Kind: service.WorkspaceWorktree, ID: "w", Name: "w", Path: "/r/w", Agents: []service.StatusAgent{{Handle: "e", Kind: "executor", Status: "working",
			Tasks: []service.StatusTask{{TaskID: "t", State: "working", CreatedAt: now.Format(time.RFC3339Nano), UpdatedAt: now.Format(time.RFC3339Nano),
				Activity: &service.StatusLine{At: now.Format(time.RFC3339Nano), Text: "tool: make PRIVATE_TOOL_ARGUMENT (in_progress)"}}}}}}}}}}
	c := homeCards(t, ShapeAt(plugins, s, true, now))["w"]
	if len(c.Rows) != 1 || c.Rows[0].Line != "Working" {
		t.Fatalf("rows %+v", c.Rows)
	}
}

// A directory workspace inside the main checkout keeps its branch card
// through the main-checkout fold, with its task row; one without tasks still
// folds into the main row.
func TestHomeDirectoryCardSurvivesMainFold(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339Nano)
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/repo/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
		{Kind: service.WorkspaceLocal, Path: "/repo", Branch: "main", InMain: ".", Agents: []service.StatusAgent{{Handle: "s", RecordedName: task.RecordedName{Name: "Orchestrator", Source: "user"}, Kind: "session", Status: "idle"}}},
		{Kind: service.WorkspaceDirectory, ID: "docs", Name: "docs", Path: "/repo/docs", InMain: "docs",
			Chain: []service.StatusLink{{TaskID: "t", Title: "Docs pass", State: "working", CreatedAt: ts, UpdatedAt: ts}},
			Agents: []service.StatusAgent{{Handle: "e", Kind: "executor", Profile: "writer", Status: "working",
				Tasks: []service.StatusTask{{TaskID: "t", Title: "Docs pass", State: "working", CreatedAt: ts, UpdatedAt: ts, Now: &service.StatusLine{At: ts, Text: "Writing the page"}}}}}},
		{Kind: service.WorkspaceDirectory, ID: "notes", Name: "notes", Path: "/repo/notes", InMain: "notes",
			Agents: []service.StatusAgent{{Handle: "n", RecordedName: task.RecordedName{Name: "Notes", Source: "user"}, Kind: "session", Status: "idle"}}},
	}}}}
	m := ShapeAt(plugins, s, true, now)
	c := homeCards(t, m)["docs"]
	if c == nil || len(c.Rows) != 1 || c.Rows[0].Line != "Writing the page" || len(c.Chain) != 1 {
		t.Fatalf("the docs card %+v", c)
	}
	if _, ok := homeCards(t, m)["notes"]; ok {
		t.Fatal("a directory without tasks did not fold into main")
	}
}

// The cut ends at a worker or at a review.
func TestHomeTruncatedRound(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339Nano)
	// 2*n tasks: worker i, then a review with verdict NOGO; the last review waits.
	chain := func(n, keep int) service.StatusWorkspace {
		var all []service.StatusLink
		for i := 0; i < n; i++ {
			all = append(all, service.StatusLink{TaskID: fmt.Sprintf("w%d", i), Title: "work", State: "completed", Reported: true, CreatedAt: ts, UpdatedAt: ts},
				service.StatusLink{TaskID: fmt.Sprintf("r%d", i), Title: "review", State: "completed", Reported: true, Verdict: "NOGO", CreatedAt: ts, UpdatedAt: ts})
		}
		all[len(all)-1] = service.StatusLink{TaskID: "rlast", Title: "review", State: "submitted", CreatedAt: ts, UpdatedAt: ts}
		cut := len(all) - keep
		before := 0
		for _, l := range all[:cut] {
			if l.Verdict != "" {
				before++
			}
		}
		return service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "w", Name: "w", Path: "/r/w", Chain: all[cut:], ChainMore: cut, ChainVerdicts: before, Rounds: n - 1}
	}
	for _, tc := range []struct {
		name      string
		n, keep   int
		first     string
		firstDone string
	}{
		// 26 tasks, 24 kept: the cut ends at a review, so the first kept
		// worker opens round 2.
		{"cut after a review", 13, 24, "R2", "w1"},
		// 25 kept of 26: the cut ends at a worker; the first kept review
		// is in round 1, and the next worker opens round 2.
		{"cut after a worker", 13, 25, "R1", "r0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Workspaces: []service.StatusWorkspace{chain(tc.n, tc.keep)}}}}
			c := homeCards(t, ShapeAt(plugins, s, true, now))["w"]
			if c.Chain[0].TaskID != tc.firstDone || c.Chain[0].Round != tc.first || c.Round != "R13" {
				t.Fatalf("first %+v card round %q", c.Chain[0], c.Round)
			}
			for i, l := range c.Chain {
				if strings.HasPrefix(l.TaskID, "w") {
					want := fmt.Sprintf("R%s", strings.TrimPrefix(l.TaskID, "w"))
					var k int
					fmt.Sscanf(want, "R%d", &k)
					if l.Round != fmt.Sprintf("R%d", k+1) {
						t.Fatalf("link %d %+v: want R%d", i, l, k+1)
					}
				}
			}
		})
	}
}

// A row has one line: the fields of an approval's detail share it.
func TestHomeApprovalRowHasOneLine(t *testing.T) {
	s := service.Status{Approvals: []service.StatusApproval{{ID: "apr_1", TaskID: "a", Detail: "command: ls\ncwd: /w"}}}
	f := newHomeFacts(plugins, s, time.Now())
	f.waits = s.TaskWaits()
	r, ok := taskRow(service.StatusAgent{Handle: "x", Kind: "executor"}, service.StatusTask{TaskID: "a", State: "input-required", Reason: "approval"}, f)
	if !ok || r.Line != "command: ls · cwd: /w" {
		t.Fatalf("%+v", r)
	}
}

func TestHomeAskKeepsOwnerWaits(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	asked := now.Add(-5 * time.Minute).Format(time.RFC3339Nano)
	f := newHomeFacts(plugins, service.Status{}, now)
	a := service.StatusAgent{Handle: "x", Kind: "executor", Profile: "impl"}
	for _, c := range []struct {
		t    service.StatusTask
		kind string
	}{
		{service.StatusTask{TaskID: "w", State: "working", AskedAt: asked}, RowWaits},
		{service.StatusTask{TaskID: "n", State: "input-required · no report", Reason: "no-report", AskedAt: asked}, RowWaits},
		{service.StatusTask{TaskID: "a", State: "input-required", Reason: "approval", AskedAt: asked}, RowNeedsYou},
		{service.StatusTask{TaskID: "q", State: "input-required", Reason: "question", AskedAt: asked}, RowNeedsYou},
		{service.StatusTask{TaskID: "u", State: "input-required", Reason: "owner-resolution", Unresolved: true, AskedAt: asked}, RowUnknown},
	} {
		r, ok := taskRow(a, c.t, f)
		if !ok || r.Kind != c.kind || (c.kind == RowWaits) != (r.LineAt == asked && r.Line == "Asked") {
			t.Errorf("%s: %+v", c.t.TaskID, r)
		}
	}
}

// A canceled task is a link that says so: the evidence a client burns
// the card of the row that leaves on; another end without a report is not.
func TestHomeChainCanceled(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339Nano)
	link := func(id, state string) service.StatusLink {
		return service.StatusLink{TaskID: id, Title: id, State: state, CreatedAt: ts, UpdatedAt: ts}
	}
	ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "w", Name: "w", Path: "/r/w",
		Chain: []service.StatusLink{link("c", "canceled"), link("f", "failed"), link("r", "rejected"), link("k", "working")}}
	c := homeCard(ws, newHomeFacts(plugins, service.Status{}, now))
	var got []string
	for _, l := range c.Chain {
		got = append(got, fmt.Sprintf("%s:%s:%v", l.TaskID, l.Card.State, l.Canceled))
	}
	if strings.Join(got, ",") != "c:canceled:true,f:fail:false,r:canceled:false,k:live:false" {
		t.Fatalf("chain %v", got)
	}
}
