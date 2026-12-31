package ownerview

import (
	"cmp"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Home: each worktree or directory workspace is a branch card. The card and its rows are facts from the
// snapshot, computed on read; both ends render them.

// Row clocks: what a client shows from ClockAt on its own minute timer. live:
// since the last activity, "now" under a minute, "silent Nm" from 10 minutes
// without activity (the clients run the clock, the page's and the app's
// copies use the same 10 minutes); age: since ClockAt; seconds: like age, in
// seconds under a minute.
const (
	ClockLive    = "live"
	ClockAge     = "age"
	ClockSeconds = "seconds"
)

// BranchCard is one workspace's card: its chain, its review round and the
// rows of the tasks that run, wait or need the owner.
type BranchCard struct {
	Chain []ChainLink `json:"chain"`
	// ChainMore counts the older tasks the chain leaves out.
	ChainMore int `json:"chainMore,omitempty"`
	// Round is the review round, "R3"; empty before the first verdict.
	Round string `json:"round,omitempty"`
	// Title is the card's name, unique in its project: the workspace's label,
	// its name when another card has the same label, or the label with " · N"
	// when that name is taken too. The full path stays in the tooltip.
	Title string `json:"title"`
	// Tasks counts every task of the workspace (the chain and ChainMore).
	Tasks int `json:"tasks"`
	// Dim marks a card at rest: the status's atRest (read from every task
	// before any cut), no row, and not a kept worktree. It is drawn as a
	// dimmed agent row is.
	Dim bool `json:"dim,omitempty"`
	// Finished is the session that holds a card at rest with no open task
	// (StatusWorkspace.Finished): Home folds it under that session, or without
	// a name for service.FinishedUnlisted.
	Finished string `json:"finished,omitempty"`
	// Needs counts its rows that need the owner (the badge). Without it,
	// a client shows the liveness of its working rows: a silent one's,
	// else the newest one's.
	Needs int       `json:"needs,omitempty"`
	Rows  []TaskRow `json:"rows"`
}

// ChainLink is one task of a card's chain, oldest first: the
// round it opens ("R2" on the first task of a round after a verdict),
// its title, label and verdict, and when it last changed, for its age on
// the task page.
type ChainLink struct {
	TaskID  string `json:"taskId"`
	Round   string `json:"round,omitempty"`
	Title   string `json:"title"`
	Role    string `json:"role,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	At      string `json:"at,omitempty"`
	// Canceled marks a task whose state is canceled: the evidence a
	// client needs to burn the card of the row that leaves.
	Canceled bool `json:"canceled,omitempty"`
	// Card is its small card (linkCard).
	Card TaskCard `json:"card"`
}

// Row kinds.
const (
	RowWorking  = "working"
	RowWaits    = "waits"
	RowNeedsYou = "needs-you"
	RowReported = "reported"
	RowUnknown  = "unknown"
)

// TaskRow is one task row of a card, its title in the workspace's agents by
// TaskID: Role is its executor's profile (else its harness); Line is its
// current activity, its wait or what it asks. Clock and ClockAt are its
// liveness or the age of its wait, StartedAt its start, for the elapsed time
// of the task page (the card row shows the nickname and the line only):
// timestamps, so a client's clock moves them without a new snapshot.
type TaskRow struct {
	TaskID  string `json:"taskId"`
	Handle  string `json:"handle"`
	Harness string `json:"harness,omitempty"`
	Role    string `json:"role"`
	// Nickname is the nickname of the task's executor, from its handle; empty
	// for a row whose agent is not an executor. Display only.
	Nickname string `json:"nickname,omitempty"`
	Model    string `json:"model,omitempty"`
	Kind     string `json:"kind"`
	Line     string `json:"line"`
	// LineAt is the time Line's age counts from: the client shows
	// "Line 12m ago" on its own clock (an open ask).
	LineAt    string `json:"lineAt,omitempty"`
	Clock     string `json:"clock,omitempty"`
	ClockAt   string `json:"clockAt,omitempty"`
	StartedAt string `json:"startedAt,omitempty"`
	Verdict   string `json:"verdict,omitempty"`
	// Need is what the task waits for, beside its card.
	Need *TaskNeed `json:"need,omitempty"`
	// Swarm is, on a swarm member's task, its parent task: the page shows
	// the member in its swarm's row, not as a row of its own.
	Swarm string `json:"swarm,omitempty"`
	// Queued marks a task the service has queued: its state is submitted
	// (a workspace wait included), read before the display words; Waits
	// also holds starting, asked and other waits.
	Queued bool `json:"queued,omitempty"`
	// Card is the row's card; a swarm member's row has none, its member has
	// it (MemberPresentation).
	Card *TaskCard `json:"card,omitempty"`
	// Finalizer marks a swarm member's task whose member hands in the
	// swarm's result (SwarmMember.Finalizer, the same read), for the
	// island card; the pages read the roster, so it is not sent.
	Finalizer bool `json:"-"`
	// Title is the task's title, for the island's one-card play; the pages
	// have it from the workspace's agents.
	Title string `json:"-"`
}

// swarmParents is the set of the parents of the swarms w shows.
func swarmParents(w service.StatusWorkspace) map[string]bool {
	out := map[string]bool{}
	for _, s := range w.Swarms {
		out[s.TaskID] = true
	}
	return out
}

// finalizers are the tasks of the shown swarms' finalizers.
func finalizers(w service.StatusWorkspace) map[string]bool {
	out := map[string]bool{}
	for _, s := range w.Swarms {
		for _, m := range s.Members {
			if m.Finalizer && m.TaskID != "" {
				out[m.TaskID] = true
			}
		}
	}
	return out
}

// swarmRows are the task rows of the members of the swarms w shows, with
// or without a card.
func swarmRows(w service.StatusWorkspace, f homeFacts) []TaskRow {
	swarms, fin := swarmParents(w), finalizers(w)
	var out []TaskRow
	for _, a := range w.Agents {
		for _, t := range a.Tasks {
			if !swarms[t.Swarm] {
				continue
			}
			if row, ok := taskRow(a, t, f); ok {
				row.Finalizer = fin[t.TaskID]
				out = append(out, row)
			}
		}
	}
	return out
}

// roleOf is an agent's label from owner configuration: its profile, else
// its harness; never a built-in role word.
func roleOf(plugins *harness.Registry, a service.StatusAgent) string {
	if a.Profile != "" {
		return a.Profile
	}
	return plugins.DisplayName(a.Harness)
}

// homeFacts are the snapshot facts a card needs beyond its workspace.
type homeFacts struct {
	roles map[string]string // task id -> its agent's role label
	// states are the tasks' service states, read before the display words;
	// waits is the request that each waits by (service.Status.TaskWaits).
	states  map[string]string
	waits   map[string]service.TaskWait
	now     time.Time
	plugins *harness.Registry
}

func newHomeFacts(plugins *harness.Registry, s service.Status, now time.Time) homeFacts {
	f := homeFacts{roles: map[string]string{}, now: now, plugins: plugins}
	for _, r := range s.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				for _, t := range a.Tasks {
					f.roles[t.TaskID] = roleOf(plugins, a)
				}
			}
		}
	}
	return f
}

// homeCard is a worktree's or directory workspace's card; nil for a
// local directory.
func homeCard(w service.StatusWorkspace, f homeFacts) *BranchCard {
	if w.Kind != service.WorkspaceWorktree && w.Kind != service.WorkspaceDirectory {
		return nil
	}
	c := &BranchCard{Chain: []ChainLink{}, Rows: []TaskRow{}, ChainMore: w.ChainMore}
	// Labels count the verdicts of the tasks the chain leaves out too
	// (the status's chainVerdicts), so a cut chain keeps its rounds.
	verdicts, openAfter := w.ChainVerdicts, false
	round := verdicts + 1
	listed := map[string]*TaskCard{}
	for _, a := range w.Agents {
		for _, t := range a.Tasks {
			card, _ := taskCard(f.plugins, a, t, f.states[t.TaskID], f.waits[t.TaskID])
			listed[t.TaskID] = &card
		}
	}
	for _, s := range presentSwarms(f.plugins, w, f.waits) {
		listed[s.TaskID] = s.linkOf()
	}
	for i, l := range w.Chain {
		link := ChainLink{TaskID: l.TaskID, Title: l.Title, Role: l.Profile, Verdict: l.Verdict, Canceled: l.State == task.Canceled, Card: linkCard(l, listed[l.TaskID])}
		if i == 0 || verdicts+1 != round {
			round = verdicts + 1
			link.Round = fmt.Sprintf("R%d", round)
		}
		if !openLink(l) {
			link.At = l.UpdatedAt
		}
		if l.Verdict != "" {
			verdicts++
			openAfter = false
		} else if openLink(l) {
			openAfter = true
		}
		c.Chain = append(c.Chain, link)
	}
	// The round in progress: the reports with a verdict, one more while
	// work runs or waits after the last of them.
	if w.Rounds > 0 {
		n := w.Rounds
		if openAfter {
			n++
		}
		c.Round = fmt.Sprintf("R%d", n)
	}
	swarms := swarmParents(w)
	for _, a := range w.Agents {
		for _, t := range a.Tasks {
			if swarms[t.Swarm] {
				continue
			}
			row, ok := taskRow(a, t, f)
			if !ok {
				continue
			}
			if row.NeedsOwner() {
				c.Needs++
			}
			row.Card = listed[t.TaskID]
			c.Rows = append(c.Rows, row)
		}
	}
	// The members' owner needs count on their branch as each roster has them,
	// also of a member whose row the status left out.
	for _, s := range w.Swarms {
		for _, m := range s.Members {
			if memberWait(m, f.waits).For == service.WaitOwner {
				c.Needs++
			}
		}
	}
	// A directory workspace is a card once it has tasks: a promoted
	// directory alone is a place, not a branch.
	if w.Kind == service.WorkspaceDirectory && len(c.Chain) == 0 && len(c.Rows) == 0 {
		return nil
	}
	c.Tasks = len(c.Chain) + c.ChainMore
	// A kept worktree's work waits for the owner.
	if c.Dim = w.AtRest && len(c.Rows) == 0 && w.State != task.WorkspaceKept; c.Dim {
		c.Finished = w.Finished
	}
	return c
}

// cardTitles names a project's cards, each title unique among them. A card
// whose label no other card has keeps it, and that title is reserved. The
// cards of a shared label, in creation order (Seq), take their workspace name
// when it is free (live names never clash), else the label with " · 2", " ·
// 3"… the first number not taken. A number, not a time, so the title differs
// however a client formats it.
func cardTitles(ws []WorkspacePresentation) {
	labels := map[string]int{}
	for _, w := range ws {
		if w.Card != nil {
			labels[w.Label]++
		}
	}
	taken := map[string]bool{}
	var shared []int
	for i, w := range ws {
		if w.Card == nil {
			continue
		}
		if labels[w.Label] == 1 {
			w.Card.Title, taken[w.Label] = w.Label, true
		} else {
			shared = append(shared, i)
		}
	}
	sort.SliceStable(shared, func(a, b int) bool { return ws[shared[a]].Seq < ws[shared[b]].Seq })
	for _, i := range shared {
		w := ws[i]
		title := w.Name
		for n := 2; title == "" || taken[title]; n++ {
			title = fmt.Sprintf("%s · %d", w.Label, n)
		}
		w.Card.Title, taken[title] = title, true
	}
}

// openLink reports whether a chain link's task still runs or waits: one with a
// report or a verdict does not.
func openLink(l service.StatusLink) bool {
	return !l.Reported && l.Verdict == "" && !task.Terminal(l.State)
}

// activityAt is when a task last showed activity: its latest line, else
// its last update.
func activityAt(t service.StatusTask) time.Time {
	if t.Activity != nil {
		if at, err := time.Parse(time.RFC3339Nano, t.Activity.At); err == nil {
			return at
		}
	}
	at, _ := time.Parse(time.RFC3339Nano, t.UpdatedAt)
	return at
}

// NeedsOwner reports whether the row's task waits for the owner.
func (r TaskRow) NeedsOwner() bool { return r.Need != nil && r.Need.For == service.WaitOwner }

// taskRow is a task's row when it runs, waits or needs the owner; false for a
// finished task, which is a dot only. t.State is the display word (shapeAt);
// t.Wait and t.Reason are the service's facts, and so is the queued bit
// (f.states), which alone picks the queue row.
func taskRow(a service.StatusAgent, t service.StatusTask, f homeFacts) (TaskRow, bool) {
	row := TaskRow{TaskID: t.TaskID, Handle: a.Handle, Harness: a.Harness, Role: roleOf(f.plugins, a), Verdict: t.Verdict, Swarm: t.Swarm, Queued: f.states[t.TaskID] == task.Submitted, Title: t.Title}
	if a.Kind == task.KindExecutor && a.Handle != "" {
		row.Nickname = task.Nickname(a.Handle)
	}
	elapsed := true
	age := func(clock, at string) { row.Clock, row.ClockAt = clock, at }
	state, w := t.State, f.waits[t.TaskID]
	_, row.Need = taskCard(f.plugins, a, t, f.states[t.TaskID], w)
	if row.NeedsOwner() && w.Reason != task.ReasonOwnerResolution && strings.HasPrefix(state, "working") {
		state = "" // the request came before the state that says so
	}
	unknown := "Status unknown"
	if n := row.Need; n != nil && n.Kind == attention.Resolve {
		unknown = n.Word
	}
	reason, reported := cmp.Or(w.Reason, t.Reason), strings.HasPrefix(state, "delivered")
	switch {
	case row.Queued:
		row.Kind, row.Line, elapsed = RowWaits, waitLine(t, f), false
		age(ClockAge, t.CreatedAt)
	case strings.HasPrefix(state, "working") && t.Wait == service.WaitStarting:
		row.Kind, row.Line, elapsed = RowWaits, "Starting the session", false
		age(ClockSeconds, t.UpdatedAt)
	case strings.HasPrefix(state, "working"):
		// The now line, else a fixed neutral word: a tool title or its
		// arguments stay in detail views.
		row.Kind, row.Line = RowWorking, "Working"
		switch {
		case t.Background != nil && t.Waiting != "":
			row.Line = t.Waiting
		case t.Now != nil && t.Now.Text != "":
			row.Line = t.Now.Text
		}
		age(ClockLive, activityAt(t).UTC().Format(time.RFC3339Nano))
	case reported:
		row.Kind, row.Line = RowReported, cmp.Or(reportLines[w.Reason], unknown)
		age(ClockAge, t.UpdatedAt)
	case reason == task.ReasonApproval:
		row.Kind, row.Line = RowNeedsYou, cmp.Or(w.Line, "Waits for an approval")
	case reason == task.ReasonQuestion:
		row.Kind, row.Line = RowNeedsYou, cmp.Or(w.Line, "Asks a question")
	case reason == task.ReasonOwnerResolution:
		row.Kind, row.Line = RowUnknown, unknown
		age(ClockAge, t.UpdatedAt)
	case t.Reason == "no-report":
		row.Kind, row.Line = RowWaits, "Turn ended without a report"
		age(ClockAge, t.UpdatedAt)
	case strings.HasPrefix(state, "pending"):
		row.Kind, row.Line = RowWaits, "Waits"
	default:
		return TaskRow{}, false
	}
	// An open ask is the wait of a row that works or waits: the executor
	// needs its originator; owner waits keep their row.
	if t.AskedAt != "" && (row.Kind == RowWorking || row.Kind == RowWaits) {
		row.Kind, row.Line, row.LineAt, elapsed = RowWaits, "Asked", t.AskedAt, false
		age(ClockAge, t.AskedAt)
	}
	if t.Wait == service.WaitInput && row.Kind != RowNeedsYou {
		row.Line += " · a message waits for the next turn"
	}
	// The card row says the nickname and the line; the task page adds the
	// model.
	row.Model = f.plugins.ShortModel(a.Harness, a.Model)
	if elapsed {
		row.StartedAt = t.CreatedAt
	}
	return row, true
}

// reportLines are the lines of a task that reported, by what it still waits
// for: its result stands beside the line.
var reportLines = map[string]string{"": "Report ready", task.ReasonApproval: "Needs approval", task.ReasonQuestion: "Asks a question"}

// waitLine is a queued task's wait in words, from its facts: what holds it in
// its workspace, named by the holder's label.
func waitLine(t service.StatusTask, f homeFacts) string {
	holder := f.roles[t.WaitOn]
	if holder == "" {
		holder = "another task"
	}
	switch t.WaitKind {
	case "report":
		return "Starts when " + holder + " reports"
	case "queue":
		return "Starts after " + holder + " starts"
	case "turn":
		return "Starts when the turn of " + holder + " ends"
	case "background":
		return "Starts when the background work of " + holder + " ends"
	}
	return "Queued"
}
