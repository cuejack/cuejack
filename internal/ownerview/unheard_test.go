package ownerview

import (
	"reflect"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// The place, the sign and the words of a session that Cuejack cannot verify.
// Each row is one whose process is gone and that is silent for a day, but for
// what the case sets.
func TestPresentationUnheardSessions(t *testing.T) {
	const seen = "2026-12-20T08:00:00Z"
	tasks := func(t service.StatusTask) func(*service.StatusAgent) {
		return func(a *service.StatusAgent) { a.Tasks = []service.StatusTask{t} }
	}
	// quiet has no process evidence, as a Codex thread that is not loaded.
	quiet := func(also func(*service.StatusAgent)) func(*service.StatusAgent) {
		return func(a *service.StatusAgent) {
			a.ProcessGone = false
			also(a)
		}
	}
	nothing := func(*service.StatusAgent) {}
	day, sign := &Unheard{Since: seen, Day: true}, func(line string) *Unheard { return &Unheard{Sign: true, Line: line, Since: seen} }
	for name, c := range map[string]struct {
		set   func(*service.StatusAgent)
		stale bool
		want  string // the shown status with its place, "" for no row
		says  *Unheard
	}{
		"gone for a day":         {set: nothing},
		"gone now":               {set: func(a *service.StatusAgent) { a.DaySilent = false }, want: "unverifiable folded hide", says: &Unheard{Line: "its process is gone"}},
		"silent for a day":       {set: quiet(nothing), want: "unverifiable folded hide", says: day},
		"silent for an hour":     {set: quiet(func(a *service.StatusAgent) { a.DaySilent = false }), want: "unverifiable", says: &Unheard{Since: seen}},
		"ended task":             {set: quiet(tasks(service.StatusTask{TaskID: "t", State: "completed"})), want: "unverifiable folded hide", says: day},
		"open tasks":             {set: func(a *service.StatusAgent) { a.OpenTasks = 2 }, want: "unverifiable", says: sign("2 open tasks")},
		"open task, no evidence": {set: quiet(tasks(service.StatusTask{TaskID: "t", State: "working"})), want: "unverifiable", says: sign("1 open task")},
		"uncertain task":         {set: tasks(service.StatusTask{TaskID: "t", State: "unknown"}), want: "unverifiable", says: sign("1 open task")},
		// Its row says the need itself.
		"unresolved result": {set: tasks(service.StatusTask{TaskID: "t", State: "completed", Unresolved: true}), want: "unverifiable", says: sign("")},
		"waiting message":   {set: quiet(func(a *service.StatusAgent) { a.WaitingMessages = 1 }), want: "unverifiable", says: sign("1 message waits")},
		"work and messages": {set: func(a *service.StatusAgent) { a.OpenTasks, a.WaitingMessages = 1, 3 }, want: "unverifiable",
			says: sign("1 open task · 3 messages wait")},
		"work not known":    {set: quiet(func(a *service.StatusAgent) { a.WorkUnknown = true }), want: "unverifiable", says: sign("its work is not known")},
		"permission prompt": {set: prompted(harness.Prompt{ID: "p", Title: "Run ls?"}), want: "waiting-on-user"},
		"question":          {set: prompted(harness.Prompt{ID: "q", Kind: harness.QuestionPrompt, Title: "Region?"}), want: "waiting-on-user"},
		"live":              {set: func(a *service.StatusAgent) { a.Status, a.ProcessGone, a.DaySilent = "idle", false, false }, want: "idle"},
		"released":          {set: func(a *service.StatusAgent) { a.Status, a.ProcessGone, a.DaySilent = "stopped", false, false }, want: "stopped folded hide"},
		// A stopped session keeps its place whatever waits for it.
		"released with work": {set: func(a *service.StatusAgent) {
			a.Status, a.ProcessGone, a.DaySilent, a.OpenTasks = "stopped", false, false, 1
		}, want: "stopped folded"},
		"dormant with a message":        {set: quiet(func(a *service.StatusAgent) { a.Dormant, a.WaitingMessages = true, 1 }), want: "unverifiable", says: sign("1 message waits")},
		"dormant with a message, stale": {set: quiet(func(a *service.StatusAgent) { a.Dormant, a.WaitingMessages = true, 1 }), stale: true, want: "unverifiable", says: sign("1 message waits")},
		"dormant with a need": {set: quiet(func(a *service.StatusAgent) {
			a.Dormant, a.Tasks = true, []service.StatusTask{{TaskID: "t", State: "completed", Unresolved: true}}
		}), want: "unverifiable", says: sign("")},
		"load with no session": {set: quiet(func(a *service.StatusAgent) { a.Unbound = true }), want: "unverifiable"},
		// Not seen now is not gone, but it is still silent.
		"stale paired machine":             {set: nothing, stale: true, want: "unverifiable folded hide", says: day},
		"stale paired machine, an hour":    {set: func(a *service.StatusAgent) { a.DaySilent = false }, stale: true, want: "unverifiable", says: &Unheard{Since: seen}},
		"paired machine with a silent one": {set: quiet(nothing), stale: true, want: "unverifiable folded hide", says: day},
		// The owner hid it: only a folded row stays away, whatever came first.
		"hidden":                 {set: quiet(func(a *service.StatusAgent) { a.Hidden = true })},
		"hidden, stale":          {set: quiet(func(a *service.StatusAgent) { a.Hidden = true }), stale: true},
		"hidden, open task":      {set: quiet(func(a *service.StatusAgent) { a.Hidden, a.OpenTasks = true, 1 }), want: "unverifiable", says: sign("1 open task")},
		"hidden, message":        {set: quiet(func(a *service.StatusAgent) { a.Hidden, a.WaitingMessages = true, 1 }), want: "unverifiable", says: sign("1 message waits")},
		"hidden, work not known": {set: quiet(func(a *service.StatusAgent) { a.Hidden, a.WorkUnknown = true, true }), want: "unverifiable", says: sign("its work is not known")},
		"hidden, prompt":         {set: func(a *service.StatusAgent) { prompted(harness.Prompt{ID: "p", Title: "Run ls?"})(a); a.Hidden = true }, want: "waiting-on-user"},
		"hidden, live": {set: func(a *service.StatusAgent) {
			a.Hidden, a.Status, a.ProcessGone, a.DaySilent = true, "idle", false, false
		}, want: "idle"},
		"hidden, silent for an hour": {set: quiet(func(a *service.StatusAgent) { a.Hidden, a.DaySilent = true, false }), want: "unverifiable", says: &Unheard{Since: seen}},
	} {
		t.Run(name, func(t *testing.T) {
			agent := service.StatusAgent{Handle: "s", Kind: "session", Status: "unverifiable", Why: "Its process is gone.", ProcessGone: true, DaySilent: true, LastSeen: seen}
			c.set(&agent)
			s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{
				Kind: "local", Lobby: true, Path: "/w", Agents: []service.StatusAgent{agent}}}}}}
			v := ShapeAt(plugins, s, !c.stale, time.Now())
			rows := v.Presentation.Repositories[0].Workspaces[0].Agents
			if c.want == "" {
				if len(rows) != 0 || len(v.Presentation.Other) != 0 {
					t.Fatalf("still listed: %+v", rows)
				}
				return
			}
			if len(rows) != 1 || len(v.Presentation.Other) != 1 {
				t.Fatalf("rows = %+v", rows)
			}
			a := rows[0]
			got := a.Status
			if a.Folded {
				got += " folded"
			}
			if a.Hide {
				got += " hide"
			}
			if got != c.want || !reflect.DeepEqual(a.Unheard, c.says) || a.Why != agent.Why || a.DisplayState != agent.Status {
				t.Fatalf("%q display %q says %+v why %q", got, a.DisplayState, a.Unheard, a.Why)
			}
		})
	}
}

// prompted is a session that waits on its user, as the status says it.
func prompted(p harness.Prompt) func(*service.StatusAgent) {
	return func(a *service.StatusAgent) {
		a.Status, a.Why, a.Prompts = "waiting-on-user", p.Title, []harness.Prompt{p}
	}
}
