package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The run log: one JSON line per package of a go test -json run that held
// a slot (make test, make race), in one log for both lanes beside their
// hold logs, so that its lines have one arrival order and a later reader
// can count the packages that ran again on the same code. The test ID is Go's: the hash of
// the test binary and its arguments, which the go command prints with
// GODEBUG=gocachetest=1. Two lines with the same test ID that both ran are
// a repeat on the same code, in either lane. pid and lane are the
// helper's, as in its hold line. A fresh run (-count) has no test ID: Go
// does not cache it and prints none.
const (
	runsFile  = "test-runs"
	runsMutex = "test-runs.mutex"
	// runsMax bounds the run log; a make test of the module writes about
	// 55 lines of about 250 bytes, so it keeps about a week. Past it an
	// append keeps the newest lines that fill runsKeep and puts a cut
	// line first, as the hold log does.
	runsMax  = 16 << 20
	runsKeep = runsMax * 3 / 4
	// runsLockWait bounds the wait for the run log's mutex; an append
	// holds it for milliseconds.
	runsLockWait = time.Second
	// cacheDebug makes the go command print each package's test ID on
	// its standard error. GODEBUG is part of every test's cache key (the
	// go command hashes it), so make test and make race always set it and
	// share their results as before.
	cacheDebug = "gocachetest=1"
)

// runRecord is one package of a run. TestID is absent when Go printed
// none (a package without tests, a fresh run, a failed build);
// FailedBuild is the package whose build failed, as go test reported it;
// LoadStart is absent when the load was unreadable.
type runRecord struct {
	Ended       string   `json:"ended"`
	PID         int      `json:"pid"`
	Lane        string   `json:"lane"`
	Package     string   `json:"package"`
	TestID      string   `json:"testID,omitempty"`
	Cached      bool     `json:"cached"`
	Elapsed     float64  `json:"elapsedSeconds"`
	Result      string   `json:"result"`
	FailedBuild string   `json:"failedBuild,omitempty"`
	LoadStart   *float64 `json:"loadStart,omitempty"`
}

// withCacheDebug adds cacheDebug to a GODEBUG value.
func withCacheDebug(godebug string) string {
	if godebug == "" {
		return cacheDebug
	}
	return godebug + "," + cacheDebug
}

// testIDLine is the go command's first line for a package's test: "test
// ID <action> => <test ID>". The first is the ID of the test that Go
// looks up before it links (a cached result is found by it); a package
// that runs gets a second one for the linked binary, which is ignored.
var testIDLine = regexp.MustCompile(`^testcache: (\S+): test ID [0-9a-f]+ => ([0-9a-f]{64})$`)

// testcacheFilter passes the command's standard error through, except
// the go command's "testcache: " lines, which it reads for the test IDs:
// they are never in the run's output. It keeps a partial line until its
// end, within maxLine; a longer line passes through.
type testcacheFilter struct {
	out io.Writer
	mu  sync.Mutex
	buf []byte
	ids map[string]string
}

func newTestcacheFilter(out io.Writer) *testcacheFilter {
	return &testcacheFilter{out: out, ids: map[string]string{}}
}

func (f *testcacheFilter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf = append(f.buf, p...)
	for {
		i := bytes.IndexByte(f.buf, '\n')
		if i < 0 {
			break
		}
		f.line(f.buf[:i+1])
		f.buf = f.buf[i+1:]
	}
	if len(f.buf) > maxLine {
		f.out.Write(f.buf)
		f.buf = nil
	}
	return len(p), nil
}

func (f *testcacheFilter) line(line []byte) {
	text := strings.TrimRight(string(line), "\n")
	if !strings.HasPrefix(text, "testcache: ") {
		f.out.Write(line)
		return
	}
	if m := testIDLine.FindStringSubmatch(text); m != nil {
		if _, ok := f.ids[m[1]]; !ok {
			f.ids[m[1]] = m[2]
		}
	}
}

// flush passes on a last line without its end.
func (f *testcacheFilter) flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.buf) > 0 {
		f.line(f.buf)
		f.buf = nil
	}
}

func (f *testcacheFilter) testIDs() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make(map[string]string, len(f.ids))
	for k, v := range f.ids {
		ids[k] = v
	}
	return ids
}

// recordRuns appends the run's package lines to the run log in the
// directory of the lane's slots, under the run log's own mutex, which it
// waits for at most runsLockWait: a stalled holder costs this run's
// lines, never the return. A failure is said once and never changes the
// command's status.
func recordRuns(base, lane string, pid int, packages []packageResult, ids map[string]string) {
	if len(packages) == 0 {
		return
	}
	var lines []byte
	for _, p := range packages {
		r := runRecord{Ended: p.ended.UTC().Format(holdTime), PID: pid, Lane: lane, Package: p.pkg, TestID: ids[p.pkg],
			Cached: p.cached, Elapsed: p.elapsed, Result: p.result, FailedBuild: p.failedBuild}
		if p.load.ok {
			v := p.load.value
			r.LoadStart = &v
		}
		line, err := json.Marshal(r)
		if err != nil {
			fmt.Fprintln(os.Stderr, "heavyslot: run log:", err)
			return
		}
		lines = append(append(lines, line...), '\n')
	}
	dir := filepath.Dir(base)
	if err := appendBounded(filepath.Join(dir, runsMutex), filepath.Join(dir, runsFile), lines, runsMax, runsKeep, runsLockWait); err != nil {
		fmt.Fprintln(os.Stderr, "heavyslot: run log:", err)
	}
}

// packageResult is one package's end as the reporter saw it.
type packageResult struct {
	pkg, result, failedBuild string
	cached                   bool
	elapsed                  float64
	load                     sample
	ended                    time.Time
}
