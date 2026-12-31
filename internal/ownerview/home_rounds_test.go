package ownerview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// roundsStatus is this case:
// two directory workspaces on one folder with one title, the first with
// its only task cancelled and its executor idle, the second running; and a
// card of 41 tasks, 24 in the chain and 17 left out.
func roundsStatus(now time.Time) service.Status {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	exec := func(handle, status string, tasks ...service.StatusTask) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: "executor", Harness: "codex", Profile: "review", Status: status, Tasks: tasks}
	}
	long := []service.StatusLink{}
	for i := 0; i < 23; i++ {
		long = append(long, service.StatusLink{TaskID: fmt.Sprintf("p%d", i), Title: "PoC step", State: "completed", Reported: true, UpdatedAt: at(time.Hour)})
	}
	long = append(long, service.StatusLink{TaskID: "p23", Title: "PoC 24", State: "working"})
	return service.Status{Repositories: []service.StatusRepository{{Repository: "/Users/owner/vision/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
		{Kind: service.WorkspaceDirectory, ID: "wsp_a", Name: "audit-r4", Title: "audit-r4", Seq: 1, State: "ready", AtRest: true, Path: "/x/vision-demo/audit-r4",
			Chain:  []service.StatusLink{{TaskID: "a1", Title: "Audit", State: "canceled", UpdatedAt: at(5 * time.Minute)}},
			Agents: []service.StatusAgent{exec("codex-review-000112", "idle", service.StatusTask{TaskID: "a1", State: "canceled"})}},
		{Kind: service.WorkspaceDirectory, ID: "wsp_b", Name: "audit-r4-b", Title: "audit-r4", Seq: 2, State: "ready", Path: "/x/vision-demo/audit-r4",
			Chain:  []service.StatusLink{{TaskID: "b1", Title: "Audit again", State: "working"}},
			Agents: []service.StatusAgent{exec("codex-review-aa11bb", "working", service.StatusTask{TaskID: "b1", State: "working", CreatedAt: at(time.Minute), UpdatedAt: at(0)})}},
		{Kind: service.WorkspaceDirectory, ID: "wsp_p", Name: "demo16-record", Title: "c7-odd-tile", Seq: 3, State: "ready", Path: "/tmp/demos/c7-odd-tile",
			Chain: long, ChainMore: 17,
			Agents: []service.StatusAgent{exec("claude-impl-000276", "working", service.StatusTask{TaskID: "p23", State: "working", CreatedAt: at(32 * time.Minute), UpdatedAt: at(8 * time.Minute)})}},
	}}}}
}

func TestHomeCardCountsTasks(t *testing.T) {
	now := time.Date(2026, 11, 20, 3, 27, 0, 0, time.UTC)
	cards := homeCards(t, ShapeAt(plugins, roundsStatus(now), true, now))
	if c := cards["wsp_p"]; c.Tasks != 41 || len(c.Chain) != 24 {
		t.Fatalf("long card tasks %d chain %d", c.Tasks, len(c.Chain))
	}
	if c := cards["wsp_a"]; c.Tasks != 1 {
		t.Fatalf("short card tasks %d", c.Tasks)
	}
}

func TestHomeCardTitleOnClash(t *testing.T) {
	now := time.Date(2026, 11, 20, 3, 27, 0, 0, time.UTC)
	titles := func(s service.Status) []string {
		t.Helper()
		cards := homeCards(t, ShapeAt(plugins, s, true, now))
		out := []string{cards["wsp_a"].Title, cards["wsp_b"].Title, cards["wsp_p"].Title}
		if out[0] == out[1] || out[0] == out[2] || out[1] == out[2] {
			t.Fatalf("titles not unique: %q", out)
		}
		return out
	}
	if got := titles(roundsStatus(now)); strings.Join(got, "|") != "audit-r4|audit-r4-b|c7-odd-tile" {
		t.Fatalf("titles %q", got)
	}
	// A third card's own label is the second card's name.
	s := roundsStatus(now)
	s.Repositories[0].Workspaces[2].Title = "audit-r4-b"
	if got := titles(s); strings.Join(got, "|") != "audit-r4|audit-r4 · 2|audit-r4-b" {
		t.Fatalf("reserved label: %q", got)
	}
	// A closed workspace and a newer one of the same name,
	// recorded in one minute.
	s = roundsStatus(now)
	s.Repositories[0].Workspaces[1].Name = "audit-r4"
	if got := titles(s); strings.Join(got, "|") != "audit-r4|audit-r4 · 2|c7-odd-tile" {
		t.Fatalf("same names: %q", got)
	}
	// The number skips a title another card has.
	s.Repositories[0].Workspaces[2].Title = "audit-r4 · 2"
	if got := titles(s); strings.Join(got, "|") != "audit-r4|audit-r4 · 3|audit-r4 · 2" {
		t.Fatalf("taken number: %q", got)
	}
}

// A fitted view that cut the task needing the owner and its executor keeps
// the card normal: rest comes from the status, not from what survived the
// cut.
func TestHomeCardAtRest(t *testing.T) {
	now := time.Date(2026, 11, 20, 3, 27, 0, 0, time.UTC)
	cards := homeCards(t, ShapeAt(plugins, roundsStatus(now), true, now))
	if !cards["wsp_a"].Dim || cards["wsp_b"].Dim || cards["wsp_p"].Dim {
		t.Fatalf("dim a %v b %v p %v", cards["wsp_a"].Dim, cards["wsp_b"].Dim, cards["wsp_p"].Dim)
	}
	held := roundsStatus(now)
	held.Repositories[0].Workspaces[0].Finished = "s_1"
	if c := homeCards(t, ShapeAt(plugins, held, true, now))["wsp_a"]; c.Finished != "s_1" {
		t.Errorf("a card at rest is finished for %q", c.Finished)
	}
	for name, change := range map[string]func(w *service.StatusWorkspace){
		"not at rest": func(w *service.StatusWorkspace) { w.AtRest = false },
		"a row":       func(w *service.StatusWorkspace) { w.Agents[0].Tasks[0].State = "working" },
		"kept":        func(w *service.StatusWorkspace) { w.Kind, w.State = service.WorkspaceWorktree, "kept" },
	} {
		s := roundsStatus(now)
		s.Repositories[0].Workspaces[0].Finished = "s_1"
		change(&s.Repositories[0].Workspaces[0])
		if c := homeCards(t, ShapeAt(plugins, s, true, now))["wsp_a"]; c.Dim || c.Finished != "" {
			t.Errorf("%s: still at rest: dim %t, finished %q", name, c.Dim, c.Finished)
		}
	}
	// The old task needs the owner; 24 newer ones were
	// cancelled. The status says not at rest; the fit cuts the task, then
	// its executor.
	s := roundsStatus(now)
	w := &s.Repositories[0].Workspaces[0]
	w.AtRest, w.ChainMore = false, 1
	w.Chain = nil
	for i := 0; i < 24; i++ {
		w.Chain = append(w.Chain, service.StatusLink{TaskID: fmt.Sprintf("c%d", i), Title: "Cancelled", State: "canceled"})
	}
	w.Agents[0].Tasks = []service.StatusTask{{TaskID: "old", State: "input-required", Reason: "owner-resolution", Unresolved: true}}
	if c := homeCards(t, ShapeAt(plugins, s, true, now))["wsp_a"]; c.Dim || len(c.Rows) != 1 {
		t.Fatalf("full view: dim %v rows %d", c.Dim, len(c.Rows))
	}
	w.Agents[0].Tasks = nil
	if c := homeCards(t, ShapeAt(plugins, s, true, now))["wsp_a"]; c.Dim {
		t.Fatal("the cut task's card is dimmed")
	}
	w.Agents = nil
	if c := homeCards(t, ShapeAt(plugins, s, true, now))["wsp_a"]; c.Dim {
		t.Fatal("the cut executor's card is dimmed")
	}
}
