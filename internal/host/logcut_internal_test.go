package host

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

// wantCut is the expected cut of b: the marker and the longest suffix of
// b that starts at a line and fits the bound with it.
func wantCut(b []byte) []byte {
	keep := len(b) - (logLimit/2 - len(logCutMarker))
	for o := keep; o < len(b); o++ {
		if b[o-1] == '\n' {
			return append([]byte(logCutMarker), b[o:]...)
		}
	}
	return []byte(logCutMarker)
}

func TestCutLogKeepsWholeLines(t *testing.T) {
	keep := logLimit/2 - len(logCutMarker)
	line := func(n int) string { return strings.Repeat("x", n-1) + "\n" }
	exact := strings.Repeat(line(100), keep/100) + line(keep%100) // exactly keep bytes of lines
	cases := map[string]string{
		"within the bound":           strings.Repeat(line(100), logLimit/100),
		"short lines":                strings.Repeat(line(37), 5000),
		"kept part starts at a line": strings.Repeat(line(100), 1000) + exact,
		"one long line":              strings.Repeat("y", 3*logLimit),
		"long line ending":           strings.Repeat("y", 3*logLimit) + "\n",
		"long line then short lines": strings.Repeat("y", 3*logLimit) + "\n" + strings.Repeat(line(50), 10),
		"short lines then long line": strings.Repeat(line(50), 10) + strings.Repeat("y", 3*logLimit),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "log")
			if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
				t.Fatal(err)
			}
			before, _ := os.Stat(path)
			if err := cutLog(path); err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(path)
			want := []byte(in)
			if len(in) > logLimit {
				want = wantCut([]byte(in))
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("got %d bytes %q..., want %d bytes %q...", len(got), got[:min(len(got), 80)], len(want), want[:min(len(want), 80)])
			}
			if len(got) > logLimit/2 && len(in) > logLimit {
				t.Fatalf("%d bytes kept, at most %d", len(got), logLimit/2)
			}
			if after, _ := os.Stat(path); !os.SameFile(before, after) {
				t.Fatal("the cut replaced the file")
			}
		})
	}
	// The expectation itself: a kept part that starts at a line is whole.
	if got := wantCut([]byte(cases["kept part starts at a line"])); string(got) != logCutMarker+exact {
		t.Fatalf("the exact case keeps %d bytes, want %d", len(got), len(logCutMarker+exact))
	}
	if err := cutLog(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatal(err)
	}
}

func TestFailedLogOpenLeaksNoFd(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, stderrFile), 0o700); err != nil {
		t.Fatal(err)
	}
	h := &Host{plugins: plugins, dir: dir, prof: Profile{Adapter: AdapterCommand{Command: []string{"/usr/bin/true"}}}, spec: Spec{Cwd: dir}, done: make(chan struct{})}
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	count := func() int {
		fds, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(fds)
	}
	before := count()
	for range 8 {
		if _, err := h.startAdapter(); err == nil {
			t.Fatal("adapter started without its stderr file")
		}
	}
	if after := count(); after != before {
		t.Fatalf("open descriptors %d before, %d after eight failed starts", before, after)
	}
}
