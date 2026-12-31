// Package schedule is the time contract of Schedules: cadences, due
// instants in a time zone, grace and the limits on how often a schedule may
// run. It is pure: it reads no clock and keeps no state, so the ledger
// computes every due in its own transaction.
package schedule

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/zone"
)

const (
	// MinGap is the least time between two admitted runs of a schedule, and
	// the least --every.
	MinGap = 5 * time.Minute
	// MaxGrace bounds the default grace of a due, and is the grace of a due
	// with no next one.
	MaxGrace = 12 * time.Hour
	// Tolerance is added to every grace: two re-evaluation intervals, so
	// a due missed by a short stop of the daemon still runs.
	Tolerance = 2 * time.Minute
	// horizon bounds the search for a cron due: a schedule with no due in
	// this time has none. February 29 recurs within eight years.
	horizon = 9 * 366 * 24 * time.Hour
	// maxSteps bounds the dues one evaluation walks (Passed).
	maxSteps = 1 << 20
)

// Cadence is exactly one of Every (anchored at the start), Cron (five
// fields, in the zone) and At (once).
type Cadence struct {
	Every time.Duration `json:"every,omitempty"`
	Cron  string        `json:"cron,omitempty"`
	At    time.Time     `json:"at,omitzero"`
}

// Once reports whether the cadence is a one-shot.
func (c Cadence) Once() bool { return !c.At.IsZero() }

// Spec is a schedule's cadence in its zone, from its start to its
// cutoff (Until, zero for none).
type Spec struct {
	Cadence Cadence
	Zone    *time.Location
	Start   time.Time
	Until   time.Time
	cron    *cron
}

// New checks a cadence and returns its spec. The zone is an IANA name;
// "" is Local.
func New(c Cadence, zone string, start, until time.Time) (Spec, error) {
	n := 0
	if c.Every != 0 {
		n++
	}
	if c.Cron != "" {
		n++
	}
	if !c.At.IsZero() {
		n++
	}
	if n != 1 {
		return Spec{}, errors.New("give exactly one of --every, --cron and --at")
	}
	loc, err := Zone(zone)
	if err != nil {
		return Spec{}, err
	}
	s := Spec{Cadence: c, Zone: loc, Start: start.UTC(), Until: until}
	if !until.IsZero() {
		s.Until = until.UTC()
	}
	switch {
	case c.Every != 0:
		if c.Every < MinGap {
			return Spec{}, fmt.Errorf("--every must be at least %s", words(MinGap))
		}
	case c.Cron != "":
		if s.cron, err = parseCron(c.Cron); err != nil {
			return Spec{}, err
		}
	default:
		s.Cadence.At = c.At.UTC()
	}
	return s, nil
}

// Zone loads an IANA zone; "" or "Local" is the daemon's local zone.
func Zone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("unknown time zone %q: give an IANA name such as Europe/Berlin", name)
	}
	return loc, nil
}

// ZoneName is the IANA name stored for a zone: the local zone by its
// name when the system gives one, else "Local".
func ZoneName(loc *time.Location) string {
	if loc == time.Local {
		if name := zone.LocalName(); name != "" {
			return name
		}
		return "Local"
	}
	return loc.String()
}

// Warning is a note for a cron expression whose minutes are closer than
// MinGap: the minimum holds at admission, so some of its dues are
// skipped. "" for none.
func (s Spec) Warning() string {
	if s.cron != nil && s.cron.closeMinutes() {
		return fmt.Sprintf("Some dues of this cron are less than %s apart. Cuejack skips a due that comes less than %s after the last run.",
			words(MinGap), words(MinGap))
	}
	return ""
}

// First is the first due: the first cadence instant after the start, At
// itself for a one-shot whose At is after it.
func (s Spec) First() (time.Time, bool) {
	return s.Next(s.Start)
}

// Next is the first due after the instant (strictly) and after the
// start, before the cutoff; false when there is none.
func (s Spec) Next(after time.Time) (time.Time, bool) {
	after = after.UTC()
	// No due comes at or before the start, whoever asks: an edit recomputes
	// from now, which may be before a future start.
	if after.Before(s.Start) {
		after = s.Start
	}
	switch {
	case s.Cadence.Once():
		if s.Cadence.At.After(after) {
			return s.limit(s.Cadence.At)
		}
		return time.Time{}, false
	case s.Cadence.Every != 0:
		p := s.Cadence.Every
		k := int64(1)
		if after.After(s.Start) {
			k = int64(after.Sub(s.Start)/p) + 1
		}
		return s.limit(s.Start.Add(time.Duration(k) * p))
	}
	return s.nextCron(after)
}

func (s Spec) limit(t time.Time) (time.Time, bool) {
	if !s.Until.IsZero() && !t.Before(s.Until) {
		return time.Time{}, false
	}
	return t, true
}

// nextCron walks the zone's calendar days from the instant's day. A wall
// time that does not exist that day (spring DST) is skipped; one that
// occurs twice (autumn) is its first instant only.
func (s Spec) nextCron(after time.Time) (time.Time, bool) {
	local := after.In(s.Zone)
	y, m, d := local.Date()
	end := after.Add(horizon)
	for day := time.Date(y, m, d, 12, 0, 0, 0, time.UTC); !day.After(end); day = day.AddDate(0, 0, 1) {
		if !s.cron.dayMatches(day.Day(), int(day.Month()), int(day.Weekday())) {
			continue
		}
		for _, h := range s.cron.hours {
			for _, mi := range s.cron.minutes {
				t, ok := firstInstant(day.Year(), day.Month(), day.Day(), h, mi, s.Zone)
				if ok && t.After(after) {
					return s.limit(t)
				}
			}
		}
	}
	return time.Time{}, false
}

// firstInstant is the earliest instant whose wall clock in loc is the
// given minute; false when that wall time does not exist there.
func firstInstant(y int, mo time.Month, d, h, mi int, loc *time.Location) (time.Time, bool) {
	var best time.Time
	for _, t := range instants(y, mo, d, h, mi, 0, loc) {
		if best.IsZero() || t.Before(best) {
			best = t
		}
	}
	return best, !best.IsZero()
}

// instants is every instant whose wall clock in loc is the given time.
func instants(y int, mo time.Month, d, h, mi, sec int, loc *time.Location) []time.Time {
	wall := time.Date(y, mo, d, h, mi, sec, 0, time.UTC)
	var out []time.Time
	for _, probe := range []time.Duration{-30 * time.Hour, 0, 30 * time.Hour} {
		_, off := wall.Add(probe).In(loc).Zone()
		t := wall.Add(-time.Duration(off) * time.Second)
		l := t.In(loc)
		if l.Year() != y || l.Month() != mo || l.Day() != d || l.Hour() != h || l.Minute() != mi || l.Second() != sec {
			continue
		}
		dup := false
		for _, o := range out {
			dup = dup || o.Equal(t)
		}
		if !dup {
			out = append(out, t.UTC())
		}
	}
	return out
}

// Passed is the dues from first (an undecided due) up to now: the
// latest, and how many come before it with the first and last of them.
// ok is false when first is after now.
func (s Spec) Passed(first, now time.Time) (latest time.Time, older int, olderFirst, olderLast time.Time, ok bool) {
	if first.After(now) {
		return time.Time{}, 0, time.Time{}, time.Time{}, false
	}
	if s.Cadence.Every != 0 && !s.Cadence.Once() {
		p := s.Cadence.Every
		k := int64(now.Sub(s.Start) / p)
		latest = s.Start.Add(time.Duration(k) * p)
		if !s.Until.IsZero() && !latest.Before(s.Until) {
			// The last due before the cutoff.
			k = int64((s.Until.Sub(s.Start) - 1) / p)
			latest = s.Start.Add(time.Duration(k) * p)
		}
		if latest.Before(first) {
			return first, 0, time.Time{}, time.Time{}, true
		}
		older = int(latest.Sub(first) / p)
		if older > 0 {
			olderFirst, olderLast = first, latest.Add(-p)
		}
		return latest, older, olderFirst, olderLast, true
	}
	latest = first
	for steps := 0; steps < maxSteps; steps++ {
		next, more := s.Next(latest)
		if !more || next.After(now) {
			break
		}
		if older == 0 {
			olderFirst = latest
		}
		older++
		olderLast = latest
		latest = next
	}
	return latest, older, olderFirst, olderLast, true
}

// Grace is how late a due may still run. Tolerance comes on top of it
// (Late).
func (s Spec) Grace(due time.Time, fixed *time.Duration) time.Duration {
	if fixed != nil {
		return *fixed
	}
	next, ok := s.Next(due)
	if !ok {
		return MaxGrace
	}
	return min(next.Sub(due)/2, MaxGrace)
}

// Late reports whether a due run at now is past its grace and the
// tolerance.
func (s Spec) Late(due, now time.Time, fixed *time.Duration) bool {
	return now.Sub(due) > s.Grace(due, fixed)+Tolerance
}

// ParseTime reads --at, --start or --until: a time with an
// offset (RFC 3339) as given; a local time without one ("2006-01-02T15:04",
// "2006-01-02 15:04", seconds optional) in loc. A local time that does not
// exist there, or occurs twice, is refused: nothing is guessed.
func ParseTime(text string, loc *time.Location) (time.Time, error) {
	text = strings.TrimSpace(text)
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t.UTC(), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		w, err := time.Parse(layout, text)
		if err != nil {
			continue
		}
		list := instants(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), loc)
		clock := w.Format("15:04")
		switch len(list) {
		case 0:
			return time.Time{}, fmt.Errorf("%s does not exist on %s in %s. Give the time with an offset.", clock, w.Format("2006-01-02"), ZoneName(loc))
		case 1:
			return list[0], nil
		}
		return time.Time{}, fmt.Errorf("%s occurs twice on %s in %s. Give the time with an offset.", clock, w.Format("2006-01-02"), ZoneName(loc))
	}
	return time.Time{}, fmt.Errorf("%q is not a time: give 2006-01-02T15:04 (in the schedule's zone) or RFC 3339 with an offset", text)
}

// ParseDuration reads --every and --grace: a Go duration (90m, 1h30m) or
// whole days (1d, 7d).
func ParseDuration(text string) (time.Duration, error) {
	text = strings.TrimSpace(text)
	if days, ok := strings.CutSuffix(text, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 || n > 3660 {
			return 0, fmt.Errorf("%q is not a duration such as 30m, 1h or 1d", text)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%q is not a duration such as 30m, 1h or 1d", text)
	}
	return d, nil
}

// Describe is the cadence in words, for the views. A cron cadence keeps
// its expression and adds words when they are short and exact.
func (s Spec) Describe() string {
	switch {
	case s.Cadence.Once():
		return "once at " + s.Cadence.At.In(s.Zone).Format("2006-01-02 15:04 MST")
	case s.Cadence.Every != 0:
		return "every " + words(s.Cadence.Every)
	}
	text := "cron " + s.Cadence.Cron + " (" + ZoneName(s.Zone) + ")"
	if s.cron != nil {
		if w, ok := s.cron.words(); ok {
			text += ": " + w
		}
	}
	return text
}

// words is a duration as a reader writes it: 5m, 1h, 1h30m, 2d.
func words(d time.Duration) string {
	if d > 0 && d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	var b strings.Builder
	if h := d / time.Hour; h > 0 {
		fmt.Fprintf(&b, "%dh", h)
	}
	if m := d % time.Hour / time.Minute; m > 0 {
		fmt.Fprintf(&b, "%dm", m)
	}
	if s := d % time.Minute; s > 0 || b.Len() == 0 {
		b.WriteString(s.String())
	}
	return b.String()
}
