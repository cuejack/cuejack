package menubar

import (
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// Approvals in the status item's plays. The unit is one approval, by its id:
// what it asks for, whom it waits for, how it ended and who decided it belong
// together. A source's newest good read says them; the queue keeps only what
// the owner has seen of each on the island, and a play is what the one tells
// beyond the other (ApprovalCards).

// Bond is what an approval does to its task's card: the island binds a card
// that waits.
type Bond string

const (
	BondNone     Bond = ""         // nothing binds the card
	BondCaller   Bond = "caller"   // it waits for its caller
	BondOwner    Bond = "owner"    // it waits for the owner
	BondAllowed  Bond = "allowed"  // allowed: the bond lets go
	BondRejected Bond = "rejected" // rejected: it tightens and drags the card down
	BondEnded    Bond = "ended"    // no longer waits, nobody judged it
)

// Waits reports whether a card with this bond waits for an answer.
func (b Bond) Waits() bool { return b == BondCaller || b == BondOwner }

// BondOrder is what matters first: of a task's approvals for its card, and of
// a row's cards for their names.
var BondOrder = []Bond{BondOwner, BondRejected, BondEnded, BondAllowed, BondCaller}

// approvalWait is how long an approval has to be seen waiting, from one read
// of its source to a later one, before a play tells that it waits: most are
// answered within seconds. The status is read every 5 s, so this is two reads
// in a row; it is a little less, for a read that comes early.
const approvalWait = 4 * time.Second

// Approval is one approval as its source's newest good read has it, on its
// task's card (Bond, Tool, By, Caller and Decider are its own). Quiet: this
// read is its source's first, or the first after a gap or a cut, so how the
// approval stands is no news, but a need of the owner's of one that was known
// to wait. Gone: its task has no row any more. Behind: it waits, but its
// task waits by another request, a question too (service.TaskWait).
type Approval struct {
	ID          string
	Card        MotionCard
	Quiet, Gone bool
	Behind      bool
}

// observation tells one good read of a source from the next: this Mac's by its
// time, a paired Mac's by the count of its answers, as one answer comes with
// many reads of this Mac.
type observation struct {
	at    time.Time
	reads int64
}

// approvalNow is one approval as a read has it: its task, what it asks for,
// how it stands (for the owner by the needs selection,
// service.StatusApproval.NeedsOwner), who decided it, and the handles of the
// agent that answers it and of the one that did, "" when not known.
type approvalNow struct {
	id, task, tool  string
	bond            Bond
	behind          bool // it waits, and its task waits by another request (service.TaskWait)
	by              string
	caller, decider string
}

// approvalsOf are the approvals of the read s.
func approvalsOf(s service.Status) (out []approvalNow) {
	waits := s.TaskWaits()
	for _, a := range s.Approvals {
		bond := BondCaller
		if a.NeedsOwner() {
			bond = BondOwner
		}
		out = append(out, approvalNow{id: a.ID, task: a.TaskID, tool: a.Tool, bond: bond, behind: waits[a.TaskID].ID != a.ID, caller: a.Caller})
	}
	for _, e := range s.EndedApprovals {
		bond := BondEnded
		switch e.Choice {
		case service.RequestAllowedOnce, service.RequestAllowedAlways:
			bond = BondAllowed
		case service.RequestRejected:
			bond = BondRejected
		}
		out = append(out, approvalNow{id: e.ID, task: e.TaskID, tool: e.Tool, bond: bond, by: e.By, caller: e.Caller, decider: e.Decider})
	}
	return out
}

// approvalSeen is an approval that a source has, since the first read that had
// it; ripe once a play may tell of it: it had waited approvalWait, or its end
// is news.
type approvalSeen struct {
	Approval
	key   string
	since time.Time
	ripe  bool
}

// seeApprovals are the approvals of next's read of source id, read at at. An
// end that src (nil: never read) did not have is news, whether a read saw it
// wait or not. One that is in neither list is forgotten: how it ended is not
// known. A cut read says nothing. The facts are always this read's; whether it
// is another answer than the last only counts for how long an approval was seen
// waiting. A count that went back is a new worker's, as after a gap.
func seeApprovals(id string, read []approvalNow, src, next *motionSource, who map[string]MotionCaller, at time.Time) (out []approvalSeen) {
	quiet := src == nil || src.hold != "" || next.observed.reads < src.observed.reads
	if src == nil {
		src = &motionSource{}
	}
	if next.hold != "" {
		for _, a := range src.approvals {
			a.Quiet = false
			out = append(out, a)
		}
		return out
	}
	known := func(handle string) MotionCaller {
		c, ok := who[handle]
		if ok {
			c.Key = id + "/" + handle
		}
		return c
	}
	for _, now := range read {
		var a approvalSeen
		row := next.rows[now.task]
		i := slices.IndexFunc(src.approvals, func(s approvalSeen) bool { return s.key == now.id })
		switch {
		case i >= 0:
			a = src.approvals[i]
		case now.bond.Waits() && row == nil:
			continue
		default:
			a = approvalSeen{key: now.id, since: at}
		}
		news := i < 0 || a.Card.Bond.Waits()
		if row != nil {
			// A row of approvals has no hands, and its cards show their faces.
			a.Card = row.card(id + "/" + now.task)
			a.Card.Swarm, a.Card.Queued = "", false
		}
		a.ID, a.Quiet, a.Gone = id+"/"+now.id, quiet && (i < 0 || now.bond != BondOwner), row == nil
		a.Behind = now.behind
		a.Card.Approval, a.Card.Bond, a.Card.Tool, a.Card.By = a.ID, now.bond, now.tool, now.by
		a.Card.Caller, a.Card.Decider = known(now.caller), known(now.decider)
		if !now.bond.Waits() {
			a.ripe = a.ripe || news && !quiet && a.Card.Task != "" // without a row it has no card
		} else {
			a.ripe = a.ripe || a.Quiet || src.observed != next.observed && at.Sub(a.since) >= approvalWait
		}
		out = append(out, a)
	}
	return out
}

// tellable sets Approvals and Needs from every source of m, this Mac first.
func (w *MotionWatch) tellable(m Model) {
	w.Approvals, w.Needs = nil, nil
	ids := []string{""}
	for _, mp := range m.Machines {
		if mp.pairing != "" {
			ids = append(ids, mp.pairing)
		}
	}
	for _, id := range ids {
		src := w.sources[id]
		if src == nil {
			continue
		}
		for _, f := range src.needs {
			f.Waits = f.Waits && src.hold == ""
			w.Needs = append(w.Needs, f)
		}
		for _, a := range src.approvals {
			if a.ripe {
				// An away source's stand as they were, and are no news again.
				a.Quiet = a.Quiet && src.hold == ""
				w.Approvals = append(w.Approvals, a.Approval)
			}
		}
	}
}

// Told is what the owner has seen of an approval on the island (Seen), and the
// last way it stood that is no news to them (Past): seen, there from the
// start, or let go by without a play.
type Told struct{ Seen, Past Bond }

// tells reports whether a has something to tell beyond t. That it waits is told
// once, that it needs the owner each time it turns to them, an answer always;
// that it ended with nobody's answer, only to who saw it wait.
// A task that ended plays its own end.
func (a Approval) tells(t Told) bool {
	b := a.Card.Bond
	switch b {
	case t.Past:
		return false
	case BondCaller:
		return t.Past == BondNone
	case BondEnded:
		return t.Seen.Waits() && !a.Gone
	}
	return true
}

// ApprovalCards are the cards of a play that tells all of all beyond told, one
// a task, beside or in place of the cards that show already (shown, nil for a
// new play). A task's card shows one of its approvals whole, by BondOrder: the
// one that the task waits by, or an end not told yet; without any, what it
// showed, unless that waits behind another request now. It says what that one
// asks to use unless the others ask for something else. passed are the
// ends that another approval of their task speaks before.
func ApprovalCards(all []Approval, told map[string]Told, shown []MotionCard) (cards []MotionCard, passed []string) {
	type choice struct {
		best  Approval
		found bool
		tool  *string // what the first one asks to use
		mixed bool
		ends  []string
	}
	tasks := map[string]*choice{}
	var order []string
	for _, c := range shown {
		tasks[c.Task] = &choice{}
		order = append(order, c.Task)
	}
	for _, a := range all {
		tells := a.tells(told[a.ID])
		if !a.Card.Bond.Waits() && !tells {
			continue
		}
		t := tasks[a.Card.Task]
		if t == nil {
			t = &choice{}
			tasks[a.Card.Task] = t
			order = append(order, a.Card.Task)
		}
		if t.tool == nil {
			t.tool = &a.Card.Tool
		}
		t.mixed = t.mixed || *t.tool != a.Card.Tool
		if a.Behind {
			continue
		}
		if !a.Card.Bond.Waits() {
			t.ends = append(t.ends, a.ID)
		}
		if !t.found || slices.Index(BondOrder, a.Card.Bond) < slices.Index(BondOrder, t.best.Card.Bond) {
			t.best, t.found = a, true
		}
	}
	for i, task := range order {
		t := tasks[task]
		if i >= len(shown) && !t.found {
			continue
		}
		var on MotionCard
		if i < len(shown) {
			on = shown[i]
			if !t.found {
				// It stands, as the newest read has it.
				k := slices.IndexFunc(all, func(a Approval) bool { return a.ID == on.Approval })
				if k < 0 || all[k].Behind {
					continue
				}
				t.best = all[k]
			}
		}
		c := t.best.Card
		for _, id := range t.ends {
			if id != t.best.ID {
				passed = append(passed, id)
			}
		}
		if i >= len(shown) && !t.best.tells(told[c.Approval]) {
			continue
		}
		if t.mixed {
			c.Tool = ""
		}
		switch seen := told[c.Approval].Seen; {
		case on.Approval == c.Approval && (on.Bond.Waits() || on.Bond == c.Bond):
			c.Was = on.Bond
		case seen.Waits():
			c.Was = seen
		}
		cards = append(cards, c)
	}
	return cards, passed
}

// ApprovalEvent is the play of cards, all that it has.
func ApprovalEvent(cards []MotionCard) MotionEvent {
	e := MotionEvent{Kind: MotionApproval, Cards: cards, Count: len(cards)}
	unknown := false
	for _, c := range cards {
		e.Tasks = append(e.Tasks, c.Task)
		local := c.Task != "" && c.Task[0] == '/'
		e.Local, e.Peer = e.Local || local, e.Peer || !local
		unknown = unknown || c.Caller.Key == ""
		if c.Caller.Key != "" && !slices.ContainsFunc(e.Callers, func(h MotionCaller) bool { return h.Key == c.Caller.Key }) {
			e.Callers = append(e.Callers, c.Caller)
		}
	}
	if len(e.Callers) == 1 && !unknown {
		e.Caller, e.CallerKey = e.Callers[0].Harness, e.Callers[0].Key
	}
	return e
}

// Bonds counts an approval play's cards by their bond after it.
func (e MotionEvent) Bonds() map[Bond]int {
	out := map[Bond]int{}
	for _, c := range e.Cards {
		out[c.Bond]++
	}
	return out
}
