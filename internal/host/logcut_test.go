package host_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
)

// fakeLine is the fake adapter's stderr line i (FAKE_ACP_STDERR_LINES).
func fakeLine(i int) string { return fmt.Sprintf("fake stderr line %06d\n", i) }

// overBound is a count of fake lines whose bytes pass the bound.
var overBound = 3 * host.LogLimit / len(fakeLine(0))

// cutPart checks that log starts with a cut: the marker, then whole fake
// lines in order ending with line last, at most half the bound in all. It
// returns the bytes after the cut.
func cutPart(t *testing.T, log []byte, last int) []byte {
	t.Helper()
	rest, ok := bytes.CutPrefix(log, []byte(host.LogCutMarker))
	if !ok {
		t.Fatalf("log does not start with the marker: %q", log[:min(len(log), 120)])
	}
	end := bytes.Index(rest, []byte(fakeLine(last)))
	if end < 0 {
		t.Fatalf("log lacks line %d", last)
	}
	end += len(fakeLine(last))
	if n := len(host.LogCutMarker) + end; n > host.LogLimit/2 {
		t.Fatalf("cut part has %d bytes, at most %d", n, host.LogLimit/2)
	}
	lines := strings.SplitAfter(string(rest[:end]), "\n")
	lines = lines[:len(lines)-1]
	first := last - len(lines) + 1
	for i, l := range lines {
		if l != fakeLine(first+i) {
			t.Fatalf("line %d after the marker is %q, want %q", i, l, fakeLine(first+i))
		}
	}
	if len(lines) < 100 {
		t.Fatalf("only %d lines kept", len(lines))
	}
	return rest[end:]
}

func allLines(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(fakeLine(i))
	}
	return b.String()
}

func TestAdapterStderrCutAtNextStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start(fmt.Sprintf("FAKE_ACP_STDERR_LINES=%d", overBound), "FAKE_ACP_STDERR_EXIT=1")
	path := filepath.Join(e.dir, "adapter.stderr")
	for i := range 2 {
		if _, err := e.prompt(fmt.Sprintf("task-%d", i), fmt.Sprintf("att-%d", i), fmt.Sprintf("nonce-cut-%d", i), "hello"); err == nil {
			t.Fatalf("prompt %d answered by an adapter that failed to start", i)
		}
	}
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rest := cutPart(t, log, overBound-1); string(rest) != allLines(overBound) {
		t.Fatalf("the second start's output is not whole after the cut: %d bytes", len(rest))
	}
}

func TestFailedAdapterStartKeepsItsLastLines(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_STDERR_LINES=3", "FAKE_ACP_STDERR_EXIT=1")
	path := filepath.Join(e.dir, "adapter.stderr")
	for i := range 2 {
		if _, err := e.prompt(fmt.Sprintf("task-%d", i), fmt.Sprintf("att-%d", i), fmt.Sprintf("nonce-fail-%d", i), "hello"); err == nil {
			t.Fatalf("prompt %d answered by an adapter that failed to start", i)
		}
		if log, _ := os.ReadFile(path); string(log) != strings.Repeat(allLines(3), i+1) {
			t.Fatalf("after start %d: %q", i+1, log)
		}
	}
}

func TestAdapterStderrSurvivorKeepsWriting(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start(fmt.Sprintf("FAKE_ACP_STDERR_LINES=%d", overBound))
	e.mustPrompt("task-1", "att-1", "nonce-survivor-1", "hello")
	e.phase(host.PhaseEnded)
	path := filepath.Join(e.dir, "adapter.stderr")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	barrier := filepath.Join(e.root, "write-now")
	survivor := exec.Command("/bin/sh", "-c", `while [ ! -e "$1" ]; do sleep 0.02; done; echo "survivor line" >&2`, "sh", barrier)
	survivor.Stderr = f
	if err := survivor.Start(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	t.Cleanup(func() { _ = survivor.Process.Kill(); _ = survivor.Wait() })
	e.killHost()
	e.start()
	e.mustPrompt("task-2", "att-2", "nonce-survivor-2", "hello")
	e.phase(host.PhaseEnded)
	if err := os.WriteFile(barrier, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := survivor.Wait(); err != nil {
		t.Fatalf("survivor: %v", err)
	}
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rest := cutPart(t, log, overBound-1); string(rest) != "survivor line\n" {
		t.Fatalf("after the cut: %q", rest)
	}
}

func TestHostLogCutAtHostStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	path := filepath.Join(e.dir, "host.log")
	n := 2 * host.LogLimit / len(fakeLine(0))
	if err := os.WriteFile(path, []byte(allLines(n)), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-hostlog-1", "hello")
	if _, err := old.WriteString("old host: last error\n"); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rest := cutPart(t, log, n-1); string(rest) != "old host: last error\n" {
		t.Fatalf("after the cut: %q", rest)
	}
}

// The cutting process exits between its write and its truncate. The file is
// just over the bound, where a kept part as long as the bound would overlap
// its source.
func TestInterruptedCutKeepsNewestLines(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var b strings.Builder
	for i := range 3500 {
		fmt.Fprintf(&b, "numbered line %05d\n", i) // 20 bytes
	}
	orig := b.String()
	path, control := filepath.Join(dir, "log"), filepath.Join(dir, "control")
	for _, p := range []string{path, control} {
		if err := os.WriteFile(p, []byte(orig), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], path)
	cmd.Env = append(os.Environ(), roleEnv+"=cutter")
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 77 {
		t.Fatalf("cutter: %v %s", err, out)
	}
	mid, _ := os.ReadFile(path)
	if len(mid) != len(orig) || !strings.HasPrefix(string(mid), host.LogCutMarker) || !strings.HasSuffix(string(mid), orig[len(orig)-host.LogLimit/2:]) {
		t.Fatalf("after the interrupted cut: %d bytes; the newest half bound is not intact", len(mid))
	}
	if err := host.CutLog(path); err != nil {
		t.Fatal(err)
	}
	if err := host.CutLog(control); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want, _ := os.ReadFile(control)
	if string(got) != string(want) {
		t.Fatalf("after the next cut: %d bytes, an uninterrupted cut keeps %d", len(got), len(want))
	}
	lines := strings.SplitAfter(strings.TrimPrefix(string(got), host.LogCutMarker), "\n")
	lines = lines[:len(lines)-1]
	first := 3500 - len(lines)
	for i, l := range lines {
		if l != fmt.Sprintf("numbered line %05d\n", first+i) {
			t.Fatalf("kept line %d is %q", i, l)
		}
	}
	if len(lines) < 1000 {
		t.Fatalf("only %d lines kept", len(lines))
	}
}
