package service

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/host"
)

// The agy reader with a stub agy on PATH: a /usage that exits 1 and prints
// nothing, agy's own error answer, and text that is no answer. The clock is the
// table's, so no test waits for it.
func TestAgyPlainFailureRecovers(t *testing.T) {
	dir := t.TempDir()
	mode, calls := filepath.Join(dir, "mode"), filepath.Join(dir, "calls")
	fixtures, err := filepath.Abs(filepath.Join("..", "harness", "antigravity", "testdata", "limits"))
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 1.5.12; exit 0; fi\n" +
		"if [ \"$1\" = login ]; then exit 0; fi\n" +
		"if [ \"$2\" = /credits ]; then cat " + filepath.Join(fixtures, "credits.json") + "; exit 0; fi\n" +
		"echo usage >> " + calls + "\n" +
		"case \"$(cat " + mode + ")\" in good) cat " + filepath.Join(fixtures, "usage.json") + ";; empty) exit 1;; envelope) cat " + filepath.Join(fixtures, "error.json") + "; exit 1;; text) echo 'Sure! Here is your usage.'; exit 1;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, antigravity.Command), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	set := func(m string) {
		if err := os.WriteFile(mode, []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reads := func() int {
		raw, _ := os.ReadFile(calls)
		return strings.Count(string(raw), "usage\n")
	}
	s := openFresh(t)
	// The fake agy is a shell script, which can take more than the
	// product's 3 s version bound to start on a loaded machine;
	// this rule is about the reads, not that bound.
	reg, err := newRegistry(antigravity.Plugin{VersionBound: time.Minute, Environ: os.Environ})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(s, host.ProfilesConfig(reg, nil), reg)
	var mu sync.Mutex
	clock := time.Now()
	svc.usage.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	agy := func() UsageView { return find(usageSettled(t, svc, StatusRequest{}), antigravity.Name, "") }

	set("good")
	first := agy()
	if reads() != 1 || first.ObservedAt == "" || first.Error != "" {
		t.Fatalf("first = %+v", first)
	}
	set("empty")
	advance(antigravity.Plugin{}.UsageMinAge())
	d := agy()
	if reads() != 2 || d.ObservedAt != first.ObservedAt || len(d.Windows) == 0 ||
		d.Error != "agy /usage exited 1 and printed nothing" || d.RetryAt == "" {
		t.Fatalf("after exit 1 with nothing printed = %+v", d)
	}
	set("good")
	advance(UsageFresh - time.Second)
	if agy(); reads() != 2 {
		t.Fatalf("read again before the backoff: %d reads", reads())
	}
	advance(time.Second)
	if d = agy(); reads() != 3 || d.Error != "" || d.ObservedAt == "" {
		t.Fatalf("after the backoff = %+v, %d reads", d, reads())
	}
	set("envelope")
	advance(antigravity.Plugin{}.UsageMinAge())
	if d = agy(); reads() != 4 || d.Error != "agy /usage answered with an error" || d.RetryAt == "" || len(d.Windows) == 0 {
		t.Fatalf("after agy's error answer = %+v", d)
	}
	set("good")
	advance(UsageFresh)
	if d = agy(); reads() != 5 || d.Error != "" {
		t.Fatalf("after the error answer's backoff = %+v, %d reads", d, reads())
	}
	set("text")
	advance(antigravity.Plugin{}.UsageMinAge())
	if d = agy(); reads() != 6 || d.RetryAt == "" || d.ObservedAt == "" || len(d.Windows) == 0 ||
		d.Error != "agy /usage printed 26 bytes (not one complete JSON document), then exited 1, not an answer Cuejack reads" {
		t.Fatalf("exit 1 with text = %+v", d)
	}
	set("good")
	advance(UsageFresh)
	if d = agy(); reads() != 7 || d.Error != "" || d.RetryAt != "" {
		t.Fatalf("after the text's backoff = %+v, %d reads", d, reads())
	}
}
