package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func events(t *testing.T, es ...event) string {
	t.Helper()
	var b strings.Builder
	for _, e := range es {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

// fakeLoad returns the given loads in turn, then the last one.
func fakeLoad(loads ...float64) func() (float64, error) {
	return func() (float64, error) {
		if len(loads) == 0 {
			return 0, errors.New("no reading")
		}
		v := loads[0]
		if len(loads) > 1 {
			loads = loads[1:]
		}
		return v, nil
	}
}

// A timeout above the bound, a failure below it, and a fast assertion
// failure above it (1 ms inside a 0.99 s package with a 1 s timeout).
func TestFailuresAreMarkedWithTheirLoad(t *testing.T) {
	in := events(t,
		event{Action: "start", Package: "p/ok"},
		event{Action: "output", Package: "p/ok", Test: "TestA", Output: "=== RUN   TestA\n", OutputType: "frame"},
		event{Action: "pass", Package: "p/ok", Test: "TestA"},
		event{Action: "output", Package: "p/ok", Output: "PASS\n", OutputType: "frame"},
		event{Action: "output", Package: "p/ok", Output: "ok  \tp/ok\t0.1s\n"},
		event{Action: "pass", Package: "p/ok", Elapsed: 0.1},
		event{Action: "start", Package: "p/loaded"},
		event{Action: "output", Package: "p/loaded", Test: "TestGood", Output: "good log\n"},
		event{Action: "pass", Package: "p/loaded", Test: "TestGood"},
		event{Action: "output", Package: "p/loaded", Test: "TestBad", Output: "bad log\n"},
		event{Action: "fail", Package: "p/loaded", Test: "TestBad"},
		event{Action: "output", Package: "p/loaded", Test: "TestHung", Output: "panic: test timed out after 5m0s\n"},
		event{Action: "output", Package: "p/loaded", Output: "FAIL\tp/loaded\t137.0s\n"},
		event{Action: "fail", Package: "p/loaded", Elapsed: 137},
		event{Action: "start", Package: "p/quiet"},
		event{Action: "output", Package: "p/quiet", Test: "TestX", Output: "x failed\n"},
		event{Action: "fail", Package: "p/quiet", Test: "TestX"},
		event{Action: "fail", Package: "p/quiet", Elapsed: 2},
		event{Action: "start", Package: "p/fast"},
		event{Action: "output", Package: "p/fast", Test: "TestFastAssertion", Output: "fast_test.go:9: want 1\n"},
		event{Action: "fail", Package: "p/fast", Test: "TestFastAssertion", Elapsed: 0.001},
		event{Action: "fail", Package: "p/fast", Elapsed: 0.99},
	) + "not an event\n"
	var out, notes strings.Builder
	// Readings: p/ok's start, p/loaded's start and end, p/quiet's start and
	// end, p/fast's start and end.
	r := newReporter(&out, &notes, "make race LANE=heavy PKGS=", 20, fakeLoad(5, 5, 41, 3, 3, 60))
	readAll(r, in)
	r.summary()
	text := out.String()
	for _, want := range []string{"ok  \tp/ok\t0.1s\n", "bad log\n", "panic: test timed out", "FAIL\tp/loaded\t137.0s\n", "x failed\n", "not an event\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"=== RUN", "PASS\n", "good log"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("output has %q:\n%s", unwanted, text)
		}
	}
	report := notes.String()
	for _, want := range []string{
		"FAIL p/loaded after 137.0s; 1-minute load average 5.0 at its start, 41.0 at its end (bound 20)",
		"failed under load (load 41.0): rerun alone before it counts",
		"rerun: make race LANE=heavy PKGS=p/loaded",
		"FAIL p/quiet after 2.0s",
		"p/loaded timed out (go test's -timeout)",
		"FAIL p/fast after 1.0s; 1-minute load average 60.0 at its start, 60.0 at its end",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("summary lacks %q:\n%s", want, report)
		}
	}
	if strings.Count(report, "under load") != 1 || strings.Contains(report, "PKGS=p/quiet") || strings.Contains(report, "PKGS=p/fast") {
		t.Errorf("a failure without Go's timeout report, or below the bound, was marked:\n%s", report)
	}
}

// The dump that test2json gives to a test that passed (it printed last).
func TestTimeoutDumpIsKept(t *testing.T) {
	in := events(t,
		event{Action: "start", Package: "p/hung"},
		event{Action: "output", Package: "p/hung", Test: "TestHang", Output: "=== CONT  TestHang\n", OutputType: "frame"},
		event{Action: "output", Package: "p/hung", Test: "TestLater", Output: "--- PASS: TestLater (0.50s)\n", OutputType: "frame"},
		event{Action: "output", Package: "p/hung", Test: "TestLater", Output: "panic: test timed out after 2s\n"},
		event{Action: "output", Package: "p/hung", Test: "TestLater", Output: "goroutine 3 [select (no cases)]:\n"},
		event{Action: "pass", Package: "p/hung", Test: "TestLater"},
		event{Action: "output", Package: "p/hung", Output: "FAIL\tp/hung\t2.0s\n"},
		event{Action: "fail", Package: "p/hung", Elapsed: 2},
	)
	var out, notes strings.Builder
	r := newReporter(&out, &notes, "", 20, fakeLoad(1))
	readAll(r, in)
	r.summary()
	for _, want := range []string{"=== CONT  TestHang", "panic: test timed out after 2s", "goroutine 3 [select (no cases)]:", "FAIL\tp/hung"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "--- PASS: TestLater") {
		t.Errorf("a passed test's own line is shown:\n%s", out.String())
	}
}

// readAll feeds text to the reporter without a cache between readings.
func readAll(r *reporter, text string) {
	for _, line := range strings.SplitAfter(text, "\n") {
		if line != "" {
			r.lastAt = r.lastAt.AddDate(-1, 0, 0)
			r.handle([]byte(line), false)
		}
	}
}

// A build failure prints its output and is not marked with load; an
// unreadable load is said, never taken as under load.
func TestBuildFailureAndUnknownLoad(t *testing.T) {
	in := events(t,
		event{Action: "build-output", Output: "# p/broken\nbroken.go:1: syntax error\n"},
		event{Action: "build-fail"},
		event{Action: "start", Package: "p/broken"},
		event{Action: "output", Package: "p/broken", Output: "FAIL\tp/broken [build failed]\n", OutputType: "frame"},
		event{Action: "fail", Package: "p/broken", FailedBuild: "p/broken"},
		event{Action: "start", Package: "p/x"},
		event{Action: "fail", Package: "p/x", Elapsed: 1},
	)
	var out, notes strings.Builder
	r := newReporter(&out, &notes, "make test LANE=heavy PKGS=", 20, fakeLoad())
	readAll(r, in)
	r.summary()
	if !strings.Contains(out.String(), "syntax error") || !strings.Contains(out.String(), "[build failed]") {
		t.Errorf("build output missing:\n%s", out.String())
	}
	if strings.Contains(notes.String(), "p/broken") {
		t.Errorf("a build failure was marked with load:\n%s", notes.String())
	}
	if !strings.Contains(notes.String(), "load average unknown at its start, unknown at its end") || strings.Contains(notes.String(), "under load") {
		t.Errorf("unknown load:\n%s", notes.String())
	}
}

// Through the helper, with a real go test -json run: the exit status of
// the command passes through, the output reads as go test's, and the
// summary names the failed package.
func TestJSONRunThroughTheHelper(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go tool")
	}
	dir := privateDir(t)
	mod := filepath.Join(dir, "mod")
	writeFiles(t, mod, map[string]string{
		"go.mod":         "module example.com/m\n\ngo 1.21\n",
		"a/a_test.go":    "package a\n\nimport \"testing\"\n\nfunc TestPass(t *testing.T) { t.Log(\"quiet\") }\n",
		"b/b_test.go":    "package b\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) { t.Fatal(\"loud failure\") }\n",
		"c/c_nothing.go": "package c\n",
		// The fast assertion as a real run: a slow pass, then a fast
		// assertion, close to the timeout but inside it.
		"d/d_test.go": "package d\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSlowPass(t *testing.T) { time.Sleep(2500 * time.Millisecond) }\n\nfunc TestFastAssertion(t *testing.T) { t.Fatal(\"fast assertion\") }\n",
		// Go's own timeout.
		"e/e_test.go": "package e\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestHang(t *testing.T) { time.Sleep(time.Minute) }\n",
	})
	cmd := helperCommand("-target", "test", "-lane", "light", "-lock", filepath.Join(dir, "light.lock"),
		"-json", "-load-bound", "0", "-rerun", "make test LANE=heavy PKGS=", "--", "go", "test", "-json", "-count=1", "-timeout", "3s", "./...")
	cmd.Dir = mod
	cmd.Env = append(cmd.Env, "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Fatalf("err = %v, want go test's status 1:\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{"ok  \texample.com/m/a", "loud failure", "FAIL\texample.com/m/b",
		"heavyslot: FAIL example.com/m/b after", "heavyslot: FAIL example.com/m/d after", "fast assertion",
		"example.com/m/e timed out", "rerun: make test LANE=heavy PKGS=example.com/m/e"} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	// Only e is marked: b and d fail fast (bound 0, so every load is above).
	if strings.Count(text, "under load") != 1 {
		t.Errorf("want only Go's timeout marked as under load:\n%s", text)
	}
	if strings.Contains(text, "quiet") || strings.Contains(text, "=== RUN   TestPass") || strings.Contains(text, `"Action"`) {
		t.Errorf("output shows a passed test's lines or raw events:\n%s", text)
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// With -count above 1, a failed run's lines show even when another run of
// the same test passed.
func TestFailedRunShowsBesideAPassedRun(t *testing.T) {
	in := events(t,
		event{Action: "start", Package: "p/count"},
		event{Action: "run", Package: "p/count", Test: "TestFlaky"},
		event{Action: "output", Package: "p/count", Test: "TestFlaky", Output: "first run ok\n"},
		event{Action: "pass", Package: "p/count", Test: "TestFlaky"},
		event{Action: "run", Package: "p/count", Test: "TestFlaky"},
		event{Action: "output", Package: "p/count", Test: "TestFlaky", Output: "flaky_test.go:9: second run broke\n"},
		event{Action: "fail", Package: "p/count", Test: "TestFlaky"},
		event{Action: "run", Package: "p/count", Test: "TestFlaky"},
		event{Action: "output", Package: "p/count", Test: "TestFlaky", Output: "third run ok\n"},
		event{Action: "pass", Package: "p/count", Test: "TestFlaky"},
		event{Action: "output", Package: "p/count", Output: "FAIL\tp/count\t1.0s\n"},
		event{Action: "fail", Package: "p/count", Elapsed: 1},
	)
	var out, notes strings.Builder
	r := newReporter(&out, &notes, "", 20, fakeLoad(1))
	readAll(r, in)
	text := out.String()
	if !strings.Contains(text, "second run broke") || !strings.Contains(text, "FAIL\tp/count") {
		t.Errorf("the failed run's lines are missing:\n%s", text)
	}
	if strings.Contains(text, "first run ok") || strings.Contains(text, "third run ok") {
		t.Errorf("a passed run's lines are shown:\n%s", text)
	}
}
