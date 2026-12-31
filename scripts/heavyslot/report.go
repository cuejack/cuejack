package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// event is one line of go test -json (cmd/test2json).
type event struct {
	Action      string
	Package     string
	Test        string
	Output      string
	OutputType  string
	FailedBuild string
	Elapsed     float64
}

// Bounds of what the reporter keeps: one input line, and the output it
// holds for one package until the package ends. A cut keeps the newest
// lines and says how much it dropped.
const (
	maxLine       = 4 << 20
	maxHeld       = 8 << 20
	loadSampleAge = 2 * time.Second
)

// outputLine is a line of a package's output held until the package ends.
type outputLine struct {
	run   testRun
	text  string
	frame bool
}

// testRun is one run of a test: with -count above 1 a test name runs
// several times, and a passed run must not hide a failed one's lines.
type testRun struct {
	test string
	n    int
}

// pkgRun is what the reporter holds for one package while it runs.
type pkgRun struct {
	load sample
	// last is the package's last package-level output line: on a pass,
	// go test's own summary.
	last      string
	lines     []outputLine
	timedOut  bool
	held, cut int
	// started counts the runs of each test name; passed holds the runs
	// that passed or were skipped.
	started map[string]int
	passed  map[testRun]bool
}

// sample is a load average reading; ok is false when it could not be read.
type sample struct {
	value float64
	ok    bool
}

func (s sample) String() string {
	if !s.ok {
		return "unknown"
	}
	return strconv.FormatFloat(s.value, 'f', 1, 64)
}

// failure is a package that failed, with the load at its start and end.
type failure struct {
	pkg        string
	elapsed    float64
	start, end sample
	timedOut   bool
}

// timeoutPanic starts the line a test binary prints when go test's
// -timeout ends it.
const timeoutPanic = "panic: test timed out after "

// reporter shows go test -json events as go test's text: a passing
// package's own lines (its "ok" line), a failing package's lines with the
// output of its failed and unfinished tests, and build output at once. It
// records the 1-minute load average when a package starts and when it
// fails, and after the run it prints each failed package with its wall
// time and both loads. It marks a package as failed under load only when
// Go reported that it timed out (the test binary's timeout panic) and the
// load was above the bound: such a failure counts only after a rerun
// alone, which it offers. A failure without Go's timeout report is a
// failure at any load. It never reruns anything itself. Lines that are not events pass
// through unchanged.
type reporter struct {
	out, notes io.Writer
	rerun      string
	bound      float64
	readLoad   func() (float64, error)
	last       sample
	lastAt     time.Time
	runs       map[string]*pkgRun
	failures   []failure
	// packages is every package's end, in arrival order, for the run log.
	packages []packageResult
}

func newReporter(out, notes io.Writer, rerun string, bound float64, readLoad func() (float64, error)) *reporter {
	return &reporter{out: out, notes: notes, rerun: rerun, bound: bound, readLoad: readLoad, runs: map[string]*pkgRun{}}
}

// load reads the load average, at most once per loadSampleAge: the
// 1-minute average moves slowly, and many packages start at once.
func (r *reporter) load() sample {
	if !r.lastAt.IsZero() && time.Since(r.lastAt) < loadSampleAge {
		return r.last
	}
	value, err := r.readLoad()
	r.last, r.lastAt = sample{value: value, ok: err == nil}, time.Now()
	return r.last
}

// read handles the command's output to its end.
func (r *reporter) read(in io.Reader) {
	br := bufio.NewReaderSize(in, 64<<10)
	for {
		line, long, err := readLine(br)
		if len(line) > 0 {
			r.handle(line, long)
		}
		if err != nil {
			return
		}
	}
}

// readLine reads one line of at most maxLine bytes; the rest of a longer
// line is dropped and long says so.
func readLine(br *bufio.Reader) (line []byte, long bool, err error) {
	for {
		part, err := br.ReadSlice('\n')
		if len(line)+len(part) <= maxLine {
			line = append(line, part...)
		} else {
			long = true
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, long, err
		}
	}
}

func (r *reporter) handle(line []byte, long bool) {
	var e event
	if long || json.Unmarshal(line, &e) != nil || e.Action == "" {
		r.out.Write(line)
		if long {
			fmt.Fprintf(r.notes, "heavyslot: a line longer than %d bytes was cut\n", maxLine)
		}
		return
	}
	switch e.Action {
	case "build-output":
		io.WriteString(r.out, e.Output)
		return
	case "build-fail":
		return
	}
	if e.Package == "" {
		return
	}
	run := r.runs[e.Package]
	if run == nil {
		run = &pkgRun{started: map[string]int{}, passed: map[testRun]bool{}}
		r.runs[e.Package] = run
		run.load = r.load()
	}
	switch {
	case e.Test != "" && e.Action == "run":
		run.started[e.Test]++
	case e.Action == "output":
		// Go's own report of a timeout: the test binary's panic. test2json
		// gives it and the goroutine dump to the test that printed last,
		// often one that passed; from the panic on, lines are the package's.
		run.timedOut = run.timedOut || strings.HasPrefix(e.Output, timeoutPanic)
		if e.Test == "" {
			run.last = e.Output
		}
		if run.timedOut {
			e.Test = ""
		}
		run.hold(outputLine{run: run.current(e.Test), text: e.Output, frame: e.OutputType == "frame"})
	case e.Test != "" && (e.Action == "pass" || e.Action == "skip"):
		run.passed[run.current(e.Test)] = true
		run.drop()
	case e.Test != "":
	case e.Action == "pass" || e.Action == "skip":
		r.ended(e, run)
		for _, l := range run.lines {
			if l.run.test == "" && !l.frame {
				io.WriteString(r.out, l.text)
			}
		}
		delete(r.runs, e.Package)
	case e.Action == "fail":
		r.ended(e, run)
		if run.cut > 0 {
			fmt.Fprintf(r.out, "heavyslot: %d bytes of earlier output of %s were cut\n", run.cut, e.Package)
		}
		for _, l := range run.lines {
			if l.run.test == "" || !run.passed[l.run] {
				io.WriteString(r.out, l.text)
			}
		}
		delete(r.runs, e.Package)
		if e.FailedBuild == "" {
			r.failures = append(r.failures, failure{pkg: e.Package, elapsed: e.Elapsed, start: run.load, end: r.load(), timedOut: run.timedOut})
		}
	}
}

// ended keeps a package's end for the run log. A result is cached only
// when the package passed and its last package-level line, written by go
// test after the test binary ended, is "ok  \t<this package>\t(cached)":
// a line that a test prints is earlier, or names another package.
func (r *reporter) ended(e event, run *pkgRun) {
	cached := e.Action == "pass" && strings.HasPrefix(run.last, "ok  \t"+e.Package+"\t(cached)")
	r.packages = append(r.packages, packageResult{pkg: e.Package, result: e.Action, failedBuild: e.FailedBuild,
		cached: cached, elapsed: e.Elapsed, load: run.load, ended: time.Now()})
}

// hold keeps a line until the package ends, within maxHeld: past it, the
// lines of passed tests go first, then the oldest.
func (p *pkgRun) hold(l outputLine) {
	p.lines = append(p.lines, l)
	p.held += len(l.text)
	for p.held > maxHeld && len(p.lines) > 1 {
		p.held -= len(p.lines[0].text)
		p.cut += len(p.lines[0].text)
		p.lines = p.lines[1:]
	}
}

// current is the test's run in progress; a test with no run event yet
// (package-level output has no test) is run 0.
func (p *pkgRun) current(test string) testRun {
	if test == "" {
		return testRun{}
	}
	return testRun{test: test, n: p.started[test]}
}

// drop removes the lines of passed runs once they are many.
func (p *pkgRun) drop() {
	if len(p.lines) < 1024 {
		return
	}
	kept := p.lines[:0]
	p.held = 0
	for _, l := range p.lines {
		if l.run.test == "" || !p.passed[l.run] {
			kept = append(kept, l)
			p.held += len(l.text)
		}
	}
	p.lines = kept
}

// summary prints each failed package with its load and wall time. A
// timeout above the bound is not counted until a rerun alone; the first
// result stays as it is, and the rerun is the owner's separate step.
func (r *reporter) summary() {
	for _, f := range r.failures {
		fmt.Fprintf(r.notes, "heavyslot: FAIL %s after %.1fs; 1-minute load average %s at its start, %s at its end (bound %.0f)\n",
			f.pkg, f.elapsed, f.start, f.end, r.bound)
		peak := f.start
		if f.end.ok && (!peak.ok || f.end.value > peak.value) {
			peak = f.end
		}
		// Only Go's own timeout report, at a load above the bound, is a
		// sign of load; every other failure is a failure.
		if !f.timedOut || !peak.ok || peak.value <= r.bound {
			continue
		}
		fmt.Fprintf(r.notes, "heavyslot: %s timed out (go test's -timeout)\n", f.pkg)
		fmt.Fprintf(r.notes, "heavyslot: failed under load (load %s): rerun alone before it counts\n", peak)
		if r.rerun != "" {
			fmt.Fprintf(r.notes, "heavyslot: rerun: %s%s\n", r.rerun, f.pkg)
		}
	}
}

// defaultLoadBound is twice the number of CPUs: above it every runnable
// thread waits about half its time or more, and timing bounds stretch.
func defaultLoadBound() float64 {
	return 2 * float64(runtime.NumCPU())
}
