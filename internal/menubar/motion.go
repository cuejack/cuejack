package menubar

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/task"
)

// The events the menu bar icon plays: a deal when a task row is new, a
// report when a row turns reported, a cancel when a row leaves and its
// read says the task was canceled, a start when a queued row leaves the
// queue and still lives. A task that failed has no row any more: its read's
// list of failed tasks makes its row's end a report. All come from two good reads of one source's rows
// (this Mac or a paired Mac), the rows the popover deals, turns and burns
// on Home.

// Motion event kinds.
const (
	MotionDeal   = "deal"
	MotionReport = "report"
	MotionCancel = "cancel"
	MotionStart  = "start"
	// MotionApproval: approvals that begin to wait, turn to the owner or
	// end; each card says which (MotionCard.Bond). The watch gives their
	// facts (Approvals), ApprovalCards the play.
	MotionApproval = "approval"
	// MotionNeed: tasks that began to need the owner by a question or an
	// unknown end; each card says which (MotionCard.Need).
	MotionNeed = "need"
)

// MotionCards is the most cards one play draws, its hand
// on the table included; counts keep the rest for "+N".
const MotionCards = 6

// MotionCard is one card of a play: its task's harness, its review verdict
// (a report: GO, NOGO or none), whether the task failed (a report: its
// state is failed; false also when nothing says so), whether the service
// has it queued, its swarm
// (the parent task, "" for a single task; cards of one swarm make one
// hand), whether its member is the swarm's finalizer (TaskRow.Finalizer),
// its task, keyed within its source, and for a play of one card its
// executor's name (MotionCaller.Short) and its task's title.
type MotionCard struct {
	Harness   string
	Verdict   string
	Broken    bool
	Queued    bool
	Swarm     string
	Finalizer bool
	Task      string
	Name      string
	Title     string
	// In an approval play: the one approval that the card shows (Approval.ID),
	// the card's bond before and after the play (equal: the card stands as it
	// is), what the approval asks to use, who decided it ("agent", "owner" or
	// ""), the agent that answers it and the one that did (Key empty: not
	// known).
	Approval        string
	Was, Bond       Bond
	Tool            string
	By              string
	Caller, Decider MotionCaller
	// In a need play: the card's face (attention.FaceQuestion or
	// FaceUncertain).
	Need string
}

// ResultFace is the face the card turns to when its task reported.
func (c MotionCard) ResultFace() string { return ownerview.ResultFace(c.Verdict, c.Broken) }

// Failed reports whether the card shows a failure: its
// verdict is NOGO or its task failed.
func (c MotionCard) Failed() bool {
	f := c.ResultFace()
	return f == ownerview.FaceNogo || f == ownerview.FaceFail
}

// verdictOf is a row's verdict as a card's: GO, NOGO or none.
func verdictOf(v string) string {
	switch v {
	case ownerview.VerdictGo, ownerview.VerdictNogo:
		return v
	}
	return ownerview.VerdictNone
}

// MotionEvent is one play's events of one kind. Cards are the first
// MotionCards cards in row order (an approval play's are all of them); Count is all of them, Passed the GO
// reports, Rejected the NOGO reports and Broken the failed tasks without a
// NOGO, shown or not, each card in one of them at most. Caller is the harness of
// the caller of the first card, "" when unknown (the strip's deck); CallerKey names the play's one caller within its source,
// "" when its cards have more than one caller or one unknown. A deal and a start also carry the caller's
// hand on the table: Held are its other live cards of the same read, none
// of the play's own tasks, oldest first by arrival (the drawing takes the
// newest that fit). Tasks are all the play's tasks, shown or not, each
// once: a merge counts each task once and keeps them out of the hand.
// Callers are the distinct known callers of all the cards, in arrival
// order: one caller and a CallerKey is a play of one caller (its name and
// hand show), anything else is a mixed play (no name, no hand).
type MotionEvent struct {
	Kind      string
	Cards     []MotionCard
	Count     int
	Passed    int
	Rejected  int
	Broken    int
	Caller    string
	CallerKey string
	Callers   []MotionCaller
	Held      []MotionCard
	Tasks     []string
	// Swarms are the swarms of all the cards, shown or not, each once.
	Swarms []string
	// Local and Peer tell where the cards came from: this Mac, a paired
	// Mac (the play log's source).
	Local, Peer bool
}

// Failed reports whether any card of the play, shown or not, is a failure.
func (e MotionEvent) Failed() bool { return e.Rejected+e.Broken > 0 }

// MotionCaller is one caller of a play's cards: its key within its source
// (CallerKey), its harness with that one's name, its shown name with the name's source (as
// AgentPresentation has them: task.NameTask is "Nickname · title"), its
// nickname and, for a task-named executor, the title itself (the recorded
// name, typed: never parsed back from the shown name).
type MotionCaller struct {
	Key                    string
	Harness, HarnessName   string
	Name, NameSource, Nick string
	Title                  string
}

// Short is the agent's name in one word or few: a task-named executor's
// nickname (its title is shown apart), else its shown name, else its
// harness's label.
func (c MotionCaller) Short() string {
	switch {
	case c.NameSource == task.NameTask && c.Nick != "":
		return c.Nick
	case c.Name != "":
		return c.Name
	}
	return c.HarnessLabel()
}

// HarnessLabel is its harness's name, else the harness's key.
func (c MotionCaller) HarnessLabel() string { return cmp.Or(c.HarnessName, c.Harness) }

type motionRow struct {
	kind, verdict string
	name, title   string
	queued        bool
	harness       string
	swarm         string
	finalizer     bool
	// caller is the handle of the row's caller (its executor's
	// originator), callerHarness that session's harness and who the
	// caller as a play shows it (Key empty: the source sets it).
	caller, callerHarness string
	who                   MotionCaller
	// seq is the order the watch first saw the row in: arrival, not a
	// clock.
	seq uint64
}

// motionSource is one source's baseline: this Mac ("") or a paired Mac by
// its pairing id: each pairing has its own reads, so a read is compared only
// with that pairing's last one. Task ids are keyed within their source, so an id equal
// on two Macs is two rows.
type motionSource struct {
	rows map[string]*motionRow
	// approvals are the ones this source was seen to have waiting, as its
	// newest read has them, in its order; observed is that read.
	approvals []approvalSeen
	observed  observation
	// needs are its questions and unknown ends, by its last whole read.
	needs []NeedFact
	// hold: the next good read gives no deal: holdCut (the last read was
	// cut) or holdGap (a paired Mac was away); "" none.
	hold string
}

// Why a source's read gives no deal (MotionHold.Reason).
const (
	holdFirst    = "first"     // the source's first good read: the baseline
	holdCut      = "cut"       // a cut read
	holdAfterCut = "after-cut" // the complete read after a cut: the baseline
	holdGap      = "gap"       // a paired Mac away: no read
	holdReturn   = "return"    // a paired Mac's first good read after a gap
)

// MotionHold is a read of a source that the watch's rule kept from
// dealing, for the play log: Peer is a paired Mac,
// Reason one of first, cut, after-cut, gap and return, Rows its rows no
// baseline had (the deals it held back; 0 for a gap).
type MotionHold struct {
	Peer   bool
	Reason string
	Rows   int
}

// MotionWatch compares each source's good read with its last good one.
// The sources are this Mac and each paired Mac of the read. A read of this
// Mac that failed or is stale gives no event and keeps every baseline (the
// paired Macs' views come with it). A paired Mac whose actual read did not
// reach it, or whose view is stale or missing (MachinePresentation.fresh),
// gives no event and keeps its baseline; its next good read is a return
// and gives no deal. A read that is not complete (the source's Complete
// bit) gives no event, and its next complete read gives no deal: a row can
// appear or leave because the cut moved. This Mac's cut read becomes its
// baseline (a report needs the row in both reads). Only a complete read
// makes a paired Mac's baseline: its cut read keeps the last complete rows
// (a report first seen in a cut view still turns once on the next complete
// read), and a cut read of a paired Mac never seen leaves it unseen. A source's first good read is
// only the baseline. The events of all sources merge: one deal and one report,
// this Mac's rows first, then the paired Macs in status order.
type MotionWatch struct {
	sources map[string]*motionSource
	seq     uint64
	// Holds are this Next's holds whose reason differs from the reason
	// the source's hold had: a hold that lasts is told once, whatever its
	// count. Every Next sets them, a failed read to none.
	Holds []MotionHold
	// Approvals are the approvals that a play may tell of, as each source's
	// newest good read has them.
	Approvals []Approval
	// Needs are every source's questions and unknown ends; none waits by a
	// read that failed, was cut or is away.
	Needs []NeedFact
	// active is each source's hold reason, kept for the sources of the
	// read (also one never seen whole), dropped when it deals again or
	// leaves the list.
	active map[string]string
}

// Next returns the events of m against the last good reads.
func (w *MotionWatch) Next(m Model) []MotionEvent {
	w.Holds = nil
	if !m.StatusRead || m.Stale || !m.Online {
		for i := range w.Needs {
			w.Needs[i].Waits = false
		}
		return nil
	}
	if w.sources == nil {
		w.sources = map[string]*motionSource{}
		w.active = map[string]string{}
	}
	ev := motionEvents{deal: MotionEvent{Kind: MotionDeal}, report: MotionEvent{Kind: MotionReport}, cancel: MotionEvent{Kind: MotionCancel}, start: MotionEvent{Kind: MotionStart}}
	w.read("", &m.Presentation, m.approvals, m.asks, m.Status.Complete, false, observation{at: m.readAt}, m.readAt, &ev)
	present := map[string]bool{"": true}
	for _, mp := range m.Machines {
		if mp.pairing == "" {
			continue
		}
		present[mp.pairing] = true
		if !mp.fresh() {
			// Away: the baseline stays; coming back deals nothing.
			if src := w.sources[mp.pairing]; src != nil {
				src.hold = holdGap
				w.held(mp.pairing, holdGap, 0)
			}
			continue
		}
		w.read(mp.pairing, mp.Tree, mp.approvals, mp.asks, mp.Complete, true, observation{reads: mp.reads}, m.readAt, &ev)
	}
	// An unpaired Mac's baseline goes: a pairing again starts with a
	// baseline read.
	for id := range w.sources {
		if !present[id] {
			delete(w.sources, id)
		}
	}
	for id := range w.active {
		if !present[id] {
			delete(w.active, id)
		}
	}
	w.tellable(m)
	var out []MotionEvent
	for _, e := range []MotionEvent{ev.deal, ev.report, ev.cancel, ev.start} {
		if e.CallerKey == "" {
			// A mixed play (a later source added another caller) shows
			// no hand.
			e.Held = nil
		}
		if e.Count > 0 {
			out = append(out, e)
		}
	}
	return out
}

type motionEvents struct{ deal, report, cancel, start MotionEvent }

// read compares one source's good read with its baseline, adds its events
// and makes the read the baseline. A cut read gives nothing. With keep (a
// paired Mac) only a complete read makes a baseline: a cut read keeps the
// last complete rows and suppresses the next deal, or leaves a source
// never seen unseen.
func (w *MotionWatch) read(id string, p *ownerview.Presentation, approvals []approvalNow, asks []NeedFact, complete, keep bool, o observation, at time.Time, ev *motionEvents) {
	src, seen := w.sources[id]
	rows, order, who := w.motionRows(id, p, src)
	if !complete && keep {
		if seen {
			src.hold = holdCut
		}
		w.held(id, holdCut, src.fresh(rows))
		return
	}
	next := &motionSource{rows: rows, observed: o}
	w.sources[id] = next
	if !complete {
		next.hold = holdCut
	}
	next.approvals = seeApprovals(id, approvals, src, next, who, at)
	if complete {
		next.needs = seeNeeds(id, asks, !seen || src.hold != "", rows, who)
	} else if seen {
		next.needs = src.needs
	}
	switch {
	case !seen:
		w.held(id, holdFirst, len(rows))
		return
	case !complete:
		w.held(id, holdCut, src.fresh(rows))
		return
	case src.hold == holdCut:
		w.held(id, holdAfterCut, src.fresh(rows))
	case src.hold == holdGap:
		w.held(id, holdReturn, src.fresh(rows))
	default:
		delete(w.active, id)
	}
	// A deal, a start and a burn compare two complete observations: after
	// a cut read or a return (src.hold) this read is only the baseline for
	// them; a report still turns once against the kept rows.
	whole := src.hold == ""
	canceled := map[string]bool{}
	for _, t := range p.Canceled {
		canceled[t] = true
	}
	failed := map[string]string{}
	for _, t := range p.Failed {
		failed[t.TaskID] = t.Verdict
	}
	firstDeal, firstStart := ev.deal.Count == 0, ev.start.Count == 0
	var dealt, started []MotionCard
	for _, t := range order {
		r, was := rows[t], src.rows[t]
		known := was != nil
		card := r.card(id + "/" + t)
		switch {
		case !known && whole:
			dealt = append(dealt, card)
		case known && was.kind != ownerview.RowReported && r.kind == ownerview.RowReported:
			card.Verdict = verdictOf(r.verdict)
			ev.report.add(card, r, id)
		case known && whole && was.queued && !r.queued && liveKind(r.kind):
			started = append(started, card)
		}
	}
	// A row that left with its read's evidence, in the baseline's order: a
	// failed task reports its failure (as a report, against the kept rows),
	// a canceled one burns.
	for _, t := range src.order() {
		if _, still := rows[t]; still {
			continue
		}
		was := src.rows[t]
		card := was.card(id + "/" + t)
		if verdict, ok := failed[t]; ok && was.kind != ownerview.RowReported {
			card.Verdict, card.Broken, card.Queued = verdictOf(verdict), true, false
			ev.report.add(card, was, id)
		} else if whole && canceled[t] {
			ev.cancel.add(card, was, id)
		}
	}
	for _, c := range dealt {
		ev.deal.add(c, rows[strings.TrimPrefix(c.Task, id+"/")], id)
	}
	for _, c := range started {
		ev.start.add(c, rows[strings.TrimPrefix(c.Task, id+"/")], id)
	}
	if firstDeal && len(dealt) > 0 {
		hand(&ev.deal, id, rows)
	}
	if firstStart && len(started) > 0 {
		hand(&ev.start, id, rows)
	}
}

// held records a hold of source id for the log when its reason differs
// from the reason of the source's active hold.
func (w *MotionWatch) held(id, reason string, rows int) {
	if w.active[id] == reason {
		return
	}
	w.active[id] = reason
	w.Holds = append(w.Holds, MotionHold{Peer: id != "", Reason: reason, Rows: rows})
}

// fresh counts the rows of a read that the baseline s (nil: none) lacks.
func (s *motionSource) fresh(rows map[string]*motionRow) int {
	n := 0
	for t := range rows {
		if s == nil || s.rows[t] == nil {
			n++
		}
	}
	return n
}

// liveKind is a row kind of a live task: it works, waits or needs the
// owner.
func liveKind(k string) bool {
	return k == ownerview.RowWorking || k == ownerview.RowWaits || k == ownerview.RowNeedsYou
}

// hand adds to e, whose first card came from source id, the caller's other
// live cards of the same read, oldest first by arrival: every task the
// play deals or starts (Tasks, not only the cards shown) stays out.
func hand(e *MotionEvent, id string, rows map[string]*motionRow) {
	if e.CallerKey == "" {
		return
	}
	in := map[string]bool{}
	for _, t := range e.Tasks {
		in[t] = true
	}
	var held []string
	for t, r := range rows {
		if id+"/"+r.caller == e.CallerKey && r.caller != "" && liveKind(r.kind) && !in[id+"/"+t] {
			held = append(held, t)
		}
	}
	sort.Slice(held, func(i, j int) bool { return rows[held[i]].seq < rows[held[j]].seq })
	for _, t := range held {
		r := rows[t]
		e.Held = append(e.Held, r.card(id+"/"+t))
	}
}

// card is the row's card in a play: no verdict (only a report has one).
func (r *motionRow) card(key string) MotionCard {
	return MotionCard{Harness: r.harness, Queued: r.queued, Swarm: r.swarm, Finalizer: r.finalizer, Task: key, Name: r.name, Title: r.title}
}

// order is the baseline's rows in the order they were first seen.
func (s *motionSource) order() []string {
	out := make([]string, 0, len(s.rows))
	for t := range s.rows {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return s.rows[out[i]].seq < s.rows[out[j]].seq })
	return out
}

func (e *MotionEvent) add(c MotionCard, r *motionRow, id string) {
	key := ""
	if r.caller != "" {
		key = id + "/" + r.caller
		if !slices.ContainsFunc(e.Callers, func(c MotionCaller) bool { return c.Key == key }) {
			who := r.who
			who.Key = key
			e.Callers = append(e.Callers, who)
		}
	}
	if e.Count == 0 {
		e.Caller, e.CallerKey = r.callerHarness, key
	} else if key != e.CallerKey {
		// A second caller, or one unknown: a mixed play.
		e.CallerKey = ""
	}
	if c.Swarm != "" && !slices.Contains(e.Swarms, c.Swarm) {
		e.Swarms = append(e.Swarms, c.Swarm)
	}
	e.Tasks = append(e.Tasks, c.Task)
	e.Local, e.Peer = e.Local || id == "", e.Peer || id != ""
	if len(e.Cards) < MotionCards {
		e.Cards = append(e.Cards, c)
	}
	e.Count++
	switch c.ResultFace() {
	case ownerview.FaceNogo:
		e.Rejected++
	case ownerview.FaceFail:
		e.Broken++
	case ownerview.FaceGo:
		e.Passed++
	}
}

// motionRows are one source's Home task rows (branch card rows and swarm
// member rows), each once, in row order, with the caller of each. A row
// the baseline had keeps its arrival number; a new one takes the next.
func (w *MotionWatch) motionRows(id string, p *ownerview.Presentation, src *motionSource) (map[string]*motionRow, []string, map[string]MotionCaller) {
	harness, originator := map[string]string{}, map[string]string{}
	who := map[string]MotionCaller{}
	for _, r := range p.Repositories {
		for _, ws := range r.Workspaces {
			for _, a := range ws.Agents {
				harness[a.Handle] = a.Harness
				originator[a.Handle] = a.Originator
				c := MotionCaller{Harness: a.Harness, HarnessName: a.HarnessName, Name: string(a.Name), NameSource: a.NameSource, Nick: task.Nickname(a.Handle)}
				if a.NameSource == task.NameTask {
					c.Title = a.RecordedName.Name
				}
				who[a.Handle] = c
			}
		}
	}
	rows := map[string]*motionRow{}
	var order []string
	for _, r := range p.Repositories {
		for _, ws := range r.Workspaces {
			var list []ownerview.TaskRow
			if ws.Card != nil {
				list = ws.Card.Rows
			}
			for _, t := range append(append([]ownerview.TaskRow(nil), list...), ws.SwarmRows...) {
				if t.TaskID == "" {
					continue
				}
				if _, dup := rows[t.TaskID]; dup {
					continue
				}
				row := &motionRow{kind: t.Kind, verdict: t.Verdict, queued: t.Queued, harness: t.Harness, finalizer: t.Finalizer, caller: originator[t.Handle], callerHarness: harness[originator[t.Handle]], who: who[originator[t.Handle]]}
				row.name, row.title = who[t.Handle].Short(), t.Title
				if row.name == "" {
					row.name = t.Harness
				}
				if t.Swarm != "" {
					row.swarm = id + "/" + t.Swarm
				}
				if src != nil && src.rows[t.TaskID] != nil {
					row.seq = src.rows[t.TaskID].seq
				} else {
					w.seq++
					row.seq = w.seq
				}
				rows[t.TaskID] = row
				order = append(order, t.TaskID)
			}
		}
	}
	return rows, order, who
}
