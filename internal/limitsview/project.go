package limitsview

import (
	"fmt"
	"math"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// The gates of the projection. Fixed values, not settings: they change only
// on evidence from use.
const (
	// earlyPercent: nothing is projected before this percent of the
	// window's length has passed (9 minutes of 5 hours, 5 hours of a
	// week). The one early gate.
	earlyPercent = 3
	// Remind: a window is the Home line (Soon) only when its published
	// full time is within this time of the document's clock (asOf). The
	// one time gate.
	Remind = 2 * time.Hour
)

// estimate is the projection's one computed value: where the window's average
// pace ends at the reset, and when it reaches the limit. full is the exact
// instant, from usedPercent minus 0.5, the least percent an integer reading
// can stand for, so it is never earlier than the data supports; nil when the
// line does not reach 100 before the reset. Every published form is derived
// from it (publish).
type estimate struct {
	to    int
	full  *time.Time
	reset time.Time
}

// pace is the estimate of a window of a reading observed at observed, or
// false when nothing is projected: a window with no known length or
// reset time, one at or over 100 %, one whose reading is outside its own
// span, and one too young (under 3 % of its length passed). The caller
// gives no window that is reset or of a stale reading.
//
// The pace is the window's average: the line from the window's start
// (its reset time minus its length) at 0 % to the reading. to is where
// that line is at the reset, capped at 100. The fill and the line are of
// one moment, the reading's.
func pace(w harness.UsageWindow, observed time.Time) (estimate, bool) {
	reset, err := time.Parse(time.RFC3339, w.ResetsAt)
	if err != nil || w.WindowMinutes <= 0 || w.UsedPercent >= 100 {
		return estimate{}, false
	}
	length := time.Duration(w.WindowMinutes) * time.Minute
	start := reset.Add(-length)
	elapsed := observed.Sub(start)
	if elapsed <= 0 || elapsed > length || elapsed*100 < length*earlyPercent {
		return estimate{}, false
	}
	used := float64(max(w.UsedPercent, 0))
	share := elapsed.Seconds() / length.Seconds()
	e := estimate{to: int(min(100, math.Round(used/share))), reset: reset}
	if used >= 1 {
		if full := start.Add(time.Duration(elapsed.Seconds() * 100 / (used - 0.5) * float64(time.Second))); full.Before(reset) {
			e.full = &full
		}
	}
	return e, true
}

// step is the rounding of a published time that is d away: 5 minutes
// (under an hour), 10 minutes (under a day) or an hour (a day or more).
func step(d time.Duration) time.Duration {
	switch {
	case d >= 24*time.Hour:
		return time.Hour
	case d >= time.Hour:
		return 10 * time.Minute
	}
	return 5 * time.Minute
}

// publish is the estimate as the document gives it at now, the document's
// clock. Every published time is the computed instant rounded toward later,
// never earlier:
//
//   - the window is full (amber) when the published time is before the
//     reset at every clock: the instant is at least one rounding step
//     before the reset. The step only gets smaller as the instant comes
//     near, so a window does not change between full and not full from
//     one document to the next while its reading stays.
//   - full time still ahead of now by d: fullAt is now plus d rounded up
//     to the step. The document carries the instant, never words of a
//     time left: a screen words it at its own clock (FullIn).
//   - the Home line (remind) only for a fullAt within Remind of now.
//   - a full instant at or before now has elapsed: full stays, with no
//     fullAt. An estimate is never moved into the future; the card
//     shows what the reading shows.
func publish(e estimate, now time.Time) *Projection {
	p := &Projection{To: e.to}
	if e.full == nil || e.full.Add(step(e.full.Sub(now))).After(e.reset) {
		return p
	}
	p.Full = true
	if !e.full.After(now) {
		return p
	}
	d := e.full.Sub(now)
	d = ceil0(d, step(d))
	p.FullAt = now.Add(d).UTC().Format(time.RFC3339)
	p.remind = d <= Remind
	return p
}

// AtThisPace ends the sentence under a window's row: "full in 1 h 10 min
// at this pace".
const AtThisPace = " at this pace"

// FullIn is the words of the time left to a published full time at now, the
// clock of the screen that shows them: "full in 45 min", "full in 1 h 10 min",
// "full in 2 d 5 h". The time left is rounded toward later by the step of its
// size, as publish rounds, so the words are never earlier than the pace; at the
// document's own clock they name fullAt minus asOf exactly. resetsAt is the
// window's reset: the words say a full time strictly before the reset as the
// screen words it ("resets in 9 min", whole minutes rounded up, worded at the
// same clock), else they say nothing and the amber segment says it alone ("full
// in 10 min · resets in 9 min" is no forecast). "" also when the full time is
// at or before now, or either time is no time. Every screen words a forecast by
// this one rule: the menu bar calls it, the iPhone has its port, and both are
// checked on one table (TestFullInTable).
func FullIn(fullAt, resetsAt string, now time.Time) string {
	at, err := time.Parse(time.RFC3339, fullAt)
	reset, rerr := time.Parse(time.RFC3339, resetsAt)
	if err != nil || rerr != nil || !at.After(now) || !reset.After(now) {
		return ""
	}
	d := at.Sub(now)
	left := ceil0(d, step(d))
	if left >= ceil0(reset.Sub(now), time.Minute) {
		return ""
	}
	return "full in " + duration(left)
}

// ceil0 is d rounded up to a whole step.
func ceil0(d, step time.Duration) time.Duration {
	if r := d % step; r != 0 {
		return d - r + step
	}
	return d
}

// duration is a time of whole minutes in words: "45 min", "1 h 10 min",
// "3 h"; from a day on, of whole hours: "1 d", "2 d 5 h".
func duration(d time.Duration) string {
	m := int(d / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m >= 24*60 && m%(24*60) == 0:
		return fmt.Sprintf("%d d", m/(24*60))
	case m >= 24*60:
		return fmt.Sprintf("%d d %d h", m/(24*60), m%(24*60)/60)
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}
