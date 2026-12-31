package ownerview

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Presentation is local UI text. The service snapshot remains available for details.
type Presentation struct {
	AgentCount   string                   `json:"agentCount"`
	Repositories []RepositoryPresentation `json:"repositories"`
	// NotChecked is the status's notCovered, one short line each.
	NotChecked []NotCheckedPresentation `json:"notChecked"`
	// Other is the flat Lobby projection. Tree identities remain available
	// for details; diagnostics stay in NotChecked.
	Other []OtherPresentation `json:"other"`
	// Tables is the Tables section under Workspaces.
	Tables []TablePresentation `json:"tables"`
	// Connected is the Connected agents section, never null.
	Connected []ConnectedPresentation `json:"connected"`
	// ConnectedHidden counts the connected agents' handles hidden from
	// the section.
	ConnectedHidden int `json:"connectedHidden"`
	// Canceled are the tasks this read says were canceled, wherever it
	// names them (taskFactsOf). Only a complete read lists them: a cut read
	// may leave a task out or keep an old one, so it claims nothing. The burn on Home
	// and on the status item reads this list and nothing else; each adds
	// its own freshness test.
	Canceled []string `json:"canceled,omitempty"`
	// Failed are the tasks this read says failed, read as Canceled is: a
	// failed task has no row, so this list is what tells its end from any
	// other. The status item's plays read it.
	Failed []FailedTask `json:"-"`
}

// FailedTask is a task in state failed with its report's verdict, "" for
// none.
type FailedTask struct{ TaskID, Verdict string }

// TagConnected marks a connected agent's row in the tree: it shows only
// in the Connected agents section.
const TagConnected = "connected"

// ConnectedPresentation is one row of the Connected agents section: the
// agent as the tree has it, with Line, what it last did and when.
type ConnectedPresentation struct {
	AgentPresentation
	Line string `json:"line"`
}

// TagLobby marks a row rendered only in the flat Lobby.
const TagLobby = "lobby"

// OtherPresentation is one Lobby row, linked to its full tree identity.
// Place is its readable directory caption; Detail stays available on request.
type OtherPresentation struct {
	Tag    string `json:"tag"`
	Handle string `json:"handle,omitempty"`
	Label  string `json:"label"`
	Place  string `json:"place,omitempty"`
	Detail string `json:"detail,omitempty"`
	Text   string `json:"text,omitempty"`
}
type RepositoryPresentation struct {
	Name       string                  `json:"name"`
	Path       string                  `json:"path"`
	Workspaces []WorkspacePresentation `json:"workspaces"`
	// NoDirectory marks the group of agents with no known directory.
	NoDirectory bool `json:"noDirectory,omitempty"`
}
type WorkspacePresentation struct {
	service.StatusWorkspace
	Identity     string              `json:"identity"`
	Label        string              `json:"label"`
	MainCheckout bool                `json:"mainCheckout"`
	Child        bool                `json:"child"`
	Count        string              `json:"count"`
	NeedsYou     bool                `json:"needsYou"`
	Agents       []AgentPresentation `json:"agents"`
	// Card is a worktree's or directory workspace's branch card on Home.
	Card *BranchCard `json:"card,omitempty"`
	// SwarmRows are the task rows of the members of the workspace's
	// swarms (swarmRows), with or without a card.
	SwarmRows []TaskRow `json:"swarmRows,omitempty"`
	// Swarms are the workspace's swarms with their members' cards: they
	// shadow the status's.
	Swarms []SwarmPresentation `json:"swarms,omitempty"`
}
type AgentPresentation struct {
	service.StatusAgent
	// Name and NameSource are the shown name: they shadow the status's
	// recorded name for the owner's devices, which address agents by
	// handle.
	Name       task.ShownName `json:"name"`
	NameSource string         `json:"nameSource,omitempty"`
	Label      string         `json:"label"`
	// HarnessName is the harness's name for the menu bar's own drawing.
	HarnessName  string `json:"-"`
	NeedsYou     bool   `json:"needsYou"`
	Activity     string `json:"currentActivity,omitempty"`
	DisplayState string `json:"displayState"`
	// Glow is the row's Aurora glow: needs-you, working, idle, calm, off
	// or none.
	Glow string `json:"glow"`
	// Dim marks an agent idle for two days or more.
	Dim bool `json:"dim,omitempty"`
	// Folded puts the row in its list's one closed line: "N stopped", or
	// "N not heard from in a day" with Unheard.Day. It is a place only: what
	// the row says and offers follows Status.
	Folded bool `json:"folded,omitempty"`
	// Hide: the owner can hide the row: it is folded and nothing waits for it.
	Hide bool `json:"hide,omitempty"`
	// Unheard is set on a session that Cuejack cannot verify.
	Unheard *Unheard `json:"unheard,omitempty"`
	// Other is the tag of an agent shown in the Other section instead of
	// its workspace.
	Other string `json:"other,omitempty"`
	// Tag is the short tag of a row that stays in its workspace.
	Tag string `json:"tag,omitempty"`
	// Inert marks a row that offers no action on any surface:
	// it opens nothing, so no Forget, conversation or message.
	Inert bool `json:"inert,omitempty"`
	// Reply is the status's reply, which no status document has: only the
	// phone's view sets it.
	Reply *service.StatusReply `json:"reply,omitempty"`
}

// Unheard is what the row of a session that Cuejack cannot verify says. It
// never says that the session ended.
type Unheard struct {
	// Sign: the row has the warning sign and always stays in view, because
	// work, a message or a need waits.
	Sign bool `json:"sign,omitempty"`
	// Line is what waits, or that its process is gone; Since is when Cuejack
	// last saw it, for "not heard from for 3h" on the client's clock.
	Line  string `json:"line,omitempty"`
	Since string `json:"since,omitempty"`
	// Day: nothing waits and it is silent for a day.
	Day bool `json:"day,omitempty"`
}

// The tag of a row that stays in its workspace.
const TagBackground = "in the background"

// present shapes s, whose task states are already display words; read are
// the facts of its tasks taken before; fresh is ShapeAt's live.
func present(plugins *harness.Registry, s service.Status, read taskFacts, needs []Need, count int, fresh bool, now time.Time) Presentation {
	p := Presentation{AgentCount: Plural(count, "agent"), Repositories: []RepositoryPresentation{}, NotChecked: []NotCheckedPresentation{}, Other: []OtherPresentation{},
		Connected: []ConnectedPresentation{}}
	where := placesNow()
	facts := newHomeFacts(plugins, s, now)
	facts.states, facts.waits = read.states, read.waits
	needTasks := make(map[string]string)
	for _, n := range needs {
		needTasks[n.TaskID] = n.Summary
	}
	// Agents with no known directory are one group after every repository,
	// whatever the service's order.
	repositories := make([]service.StatusRepository, 0, len(s.Repositories)+1)
	none := service.StatusRepository{}
	for _, r := range s.Repositories {
		if r.Repository == "" {
			placed := r
			placed.Workspaces = nil
			for _, w := range r.Workspaces {
				if w.Kind == service.WorkspaceLocal && w.Path == "" {
					none.Workspaces = append(none.Workspaces, w)
				} else {
					placed.Workspaces = append(placed.Workspaces, w)
				}
			}
			if len(placed.Workspaces) == 0 {
				continue
			}
			r = placed
		}
		repositories = append(repositories, r)
	}
	if len(none.Workspaces) > 0 {
		repositories = append(repositories, none)
	}
	for _, r := range repositories {
		noDirectory := r.Repository == "" && len(r.Workspaces) > 0 && r.Workspaces[0].Kind == service.WorkspaceLocal && r.Workspaces[0].Path == ""
		path := r.Repository
		if path == "" && len(r.Workspaces) > 0 {
			path = r.Workspaces[0].Path
		}
		rp := RepositoryPresentation{Name: baseName(strings.TrimSuffix(path, "/.git")), Path: path, Workspaces: []WorkspacePresentation{}, NoDirectory: noDirectory}
		// Every local or directory row in the main checkout (the checkout
		// itself, an alias of it or a directory below it) folds into one
		// main row, named by its path there. The daemon that owns the
		// rows says which they are (inMain); the menu bar reads no files
		// for it, so a paired machine's tree groups the same way. The main
		// row is the first such local row at the checkout, else the first
		// such directory row; never a worktree record.
		inMain := make([]bool, len(r.Workspaces))
		folds := make([]string, len(r.Workspaces))
		main := -1
		for _, directory := range []bool{false, true} {
			for i, w := range r.Workspaces {
				if w.Kind == service.WorkspaceWorktree || (w.Kind == service.WorkspaceDirectory) != directory || r.Repository == "" || w.InMain == "" {
					continue
				}
				inMain[i], folds[i] = true, w.InMain
				if main < 0 && w.InMain == "." {
					main = i
				}
			}
		}
		mainCheckouts := make([]bool, len(r.Workspaces))
		// short is the name a main row's label is compared with.
		short := rp.Name
		if main >= 0 {
			mainCheckouts[main], folds[main] = true, ""
			rp.Name = baseName(r.Workspaces[main].Path)
			short = rp.Name
		}
		// A plain directory group: its last component alone can be unclear
		// (the macOS temporary folder is "T"), so it and its rows named by
		// their path use the readable path.
		plain := main < 0 && path != "" && r.Kind == service.RepositoryDirectory
		if plain {
			rp.Name = where.readable(path)
		}
		lives := make([]int, len(r.Workspaces))
		for i, w := range r.Workspaces {
			if noDirectory {
				w.Lobby = true
			}
			wp := WorkspacePresentation{StatusWorkspace: w, Identity: w.ID, Label: w.Title, Agents: []AgentPresentation{}, Card: homeCard(w, facts), SwarmRows: swarmRows(w, facts), Swarms: presentSwarms(plugins, w, read.waits)}
			swarms := swarmParents(w)
			if wp.Identity == "" {
				// Status groups local rows by repository and path. They remain
				// distinct from ledger directory records at the same path.
				key, _ := json.Marshal([]string{r.Repository, w.Kind, w.Path})
				wp.Identity = "local:" + string(key)
			}
			if wp.Label == "" {
				wp.Label = w.Name
			}
			if wp.Label == "" && plain && w.Path != "" {
				wp.Label = where.readable(w.Path)
			}
			if wp.Label == "" {
				wp.Label = baseName(w.Path)
			}
			originalLabel := wp.Label
			mainCheckout := mainCheckouts[i]
			wp.MainCheckout = mainCheckout
			if w.Kind == "worktree" {
				// Status does not distinguish an owner title from the first task title.
				wp.Label = w.Name
				if wp.Label == "" {
					wp.Label = baseName(w.Path)
				}
			}
			if mainCheckout && (wp.Label == short || w.Kind == service.WorkspaceDirectory) {
				wp.Label = w.Branch
				if wp.Label == "" {
					wp.Label = "main"
				}
			}
			live := 0
			for _, a := range w.Agents {
				ap := AgentPresentation{StatusAgent: a, DisplayState: a.Status, HarnessName: plugins.DisplayName(a.Harness)}
				// The owner's devices show the shown name; the status keeps
				// the recorded one.
				ap.Name, ap.NameSource = a.Shown()
				ap.Label = string(ap.Name)
				if ap.Label == originalLabel && !(a.Kind == "session" && inMain[i]) {
					if a.Profile != "" {
						ap.Label = a.Profile
					} else if a.Harness != "" {
						ap.Label = plugins.DisplayName(a.Harness)
					}
					if short := plugins.ShortModel(a.Harness, a.Model); short != "" {
						ap.Label += " · " + short
					}
				}
				if liveStatus(a.Status) {
					live++
				}
				// A swarm member waits for the owner only by its wait (the
				// status's needs selection), never by its own flags.
				member := false
				for _, t := range a.Tasks {
					member = member || swarms[t.Swarm]
				}
				if a.Status == "waiting-on-user" && !member {
					wp.NeedsYou = true
					ap.NeedsYou = true
					ap.Activity = a.Why

				}
				var needReason, waited string
				var latest time.Time
				for _, t := range a.Tasks {
					if summary, ok := needTasks[t.TaskID]; ok {
						wp.NeedsYou = true
						ap.NeedsYou = true
						needReason = summary
					}
					if read.waits[t.TaskID].For == service.WaitOwner {
						wp.NeedsYou, ap.NeedsYou = true, true
					}
					if a.Status == "working" && t.State == "working" && t.Activity != nil {
						// Times, not text: a peer's fraction can have any length.
						if at, _ := time.Parse(time.RFC3339Nano, t.Activity.At); ap.Activity == "" || !at.Before(latest) {
							ap.Activity = humanActivity(t.Activity.Text)
							latest = at
						}
					}
					if a.Status == "working" && t.State == "working" && t.Background != nil {
						waited = waitActivity(t, now)
					}
				}
				// A session that needs the owner or has open or uncertain
				// work never folds away.
				quiet := !ap.NeedsYou && !openWork(a) && a.WaitingMessages == 0
				if quiet && dormant(a) {
					continue
				}
				// The current step, the latest tool call's title, is the
				// working row's activity when the service gives one.
				if a.Status == "working" && a.Step != "" {
					ap.Activity = a.Step
				}
				if a.Kind == task.KindSession && a.Status == task.StatusIdle && a.Why != "" {
					ap.Activity = a.Why // why messages do not wake it
				}
				if waited != "" {
					ap.Activity = waited
				}
				if needReason != "" {
					ap.Activity = needReason
				}
				if ap.NeedsYou {
					for _, task := range a.Tasks {
						if hint := read.waits[task.TaskID].Line; hint != "" {
							ap.Activity = hint
							break
						}
					}
					if len(a.Prompts) > 0 && a.Prompts[0].Title != "" {
						ap.Activity = a.Prompts[0].Title
					}
				}
				if a.Status == "idle" && !ap.NeedsYou && onlyQueuedTasks(a.Tasks) {
					ap.DisplayState = "queued"
				}
				if days := idleDays(a, now); ap.DisplayState == "idle" && !ap.NeedsYou && days >= 2 {
					ap.DisplayState = fmt.Sprintf("idle %dd", days)
					ap.Dim = true
				}
				if a.Kind == task.KindSession && a.Status == task.StatusUnverifiable && !a.Unbound {
					gone := fresh && quiet && a.ProcessGone
					if gone && a.DaySilent {
						continue // it left the list
					}
					ap.Unheard = &Unheard{Sign: !quiet, Line: waitingWork(a), Since: a.LastSeen, Day: quiet && a.DaySilent}
					if gone {
						ap.Unheard.Line, ap.Unheard.Since = "its process is gone", ""
					}
					ap.Folded = gone || ap.Unheard.Day
				}
				switch {
				case a.Status == "stopped":
					ap.Dim, ap.Folded, ap.NeedsYou = true, true, false
					ap.Activity = ""
					ap.Label = string(ap.Name)
					if ap.Label == "" {
						ap.Label = a.Handle
					}
				case a.Unbound:
					// A load before its session: placed by its cwd, but
					// nothing to act on yet. No tag: it is no error.
					ap.Inert = true
				case a.Background:
					ap.Tag = TagBackground
				case a.Asleep && strings.HasPrefix(ap.DisplayState, "idle"):
					// A calm state word, not a tag.
					ap.DisplayState = "asleep"
				case a.Awake != nil && a.Awake.String() != "" && strings.HasPrefix(ap.DisplayState, "idle"):
					// Why it stays awake, in the state's words.
					ap.DisplayState += " · awake: " + a.Awake.String()
				}
				if a.Hidden && ap.Folded {
					continue // the owner hid it
				}
				ap.Hide = ap.Folded && quiet
				ap.Glow = glow(a, ap)
				if main >= 0 && folds[i] != "" && folds[i] != "." && wp.Card == nil {
					ap.Label += " · in " + folds[i]
				}
				wp.Agents = append(wp.Agents, ap)
			}
			lives[i] = live
			rp.Workspaces = append(rp.Workspaces, wp)
		}
		// A directory workspace in the main checkout folds into the main
		// row, unless it owns a branch card: its tasks, chain and task
		// page stay its own.
		folded := func(i int) bool { return main >= 0 && inMain[i] && i != main && rp.Workspaces[i].Card == nil }
		kept := make([]WorkspacePresentation, 0, len(rp.Workspaces))
		for i, wp := range rp.Workspaces {
			if folded(i) {
				m := &rp.Workspaces[main]
				m.Agents = append(m.Agents, wp.Agents...)
				m.NeedsYou = m.NeedsYou || wp.NeedsYou
				lives[main] += lives[i]
			}
		}
		for i, wp := range rp.Workspaces {
			if folded(i) {
				continue
			}
			if lives[i] > 0 {
				wp.Count = Plural(lives[i], "agent")
			}
			kept = append(kept, wp)
		}
		rp.Workspaces = kept
		arrangeWorkspaces(&rp)
		cardTitles(rp.Workspaces)
		p.Repositories = append(p.Repositories, rp)
	}
	homes := map[int]service.StatusUnlisted{}
	for _, u := range s.Unlisted {
		homes[u.Line] = u
	}
	for i, text := range s.NotCovered {
		// Homes that could not be listed matter to the owner only while a
		// shown session there is unknown because of them.
		home, linked := homes[i]
		if linked && len(home.Handles) == 0 {
			continue
		}
		p.NotChecked = append(p.NotChecked, notChecked(plugins, text, home, where))
	}
	connected(&p, now)
	p.ConnectedHidden = s.ConnectedHidden
	other(&p)
	if s.Complete {
		p.Canceled, p.Failed = read.canceled, read.failed
	}
	return p
}

// connected fills the Connected agents section from the tree and marks
// those rows with TagConnected. An agent's work is that of the executors
// it delegated (their originator).
func connected(p *Presentation, now time.Time) {
	p.Connected = []ConnectedPresentation{}
	executors := map[string][]AgentPresentation{}
	for _, r := range p.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Kind == "executor" && a.Originator != "" {
					executors[a.Originator] = append(executors[a.Originator], a)
				}
			}
		}
	}
	for r := range p.Repositories {
		for w := range p.Repositories[r].Workspaces {
			wp := &p.Repositories[r].Workspaces[w]
			for i := range wp.Agents {
				ap := &wp.Agents[i]
				if ap.Status != "connected" {
					continue
				}
				ap.Other, ap.DisplayState, ap.Glow = TagConnected, "connected", "idle"
				line, at, open := "", ap.LastSeen, false
				newest, title := "", ""
				var latest time.Time
				for _, e := range executors[ap.Handle] {
					open = open || openWork(e.StatusAgent)
					ap.NeedsYou = ap.NeedsYou || e.NeedsYou
					for _, t := range e.Tasks {
						switch t.State {
						case "signed", "delivered", "failed", "canceled", "rejected":
							continue
						}
						when, err := time.Parse(time.RFC3339Nano, t.CreatedAt)
						if err == nil && (newest == "" || when.After(latest)) {
							newest, title, latest = t.CreatedAt, t.Title, when
						}
					}
				}
				if open {
					line, ap.Glow = title, "working"
					if newest != "" {
						at = newest
					}
				}

				if ap.NeedsYou {
					ap.Glow = "needs-you"
				}
				if when := WhenLabel(at, now); when != "" {
					if line != "" {
						line += " · "
					}
					line += when
				}
				p.Connected = append(p.Connected, ConnectedPresentation{AgentPresentation: *ap, Line: line})
			}
		}
	}
}

// WhenLabel is a past time as a connected agent's line says it: "just
// now", "N min ago", "N h ago", "yesterday", "N days ago"; "" when it is
// not known.
func WhenLabel(raw string, now time.Time) string {
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return ""
	}
	d := now.Sub(at)
	y, m, day := now.In(now.Location()).Date()
	today := time.Date(y, m, day, 0, 0, 0, 0, now.Location())
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case !at.Before(today):
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	case !at.Before(today.AddDate(0, 0, -1)):
		return "yesterday"
	}
	return fmt.Sprintf("%d days ago", int(today.Sub(at)/(24*time.Hour))+1)
}

// other projects the flat Lobby. Repository and workspace records remain in
// the shared tree for stable row identities and detail routes.
func other(p *Presentation) {
	for r := range p.Repositories {
		rp := &p.Repositories[r]
		for w := range rp.Workspaces {
			wp := &rp.Workspaces[w]
			for i := range wp.Agents {
				ap := &wp.Agents[i]
				if ap.Other == TagConnected || !wp.Lobby || ap.Status == "gone" {
					continue
				}
				ap.Other = TagLobby
				place := ap.DirectoryLabel
				if place == "" && wp.Path != "" {
					place = placesNow().readable(wp.Path)
				}
				p.Other = append(p.Other, OtherPresentation{Handle: ap.Handle, Label: ap.Label, Tag: TagLobby, Place: place, Detail: ap.Why})
			}
		}
	}
	activity := map[string]time.Time{}
	for _, r := range p.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				times := []string{a.LastSeen, a.LastActive}
				for _, t := range a.Tasks {
					times = append(times, t.UpdatedAt)
				}
				for _, raw := range times {
					if at, err := time.Parse(time.RFC3339Nano, raw); err == nil && at.After(activity[a.Handle]) {
						activity[a.Handle] = at
					}
				}
			}
		}
	}
	sort.SliceStable(p.Other, func(i, j int) bool { return activity[p.Other[i].Handle].After(activity[p.Other[j].Handle]) })
}

// glow is an agent's Aurora glow.
func glow(a service.StatusAgent, ap AgentPresentation) string {
	switch {
	case a.Status == "stopped":
		return "off"
	case ap.NeedsYou:
		return "needs-you"
	case a.Status == "gone" || a.Closed || ap.Dim:
		return "off"
	case a.Status == "working":
		return "working"
	case a.Unbound:
		// A load before its session is calm whatever its status, which is
		// unverifiable until it binds.
		return "calm"
	case a.Status != "idle" || a.Asleep:
		return "none"
	case ap.DisplayState == "queued" || a.Background:
		return "calm"
	}
	return "idle"
}

func liveStatus(status string) bool {
	return status == "working" || status == "idle" || status == "waiting-on-user"
}

func dormant(a service.StatusAgent) bool {
	return a.Kind == "session" && a.Status == "unverifiable" && a.Dormant
}

// openWork reports a session's non-final work. Work that could not be read
// counts.
func openWork(a service.StatusAgent) bool { return a.WorkUnknown || openTasks(a) > 0 }

// openTasks counts a session's non-final tasks: the service's openTasks
// covers work outside the bounded task window, the row's non-final tasks the
// rest.
func openTasks(a service.StatusAgent) int {
	n := 0
	for _, t := range a.Tasks {
		switch t.State {
		case "delivered", "signed", "failed", "canceled", "rejected":
			// shapeAt already mapped the final A2A states to display words.
		default:
			n++
		}
	}
	return max(n, a.OpenTasks)
}

// waitingWork says what waits for a session, "" for nothing.
func waitingWork(a service.StatusAgent) string {
	var out []string
	if n := openTasks(a); n > 0 {
		out = append(out, Plural(n, "open task"))
	} else if a.WorkUnknown {
		out = append(out, "its work is not known")
	}
	switch n := a.WaitingMessages; {
	case n == 1:
		out = append(out, "1 message waits")
	case n > 1:
		out = append(out, fmt.Sprintf("%d messages wait", n))
	}
	return strings.Join(out, " · ")
}

// idleDays is how many whole days an idle agent has been inactive; 0 when
// it is not idle or its last activity is unknown.
func idleDays(a service.StatusAgent, now time.Time) int {
	at, err := time.Parse(time.RFC3339Nano, a.LastActive)
	if a.Status != "idle" || err != nil || !now.After(at) {
		return 0
	}
	return int(now.Sub(at) / (24 * time.Hour))
}

func onlyQueuedTasks(tasks []service.StatusTask) bool {
	queued := false
	for _, t := range tasks {
		switch t.State {
		case "queued":
			queued = true
		case "signed", "failed", "canceled", "rejected":
			// Terminal tasks do not prevent a queued-only open task list.
		default:
			return false
		}
	}
	return queued
}

func arrangeWorkspaces(r *RepositoryPresentation) {
	hasMain := false
	for _, w := range r.Workspaces {
		hasMain = hasMain || w.MainCheckout
	}
	if !hasMain {
		return
	}
	for i := range r.Workspaces {
		w := &r.Workspaces[i]
		w.Child = w.Kind == service.WorkspaceWorktree && !w.MainCheckout
	}
	sort.SliceStable(r.Workspaces, func(i, j int) bool {
		a, b := r.Workspaces[i], r.Workspaces[j]
		if a.MainCheckout != b.MainCheckout {
			return a.MainCheckout
		}
		if a.MainCheckout {
			return false
		}
		if a.Child != b.Child {
			return a.Child
		}
		if !a.Child {
			// Flat directory rows keep their relative incoming order.
			return false
		}
		// A worktree moves only when its state group changes.
		if ga, gb := urgency(a), urgency(b); ga != gb {
			return ga < gb
		}
		if a.Seq != b.Seq {
			return a.Seq > b.Seq
		}
		return a.Identity < b.Identity
	})
}

// urgency is a worktree's state group, from its most urgent agent's
// glow: needs you, then working, then the rest.
func urgency(w WorkspacePresentation) int {
	group := 2
	for _, a := range w.Agents {
		switch a.Glow {
		case "needs-you":
			return 0
		case "working":
			group = 1
		}
	}
	return group
}

// Plural is n with its noun, "1 agent" or "2 agents".
func Plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
func baseName(path string) string {
	if path == "" {
		return noDirectoryTitle
	}
	return filepath.Base(path)
}

const noDirectoryTitle = "No directory"

// waitActivity is a working task's wait for its executor's own background
// work: its age, from the oldest wake or the cycle the session started by
// itself, then its waiting line.
func waitActivity(t service.StatusTask, now time.Time) string {
	age := "Waiting"
	if at, err := time.Parse(time.RFC3339, t.Background.Since); err == nil {
		switch d := now.Sub(at); {
		case d < time.Minute:
			age += " under 1 min"
		case d < time.Hour:
			age += fmt.Sprintf(" %d min", int(d/time.Minute))
		case d < 24*time.Hour:
			age += fmt.Sprintf(" %d h", int(d/time.Hour))
		default:
			age += fmt.Sprintf(" %d d", int(d/(24*time.Hour)))
		}
	}
	return age + ": " + t.Waiting
}

func humanActivity(raw string) string {
	raw = strings.Join(strings.Fields(raw), " ")
	for _, suffix := range []string{" (pending)", " (in_progress)", " (completed)", " (failed)"} {
		raw = strings.TrimSuffix(raw, suffix)
	}
	if strings.HasPrefix(raw, "message:") {
		return "Writing a response"
	}
	if strings.HasPrefix(raw, "thinking:") || strings.HasPrefix(raw, "thought:") {
		return "Thinking"
	}
	raw = strings.TrimPrefix(raw, "tool: ")
	raw = strings.TrimPrefix(raw, "Running ")
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	command := strings.ToLower(fields[0])
	switch command {
	case "cat", "read", "read_file", "reading":
		for _, f := range fields[1:] {
			if !strings.HasPrefix(f, "-") {
				return "Reading " + filepath.Base(strings.Trim(f, `"'`))
			}
		}
		return "Reading files"
	case "rg", "grep", "search", "glob", "searching":
		return "Searching files"
	case "ls", "list", "list_files":
		return "Listing files"
	case "apply_patch", "edit", "write", "write_file", "editing":
		return "Editing files"
	case "make":
		if len(fields) > 1 && !strings.HasPrefix(fields[1], "-") {
			return "Running make " + fields[1]
		}
		return "Running make"
	case "go":
		if len(fields) > 1 && fields[1] == "test" {
			return "Running Go tests"
		}
	case "git":
		return "Checking Git"
	}
	// Unknown tool titles and arbitrary shell arguments belong in the task detail.
	return "Working"
}

// places are the folders a readable path is named against.
type places struct {
	home  string
	temps []string
}

// placesNow reads the current home and temporary folders; tests replace it.
var placesNow = func() places {
	var p places
	if home, err := os.UserHomeDir(); err == nil {
		p.home = filepath.Clean(home)
	}
	if tmp := os.TempDir(); tmp != "" {
		p.temps = append(p.temps, filepath.Clean(tmp))
		if real, err := filepath.EvalSymlinks(tmp); err == nil {
			p.temps = append(p.temps, real)
		}
	}
	return p
}

// temporary reports whether dir is a temporary folder: the process's own,
// a macOS per-user one under /var/folders, or a common Unix one.
func (p places) temporary(dir string) bool {
	switch dir {
	case "/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp":
		return true
	}
	for _, pattern := range []string{"/var/folders/*/*/T", "/private/var/folders/*/*/T"} {
		if ok, _ := filepath.Match(pattern, dir); ok {
			return true
		}
	}
	for _, t := range p.temps {
		if dir == t {
			return true
		}
	}
	return false
}

// readable names a path for a caption: "temporary folder" for a temporary
// folder and the root of a path below one, else the path with the home
// folder as ~; either keeps at most its last two components.
func (p places) readable(path string) string {
	path = filepath.Clean(path)
	root, rest := "", strings.TrimPrefix(path, "/")
	for dir := path; ; dir = filepath.Dir(dir) {
		if p.temporary(dir) {
			root, rest = "temporary folder", strings.TrimPrefix(strings.TrimPrefix(path, dir), "/")
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if root == "" && p.home != "" && (path == p.home || strings.HasPrefix(path, p.home+"/")) {
		root, rest = "~", strings.TrimPrefix(strings.TrimPrefix(path, p.home), "/")
	}
	if rest == "" {
		if root == "" {
			return "/"
		}
		return root
	}
	parts := strings.Split(rest, "/")
	if len(parts) > 2 {
		parts = append([]string{"…"}, parts[len(parts)-2:]...)
	}
	return root + "/" + strings.Join(parts, "/")
}

// NotCheckedPresentation is one notCovered item: what Cuejack did not
// check, the short reason when one is known, and the full text.
type NotCheckedPresentation struct {
	Summary string `json:"summary"`
	Reason  string `json:"reason,omitempty"`
	Text    string `json:"text"`
}

// notChecked shortens one notCovered text for display from its typed
// parts, never by parsing the text; the text itself stays
// intact for the disclosure (agents read it unchanged). A text without
// an unlisted entry shows its first sentence.
func notChecked(plugins *harness.Registry, text string, home service.StatusUnlisted, where places) NotCheckedPresentation {
	if home.Harness == "" {
		return NotCheckedPresentation{Summary: firstSentence(text), Text: text}
	}
	var at []string
	for _, place := range home.Places {
		if filepath.IsAbs(place) {
			place = where.readable(place)
		}
		at = append(at, place)
	}
	summary := plugins.DisplayName(home.Harness) + " sessions"
	switch {
	case len(at) > 0 && home.MorePlaces > 0:
		summary += fmt.Sprintf(" at %s and %d more", strings.Join(at, ", "), home.MorePlaces)
	case len(at) > 0:
		summary += " at " + strings.Join(at, ", ")
	case home.MorePlaces > 0:
		summary += fmt.Sprintf(" in %d places", home.MorePlaces)
	}
	return NotCheckedPresentation{Summary: summary, Reason: home.Reason, Text: text}
}

func firstSentence(text string) string {
	if i := strings.Index(text, ". "); i >= 0 {
		return text[:i+1]
	}
	return text
}

// taskFacts are what a read says of its tasks, from the service's own
// states, taken before display words replace them: each task's state, those
// that ended canceled or failed, each once, and whom each waits for.
type taskFacts struct {
	states   map[string]string
	canceled []string
	failed   []FailedTask
	waits    map[string]service.TaskWait
}

// taskFactsOf joins every place where s names a task: a workspace's chain
// (its newest links only), its swarms' members and its agents' tasks. No
// place alone names all of them. A failed task's verdict comes from
// whichever place has one (a swarm member has none).
func taskFactsOf(s service.Status) taskFacts {
	f := taskFacts{states: map[string]string{}, waits: s.TaskWaits()}
	canceled, failed := map[string]bool{}, map[string]int{}
	see := func(id, state, verdict string) {
		if id == "" {
			return
		}
		f.states[id] = state
		switch state {
		case task.Canceled:
			if !canceled[id] {
				canceled[id] = true
				f.canceled = append(f.canceled, id)
			}
		case task.Failed:
			i, seen := failed[id]
			if !seen {
				i = len(f.failed)
				failed[id] = i
				f.failed = append(f.failed, FailedTask{TaskID: id})
			}
			if f.failed[i].Verdict == "" {
				f.failed[i].Verdict = verdict
			}
		}
	}
	for _, r := range s.Repositories {
		for _, w := range r.Workspaces {
			for _, l := range w.Chain {
				see(l.TaskID, l.State, l.Verdict)
			}
			for _, sw := range w.Swarms {
				for _, m := range sw.Members {
					see(m.TaskID, m.State, "")
				}
			}
			for _, a := range w.Agents {
				for _, t := range a.Tasks {
					see(t.TaskID, t.State, t.Verdict)
				}
			}
		}
	}
	return f
}
