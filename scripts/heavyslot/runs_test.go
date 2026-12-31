package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func readRuns(t *testing.T, path string) (cut cutLine, runs []runRecord) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if i == 0 && json.Unmarshal([]byte(line), &cut) == nil && cut.Dropped > 0 {
			continue
		}
		var r runRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		runs = append(runs, r)
	}
	return cut, runs
}

// The go command's testcache lines, in writes that split them, are read
// for the first test ID of each package and never reach the output.
func TestTestcacheLinesStayOutOfTheOutput(t *testing.T) {
	var out bytes.Buffer
	f := newTestcacheFilter(&out)
	id1, id2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	text := "go: downloading x\n" +
		"testcache: example.com/m/a: test ID 5458 => " + id1 + "\n" +
		"testcache: example.com/m/a: input list not found: x\n" +
		"testcache: example.com/m/a: test ID 7935 => " + id2 + "\n" +
		"testcache: example.com/m/a: save test ID " + id1 + " => input ID c => d\n" +
		"plain stderr line\n" +
		"no end"
	for i := 0; i < len(text); i += 7 {
		f.Write([]byte(text[i:min(i+7, len(text))]))
	}
	f.flush()
	if got := out.String(); got != "go: downloading x\nplain stderr line\nno end" {
		t.Errorf("output %q", got)
	}
	if ids := f.testIDs(); len(ids) != 1 || ids["example.com/m/a"] != id1 {
		t.Errorf("test IDs %v, want the first one of a", ids)
	}
}

// A real go test -json run through the helper, twice on the same code,
// once in each lane: each package has one line in the one run log, in
// arrival order, with Go's test ID and its lane; the second run finds a
// cached and shows the same ID; the hold line has the CPU time and both
// loads. A fresh run (-count=1) has no test ID: Go prints none. A run
// log that cannot be written costs a warning, never the status.
func TestRunLogRecordsEachPackage(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go tool")
	}
	dir := privateDir(t)
	mod := filepath.Join(dir, "mod")
	writeFiles(t, mod, map[string]string{
		"go.mod":         "module example.com/m\n\ngo 1.21\n",
		"a/a_test.go":    "package a\n\nimport \"testing\"\n\nfunc TestPass(t *testing.T) {}\n",
		"b/b_test.go":    "package b\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) { t.Fatal(\"fails\") }\n",
		"c/c_nothing.go": "package c\n",
	})
	runOnce := func(lane string, goArgs ...string) string {
		args := append([]string{"-target", "test", "-lane", lane, "-lock", filepath.Join(dir, lane+".lock"), "-json", "--", "go", "test", "-json"}, goArgs...)
		cmd := helperCommand(append(args, "./...")...)
		cmd.Dir = mod
		cmd.Env = append(cmd.Env, "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
		out, err := cmd.CombinedOutput()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
			t.Fatalf("err = %v, want go test's status 1:\n%s", err, out)
		}
		if strings.Contains(string(out), "testcache:") {
			t.Errorf("the run's output has the go command's testcache lines:\n%s", out)
		}
		return string(out)
	}
	runOnce("heavy")
	runOnce("light")
	runOnce("heavy", "-count=1")
	cut, runs := readRuns(t, filepath.Join(dir, runsFile))
	if cut.Dropped != 0 || len(runs) != 9 {
		t.Fatalf("run log: cut %+v, %d lines: %+v", cut, len(runs), runs)
	}
	byPkg := map[string][]runRecord{}
	for _, r := range runs {
		byPkg[strings.TrimPrefix(r.Package, "example.com/m/")] = append(byPkg[strings.TrimPrefix(r.Package, "example.com/m/")], r)
	}
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	a, b, c := byPkg["a"], byPkg["b"], byPkg["c"]
	if len(a) != 3 || a[0].Cached || !a[1].Cached || a[0].TestID != a[1].TestID || !hex.MatchString(a[0].TestID) || a[0].Result != "pass" ||
		a[0].Lane != "heavy" || a[1].Lane != "light" {
		t.Errorf("a: %+v", a)
	}
	if a[2].TestID != "" || a[2].Cached || a[2].Result != "pass" {
		t.Errorf("a, fresh: %+v", a[2])
	}
	if len(b) != 3 || b[0].Cached || b[1].Cached || b[0].TestID != b[1].TestID || !hex.MatchString(b[0].TestID) || b[0].Result != "fail" {
		t.Errorf("b, a failure is never cached: %+v", b)
	}
	if len(c) != 3 || c[0].Result != "skip" || c[0].TestID != "" {
		t.Errorf("c, no tests: %+v", c)
	}
	_, heavy := readHolds(t, filepath.Join(dir, "heavy.lock")+holdsSuffix)
	_, light := readHolds(t, filepath.Join(dir, "light.lock")+holdsSuffix)
	if len(heavy) != 2 || len(light) != 1 {
		t.Fatalf("holds %+v %+v", heavy, light)
	}
	pids := map[int]string{heavy[0].PID: "heavy", heavy[1].PID: "heavy", light[0].PID: "light"}
	for _, r := range runs {
		if pids[r.PID] != r.Lane || r.Ended == "" {
			t.Errorf("run line without its hold's pid and lane or its end: %+v", r)
		}
	}
	// The first run compiles and links: it used CPU.
	h := heavy[0]
	if h.CPUUser == nil || h.CPUSystem == nil || *h.CPUUser+*h.CPUSystem <= 0 || h.LoadStart == nil || h.LoadEnd == nil {
		t.Errorf("hold line without CPU or load: %s", mustJSON(h))
	}

	// A FIFO at the run log: one warning, the status of go test.
	os.Remove(filepath.Join(dir, runsFile))
	if err := syscall.Mkfifo(filepath.Join(dir, runsFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := runOnce("heavy"); strings.Count(out, "heavyslot: run log: ") != 1 {
		t.Errorf("want one run log warning:\n%s", out)
	}
}

// The CPU of a child that the command waited for is in the hold line.
func TestHoldLineCountsWaitedChildren(t *testing.T) {
	dir := privateDir(t)
	lock := filepath.Join(dir, "slot.lock")
	spin := `i=0; while [ $i -lt 300000 ]; do i=$((i+1)); done`
	cmd := helperCommand("-target", "test", "-lock", lock, "--", "sh", "-c", fmt.Sprintf("sh -c '%s'; exit 0", spin))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	_, holds := readHolds(t, lock+holdsSuffix)
	if len(holds) != 1 || holds[0].CPUUser == nil || *holds[0].CPUUser < 0.05 {
		t.Fatalf("hold line: %s", mustJSON(holds))
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestRunLogKeepsTheNewest(t *testing.T) {
	dir := privateDir(t)
	base := filepath.Join(dir, "slot.lock")
	const max, keep = 4096, 3072
	line := func(i int) []byte {
		b, _ := json.Marshal(runRecord{Package: fmt.Sprintf("p%06d", i), Ended: fmt.Sprintf("2026-12-12T00:00:%02d.000Z", i%60)})
		return append(b, '\n')
	}
	n, size := 0, 0
	for ; size+len(line(n)) <= max; n++ {
		size += len(line(n))
		if err := appendBounded(base+".mutex", base+".runs", line(n), max, keep, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := appendBounded(base+".mutex", base+".runs", line(n), max, keep, 0); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(base + ".runs")
	if info.Size() > keep+100 {
		t.Fatalf("the cut log has %d bytes, keep is %d", info.Size(), keep)
	}
	cut, runs := readRuns(t, base+".runs")
	if runs[len(runs)-1].Package != fmt.Sprintf("p%06d", n) || cut.Dropped+len(runs) != n+1 ||
		runs[0].Package != fmt.Sprintf("p%06d", cut.Dropped) || !strings.Contains(string(line(cut.Dropped-1)), cut.DroppedTill) {
		t.Fatalf("cut %+v, %d kept from %s to %s, %d written", cut, len(runs), runs[0].Package, runs[len(runs)-1].Package, n+1)
	}
}

// Cached is go test's own last line of a passed package, never a line
// that a test printed: one naming another package, one before a
// failure, one before go test's own summary.
func TestCachedIsGoSummaryOfAPass(t *testing.T) {
	in := events(t,
		// TestMain prints another package's cached line, then fails.
		event{Action: "output", Package: "p", Output: "ok  \texample.com/fixture\t(cached)\n"},
		event{Action: "output", Package: "p", Output: "FAIL\tp\t0.4s\n"},
		event{Action: "fail", Package: "p", Elapsed: 0.4},
		// It prints its own cached line, then fails.
		event{Action: "output", Package: "s", Output: "ok  \ts\t(cached)\n"},
		event{Action: "fail", Package: "s", Elapsed: 0.2},
		// Another package's line, then its own summary of a real run.
		event{Action: "output", Package: "q", Output: "ok  \tq/other\t(cached)\n"},
		event{Action: "output", Package: "q", Output: "ok  \tq\t0.1s\n"},
		event{Action: "pass", Package: "q", Elapsed: 0.1},
		// Its own cached line printed early, then go test's summary.
		event{Action: "output", Package: "u", Output: "ok  \tu\t(cached)\n"},
		event{Action: "output", Package: "u", Output: "ok  \tu\t0.3s\n"},
		event{Action: "pass", Package: "u", Elapsed: 0.3},
		// A cached pass, with coverage.
		event{Action: "output", Package: "r", Output: "ok  \tr\t(cached)\tcoverage: 50.0% of statements\n"},
		event{Action: "pass", Package: "r"},
	)
	var out, notes strings.Builder
	r := newReporter(&out, &notes, "", 1, fakeLoad(1))
	readAll(r, in)
	got := map[string]bool{}
	for _, p := range r.packages {
		got[p.pkg] = p.cached
	}
	want := map[string]bool{"p": false, "s": false, "q": false, "u": false, "r": true}
	for pkg, cached := range want {
		if c, ok := got[pkg]; !ok || c != cached {
			t.Errorf("%s: cached %v (seen %v), want %v", pkg, c, ok, cached)
		}
	}
}

// A process that left the command's group with its standard error (a
// file, not a pipe) costs no wait: the helper ends with the command's
// status once the group is gone, and what the command wrote to its
// standard error reaches the caller. The detached child sleeps 30 s; a
// wait for its stream would show in the time.
func TestDetachedChildDoesNotHoldTheSlot(t *testing.T) {
	for _, c := range []struct{ name, redirect string }{
		{"stderr inherited", ">/dev/null"},
		{"both redirected", ">/dev/null 2>/dev/null"},
	} {
		dir := privateDir(t)
		pidFile := filepath.Join(dir, "detached.pid")
		script := fmt.Sprintf(`%s="$1" "$0" %s & echo said on stdout; echo said on stderr >&2; exit 0`, detachEnv, c.redirect)
		cmd := helperCommand("-target", "test", "-lock", filepath.Join(dir, "slot.lock"), "-json", "-max-hold", "20s",
			"--", "sh", "-c", script, os.Args[0], pidFile)
		// A file, not a pipe: the test must not wait for the detached
		// child either.
		outPath := filepath.Join(dir, "out")
		file, ferr := os.Create(outPath)
		if ferr != nil {
			t.Fatal(ferr)
		}
		cmd.Stdout, cmd.Stderr = file, file
		began := time.Now()
		err := cmd.Run()
		took := time.Since(began)
		file.Close()
		out, _ := os.ReadFile(outPath)
		if !waitUntil(5*time.Second, func() bool { _, e := os.Stat(pidFile); return e == nil }) {
			t.Errorf("%s: the detached child never started", c.name)
		} else if data, rerr := os.ReadFile(pidFile); rerr == nil {
			// Our own child, by its recorded pid.
			if pid, perr := strconv.Atoi(string(data)); perr == nil && pid > 0 {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		if err != nil {
			t.Errorf("%s: err %v, want status 0:\n%s", c.name, err, out)
		}
		text := string(out)
		if !strings.Contains(text, "said on stdout") || !strings.Contains(text, "said on stderr") {
			t.Errorf("%s: lost the command's output:\n%s", c.name, text)
		}
		if strings.Contains(text, "stayed open") {
			t.Errorf("%s: a note of a stream held open:\n%s", c.name, text)
		}
		if took > 10*time.Second {
			t.Errorf("%s: the helper took %s; it waited for the detached child:\n%s", c.name, took, text)
		}
		if _, holds := readHolds(t, filepath.Join(dir, "slot.lock")+holdsSuffix); len(holds) != 1 || holds[0].Exit != 0 {
			t.Errorf("%s: hold line %+v", c.name, holds)
		}
	}
}

// A caller that reads the helper's standard output late (its pipe full
// at the start, read after 3.3 s) loses nothing: the build output, the
// package's failure, the FAIL summary and the package's run line, and
// the status is the command's.
func TestSlowConsumerKeepsTheFailure(t *testing.T) {
	dir := privateDir(t)
	fds := make([]int, 2)
	if err := syscall.Pipe(fds); err != nil {
		t.Fatal(err)
	}
	r, w := os.NewFile(uintptr(fds[0]), "r"), fds[1]
	defer r.Close()
	// Fill the pipe to its capacity.
	if err := syscall.SetNonblock(w, true); err != nil {
		t.Fatal(err)
	}
	filler := bytes.Repeat([]byte("x"), 4096)
	prefilled := 0
	for {
		n, err := syscall.Write(w, filler)
		if n > 0 {
			prefilled += n
		}
		if err != nil {
			break
		}
	}
	if err := syscall.SetNonblock(w, false); err != nil {
		t.Fatal(err)
	}
	wf := os.NewFile(uintptr(w), "w")
	script := `printf '%s\n' '{"ImportPath":"p","Action":"build-output","Output":"# p build note\n"}'
sleep 0.25
printf '%s\n' '{"Action":"output","Package":"p","Output":"--- FAIL: TestX detail\n"}' '{"Action":"fail","Package":"p","Elapsed":0.3}'
exit 1`
	cmd := helperCommand("-target", "test", "-lock", filepath.Join(dir, "slot.lock"), "-json", "-max-hold", "8s",
		"--", "sh", "-c", script)
	errPath := filepath.Join(dir, "stderr")
	errFile, err := os.Create(errPath)
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	cmd.Stdout, cmd.Stderr = wf, errFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	wf.Close()
	time.Sleep(3300 * time.Millisecond)
	stdout, _ := io.ReadAll(r)
	err = cmd.Wait()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Errorf("err %v, want the command's status 1", err)
	}
	errText, _ := os.ReadFile(errPath)
	out := string(stdout[prefilled:]) + string(errText)
	for _, want := range []string{"# p build note", "--- FAIL: TestX detail", "heavyslot: FAIL p after"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "stayed open") {
		t.Errorf("a note of a stream held open:\n%s", out)
	}
	if _, runs := readRuns(t, filepath.Join(dir, runsFile)); len(runs) != 1 || runs[0].Package != "p" || runs[0].Result != "fail" {
		t.Errorf("run lines %+v, want p failed", runs)
	}
}

// Another process that holds the run log's mutex costs this run's lines
// and one warning, never the return or the status; the hold line is
// still written.
func TestStalledRunLogMutexDoesNotHoldTheReturn(t *testing.T) {
	dir := privateDir(t)
	mutex, err := os.OpenFile(filepath.Join(dir, runsMutex), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer mutex.Close()
	if err := syscall.Flock(int(mutex.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	cmd := helperCommand("-target", "test", "-lock", filepath.Join(dir, "slot.lock"), "-json", "-max-hold", "300ms",
		"--", "sh", "-c", `printf '%s\n' '{"Action":"pass","Package":"p","Elapsed":0.1}'`)
	outPath := filepath.Join(dir, "out")
	file, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cmd.Stdout, cmd.Stderr = file, file
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Our own child, by its process: a helper that waits for ever fails
	// the test instead of hanging it.
	stop := time.AfterFunc(runsLockWait+10*time.Second, func() { cmd.Process.Kill() })
	began := time.Now()
	err = cmd.Wait()
	took := time.Since(began)
	stop.Stop()
	out, _ := os.ReadFile(outPath)
	if err != nil {
		t.Errorf("err %v after %s, want status 0:\n%s", err, took, out)
	}
	if n := strings.Count(string(out), "heavyslot: run log: "); n != 1 {
		t.Errorf("want one run log warning, got %d:\n%s", n, out)
	}
	if _, err := os.Stat(filepath.Join(dir, runsFile)); err == nil {
		t.Errorf("a run log was written past the held mutex")
	}
	if _, holds := readHolds(t, filepath.Join(dir, "slot.lock")+holdsSuffix); len(holds) != 1 || holds[0].Exit != 0 {
		t.Errorf("hold line %+v", holds)
	}
}

// A package whose build failed has the failed build in its run line, so
// a reader never takes it for a fresh run.
func TestRunLineHasTheFailedBuild(t *testing.T) {
	var out, notes strings.Builder
	r := newReporter(&out, &notes, "", 1, fakeLoad(1))
	readAll(r, events(t,
		event{Action: "fail", Package: "p/broken", FailedBuild: "p/broken"},
		event{Action: "pass", Package: "p/ok", Elapsed: 0.1},
	))
	dir := privateDir(t)
	recordRuns(filepath.Join(dir, "slot.lock"), "heavy", 1, r.packages, nil)
	_, runs := readRuns(t, filepath.Join(dir, runsFile))
	if len(runs) != 2 || runs[0].FailedBuild != "p/broken" || runs[0].Result != "fail" || runs[1].FailedBuild != "" {
		t.Errorf("run lines %s", mustJSON(runs))
	}
}

// A standard error that cannot be captured (no temporary directory)
// costs the run's lines and one warning, never the run: the command
// starts with the caller's GODEBUG and standard error, and its status
// stands.
func TestNoCaptureRunsTheCommandUnchanged(t *testing.T) {
	dir := privateDir(t)
	script := `echo "godebug=[$GODEBUG]" >&2; printf '%s\n' '{"Action":"pass","Package":"p","Elapsed":0.1}'`
	cmd := helperCommand("-target", "test", "-lock", filepath.Join(dir, "slot.lock"), "-json", "--", "sh", "-c", script)
	cmd.Env = append(cmd.Env, "TMPDIR="+filepath.Join(dir, "missing"), "GODEBUG=x=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("err %v, want status 0:\n%s", err, out)
	}
	text := string(out)
	if strings.Count(text, "cannot capture the command's standard error") != 1 || !strings.Contains(text, "godebug=[x=1]\n") {
		t.Errorf("want one warning and the caller's GODEBUG:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(dir, runsFile)); err == nil {
		t.Errorf("run lines written without a capture")
	}
	if _, holds := readHolds(t, filepath.Join(dir, "slot.lock")+holdsSuffix); len(holds) != 1 || holds[0].Exit != 0 {
		t.Errorf("hold line %+v", holds)
	}
}

// A standard error past the read bound keeps its newest whole lines,
// drops the line that began before the cut, and marks the capture cut,
// so its test IDs are never recorded; within the bound every line is
// read and the first test ID is kept.
func TestStderrPastTheBoundIsCut(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	text := "testcache: example.com/m/p: test ID 1234 => " + a + "\n" +
		"testcache: example.com/m/p: test ID 5678 => " + b + "\n" +
		"kept line\n"
	capture := func(max int64) (*stderrFile, string) {
		var out bytes.Buffer
		f, err := newStderrFile(&out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.close()
		if _, err := f.w.WriteString(text); err != nil {
			t.Fatal(err)
		}
		f.forward(max)
		return f, out.String()
	}
	// The cut falls inside the first line.
	f, out := capture(int64(len(text)) - 12)
	if !f.cut || out != "kept line\n" {
		t.Errorf("cut: cut %v, output %q", f.cut, out)
	}
	f, out = capture(int64(len(text)))
	if f.cut || out != "kept line\n" || f.filter.testIDs()["example.com/m/p"] != a {
		t.Errorf("whole: cut %v, output %q, IDs %v", f.cut, out, f.filter.testIDs())
	}
}
