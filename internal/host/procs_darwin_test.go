package host

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// ownSleeper starts a /bin/sleep in its own group that ends with the test.
func ownSleeper(t *testing.T) int {
	t.Helper()
	c := exec.Command("/bin/sleep", "60")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	return c.Process.Pid
}

// Every process of the Mac that the kernel shows before and after a ps listing
// has the same start in that listing. The group and the parent are compared on
// the test's own child only: another process can change its own at any time.
func TestWatchedTableGivesTheIdentityOfPS(t *testing.T) {
	child := ownSleeper(t)
	before, err := watchedTable()
	if err != nil {
		t.Fatal(err)
	}
	listed, err := psTable()
	if err != nil {
		t.Fatal(err)
	}
	after, err := watchedTable()
	if err != nil {
		t.Fatal(err)
	}
	compared := 0
	for pid, k := range before {
		p, ok := listed[pid]
		if after[pid].Start != k.Start || !ok {
			continue // it ended meanwhile
		}
		compared++
		if p.Start != k.Start || pid == child && (p.Proc != k.Proc || p.ppid != k.ppid) {
			t.Errorf("pid %d: ps %+v parent %d, the kernel %+v parent %d", pid, p.Proc, p.ppid, k.Proc, k.ppid)
		}
	}
	if _, ok := before[child]; !ok || before[child].ppid != os.Getpid() || compared < 10 {
		t.Fatalf("the child is listed: %v; %d processes compared", ok, compared)
	}
}

// A host of the build before the update journaled a process as ps gave it.
// The host after the update finds that process in the journal, not a new one,
// and a process that this one journals is the same for the checks that read
// ps.
func TestRecordedIdentityOutlivesTheReader(t *testing.T) {
	pid := ownSleeper(t)
	dir := t.TempDir()
	j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	old, err := Identify(pid) // by ps
	if err != nil || len(old) != 1 {
		t.Fatal(old, err)
	}
	if _, err := j.Append(RecAdapterProcesses, 0, adapterProcesses{AdapterPID: os.Getpid(), Procs: old}); err != nil {
		t.Fatal(err)
	}
	j.Close()
	j, records, err := OpenJournal(filepath.Join(dir, JournalFile))
	if err != nil || len(records) != 1 {
		t.Fatal(records, err)
	}
	defer j.Close()
	var rec adapterProcesses
	if err := json.Unmarshal(records[0].Data, &rec); err != nil {
		t.Fatal(err)
	}
	rows, err := watchedTable()
	if err != nil {
		t.Fatal(err)
	}
	if now := rows[pid].Proc; len(startedSince([]Proc{now}, rec.Procs)) != 0 || now != rec.Procs[0] {
		t.Fatalf("journaled %+v, read after the update %+v", rec.Procs[0], now)
	}
	if visible, _, err := classify([]Proc{rows[pid].Proc}); len(visible) != 1 || err != nil {
		t.Fatalf("the watcher's reading is not visible to ps: %v", err)
	}
	if skipped, err := SignalIdentified([]Proc{rows[pid].Proc}, 0, false); skipped != 0 || err != nil {
		t.Fatalf("a signal by the watcher's reading: skipped %d, %v", skipped, err)
	}
}

// The look runs each second in every idle session, so it must cost no
// process start. The test counts the starts of ps, the only program that the
// table readers of this package run (TestProcessSitesClassified lists every
// place that starts one).
func TestPeriodicLookStartsNoProcess(t *testing.T) {
	bin := t.TempDir()
	starts := filepath.Join(bin, "starts")
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte("#!/bin/sh\necho x >> '"+starts+"'\nexec /bin/ps \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	j, _, err := OpenJournal(filepath.Join(t.TempDir(), JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	h := &Host{plugins: plugins, j: j, st: NewState(), done: make(chan struct{})}
	p := &adapterProc{pid: os.Getpid(), exited: make(chan struct{}), seen: map[int]Proc{}}
	watched := make(chan struct{})
	go func() { defer close(watched); h.watchProcesses(p) }()
	defer func() { close(h.done); <-watched }()
	// The second child starts after a look saw the first: two looks at least.
	for range 2 {
		pid := ownSleeper(t)
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			p.seenMu.Lock()
			_, ok := p.seen[pid]
			p.seenMu.Unlock()
			if ok {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no look saw process %d", pid)
			}
		}
	}
	if b, err := os.ReadFile(starts); !os.IsNotExist(err) {
		t.Fatalf("the look started ps: %q %v", b, err)
	}
	if _, err := psTable(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(starts); len(b) == 0 {
		t.Fatal("the count does not see a start of ps")
	}
}
