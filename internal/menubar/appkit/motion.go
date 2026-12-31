package appkit

import (
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/task"
)

// The plays of the menu bar icon: events of one kind that
// arrive within mergeWindow of the first become one play; in the strip a
// play starts at least playGap after the last one ended; a play draws at most
// menubar.MotionCards cards and counts the rest.
const (
	mergeWindow = 400 * time.Millisecond
	playGap     = 3 * time.Second
)

// The island's buffer has no gap: a play holds bufferHold after its end
// (islandPlan.last) when something waits, else playHold.
const bufferHold = time.Second

type motionQueue struct {
	pending []menubar.MotionEvent
	// approvals are the newest facts, told what the owner has seen of each. The
	// pending approval play is what the ones tell beyond the other (tell), so it
	// is never older than they are. asked is since when it waits for its images.
	approvals []menubar.Approval
	told      map[string]menubar.Told
	asked     time.Time
	// needs are the newest facts of the needs, needsTold the ids of those that
	// were told. What waits in pending for them is only the ids not told yet:
	// pop builds the row.
	needs     []menubar.NeedFact
	needsTold map[string]bool
	since     time.Time
	lastEnd   time.Time
	playing   bool
}

// add merges events into the pending play of their kind, in arrival order.
func (q *motionQueue) add(now time.Time, events ...menubar.MotionEvent) {
	for _, e := range events {
		if e.Count <= 0 {
			continue
		}
		if len(q.pending) == 0 {
			q.since = now
		}
		merged := false
		for i := range q.pending {
			p := &q.pending[i]
			if p.Kind != e.Kind {
				continue
			}
			merged = true
			mergeInto(p, e)
		}
		if !merged {
			e.Cards = append([]menubar.MotionCard(nil), e.Cards...)
			e.Held = append([]menubar.MotionCard(nil), e.Held...)
			e.Tasks = append([]string(nil), e.Tasks...)
			e.Swarms = append([]string(nil), e.Swarms...)
			e.Callers = append([]menubar.MotionCaller(nil), e.Callers...)
			q.pending = append(q.pending, e)
		}
	}
}

// mergeInto adds e's cards, callers and counts to p, an event of its kind.
func mergeInto(p *menubar.MotionEvent, e menubar.MotionEvent) {
	had := map[string]bool{}
	for _, t := range p.Tasks {
		had[t] = true
	}
	for _, c := range e.Cards {
		if len(p.Cards) < menubar.MotionCards && (c.Task == "" || !had[c.Task]) {
			p.Cards = append(p.Cards, c)
		}
	}
	// Each task counts once: a task already in the play adds
	// nothing.
	added := e.Count
	for _, t := range e.Tasks {
		if had[t] {
			added--
			continue
		}
		had[t] = true
		p.Tasks = append(p.Tasks, t)
	}
	if p.Caller != e.Caller {
		p.Caller = ""
	}
	for _, s := range e.Swarms {
		if !slices.Contains(p.Swarms, s) {
			p.Swarms = append(p.Swarms, s)
		}
	}
	p.Count += added
	p.Passed += e.Passed
	p.Rejected += e.Rejected
	p.Broken += e.Broken
	p.Local, p.Peer = p.Local || e.Local, p.Peer || e.Peer
	p.Held = laterHand(*p, e)
	if p.CallerKey != e.CallerKey {
		p.CallerKey = "" // a mixed play: no name, no hand
	}
	for _, c := range e.Callers {
		if !slices.ContainsFunc(p.Callers, func(h menubar.MotionCaller) bool { return h.Key == c.Key }) {
			p.Callers = append(p.Callers, c)
		}
	}
}

// hear takes the newest facts of the approvals and returns the ones that
// waited for their play and have nothing to tell any more (Count 0: none).
func (q *motionQueue) hear(now time.Time, facts []menubar.Approval) (dropped menubar.MotionEvent) {
	told := map[string]menubar.Told{}
	for _, a := range facts {
		t := q.told[a.ID]
		if a.Quiet {
			t.Past = a.Card.Bond
		}
		told[a.ID] = t
	}
	var had []menubar.MotionCard
	if i := q.approval(); i >= 0 {
		had = q.pending[i].Cards
	}
	q.approvals, q.told = facts, told
	q.tell(now)
	var gone []menubar.MotionCard
	for _, c := range had {
		if i := q.approval(); i < 0 || !slices.ContainsFunc(q.pending[i].Cards, func(d menubar.MotionCard) bool { return d.Approval == c.Approval }) {
			gone = append(gone, c)
		}
	}
	return menubar.ApprovalEvent(gone)
}

// hearNeeds takes the newest facts of the needs: the ones that wait and were
// not told wait for a play, none else.
func (q *motionQueue) hearNeeds(now time.Time, facts []menubar.NeedFact) {
	told, wait := map[string]bool{}, menubar.MotionEvent{Kind: menubar.MotionNeed}
	for _, f := range facts {
		told[f.ID] = q.needsTold[f.ID] || f.Waits && f.Quiet
		if f.Waits && !told[f.ID] {
			wait.Tasks = append(wait.Tasks, f.ID)
		}
	}
	q.needs, q.needsTold, wait.Count = facts, told, len(wait.Tasks)
	i := slices.IndexFunc(q.pending, func(e menubar.MotionEvent) bool { return e.Kind == menubar.MotionNeed })
	switch {
	case i < 0:
		q.add(now, wait)
	case wait.Count == 0:
		q.pending = slices.Delete(q.pending, i, i+1)
	default:
		q.pending[i] = wait
	}
}

// row is e, which waits, as it plays: of needs their row by the newest facts.
func (q *motionQueue) row(e menubar.MotionEvent) menubar.MotionEvent {
	if e.Kind == menubar.MotionNeed {
		return menubar.NeedRow(q.needs, e.Tasks)
	}
	return e
}

// toldNeeds notes that the needs waiting in e are told, or let go by.
func (q *motionQueue) toldNeeds(e menubar.MotionEvent) {
	if e.Kind == menubar.MotionNeed {
		for _, id := range e.Tasks {
			q.needsTold[id] = true
		}
	}
}

// approval is where the approval play waits in pending, -1 when none does.
func (q *motionQueue) approval() int {
	return slices.IndexFunc(q.pending, func(e menubar.MotionEvent) bool { return e.Kind == menubar.MotionApproval })
}

// tell sets the pending approval play to what the approvals tell now, in the
// place it has.
func (q *motionQueue) tell(now time.Time) {
	cards, passed := menubar.ApprovalCards(q.approvals, q.told, nil)
	for _, a := range q.approvals {
		t, b := q.told[a.ID], a.Card.Bond
		waits := slices.ContainsFunc(cards, func(c menubar.MotionCard) bool { return c.Approval == a.ID })
		if slices.Contains(passed, a.ID) || !waits && t.Past == menubar.BondOwner && b == menubar.BondCaller {
			// Another answer of its task speaks, or it went back to its caller.
			t.Past = b
			q.told[a.ID] = t
		}
	}
	i, e := q.approval(), menubar.ApprovalEvent(cards)
	switch {
	case len(cards) == 0 && i >= 0:
		q.pending = slices.Delete(q.pending, i, i+1)
	case len(cards) == 0:
	case i >= 0:
		had := q.pending[i].Cards
		q.pending[i] = e
		if slices.ContainsFunc(e.Cards, func(c menubar.MotionCard) bool {
			return slices.ContainsFunc(had, func(d menubar.MotionCard) bool { return d.Approval == c.Approval })
		}) {
			return // the same play goes on, and so does its wait
		}
	default:
		if len(q.pending) == 0 {
			q.since = now
		}
		q.pending = append(q.pending, e)
	}
	q.asked = time.Time{}
}

// shows notes that e shows from now on: of an approval play, that the owner
// has seen its cards.
func (q *motionQueue) shows(now time.Time, e menubar.MotionEvent) {
	if e.Kind != menubar.MotionApproval {
		return
	}
	for _, c := range e.Cards {
		q.told[c.Approval] = menubar.Told{Seen: c.Bond, Past: c.Bond}
	}
	q.tell(now)
}

// joined is the island's play e that shows with what waits of its kind joined
// to its row, when that can join: once a play of another kind waits none does,
// and one card alone is never joined, but that its approval's change changes
// the bond it shows. A row of needs takes none: it says what was true when it
// came.
func (q *motionQueue) joined(e menubar.MotionEvent) (menubar.MotionEvent, bool) {
	if len(q.pending) != 1 || q.pending[0].Kind != e.Kind || e.Kind == menubar.MotionNeed {
		return e, false
	}
	one := oneCard(e)
	if e.Kind != menubar.MotionApproval {
		if one {
			return e, false
		}
		e.Cards, e.Tasks, e.Swarms, e.Callers = slices.Clone(e.Cards), slices.Clone(e.Tasks), slices.Clone(e.Swarms), slices.Clone(e.Callers)
		mergeInto(&e, q.pending[0])
		return e, true
	}
	if one && !slices.Contains(q.pending[0].Tasks, e.Tasks[0]) {
		return e, false
	}
	cards, _ := menubar.ApprovalCards(q.approvals, q.told, e.Cards)
	if one {
		cards = cards[:1]
	}
	row := menubar.ApprovalEvent(cards)
	return row, oneCard(row) == one // a row that shrinks to one card is another play
}

// laterHand is the hand on the table of a play that merges e into p (p's
// tasks already include e's): the later read's hand of the same caller,
// without any task the play deals or starts, shown or not; none when the
// callers differ.
func laterHand(p, e menubar.MotionEvent) []menubar.MotionCard {
	if p.CallerKey == "" || p.CallerKey != e.CallerKey {
		return nil
	}
	var held []menubar.MotionCard
	for _, h := range e.Held {
		if !slices.Contains(p.Tasks, h.Task) {
			held = append(held, h)
		}
	}
	return held
}

// ready reports whether a play may start now: one is pending, none runs,
// the merge window has passed and the gap since the last play has.
func (q *motionQueue) ready(now time.Time, gap time.Duration) bool {
	return !q.playing && len(q.pending) > 0 && now.Sub(q.since) >= mergeWindow && (q.lastEnd.IsZero() || now.Sub(q.lastEnd) >= gap)
}

// next is the play that starts now (ready): the oldest pending one.
func (q *motionQueue) next(now time.Time, gap time.Duration) (menubar.MotionEvent, bool) {
	if !q.ready(now, gap) {
		return menubar.MotionEvent{}, false
	}
	return q.pop(now), true
}

// pop takes the oldest pending play to play it now.
func (q *motionQueue) pop(now time.Time) menubar.MotionEvent {
	e := q.pending[0]
	q.pending = q.pending[1:]
	q.since, q.playing = now, true
	q.toldNeeds(e)
	e = q.row(e)
	q.shows(now, e)
	return e
}

// join takes what joined has put into the play that shows, now row, and
// returns it for the log.
func (q *motionQueue) join(now time.Time, row menubar.MotionEvent) menubar.MotionEvent {
	e := q.pending[0]
	if e.Kind == menubar.MotionApproval {
		e = menubar.ApprovalEvent(slices.DeleteFunc(slices.Clone(e.Cards), func(c menubar.MotionCard) bool { return !slices.Contains(row.Tasks, c.Task) }))
	}
	q.pending = nil
	q.shows(now, row)
	return e
}

// ended records the end of a play.
func (q *motionQueue) ended(at time.Time) { q.lastEnd, q.playing = at, false }

// drop forgets the pending plays that out names, all without it: the popover
// is open (it shows the real deal), the motion is off, or there is no place for
// them. What an approval would have told is no news any more.
func (q *motionQueue) drop(out func(menubar.MotionEvent) bool) {
	q.pending = slices.DeleteFunc(q.pending, func(e menubar.MotionEvent) bool {
		if out != nil && !out(e) {
			return false
		}
		q.toldNeeds(e)
		if e.Kind == menubar.MotionApproval {
			q.asked = time.Time{}
			for _, c := range e.Cards {
				q.told[c.Approval] = menubar.Told{Seen: q.told[c.Approval].Seen, Past: c.Bond}
			}
		}
		return true
	})
}

// The plays' lengths, long enough that a play is seen whole. The strip
// holds its end; a card pops out of the deck, turns at a report or
// breathes at a start, the cards one stagger apart. The
// one-shots: the simplified burn, the mark's ghost lifting
// before it burns, its swarm fan (the fan's cards fanStagger apart), the
// star's kick and the settle of a need's card (not a play). Reduce Motion
// fades in and out and holds.
const (
	stripTail      = 300 * time.Millisecond
	playHold       = 2500 * time.Millisecond
	cardPop        = 450 * time.Millisecond
	cardStagger    = 140 * time.Millisecond
	turnLength     = 365 * time.Millisecond
	burnFrameCount = 8
	burnLength     = 730 * time.Millisecond
	ghostLift      = 200 * time.Millisecond
	fanLength      = 500 * time.Millisecond
	fanStagger     = 40 * time.Millisecond
	breathLength   = 840 * time.Millisecond
	kickLength     = 420 * time.Millisecond
	settleLength   = 220 * time.Millisecond
	reducedFade    = 120 * time.Millisecond
)

// stripLength is how long a strip play of n cards runs: the cards'
// motions one stagger apart, the hold, and stripTail (the length the
// strip has had since it shared the removed panel's timing).
func stripLength(kind string, n int) time.Duration {
	n = max(n, 1)
	return time.Duration(n-1)*cardStagger + cardMotion(kind) + playHold + stripTail
}

// cardMotion is one card's motion in a strip play of kind: a deal's pop,
// a report's turn, a cancel's burn, a start's breath.
func cardMotion(kind string) time.Duration {
	switch kind {
	case menubar.MotionReport:
		return turnLength
	case menubar.MotionCancel:
		return burnLength
	case menubar.MotionStart:
		return breathLength
	}
	return cardPop
}

// look is what the icon's drawing depends on besides the model, sampled
// with the appearance (at most once a second without a data change).
// inBar is the item's place in a menu bar strip (itemInBar), sampled only
// for an unoccluded item; occluded is its window's raw occlusion. Occlusion says nothing about full screen:
// the play's destination is read fresh when a play would start and while
// it runs (islandDest).
type look struct {
	dark, reduce, inBar, occluded bool
}

// motionGate is what the icon may do now.
type motionGate struct {
	// mode is the setting, Off until the first good settings read (a
	// later failed read keeps the last good one in the model).
	mode string
	// repeat lets the star turn and the need hop: a fresh, online status
	// read, the item visible, no Reduce Motion. Without it the mark keeps
	// its last face, still.
	repeat bool
	reduce bool
	// open is the popover open.
	open bool
	// visible is the item drawn: in a menu bar strip and not occluded.
	// Any other item is parked, and its plays go to the island (route).
	visible bool
	// occluded is the raw evidence, for the play log only.
	occluded bool
}

// item is the item's place for the play log: visible or parked.
func (g motionGate) item() string {
	if g.visible {
		return "visible"
	}
	return "parked"
}

// holds is why the gate holds plays ("" when it does not): the setting
// is Off or the popover is open. The destination decides the rest
// (islandDest).
func (g motionGate) holds() string {
	switch {
	case g.mode == task.MenuBarMotionOff:
		return "off"
	case g.open:
		return "popover"
	}
	return ""
}

func gateOf(m menubar.Model, open bool, l look) motionGate {
	g := motionGate{mode: task.MenuBarMotionOff, reduce: l.reduce, open: open, visible: l.inBar && !l.occluded, occluded: l.occluded}
	if m.SettingsRead {
		g.mode = task.Settings(m.Settings).MenuBarMotionMode()
	}
	fresh := m.StatusRead && !m.Stale && m.Online
	g.repeat = g.mode != task.MenuBarMotionOff && fresh && g.visible && !l.reduce
	return g
}

// Settle kinds: how the mark leaves a need.
const (
	settleNone = ""
	settleMove = "move" // lowers from its lift and tilt (220 ms)
	settleFade = "fade" // Reduce Motion: a 120 ms fade
)

// settleOf is how the mark leaves a need that ended: when it was lifted
// (hopping or still) and its state is no longer needs-you. It is the end
// of the hop, not a play: it follows the hop's guards (g.repeat), and
// under Reduce Motion it is a fade; otherwise the mark just takes its
// place.
func settleOf(prevState string, wasUp bool, state string, g motionGate) string {
	if prevState != "needs-you" || state == "needs-you" || !wasUp || g.mode == task.MenuBarMotionOff {
		return settleNone
	}
	switch {
	case g.reduce:
		return settleFade
	case g.repeat:
		return settleMove
	}
	return settleNone
}

// loops is the mark's motion for an icon state: the star turns while an
// executor works on a fresh source, a need hops while one comes from a
// fresh source (Model.NeedsFresh); both only with g.repeat. A need that
// does not hop stays lifted and tilted, still.
func loops(m menubar.Model, state string, g motionGate) (spin, hop, lifted bool) {
	spin = state == "working" && m.ExecutorsWorking > 0 && g.repeat
	needs := state == "needs-you"
	hop = needs && m.NeedsFresh && g.repeat
	return spin, hop, needs && !hop
}

// cancels is why the change from prev ends the play in progress ("" when
// it does not): plays are no longer allowed (motionGate.holds), the mode
// changed, or Reduce Motion came on (a play started reduced may finish).
func (g motionGate) cancels(prev motionGate) string {
	switch {
	case g.holds() != "":
		return g.holds()
	case g.mode != prev.mode:
		return "mode"
	case g.reduce && !prev.reduce:
		return "reduce"
	}
	return ""
}

// moves reports whether a play of kind that went to route must end
// because its route changed (the item was parked or came back): a play
// never jumps from one place to another.
func (g motionGate) moves(kind, route string) bool {
	return g.route(kind) != route
}

// The mini row: the deck (the caller's logo, deals only), the caller's
// hand on the table dim in place, the play's cards, "+N". Geometry in
// points, y down.
type miniRow struct {
	card   extent
	gap    float64
	deck   float64
	logo   float64
	edge   float64
	radius float64
	mono   string // the strip draws logos in the menu bar's one color
	fontPt float64
	// most is how many cards the row shows (0: menubar.MotionCards); the
	// island lowers it until the row fits (fit).
	most int
}

var stripRow = miniRow{card: extent{W: 9, H: 13}, gap: 2, deck: 11, logo: 7, edge: 1.2, radius: 2, fontPt: 9}

// decked reports whether a row of kind starts with the caller's logo as
// its deck: a deal in a row with a deck (the strip's).
func (r miniRow) decked(kind string) bool { return kind == menubar.MotionDeal && r.deck > 0 }

// extent is a width and a height in points.
type extent struct{ W, H float64 }

// rowCard is one card the row shows: held is a card of the caller's hand
// already on the table (drawn dim, not dealt).
type rowCard struct {
	menubar.MotionCard
	held bool
}

// rowCards are the cards a play shows, at most MotionCards: the play's
// cards first, then the newest of the hand that still fit, in arrival
// order; then each swarm's cards together (one hand), placed where the
// swarm first shows. hidden counts the rest for "+N"; front is true when
// only held cards were left out, so "+N" stands before the cards, as the
// older ones are.
func rowCards(e menubar.MotionEvent) (cards []rowCard, hidden int, front bool) {
	return rowCardsOf(e, menubar.MotionCards)
}

// cards are the cards the row shows (rowCards, at most r.most).
func (r miniRow) cards(e menubar.MotionEvent) (cards []rowCard, hidden int, front bool) {
	if r.most > 0 {
		return rowCardsOf(e, r.most)
	}
	return rowCards(e)
}

// fit is the row that shows e within room points (width measures a row):
// fewer cards, the first ones kept and "+N" counting the rest, down to
// one card.
func (r miniRow) fit(e menubar.MotionEvent, room float64, width func(miniRow, menubar.MotionEvent) float64) miniRow {
	r.most = menubar.MotionCards
	for r.most > 1 && width(r, e) > room {
		r.most--
	}
	return r
}

// rowCardsOf are the cards a row of at most most cards shows (rowCards).
func rowCardsOf(e menubar.MotionEvent, most int) (cards []rowCard, hidden int, front bool) {
	own := e.Cards
	if len(own) > most {
		own = own[:most]
	}
	e.Cards = own
	room := most - len(e.Cards)
	held := e.Held
	if room < 0 {
		room = 0
	}
	if len(held) > room {
		held = held[len(held)-room:]
	}
	var list []rowCard
	for _, c := range held {
		list = append(list, rowCard{c, true})
	}
	for _, c := range e.Cards {
		list = append(list, rowCard{c, false})
	}
	// Group each swarm where it first shows, keeping order inside.
	done := map[int]bool{}
	for i, c := range list {
		if done[i] {
			continue
		}
		cards = append(cards, c)
		done[i] = true
		if c.Swarm == "" {
			continue
		}
		for j := i + 1; j < len(list); j++ {
			if !done[j] && list[j].Swarm == c.Swarm {
				cards = append(cards, list[j])
				done[j] = true
			}
		}
	}
	newHidden := e.Count - len(e.Cards)
	heldHidden := len(e.Held) - len(held)
	return cards, newHidden + heldHidden, newHidden == 0 && heldHidden > 0
}

// cardPlace is where a card stands in the row: its frame's origin and its
// turn (radians) about a point pivot card heights below its top edge
// (fanPivot when 0: a swarm's hand; 1: the island's gentle fan turns about
// the card's foot).
type cardPlace struct {
	x, y, rot, pivot float64
}

// pivotOf is the place's pivot (fanPivot by default).
func (c cardPlace) pivotOf() float64 {
	if c.pivot == 0 {
		return fanPivot
	}
	return c.pivot
}

// The fan of one swarm's hand: cards step half a card apart and turn
// fanStep each, at most fanMax from upright, about a pivot fanPivot card
// heights below their top edge; the outer cards sit a little lower.
const (
	fanStep  = 10 * math.Pi / 180
	fanMax   = 24 * math.Pi / 180
	fanPivot = 1.6
)

// layout places the row's cards after the deck (deals) and a front "+N"
// of width moreW, and returns where the "+N" goes and the row's width.
func (r miniRow) layout(cards []rowCard, deck bool, moreW float64, front bool) (places []cardPlace, moreX, width float64) {
	x := 0.
	if deck {
		x += r.deck + 4
	}
	if front && moreW > 0 {
		moreX = x
		x += moreW + 3
	}
	margin := r.card.W * .35
	for i := 0; i < len(cards); {
		c := cards[i]
		if c.Swarm == "" {
			places = append(places, cardPlace{x: x})
			x += r.card.W + r.gap
			i++
			continue
		}
		j := i
		for j < len(cards) && cards[j].Swarm == c.Swarm {
			j++
		}
		n := j - i
		// A hand's outer cards turn out past their frames: room on both
		// sides.
		x += margin
		step := r.card.W * .5
		mid := float64(n-1) / 2
		for k := 0; k < n; k++ {
			off := float64(k) - mid
			rot := math.Max(-fanMax, math.Min(fanMax, off*fanStep))
			places = append(places, cardPlace{x: x + float64(k)*step, y: math.Abs(off) * .6, rot: rot})
		}
		x += float64(n-1)*step + r.card.W + margin + r.gap
		i = j
	}
	width = x - r.gap
	if len(cards) == 0 {
		width = x
	}
	if !front && moreW > 0 {
		moreX = width + 3
		width = moreX + moreW
	}
	return places, moreX, width
}

// more is the "+N" text of n hidden cards.
func more(n int) string {
	if n <= 0 {
		return ""
	}
	return "+" + strconv.Itoa(n)
}
