package menubar

import (
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/service"
)

// The owner's questions and the tasks whose work has an unknown end, as the
// island plays them, each once. The queue keeps which were told; the row is
// built from the newest read when its turn comes (NeedRow). An approval has its
// own plays (motion_approval.go), a connection none.

// Ear is what the island's ear shows of m: the needs that the icon's badge
// stands for, and whether a fresh read says that one of them waits.
func (m Model) Ear() (needs int, fresh bool) {
	return len(m.Counted), m.StatusRead && !m.Stale && m.Online && m.NeedsFresh
}

// NeedFact is one question, or one task whose work has an unknown end, by its
// source's newest good read: its task's gold card, and whether it waits for the
// owner now, as an alert and by a read that is still good. A question that
// waits for its caller is a fact too, so one that comes back is known. Quiet:
// it is no news (the source's first read, or the first after a gap or a cut).
type NeedFact struct {
	ID           string
	Card         MotionCard
	Waits, Quiet bool

	handle string
}

// needFacts are the ones of a read: selected are its needs (attention.Needs).
func needFacts(selected []attention.Need, questions []service.StatusQuestion) (out []NeedFact) {
	for _, n := range selected {
		if n.Kind == attention.Question || n.Kind == attention.Resolve {
			out = append(out, NeedFact{ID: n.Kind + "/" + n.ID, Card: MotionCard{Task: n.TaskID, Need: n.Face()}, Waits: n.Alerts(), handle: n.Handle})
		}
	}
	for _, q := range questions {
		if id := attention.Question + "/" + q.ID; !slices.ContainsFunc(out, func(f NeedFact) bool { return f.ID == id }) {
			out = append(out, NeedFact{ID: id})
		}
	}
	return out
}

// seeNeeds are the facts of read with their source's ids and their cards.
func seeNeeds(id string, read []NeedFact, quiet bool, rows map[string]*motionRow, who map[string]MotionCaller) (out []NeedFact) {
	for _, f := range read {
		c := MotionCard{Task: id + "/" + f.Card.Task, Harness: who[f.handle].Harness, Name: who[f.handle].Short()}
		if row := rows[f.Card.Task]; row != nil {
			c = row.card(c.Task)
			c.Swarm, c.Queued = "", false // a row of needs has no hands
		}
		c.Need = f.Card.Need
		out = append(out, NeedFact{ID: id + "/" + f.ID, Card: c, Waits: f.Waits, Quiet: quiet})
	}
	return out
}

// NeedRow is the play of the facts named by ids: one card a task, all of them
// counted.
func NeedRow(facts []NeedFact, ids []string) MotionEvent {
	e := MotionEvent{Kind: MotionNeed}
	for _, f := range facts {
		if !f.Waits || !slices.Contains(ids, f.ID) || slices.Contains(e.Tasks, f.Card.Task) {
			continue
		}
		if e.Tasks = append(e.Tasks, f.Card.Task); len(e.Cards) < MotionCards {
			e.Cards = append(e.Cards, f.Card)
		}
		e.Count++
		local := strings.HasPrefix(f.Card.Task, "/")
		e.Local, e.Peer = e.Local || local, e.Peer || !local
	}
	return e
}
