// Package limitsview shapes the limit cards' document (limits-view.md): the
// readings of this machine and of the paired machines that answer in, one
// document out that the phone and the menu bar draw without computing a
// figure. The pace projection is computed here and nowhere else.
package limitsview

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
)

// Max bounds the document, in bytes of the local API's encoder.
const Max = 64 << 10

// unstartedSlack is how close a window's reset must be to its reading's time
// plus its length for the window to look unstarted.
const unstartedSlack = 5 * time.Minute

// View is the limit cards' document. Seq is the asker's number, AsOf the
// moment of the shapes. Soon is the Home line. Cut counts the readings that a
// bound left out, the oldest first; CutLine words it.
type View struct {
	Seq      int64               `json:"seq"`
	AsOf     string              `json:"asOf"`
	Soon     *Soon               `json:"soon,omitempty"`
	Accounts []Account           `json:"accounts"`
	Cut      int                 `json:"cut"`
	CutLine  string              `json:"cutLine,omitempty"`
	Machines []usageview.Machine `json:"machines"`
	Away     []usageview.Absent  `json:"away,omitempty"`
}

// Machine is the machine whose reading a card shows.
type Machine struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Freshness is a card's reading as the screens draw it: fresh, old (a pushed
// reading that nobody pushed again) or stale (Cuejack's own read failed or
// stopped). "" for a card with no reading.
type Freshness string

const (
	Fresh Freshness = "fresh"
	Old   Freshness = "old"
	Stale Freshness = "stale"
)

// Account is one card: the newest reading of a group of readings of one
// provider and account key (merge.go), taken whole with its machine, and the
// active usage limits of the group's machines. A card with no reading has
// only Reached: the limits of one machine that has no reading of the key.
// StaleAt is when the reading stops being fresh; Freshness is its state at
// AsOf and Aged the state it has from StaleAt on: a screen that keeps the
// document takes Aged at StaleAt on its own clock and decides nothing else.
type Account struct {
	Provider string `json:"provider"`
	// Name is the provider's name on the card.
	Name       string    `json:"name"`
	Account    string    `json:"account"`
	Machine    Machine   `json:"machine"`
	Source     string    `json:"source,omitempty"`
	Plan       string    `json:"plan,omitempty"`
	ObservedAt string    `json:"observedAt,omitempty"`
	StaleAt    string    `json:"staleAt,omitempty"`
	Freshness  Freshness `json:"freshness,omitempty"`
	Aged       Freshness `json:"aged,omitempty"`
	Windows    []Window  `json:"windows"`
	WindowsCut int       `json:"windowsCut,omitempty"`
	// WindowsUnread counts the windows the source gave that its read could
	// not read: a status line of the card.
	WindowsUnread int       `json:"windowsUnread,omitempty"`
	Reached       []Reached `json:"reached"`
	// ReachedCut counts the limits past service.ReachedRows, the oldest.
	ReachedCut int `json:"reachedCut,omitempty"`
	// members are the machine ids of the card's group, for its limits.
	members []string
}

// Window is one meter. Label names it alone, with its group ("Gemini Models ·
// 5h"); Group and Name are its parts: a card draws the group as a heading and
// the name on the row. Percent is the provider's used percent, Text its form
// ("68%"), Fill the bar's part (0 to 100). Hot is 90 % or more. Reset marks a
// window whose reset time passed: its percent is void, it has no bar and no
// projection. NotStarted marks a window at 0 % that no use started: it has no
// reset time. StartsAt is when the window began, its reset time minus its
// length, for the time state; "" without both.
type Window struct {
	ID         string      `json:"id"`
	Label      string      `json:"label"`
	Group      string      `json:"group,omitempty"`
	Name       string      `json:"name"`
	Minutes    int         `json:"minutes,omitempty"`
	Percent    int         `json:"percent"`
	Text       string      `json:"text"`
	Fill       int         `json:"fill"`
	Hot        bool        `json:"hot"`
	Reset      bool        `json:"reset"`
	NotStarted bool        `json:"notStarted,omitempty"`
	ResetsAt   string      `json:"resetsAt,omitempty"`
	StartsAt   string      `json:"startsAt,omitempty"`
	Project    *Projection `json:"project,omitempty"`
}

// Projection is the window's average pace carried to its reset: To is where
// the bar's light segment ends (capped at 100); Full says the limit comes
// before the reset, at FullAt (rounded). The document has no words of the
// time left: a screen words FullAt at its own clock (FullIn). remind says
// FullAt is within Remind (2 hours) of the document's clock: the window may
// be the Home line (Soon), which carries it to the screens.
type Projection struct {
	To     int    `json:"to"`
	Full   bool   `json:"full"`
	FullAt string `json:"fullAt,omitempty"`
	remind bool
}

// Reached is an active usage limit on a card: the provider refused a turn.
// Model is "" for an account-wide limit; Name the harness's window name;
// ResetsAt "" when the harness gave none.
type Reached struct {
	Model string `json:"model,omitempty"`
	Name  string `json:"name,omitempty"`
	// Window is the id of the card's window that the limit is of: the
	// window whose id is the limit's name, that has not reset and that
	// the limit does not outlive (ofWindow); "" when no window is.
	Window   string `json:"window,omitempty"`
	ResetsAt string `json:"resetsAt,omitempty"`
	SeenAt   string `json:"seenAt"`
	// Until is when the limit stops being shown (service.UsageUntil):
	// ResetsAt, else UnknownReset after SeenAt. A screen hides it at Until on
	// its own clock.
	Until   string  `json:"until,omitempty"`
	Machine Machine `json:"machine"`
}

// Kinds of the Home line.
const (
	SoonFull    = "full"
	SoonReached = "reached"
)

// Soon is the Home line: a reached limit, or a window that will be full
// within 2 hours (Remind) at its pace. At is FullAt or the reset time; a
// screen words a full window's At at its own clock (FullIn). A screen reminds
// when Soon is there and computes no threshold; it shows a full window's line
// only while the card of Soon's provider and account is not stale on its
// clock.
type Soon struct {
	Kind     string `json:"kind"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
	// Machine is the id of the card's machine: with Provider and Account it
	// names the card, as a key can have more than one.
	Machine string `json:"machine"`
	Window  string `json:"window,omitempty"`
	At      string `json:"at,omitempty"`
	// SeenAt is when a reached limit was seen: a screen words a limit with no
	// reset time (At "") by it, never as new.
	SeenAt string `json:"seenAt,omitempty"`
	// Until is a reached limit's Until: a screen hides the line at it.
	Until string `json:"until,omitempty"`
	// ObservedAt is the reading time of a full window's card, only for
	// the age that the line of an old card ends with ("23 min ago").
	// Whether the line shows is the card's freshness, never this.
	ObservedAt string `json:"observedAt,omitempty"`
}

// Reader is the owner's readings across machines and what this build's
// plugins declare of their providers.
type Reader interface {
	LimitReadings(ctx context.Context) ([]service.ReadingsPart, error)
	Plugins
}

// Plugins is what this build's plugins declare of a provider.
type Plugins interface {
	// UsageStaleAfter is how old a provider's reading may be before it is
	// stale (service.UsageStaleAfter).
	UsageStaleAfter(provider string) time.Duration
	// UsageLongestWindow is the provider's longest window in minutes, 0
	// when none is declared (service.UsageLongestWindow).
	UsageLongestWindow(provider string) int
	// ProviderName is the provider's name on a card (service.ProviderName).
	ProviderName(provider string) string
}

// Read makes the document at now: one read across machines, the merge,
// the projection and the bounds.
func Read(ctx context.Context, r Reader, seq int64, now time.Time) (View, error) {
	parts, err := r.LimitReadings(ctx)
	if err != nil {
		return View{}, err
	}
	v := Shape(parts, seq, now, r)
	if Size(v) > Max {
		return View{}, &service.Error{Code: service.Unavailable, Message: "The limits view is larger than 64 KiB, so it is not sent."}
	}
	return v, nil
}

// Size is the document's size as the local API sends it.
func Size(v View) int {
	var b bytes.Buffer
	if err := service.EncodeJSON(&b, v); err != nil {
		return Max + 1
	}
	return b.Len()
}

// candidate is one machine's reading of a key.
type candidate struct {
	reading  service.Reading
	machine  Machine
	observed time.Time
}

// staleAfter is how old a reading of provider may be before it is stale;
// with no plugins, service.UsageStale.
func staleAfter(p Plugins, provider string) time.Duration {
	if p == nil {
		return service.UsageStale
	}
	return p.UsageStaleAfter(provider)
}

// longest is the declared longest window of provider; 0 with no plugins.
func longest(p Plugins, provider string) int {
	if p == nil {
		return 0
	}
	return p.UsageLongestWindow(provider)
}

// nameOf is the provider's name on its card; its key with no plugins.
func nameOf(p Plugins, provider string) string {
	if p == nil {
		return provider
	}
	return p.ProviderName(provider)
}

// Shape merges the machines' parts at now by what plugins declare (nil:
// nothing); a card's StaleAt is its reading's time plus its provider's stale
// age.
func Shape(parts []service.ReadingsPart, seq int64, now time.Time, plugins Plugins) View {
	// The document's clock has whole seconds, as asOf has: every
	// published time is judged against asOf itself.
	now = now.Truncate(time.Second)
	v := View{Seq: seq, AsOf: now.UTC().Format(time.RFC3339), Accounts: []Account{}, Machines: []usageview.Machine{}}
	var cands []candidate
	var reached []service.Reached
	var reachedBy []Machine
	for _, p := range parts {
		v.Machines = append(v.Machines, usageview.Machine{ID: p.Machine.ID, Name: p.Machine.Name, State: p.Machine.State, Reason: p.Machine.Reason})
		if p.Readings == nil {
			v.Away = append(v.Away, usageview.Absent{Name: p.Machine.Name, Line: usageview.AbsentLine(p.Machine), Reason: p.Machine.Reason})
			continue
		}
		m := Machine{ID: p.Machine.ID, Name: p.Machine.Name}
		v.Cut += p.Readings.Cut
		for _, r := range p.Readings.Readings {
			at, err := time.Parse(time.RFC3339Nano, r.ObservedAt)
			if err != nil {
				continue
			}
			cands = append(cands, candidate{reading: r, machine: m, observed: at})
		}
		for _, l := range p.Readings.Reached {
			reached = append(reached, l)
			reachedBy = append(reachedBy, m)
		}
	}
	byKey := map[[2]string][]candidate{}
	var keys [][2]string
	for _, c := range cands {
		key := [2]string{c.reading.Provider, c.reading.Account}
		if byKey[key] == nil {
			keys = append(keys, key)
		}
		byKey[key] = append(byKey[key], c)
	}
	for _, key := range keys {
		for _, g := range groups(byKey[key], now, longest(plugins, key[0])) {
			// The group's newest reading is its card, whole.
			newest := slices.MaxFunc(g, func(a, b candidate) int {
				return cmp.Or(a.observed.Compare(b.observed), cmp.Compare(b.machine.ID, a.machine.ID))
			})
			a := card(newest, now, staleAfter(plugins, key[0]))
			for _, c := range g {
				a.members = append(a.members, c.machine.ID)
			}
			v.Accounts = append(v.Accounts, a)
		}
	}
	for i, l := range reached {
		attachReached(&v, l, reachedBy[i], now)
	}
	for i := range v.Accounts {
		a := &v.Accounts[i]
		a.Name = nameOf(plugins, a.Provider)
		slices.SortStableFunc(a.Reached, func(x, y Reached) int { return seenAt(y).Compare(seenAt(x)) })
		if n := len(a.Reached) - service.ReachedRows; n > 0 {
			a.ReachedCut, a.Reached = n, a.Reached[:service.ReachedRows]
		}
	}
	bound(&v)
	sortCards(v.Accounts)
	return v
}

// unstarted reports whether w, of a reading observed at obs, looks not
// started: at 0 % with its reset at obs plus its length, within
// unstartedSlack. Such a reset follows the read, not a running window; with
// evidence of no use a card shows the window not started (notStarted).
func unstarted(obs time.Time, w harness.UsageWindow, reset time.Time) bool {
	if w.UsedPercent != 0 || w.WindowMinutes <= 0 || obs.IsZero() {
		return false
	}
	return reset.Sub(obs.Add(time.Duration(w.WindowMinutes)*time.Minute)).Abs() <= unstartedSlack
}

// card is a reading's card at now, stale staleAfter past its reading.
func card(c candidate, now time.Time, staleAfter time.Duration) Account {
	r := c.reading
	a := Account{Provider: r.Provider, Account: r.Account, Machine: c.machine, Source: r.Source, Plan: tier(r.Plan), Windows: []Window{}, Reached: []Reached{},
		ObservedAt: c.observed.UTC().Format(time.RFC3339), StaleAt: c.observed.Add(staleAfter).UTC().Format(time.RFC3339),
		Aged: aged(r.Arrival), WindowsCut: r.WindowsCut, WindowsUnread: max(r.WindowsUnread, 0)}
	a.Freshness = a.At(now)
	for _, w := range r.Windows {
		a.Windows = append(a.Windows, window(w, c.observed, a.Freshness != Stale, now))
	}
	return a
}

// aged is what a reading's age means: a pushed reading that nobody pushed
// again is old; any other is stale, Cuejack's read failed or stopped. A
// reading of no known arrival never passes as merely old.
func aged(arrival harness.UsageArrival) Freshness {
	if arrival == harness.UsagePushed {
		return Old
	}
	return Stale
}

// At is the card's freshness at now: fresh until StaleAt (its reading's time
// plus its reader's least age and service.UsageStale: older than that is no
// longer fresh), Aged after it; "" for a card with no reading. The menu bar
// words a kept document by it at each poll; the phone has the same one
// comparison.
func (a Account) At(now time.Time) Freshness {
	at, err := time.Parse(time.RFC3339, a.StaleAt)
	if a.ObservedAt == "" || err != nil {
		return ""
	}
	if now.After(at) {
		return a.Aged
	}
	return Fresh
}

// tier is a subscription tier as a card's tag shows it: its first letter
// upper case ("pro" is "Pro").
func tier(plan string) string {
	if plan == "" {
		return ""
	}
	r := []rune(plan)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// notStarted says whether a window of a reading observed at observed was
// started by no use. A 0 % may be rounded, so it needs evidence of no use: the
// source's exact figure was none (Unused, set before rounding) and its reset is
// no running window's: at or before the reading, or unstarted's shape. A
// reading without that evidence (a source that gives whole percents) is not
// started only with the epoch reset (agy's 1970-01-01), which no running window
// has.
func notStarted(w harness.UsageWindow, observed time.Time) bool {
	if w.UsedPercent != 0 {
		return false
	}
	at, err := time.Parse(time.RFC3339, w.ResetsAt)
	if err != nil {
		return false
	}
	if at.Equal(time.Unix(0, 0)) {
		return true
	}
	return w.Unused && (!at.After(observed) || unstarted(observed, w, at))
}

// window is a window's meter at now; read says the reading may carry a
// projection: it is fresh or old, not stale.
func window(w harness.UsageWindow, observed time.Time, read bool, now time.Time) Window {
	out := Window{ID: w.ID, Label: w.Title(), Group: w.Group, Name: w.Label, Minutes: w.WindowMinutes, Percent: w.UsedPercent, Text: fmt.Sprintf("%d%%", w.UsedPercent),
		Fill: min(100, max(0, w.UsedPercent)), ResetsAt: w.ResetsAt}
	if notStarted(w, observed) {
		// No window runs: its reset time is none.
		out.NotStarted, out.ResetsAt = true, ""
		return out
	}
	if at, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil {
		if !now.Before(at) {
			out.Reset = true
		}
		if w.WindowMinutes > 0 {
			out.StartsAt = at.Add(-time.Duration(w.WindowMinutes) * time.Minute).UTC().Format(time.RFC3339)
		}
	}
	out.Hot = !out.Reset && w.UsedPercent >= 90
	if e, ok := pace(w, observed); ok && !out.Reset && read {
		out.Project = publish(e, now)
	}
	return out
}

// attachReached puts an active usage limit seen by machine m on the card of
// its provider and account key whose group holds m's reading, whichever
// machine of the group the card's reading came from; when m has no reading
// of the key, on m's own card of limits only. A limit whose reset time
// passed at now, or one without a reset time seen UnknownReset ago (its
// Until), is not active. The same limit (model, name, reset) seen by two
// machines of one card is shown once: the one seen last, whole, with its
// SeenAt and Until.
func attachReached(v *View, l service.Reached, m Machine, now time.Time) {
	r := Reached{Model: l.Model, Name: l.Name, ResetsAt: l.ResetsAt, SeenAt: l.SeenAt, Machine: m}
	// Its end by the one rule, also for a machine of an older build that
	// still sends it after its bound.
	if until, ok := service.UsageUntil(l.ResetsAt, l.SeenAt); ok {
		if !now.Before(until) {
			return
		}
		r.Until = until.Format(time.RFC3339)
	}
	at := slices.IndexFunc(v.Accounts, func(a Account) bool {
		return a.Provider == l.Provider && a.Account == l.Account && slices.Contains(a.members, m.ID)
	})
	if at < 0 {
		v.Accounts = append(v.Accounts, Account{Provider: l.Provider, Account: l.Account, Machine: m, Windows: []Window{}, Reached: []Reached{r}, members: []string{m.ID}})
		return
	}
	if r.Name != "" && slices.ContainsFunc(v.Accounts[at].Windows, func(w Window) bool { return ofWindow(r, w, now) }) {
		r.Window = r.Name
	}
	rows := v.Accounts[at].Reached
	for i, x := range rows {
		if x.Model == r.Model && x.Name == r.Name && x.ResetsAt == r.ResetsAt {
			// One row, the newest seen whole: without a reset time its SeenAt
			// gives its Until, so an older one ends first and must not hide
			// this one.
			if seenAt(r).After(seenAt(x)) {
				rows[i] = r
			}
			return
		}
	}
	v.Accounts[at].Reached = append(rows, r)
}

// seenAt is when a limit was seen; the zero time when it does not parse.
func seenAt(r Reached) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, r.SeenAt)
	return t
}

// ofWindow says whether the active limit r is of the window w of the card's
// reading: the window has r's name, it has not reset at now, and r resets at
// the latest when it does. A screen hides a window's marks once the window
// resets, so a limit that outlives the window, or whose reset time is not
// known, is never put on it: it stays a line of the card with its own reset
// time. The limit's life is its own reset.
func ofWindow(r Reached, w Window, now time.Time) bool {
	if w.ID != r.Name || w.Reset {
		return false
	}
	wr, err := time.Parse(time.RFC3339, w.ResetsAt)
	if err != nil || !now.Before(wr) {
		return false
	}
	rr, err := time.Parse(time.RFC3339, r.ResetsAt)
	return err == nil && !rr.After(wr)
}

// when is a card's time for the bound: its reading's, else its newest
// limit's.
func when(a Account) time.Time {
	at, err := time.Parse(time.RFC3339Nano, a.ObservedAt)
	if err == nil {
		return at
	}
	for _, r := range a.Reached {
		if t, err := time.Parse(time.RFC3339Nano, r.SeenAt); err == nil && t.After(at) {
			at = t
		}
	}
	return at
}

// bound keeps at most service.ReadingAccounts cards and the document within
// Max: the oldest cards go first, and Cut counts them. The Home line is of
// the cards that stay.
func bound(v *View) {
	slices.SortStableFunc(v.Accounts, newerFirst)
	for {
		v.Soon, v.CutLine = soonOf(v.Accounts), cutLine(v.Cut)
		if len(v.Accounts) == 0 || len(v.Accounts) <= service.ReadingAccounts && Size(*v) <= Max {
			return
		}
		v.Accounts, v.Cut = v.Accounts[:len(v.Accounts)-1], v.Cut+1
	}
}

// cutLine words the cut readings.
func cutLine(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 older reading is not shown."
	}
	return fmt.Sprintf("%d older readings are not shown.", n)
}

// sortCards is the cards' order: by provider and account, then the
// newest reading first.
func sortCards(list []Account) {
	slices.SortStableFunc(list, func(a, b Account) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Account, b.Account), newerFirst(a, b))
	})
}

// newerFirst orders cards by their time, the newest first, then by machine
// id: the order of the machines' answers never decides.
func newerFirst(a, b Account) int {
	return cmp.Or(when(b).Compare(when(a)), cmp.Compare(a.Machine.ID, b.Machine.ID))
}

// soonOf is the Home line: a reached limit before a window whose full time is
// within Remind; among reached limits the newest seen, among those windows
// the earliest full.
func soonOf(cards []Account) *Soon {
	var best *Soon
	var bestAt time.Time
	for _, a := range cards {
		for _, r := range a.Reached {
			seen, _ := time.Parse(time.RFC3339Nano, r.SeenAt)
			if best == nil || best.Kind != SoonReached || seen.After(bestAt) {
				best, bestAt = &Soon{Kind: SoonReached, Provider: a.Provider, Account: a.Account, Machine: a.Machine.ID, Window: r.Name, At: r.ResetsAt, SeenAt: r.SeenAt, Until: r.Until}, seen
			}
		}
	}
	if best != nil {
		return best
	}
	for _, a := range cards {
		for _, w := range a.Windows {
			if w.Project == nil || !w.Project.remind {
				continue
			}
			at, _ := time.Parse(time.RFC3339, w.Project.FullAt)
			if best == nil || at.Before(bestAt) {
				best, bestAt = &Soon{Kind: SoonFull, Provider: a.Provider, Account: a.Account, Machine: a.Machine.ID, Window: w.Label, At: w.Project.FullAt, ObservedAt: a.ObservedAt}, at
			}
		}
	}
	return best
}
