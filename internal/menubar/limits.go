package menubar

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/limitsview"
)

// The limit cards of the Usage tab (menubar-limits.md): the daemon's limits
// document (limits-view.md), the one document that the phone draws too. This
// file reads it and words its instants against the clock of each poll, also a
// forecast's time left (limitsview.FullIn); every percent, bar part and
// projection is the document's.

// LimitsView is the model of the limit cards: the cards of the last good
// document, worded at the poll's time. Failed marks a read that failed
// after it; the cards stay. AsOf is the document's time.
type LimitsView struct {
	Read    bool        `json:"read"`
	Failed  bool        `json:"failed,omitempty"`
	AsOf    string      `json:"asOf,omitempty"`
	Cards   []LimitCard `json:"cards"`
	Away    []LimitAway `json:"away,omitempty"`
	CutLine string      `json:"cutLine,omitempty"`
}

// LimitAway is a machine that did not answer, with the usage view's line.
type LimitAway struct {
	Line   string `json:"line"`
	Reason string `json:"reason,omitempty"`
}

// LimitCard is one provider account. Plan is the subscription tier. Qualifier
// follows the provider name on its line, only when two cards would look the
// same: the account key when the provider has cards of more than one, the
// machine when a key has more than one card, "MACHINE · no reading" for a
// card of refusals only. Fresh is the freshness slot. Source
// is the provider name's tooltip, "from SOURCE · MACHINE · AGE". Lines are
// the reached limits of no window (the warning color); Notes the quiet status
// lines ("1 of 5 windows unread"). Top is the card's row on the summary card.
type LimitCard struct {
	Provider  string       `json:"provider"`
	Name      string       `json:"name"`
	Plan      string       `json:"plan,omitempty"`
	Qualifier string       `json:"qualifier,omitempty"`
	Fresh     LimitFresh   `json:"fresh"`
	Source    string       `json:"source,omitempty"`
	Windows   []LimitMeter `json:"windows"`
	Lines     []string     `json:"lines,omitempty"`
	Notes     []string     `json:"notes,omitempty"`
	Top       LimitTop     `json:"top"`
}

// LimitFresh is a card's freshness slot, the right end under the bar on the
// summary row and under the name on the card. State is the document's typed
// state at this poll: "fresh" (the slot is empty), "old" (grey Age) or
// "stale" (the read-error icon, Age in the warning color, the row faded); ""
// for a card with no reading. Machine is the stale reading's machine, for the
// card's slot only, "" when the qualifier names it. Tip is the slot's tooltip and accessible label, a whole
// sentence.
type LimitFresh struct {
	State   limitsview.Freshness `json:"state,omitempty"`
	Age     string               `json:"age,omitempty"`
	Machine string               `json:"machine,omitempty"`
	Tip     string               `json:"tip,omitempty"`
}

// LimitTop is a card's row on the summary card: its tightest window (Window,
// -1 for none), chosen here: a limit reached on it, then full before its
// reset at its pace, then the highest percent; a reset window last. The row's
// second line is Line, always the window (its name with its group), then
// Status, the window's state that must stay readable ("full in 20 min",
// "Limit reached"), in Tone: "warn", "amber" or "". The page shortens Line,
// never Status.
type LimitTop struct {
	Window int    `json:"window"`
	Line   string `json:"line,omitempty"`
	Status string `json:"status,omitempty"`
	Tone   string `json:"tone,omitempty"`
}

// LimitMeter is one window on one line. Group is the heading it is under (""
// for none), Label its name on the row, Title its name alone with its group
// (the summary row's). To is where the projection's light segment ends (0:
// none); Full makes it amber. Words is the projection's sentence or "Limit
// reached" (Reached). Note is the line under the row, only at 90 % or more,
// with words, or with a limit reached on it: the words, then the reset label.
// Say takes the bar's place: "Reset · waiting for a read" after its reset.
// NotStarted: no use started the window. Time is the row's time state, drawn
// while the pointer is on it; Aria the row's accessible label, with the reset
// time.
type LimitMeter struct {
	Group      string    `json:"group,omitempty"`
	Label      string    `json:"label"`
	Title      string    `json:"title"`
	Text       string    `json:"text"`
	Fill       int       `json:"fill"`
	Hot        bool      `json:"hot,omitempty"`
	Reset      bool      `json:"reset,omitempty"`
	NotStarted bool      `json:"notStarted,omitempty"`
	To         int       `json:"to,omitempty"`
	Full       bool      `json:"full,omitempty"`
	Words      string    `json:"words,omitempty"`
	Reached    bool      `json:"reached,omitempty"`
	ResetLabel string    `json:"resetLabel"`
	Note       bool      `json:"note,omitempty"`
	Say        string    `json:"say,omitempty"`
	Time       LimitTime `json:"time"`
	Aria       string    `json:"aria"`
	short      string
	full       bool
}

// LimitTime is a window's time state: the
// bar's fill is the time passed (Bar, Passed 0 to 100), the used percent is a
// marker on it (Marker "hot", "full" or "", Faded on a stale card), and the
// right value is the time left (Value, "2h 30m", "1d 18h"; "—" with none).
// Say takes the bar's place when there is no bar: "Starts at first use",
// "Length unknown", "Reset · waiting for a read", "Reset time unknown". Tip
// is the full reset time ("resets Sun 08:00"), the row's tooltip.
type LimitTime struct {
	Bar    bool   `json:"bar,omitempty"`
	Passed int    `json:"passed"`
	Marker string `json:"marker,omitempty"`
	Faded  bool   `json:"faded,omitempty"`
	Value  string `json:"value"`
	Say    string `json:"say,omitempty"`
	Tip    string `json:"tip,omitempty"`
}

// The words of the limit cards that are not the document's.
const (
	limitReached    = "Limit reached"
	limitNoReading  = "no reading"
	defaultHome     = "default home"
	limitWaiting    = "Reset · waiting for a read"
	limitNotStarted = "Starts at first use"
	limitNoLength   = "Length unknown"
	limitNoReset    = "Reset time unknown"
	noValue         = "—"
)

// limitsDue says whether this poll reads the limits document: only after the
// Usage tab asked, only while the popover is open; at once for a first read
// or after a failed one, else at most once a minute.
func (c *Controller) limitsDue(open bool) bool {
	return c.tokensAsked && open && c.Model.Online && (c.limitsNow || time.Since(c.limitsAt) >= tokensEvery)
}

// readLimits reads the document, one call within tokensTimeout. A failed read
// keeps the last good document and marks it.
func (c *Controller) readLimits(parent context.Context) Model {
	c.limitsAt, c.limitsNow = time.Now(), false
	c.limitsSeq++
	seq := c.limitsSeq
	doc, err := within(parent, tokensTimeout, func(ctx context.Context) (limitsview.View, error) { return c.Client.LimitsView(ctx, seq) })
	if err == nil {
		c.limits, c.limitsFailed = &doc, false
	} else {
		c.limitsFailed = true
	}
	c.Model.Limits = c.presentLimits(c.now())
	return c.Model
}

// now is the clock of the words (tests set clock).
func (c *Controller) now() time.Time {
	if c.clock != nil {
		return c.clock()
	}
	return time.Now()
}

// presentLimits is the model of the cards at now; nil before the Usage tab
// asked.
func (c *Controller) presentLimits(now time.Time) *LimitsView {
	if c.limits == nil {
		if !c.limitsFailed {
			return nil
		}
		return &LimitsView{Failed: true, Cards: []LimitCard{}}
	}
	v := shapeLimits(c.Plugins, *c.limits, now)
	v.Failed = c.limitsFailed
	return &v
}

// shapeLimits words a document at now. A card turns stale at its staleAt and
// a window resets at its resetsAt on this clock, as on the phone; a stale
// card or a reset window draws no projection, an old card keeps it.
func shapeLimits(plugins *harness.Registry, doc limitsview.View, now time.Time) LimitsView {
	v := LimitsView{Read: true, AsOf: doc.AsOf, Cards: []LimitCard{}, CutLine: doc.CutLine}
	for _, a := range doc.Away {
		v.Away = append(v.Away, LimitAway{Line: a.Line, Reason: a.Reason})
	}
	// A provider with cards of more than one account key names the key on
	// each card; "" is the harness's default home.
	keys := map[string]map[string]bool{}
	cards := map[[2]string]int{}
	for _, a := range doc.Accounts {
		if keys[a.Provider] == nil {
			keys[a.Provider] = map[string]bool{}
		}
		keys[a.Provider][a.Account] = true
		cards[[2]string{a.Provider, a.Account}]++
	}
	for _, a := range doc.Accounts {
		// A key with more than one card (readings that show no one
		// account): each card names its machine.
		v.Cards = append(v.Cards, limitCard(plugins, a, len(keys[a.Provider]) > 1, cards[[2]string{a.Provider, a.Account}] > 1, now))
	}
	return v
}

// passed says whether the instant raw is at or before now; an instant that
// does not parse has not passed.
func passed(raw string, now time.Time) bool {
	at, err := time.Parse(time.RFC3339, raw)
	return err == nil && !now.Before(at)
}

func limitCard(plugins *harness.Registry, a limitsview.Account, accounts, twins bool, now time.Time) LimitCard {
	card := LimitCard{Provider: a.Provider, Name: a.Name, Plan: a.Plan, Windows: []LimitMeter{}}
	qualifier := []string{}
	if accounts {
		qualifier = append(qualifier, cmp.Or(a.Account, defaultHome))
	}
	if a.ObservedAt == "" || twins {
		qualifier = append(qualifier, a.Machine.Name)
	}
	if a.ObservedAt == "" {
		qualifier = append(qualifier, limitNoReading)
	}
	card.Qualifier = strings.Join(qualifier, " · ")
	if a.ObservedAt != "" {
		// The tooltip names where the reading came from always.
		age := ageLabel(a.ObservedAt, now)
		card.Source = strings.Join([]string{"from " + cmp.Or(plugins.UsageFrom(a.Provider, a.Source), "usage provider"), a.Machine.Name, age}, " · ")
		card.Fresh = freshSlot(a, twins, age, now)
	}
	stale := card.Fresh.State == limitsview.Stale
	// Only a stale reading has no projection: an old one keeps it, beside its
	// age, and is not faded. A limit is shown until its Until on this clock.
	active := func(r limitsview.Reached) bool { return !passed(r.Until, now) }
	group := ""
	for _, w := range a.Windows {
		m := LimitMeter{Label: w.Name, Title: w.Label, Text: w.Text, Fill: w.Fill, NotStarted: w.NotStarted,
			Reset: !w.NotStarted && (w.Reset || passed(w.ResetsAt, now)), ResetLabel: resetLabel(w.ResetsAt, now)}
		if w.Group != group {
			m.Group, group = w.Group, w.Group
		}
		m.Hot = w.Hot && !m.Reset
		if p := w.Project; p != nil && !m.Reset && !stale {
			if p.To > w.Fill {
				m.To, m.Full = p.To, p.Full
			}
			m.full = p.Full
			// The time left is worded at this poll's clock from the
			// document's instant: a kept document counts down, and a passed
			// time is not said.
			if short := limitsview.FullIn(p.FullAt, w.ResetsAt, now); short != "" {
				m.Words, m.short = short+limitsview.AtThisPace, short
			}
		}
		for _, r := range a.Reached {
			if r.Window == w.ID && active(r) && !m.Reset {
				m.Words, m.Reached = limitReached, true
			}
		}
		if m.Reset {
			m.Say = limitWaiting
		}
		m.Note = !m.Reset && !m.NotStarted && (m.Hot || m.Words != "")
		m.Time = timeState(w, m, stale, now)
		m.Aria = meterAria(m, w, now)
		card.Windows = append(card.Windows, m)
	}
	for _, r := range a.Reached {
		if r.Window != "" || !active(r) {
			continue
		}
		parts := []string{limitReached}
		if r.Model != "" {
			parts = append(parts, r.Model)
		}
		parts = append(parts, resetLabel(r.ResetsAt, now))
		if r.ResetsAt == "" {
			// Not a fresh fact: when it was seen.
			parts = append(parts, "seen "+ageLabel(r.SeenAt, now))
		}
		card.Lines = append(card.Lines, strings.Join(parts, " · "))
	}
	if a.WindowsUnread > 0 {
		// The windows the source gave that its read could not read.
		all := len(a.Windows) + a.WindowsCut + a.WindowsUnread
		card.Notes = append(card.Notes, fmt.Sprintf("%d of %d windows unread", a.WindowsUnread, all))
	}
	card.Top = top(card)
	return card
}

// freshSlot is a card's freshness slot at now: the document's typed state
// (limitsview.Account.At), the age, and a whole sentence for the tooltip and
// the accessible label. "Stale" is said only there. The machine of a stale
// reading is on the card's slot unless the qualifier names it (twins).
func freshSlot(a limitsview.Account, twins bool, age string, now time.Time) LimitFresh {
	f := LimitFresh{State: a.At(now)}
	switch f.State {
	case limitsview.Old:
		f.Age, f.Tip = age, "Updated "+age
	case limitsview.Stale:
		f.Age, f.Tip = age, "Stale · not read since "+age+" on "+a.Machine.Name
		if !twins {
			f.Machine = a.Machine.Name
		}
	}
	return f
}

// top is a card's row on the summary card: its tightest window and the row's
// second line.
func top(c LimitCard) LimitTop {
	t := LimitTop{Window: -1}
	rank := func(m LimitMeter) []int {
		b := func(v bool) int {
			if v {
				return 1
			}
			return 0
		}
		return []int{b(m.Reached), b(m.full && !m.Reset), b(!m.Reset), m.Fill}
	}
	for i, m := range c.Windows {
		if t.Window < 0 || slices.Compare(rank(m), rank(c.Windows[t.Window])) > 0 {
			t.Window = i
		}
	}
	switch {
	case t.Window < 0 && len(c.Lines) > 0:
		t.Status, t.Tone = c.Lines[0], "warn"
	case t.Window >= 0:
		m := c.Windows[t.Window]
		t.Line = m.Title
		switch {
		case m.Reached:
			t.Status, t.Tone = limitReached, "warn"
		case m.short != "":
			t.Status, t.Tone = m.short, "amber"
		}
	}
	return t
}

// timeState is a window's time state at now: the time passed between its
// start and its reset, the time left, or the words that take the bar's place.
func timeState(w limitsview.Window, m LimitMeter, stale bool, now time.Time) LimitTime {
	t := LimitTime{Value: noValue, Faded: stale}
	switch {
	case m.Hot || m.Reached:
		t.Marker = "hot"
	case m.full:
		t.Marker = "full"
	}
	reset, err := time.Parse(time.RFC3339, w.ResetsAt)
	switch {
	case m.NotStarted:
		t.Say = limitNotStarted
		return t
	case m.Reset:
		t.Say = limitWaiting
		return t
	case err != nil:
		t.Say = limitNoReset
		return t
	}
	t.Value, t.Tip = countdown(reset.Sub(now)), "resets "+reset.In(now.Location()).Format("Mon 15:04")
	start, err := time.Parse(time.RFC3339, w.StartsAt)
	if err != nil || !start.Before(reset) {
		t.Say = limitNoLength
		return t
	}
	share := now.Sub(start).Seconds() / reset.Sub(start).Seconds()
	t.Bar, t.Passed = true, int(math.Round(100*min(1, max(0, share))))
	return t
}

// countdown is a time left as the time state says it: "45m", "2h 30m",
// "3h", "1d 18h", "2d", in whole minutes rounded up, from a day on in whole
// hours.
func countdown(d time.Duration) string {
	m := int((d + time.Minute - 1) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", max(m, 0))
	case m < 24*60 && m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	case m < 24*60:
		return fmt.Sprintf("%dh %dm", m/60, m%60)
	}
	if h := m % (24 * 60) / 60; h > 0 {
		return fmt.Sprintf("%dd %dh", m/(24*60), h)
	}
	return fmt.Sprintf("%dd", m/(24*60))
}

// meterAria is a row's accessible label: its name, the percent, the time
// passed and the full reset time, also when the row shows none of them.
func meterAria(m LimitMeter, w limitsview.Window, now time.Time) string {
	parts := []string{m.Title}
	switch {
	case m.NotStarted:
		parts = append(parts, "0% used", "not started")
	case m.Reset:
		parts = append(parts, "reset, waiting for a read")
	default:
		parts = append(parts, m.Text+" used")
		if m.Time.Bar {
			parts = append(parts, fmt.Sprintf("%d%% of the time passed", m.Time.Passed))
		}
		parts = append(parts, cmp.Or(m.Time.Tip, m.ResetLabel))
	}
	if m.Words != "" {
		parts = append(parts, m.Words)
	}
	return strings.Join(parts, ", ")
}

func ageLabel(raw string, now time.Time) string {
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return "no reading yet"
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	default:
		return at.In(now.Location()).Format("Mon 15:04")
	}
}
func resetLabel(raw string, now time.Time) string {
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return "reset time unknown"
	}
	d := at.Sub(now)
	if d <= 0 {
		return "reset time passed"
	}
	if d >= 24*time.Hour {
		return "resets " + at.In(now.Location()).Format("Mon 15:04")
	}
	minutes := int((d + time.Minute - 1) / time.Minute)
	if minutes >= 60 {
		return fmt.Sprintf("resets in %d h %d min", minutes/60, minutes%60)
	}
	return fmt.Sprintf("resets in %d min", minutes)
}
