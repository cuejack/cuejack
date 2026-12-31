package limitsview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// conservative is the full instant of rule D, computed here apart from
// the code: the line from the window's start through the reading reaches
// 100 % from usedPercent minus 0.5.
func conservative(w harness.UsageWindow, observed time.Time) time.Time {
	reset, _ := time.Parse(time.RFC3339, w.ResetsAt)
	start := reset.Add(-time.Duration(w.WindowMinutes) * time.Minute)
	e := observed.Sub(start).Seconds()
	return start.Add(time.Duration(e * 200 / float64(2*w.UsedPercent-1) * float64(time.Second)))
}

// encoded is the document as the local API sends it, read back.
func encoded(t *testing.T, v View) View {
	t.Helper()
	var b bytes.Buffer
	if err := service.EncodeJSON(&b, v); err != nil {
		t.Fatal(err)
	}
	var out View
	if err := json.Unmarshal(b.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

var wordsForm = regexp.MustCompile(`^full in (?:(\d+) d)?(?: ?(\d+) h)?(?: ?(\d+) min)?$`)

// spoken is the time that words name.
func spoken(t *testing.T, words string) time.Duration {
	t.Helper()
	m := wordsForm.FindStringSubmatch(words)
	if m == nil || m[1] == "" && m[2] == "" && m[3] == "" || m[1] != "" && m[3] != "" {
		t.Fatalf("words %q are not of the form", words)
	}
	d, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	min, _ := strconv.Atoi(m[3])
	return time.Duration(d)*24*time.Hour + time.Duration(h)*time.Hour + time.Duration(min)*time.Minute
}

// roundStep is the rounding of a published time d away, written here
// apart from the code: 5 minutes, 10 from an hour, an hour from a day.
func roundStep(d time.Duration) time.Duration {
	if d >= 24*time.Hour {
		return time.Hour
	}
	if d >= time.Hour {
		return 10 * time.Minute
	}
	return 5 * time.Minute
}

// checkPublished checks the projection's invariant on one encoded document
// of one reading w observed at observed.
func checkPublished(t *testing.T, name string, v View, w harness.UsageWindow, observed time.Time) {
	t.Helper()
	asOf, err := time.Parse(time.RFC3339, v.AsOf)
	if err != nil {
		t.Fatalf("%s: asOf %q", name, v.AsOf)
	}
	a := v.Accounts[0]
	p := a.Windows[0].Project
	reset, _ := time.Parse(time.RFC3339, w.ResetsAt)
	length := time.Duration(w.WindowMinutes) * time.Minute
	elapsed := observed.Sub(reset.Add(-length))
	// The one list: a stale reading, a reset window, 100 % or more, a reading
	// outside the window, under 3 % of the window.
	want := a.Freshness != Stale && asOf.Before(reset) && w.UsedPercent < 100 && elapsed > 0 && elapsed <= length && elapsed*100 >= length*3
	if (p != nil) != want {
		t.Fatalf("%s: projection %+v, want one: %v (freshness %q, elapsed %s of %s)", name, p, want, a.Freshness, elapsed, length)
	}
	if p == nil {
		if v.Soon != nil {
			t.Fatalf("%s: a Home line without a projection: %+v", name, v.Soon)
		}
		return
	}
	full := conservative(w, observed)
	if p.To > 100 || p.To < w.UsedPercent {
		t.Fatalf("%s: to = %d", name, p.To)
	}
	// Full: the instant is before the reset by its rounding step at
	// least, so the published time is before the reset.
	if p.Full != (w.UsedPercent >= 1 && !full.Add(roundStep(full.Sub(asOf))).After(reset)) {
		t.Fatalf("%s: full = %v, the instant %s is %s before the reset", name, p.Full, full, reset.Sub(full))
	}
	if p.FullAt == "" {
		if p.Full && full.After(asOf) {
			t.Fatalf("%s: no fullAt for a full time still ahead (%s)", name, full)
		}
	} else {
		at, err := time.Parse(time.RFC3339, p.FullAt)
		switch {
		case err != nil || !p.Full:
			t.Fatalf("%s: fullAt %q with full %v", name, p.FullAt, p.Full)
		case at.Before(full):
			t.Fatalf("%s: fullAt %s is earlier than the pace's %s", name, at, full)
		case !full.After(asOf) || !at.After(asOf):
			t.Fatalf("%s: fullAt %s for an instant %s at or before asOf %s", name, at, full, asOf)
		case !at.Before(reset):
			t.Fatalf("%s: fullAt %s is not before the reset %s", name, at, reset)
		}
		// A full time always has its words at the document's clock, and they
		// name it exactly: publish's margin puts it before the reset as the
		// screen words the reset.
		if said := FullIn(p.FullAt, w.ResetsAt, asOf); said == "" || !asOf.Add(spoken(t, said)).Equal(at) {
			t.Fatalf("%s: words %q at %s, fullAt %s", name, said, asOf, at)
		}
	}
	// The Home line only for a full time within 2 hours of asOf.
	remind := false
	if at, err := time.Parse(time.RFC3339, p.FullAt); err == nil {
		remind = at.Sub(asOf) <= Remind
	}
	switch {
	case !remind && v.Soon != nil:
		t.Fatalf("%s: a Home line without a full time within 2 hours: %+v of %+v", name, v.Soon, p)
	case remind && (v.Soon == nil || v.Soon.At != p.FullAt || v.Soon.ObservedAt != a.ObservedAt):
		t.Fatalf("%s: the Home line %+v is not the window's %+v of %+v", name, v.Soon, p, a)
	}
}

// The grid: window lengths (5 hours, a week, 30 days), percent, window
// position, reading ages (fresh, old or stale, and ahead of the clock),
// pushed and pulled readings, and clocks at the hour and the day.
func TestPublishedNeverEarlierOrMoreCertain(t *testing.T) {
	clocks := []time.Time{at(14, 15, 30), at(14, 15, 59).Add(59 * time.Second), at(14, 16, 0), at(14, 23, 59).Add(59 * time.Second),
		at(15, 0, 0).Add(time.Second), at(14, 15, 30).Add(37 * time.Second)}
	offsets := []time.Duration{-42 * time.Minute, -15 * time.Minute, -14*time.Minute - 59*time.Second, -5 * time.Minute, -time.Minute, -17 * time.Second, 0,
		30 * time.Second, 61 * time.Second, 5 * time.Hour}
	n, seen := 0, map[string]int{}
	for _, minutes := range []int{300, 10080, 43200} {
		length := time.Duration(minutes) * time.Minute
		for _, used := range []int{0, 1, 2, 9, 10, 11, 18, 25, 50, 68, 90, 92, 99} {
			for _, share := range []float64{0.02, 0.03, 0.031, 0.09, 0.1, 0.15, 0.3, 0.5, 0.7, 0.9, 0.97, 0.99} {
				for _, now := range clocks {
					for _, off := range offsets {
						for _, arrival := range []harness.UsageArrival{harness.UsagePushed, harness.UsagePulled} {
							observed := now.Add(off).Truncate(time.Second)
							reset := observed.Add(time.Duration((1 - share) * float64(length))).Truncate(time.Second)
							w := harness.UsageWindow{ID: "w", Label: "w", WindowMinutes: minutes, UsedPercent: used, ResetsAt: stamp(reset)}
							v := encoded(t, Shape([]service.ReadingsPart{mini(service.Reading{Provider: "p", Arrival: arrival, ObservedAt: stamp(observed),
								Windows: []harness.UsageWindow{w}})}, 1, now, nil))
							a := v.Accounts[0]
							if a.Windows[0].NotStarted {
								continue
							}
							checkPublished(t, fmt.Sprintf("%dm %d%% %.3f now %s off %s %s", minutes, used, share, now.Format(time.RFC3339), off, arrival), v, w, observed)
							n++
							switch p := a.Windows[0].Project; {
							case p == nil:
								seen["none"]++
							case a.Freshness == Old && p.FullAt != "":
								seen["old words"]++
							case v.Soon != nil:
								seen["remind"]++
							case p.FullAt != "":
								seen["words"]++
							case p.Full:
								seen["elapsed"]++
							default:
								seen["pace"]++
							}
						}
					}
				}
			}
		}
	}
	t.Logf("%d documents checked: %v", n, seen)
	for _, k := range []string{"none", "remind", "words", "old words", "elapsed", "pace"} {
		if seen[k] == 0 {
			t.Fatalf("the grid has no case of %s: %v", k, seen)
		}
	}
}

// Rounding never moves the full time earlier than the pace.
func TestNeverEarlierThanPace(t *testing.T) {
	obs := at(14, 15, 27)
	for _, w := range []harness.UsageWindow{five(92, at(14, 18, 0)), week(70)} {
		v := encoded(t, Shape([]service.ReadingsPart{mini(reading(obs, w))}, 1, now, nil))
		checkPublished(t, w.ID, v, w, obs)
		if p := v.Accounts[0].Windows[0].Project; p == nil || p.FullAt == "" {
			t.Fatalf("%s: no fullAt: %+v", w.ID, p)
		}
	}
}

// A reading 5 hours ahead of the merging clock is shown with its machine and its
// projection, from the reading's own time: no clock is compared.
func TestFutureClockReadingHasItsProjection(t *testing.T) {
	w := five(95, at(14, 22, 0))
	obs := at(14, 20, 30)
	v := encoded(t, Shape([]service.ReadingsPart{mini(), part("m_mbp", "MacBook Pro", []service.Reading{reading(obs, w)})}, 1, now, nil))
	a := only(t, v)
	if p := a.Windows[0].Project; a.Machine.ID != "m_mbp" || a.Freshness != Fresh || p == nil || FullIn(p.FullAt, w.ResetsAt, now) != "full in 5 h 20 min" || v.Soon != nil {
		t.Fatalf("card = %+v, soon = %+v", a, v.Soon)
	}
	checkPublished(t, "ahead", v, w, obs)
}

// A reading whose pace crossed the limit before now
// (15:18:04 for 99 % at 15:16) keeps full, with no fullAt, no words and
// no Home line; a later document of the same reading does not move it.
func TestPastProjectionDoesNotMoveIntoFuture(t *testing.T) {
	w := five(99, at(14, 18, 0))
	obs := at(14, 15, 16)
	for _, clock := range []time.Time{now, now.Add(time.Minute)} {
		v := encoded(t, Shape([]service.ReadingsPart{mini(reading(obs, w))}, 1, clock, nil))
		p := only(t, v).Windows[0].Project
		if p == nil || !p.Full || p.FullAt != "" || v.Soon != nil {
			t.Fatalf("at %s: project = %+v, soon = %+v", clock, p, v.Soon)
		}
		checkPublished(t, "elapsed", v, w, obs)
	}
}
