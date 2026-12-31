package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/host"
)

func TestAntigravityUsageBackoffState(t *testing.T) {
	dir := t.TempDir()
	mode, calls := filepath.Join(dir, "mode"), filepath.Join(dir, "calls")
	fixtures, err := filepath.Abs(filepath.Join("..", "harness", "antigravity", "testdata", "limits"))
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 1.5.12; exit 0; fi\n" +
		"if [ \"$1\" = login ]; then exit 0; fi\n" +
		"if [ \"$2\" = /credits ]; then if [ \"$(cat " + mode + ")\" = credits-empty ]; then echo SYNTHETIC_R21_STDERR >&2; exit 1; fi; cat " + filepath.Join(fixtures, "credits.json") + "; exit 0; fi\n" +
		"echo usage >> " + calls + "\n" +
		"case \"$(cat " + mode + ")\" in good|credits-empty) cat " + filepath.Join(fixtures, "usage.json") + ";; empty) echo SYNTHETIC_R21_STDERR >&2; exit 1;; text) echo 'Sure! Here is your usage.'; exit 1;; esac\n"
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
	if reads() != 1 || first.Credits == nil || len(first.Windows) == 0 || first.Error != "" {
		t.Fatalf("first reading = %+v", first)
	}
	set("empty")
	advance(15 * time.Minute)
	last := agy()
	steps := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, step := range steps[:5] {
		before := reads()
		advance(step - time.Second)
		last = agy()
		if reads() != before || last.ObservedAt != first.ObservedAt || last.Credits == nil || len(last.Windows) != len(first.Windows) {
			t.Fatalf("before %s boundary: %d reads, view %+v", step, reads(), last)
		}
		advance(time.Second)
		last = agy()
		mu.Lock()
		due := clock.Add(steps[i+1]).UTC().Format(time.RFC3339)
		mu.Unlock()
		if reads() != before+1 || last.Error != "agy /usage exited 1 and printed nothing" || last.RetryAt != due || strings.Contains(last.Error, "SYNTHETIC_R21_STDERR") {
			t.Fatalf("at %s boundary: %d reads, view %+v", step, reads(), last)
		}
	}
	before := reads()
	advance(16 * time.Minute)
	if _, err := svc.Status(context.Background(), Owner, StatusRequest{}); err != nil || reads() != before {
		t.Fatalf("status without usage: %d reads, %v", reads(), err)
	}
	if last = agy(); reads() != before+1 {
		t.Fatalf("usage demand past ceiling: %d reads, %+v", reads(), last)
	}
	set("credits-empty")
	advance(15 * time.Minute)
	last = agy()
	if last.Credits != nil || last.Error != "" || len(last.Windows) == 0 {
		t.Fatalf("good usage with plain credits failure: %+v", last)
	}
}
