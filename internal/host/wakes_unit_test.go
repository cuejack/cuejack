package host

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// TestWakesJournalRoundTrip: a wakes record replays to what was
// journaled, and the last record is the state.
func TestWakesJournalRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), JournalFile)
	j, _, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 10, 14, 12, 0, 0, 123e6, time.FixedZone("CST", 8*3600))
	first := bounded(harness.Wakes{Cycle: harness.CycleRunning, CycleAt: since, Wakes: []harness.Wake{
		{Kind: harness.WakeMonitor, Label: "CI checks", Since: since, Due: since.Add(30 * time.Minute)},
		{Kind: harness.WakeShell, Label: "tests", Since: since, Ended: true},
	}})
	second := bounded(harness.Wakes{Cycle: harness.CycleIdle, CycleAt: since.Add(time.Minute), Wakes: []harness.Wake{
		{Kind: harness.WakeWakeup, Since: since, Due: since.Add(time.Hour)},
	}})
	for _, w := range []SessionWakes{first, second} {
		if _, err := j.Append(RecWakes, 0, w); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Sync(); err != nil {
		t.Fatal(err)
	}
	j.Close()
	_, records, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	st := NewState()
	for i, r := range records {
		if err := st.Apply(r); err != nil {
			t.Fatal(err)
		}
		if want := []SessionWakes{first, second}[i]; !sameInstants(st.Wakes, want) {
			t.Fatalf("record %d replays to %+v, want %+v", i, st.Wakes, want)
		}
	}
}

// sameInstants compares wakes records by instant, not time zone.
func sameInstants(a, b SessionWakes) bool {
	norm := func(w SessionWakes) SessionWakes {
		w.CycleAt = w.CycleAt.UTC()
		ws := append([]harness.Wake{}, w.Wakes.Wakes...)
		for i := range ws {
			ws[i].Since, ws[i].Due = ws[i].Since.UTC(), ws[i].Due.UTC()
		}
		w.Wakes.Wakes = ws
		return w
	}
	return reflect.DeepEqual(norm(a), norm(b))
}

// TestWakesRecordIsBounded: at most maxWakes wakes, the newest, with the
// rest counted; each label one line of at most wakeLabelLimit bytes.
func TestWakesRecordIsBounded(t *testing.T) {
	since := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	var ws []harness.Wake
	for i := range maxWakes + 3 {
		ws = append(ws, harness.Wake{Kind: harness.WakeShell, Label: fmt.Sprintf("job %d\nsecond line", i), Since: since.Add(time.Duration(i) * time.Second)})
	}
	ws[len(ws)-1].Label = strings.Repeat("x", 5000)
	got := bounded(harness.Wakes{Wakes: ws})
	if got.Omitted != 3 || len(got.Wakes.Wakes) != maxWakes || got.Wakes.Wakes[0].Label != "job 3 second line" {
		t.Fatalf("omitted %d, %d wakes, first %q", got.Omitted, len(got.Wakes.Wakes), got.Wakes.Wakes[0].Label)
	}
	if l := got.Wakes.Wakes[maxWakes-1].Label; len(l) > wakeLabelLimit {
		t.Fatalf("label of %d bytes", len(l))
	}
	if ws[0].Label != "job 0\nsecond line" {
		t.Fatal("bounded changed its input")
	}
	// Times are journaled in UTC, whatever zone a reader gave.
	east := time.FixedZone("UTC+8", 8*3600)
	got = bounded(harness.Wakes{CycleAt: since.In(east), Wakes: []harness.Wake{{Kind: harness.WakeWakeup, Since: since.In(east), Due: since.Add(time.Minute).In(east)}}})
	if k := got.Wakes.Wakes[0]; got.CycleAt.Location() != time.UTC || k.Since.Location() != time.UTC || k.Due.Location() != time.UTC {
		t.Fatalf("times not in UTC: %+v", got)
	}
}

// fixedReader reports one wake, labelled, at its first notification.
type fixedReader struct {
	label string
	w     harness.Wakes
}

func (r *fixedReader) Notify(string, json.RawMessage, time.Time) bool {
	if len(r.w.Wakes) > 0 {
		return false
	}
	r.w = harness.Wakes{Wakes: []harness.Wake{{Kind: harness.WakeShell, Label: r.label, Since: time.Unix(1, 0)}}}
	return true
}
func (r *fixedReader) Wakes() harness.Wakes { return r.w }

// TestLateExitOfAReplacedAdapterKeepsWakes: the exit callback of an
// adapter already replaced comes after the new adapter recorded its
// wakes; it clears nothing. The owner's own exit clears them.
func TestLateExitOfAReplacedAdapterKeepsWakes(t *testing.T) {
	j, _, err := OpenJournal(filepath.Join(t.TempDir(), JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	h := &Host{plugins: plugins, j: j, st: NewState(), done: make(chan struct{})}
	adapter := func(label string) *adapterProc {
		return &adapterProc{pid: 1 << 30, exited: make(chan struct{}), wakes: &fixedReader{label: label}}
	}
	old, cur := adapter("old"), adapter("current")
	h.mu.Lock()
	h.ad = old
	if err := h.wakesLocked(old, "x", nil); err != nil {
		t.Fatal(err)
	}
	h.ad = cur // old is reaped; ensureAdapter started a replacement
	if err := h.wakesLocked(cur, "x", nil); err != nil {
		t.Fatal(err)
	}
	h.mu.Unlock()
	h.adapterExited(old)
	if w := h.st.Wakes.Wakes.Wakes; len(w) != 1 || w[0].Label != "current" {
		t.Fatalf("after the old adapter's late exit: %+v", h.st.Wakes)
	}
	h.adapterExited(cur)
	if !h.st.Wakes.Zero() || h.st.Wakes.Reason != "the adapter exited" {
		t.Fatalf("after the owner's exit: %+v", h.st.Wakes)
	}
}
