package task

import (
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestSpoolRefusalsByHarness(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i, h := range []string{"codex", "codex", "claude"} {
		r := UsageReport{Session: h + ":x", Harness: h, Origin: OriginSpool, Spool: "r" + string(rune('a'+i)) + ".json",
			Items: []harness.UsageItem{item("k", "m", 1, time.Now())}}
		if out := record(t, f, r); out.Refused != RefusedNotRegistered {
			t.Fatalf("report %d: %+v", i, out)
		}
	}
	if _, err := f.s.RecordUsageLoss(f.ctx, "codex:y", "codex", "lost-y"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.CountUsageSpool(f.ctx, "not_a_reporter", "", "o1"); err != nil {
		t.Fatal(err)
	}
	_, read := f.readUsage(UsageSelection{})
	want := map[SpoolRefusal]int{{RefusedNotRegistered, "codex"}: 3, {RefusedNotRegistered, "claude"}: 1, {"not_a_reporter", ""}: 1}
	if len(read.Items.Refused) != len(want) {
		t.Fatalf("refused %+v", read.Items.Refused)
	}
	for k, n := range want {
		if read.Items.Refused[k] != n {
			t.Fatalf("refused %+v, want %+v", read.Items.Refused, want)
		}
	}
	if st, _ := f.s.UsageSpoolState(f.ctx); st.Counts[RefusedNotRegistered] != 4 {
		t.Fatalf("summed by reason: %+v", st.Counts)
	}
}
