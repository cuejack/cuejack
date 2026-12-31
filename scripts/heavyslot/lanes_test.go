package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// laneHelper starts the helper in a lane with extra flags.
func laneHelper(t *testing.T, lock, laneName, target string, extra []string, command ...string) (*exec.Cmd, *output) {
	t.Helper()
	args := append([]string{"-target", target, "-lane", laneName, "-lock", lock, "-interval", "100ms"}, extra...)
	args = append(append(args, "--"), command...)
	return start(t, helperCommand(args...))
}

func lines(path string) []string {
	data, _ := os.ReadFile(path)
	return strings.Fields(string(data))
}

// The light lane of a small machine runs three holders at once; a fourth waits, names the
// three holders and its place, and runs when one ends. The heavy lane is
// separate: its holder runs beside the three.
func TestLightLaneHoldsThree(t *testing.T) {
	dir := privateDir(t)
	light, heavy := filepath.Join(dir, "light.lock"), filepath.Join(dir, "heavy.lock")
	log := filepath.Join(dir, "log")
	t.Cleanup(func() {
		for i := 0; i < 4; i++ {
			os.WriteFile(filepath.Join(dir, "release"+strconv.Itoa(i)), nil, 0o600)
		}
	})
	var holders []*exec.Cmd
	for i := 0; i < 3; i++ {
		name := "l" + strconv.Itoa(i)
		cmd, _ := laneHelper(t, light, "light", "check", nil, "sh", "-c", "echo "+name+" >> "+log+"; "+waitRelease(filepath.Join(dir, "release"+strconv.Itoa(i))))
		holders = append(holders, cmd)
		waitFor(t, name+" to run", fileHas(log, name))
	}
	fourth, out := laneHelper(t, light, "light", "test", nil, "sh", "-c", "echo l3 >> "+log)
	waitFor(t, "the fourth to wait", func() bool { return strings.Contains(out.String(), "place 1 in the queue") })
	report := out.String()
	if !strings.Contains(report, "waiting for the light lane") || strings.Count(report, "make check (pid") != 3 {
		t.Errorf("the waiter does not name the lane and its three holders:\n%s", report)
	}
	heavyCmd, heavyOut := laneHelper(t, heavy, "heavy", "race", nil, "sh", "-c", "echo h >> "+log)
	if err := heavyCmd.Wait(); err != nil {
		t.Fatal(err, heavyOut.String())
	}
	if got := lines(log); len(got) != 4 || got[3] != "h" {
		t.Fatalf("log = %v, want the heavy holder beside three light ones and the fourth light waiting", got)
	}
	os.WriteFile(filepath.Join(dir, "release1"), nil, 0o600)
	if err := holders[1].Wait(); err != nil {
		t.Fatal(err)
	}
	if err := fourth.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
	if got := lines(log); len(got) != 5 || got[4] != "l3" {
		t.Fatalf("log = %v, want the fourth after a holder ended", got)
	}
	// It took the freed slot: the slot files are the lane's first path
	// and two numbered ones.
	for _, path := range []string{light, light + ".1", light + ".2"} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("slot file %s: %v", path, err)
		}
	}
}

// The CPUs and the memory each bound the heavy lane, the CPUs the light one;
// one and three slots are the least.
func TestHoldersFollowTheMachine(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		name    string
		cpus    int
		memory  uint64
		holders int
		light   int
	}{
		{"one by three CPUs, 64 GB", 18, 64 * gib, 3, 6},
		{"one place by its memory", 10, 34 * gib, 1, 3},
		{"two by its CPUs", 12, 64 * gib, 2, 4},
		{"two by its memory", 24, 48 * gib, 2, 8},
		{"many CPUs, 32 GB", 32, 32 * gib, 1, 10},
		{"a large machine", 32, 192 * gib, 5, 10},
		{"smaller than one place", 4, 8 * gib, 1, 3},
		{"unreadable memory", 18, 0, 1, 6},
	} {
		if got := heavyHolders(c.cpus, c.memory); got != c.holders {
			t.Errorf("%s: heavyHolders(%d, %d GiB) = %d, want %d", c.name, c.cpus, c.memory/gib, got, c.holders)
		}
		if got := lightHolders(c.cpus); got != c.light {
			t.Errorf("%s: lightHolders(%d) = %d, want %d", c.name, c.cpus, got, c.light)
		}
	}
	if cpus, memory := machine(); cpus < 1 || memory < gib {
		t.Errorf("this machine reads as %d CPUs, %d bytes", cpus, memory)
	}
}

// heavyOn starts a heavy hold on a machine ("CPUs GiB") that logs its name
// and its Go settings and waits for release+name.
func heavyOn(t *testing.T, machine, lock, name string) (*exec.Cmd, *output) {
	t.Helper()
	dir := filepath.Dir(lock)
	release := filepath.Join(dir, "release-"+name)
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	cmd := helperCommand("-target", name, "-lock", lock, "-interval", "100ms", "--",
		"sh", "-c", `echo "`+name+`[$GOMAXPROCS][$GOFLAGS]" >> `+filepath.Join(dir, "log")+"; "+waitRelease(release))
	cmd.Env = append(cmd.Env, machineEnv+"="+machine, "GOMAXPROCS=", "GOFLAGS=-trimpath")
	return start(t, cmd)
}

// Three holders on a machine for three, a fourth waits; each Go run has
// half of the CPUs, after the caller's GOFLAGS. A machine for one
// serializes and keeps the caller's settings.
func TestHeavyLaneHoldsWhatTheMachineCarries(t *testing.T) {
	half := max(1, runtime.NumCPU()/2)
	for _, c := range []struct {
		machine, settings string
		holders           int
	}{
		{"18 64", fmt.Sprintf("[%d][-trimpath -p=%d]", half, half), 3},
		{"10 34", "[][-trimpath]", 1},
	} {
		dir := privateDir(t)
		lock, log := filepath.Join(dir, "heavy.lock"), filepath.Join(dir, "log")
		for i := 0; i < c.holders; i++ {
			name := "h" + strconv.Itoa(i)
			heavyOn(t, c.machine, lock, name)
			waitFor(t, name+" to run", fileHas(log, name+c.settings))
		}
		_, out := heavyOn(t, c.machine, lock, "last")
		waitFor(t, "the last to wait", func() bool { return strings.Contains(out.String(), "place 1 in the queue; held by") })
		if n := strings.Count(strings.SplitN(out.String(), "\n", 2)[0], "make h"); n != c.holders {
			t.Errorf("machine %s: the waiter names %d holders, want %d:\n%s", c.machine, n, c.holders, out.String())
		}
		if got := lines(log); strings.Contains(strings.Join(got, " "), "last") {
			t.Fatalf("machine %s: %v ran at once", c.machine, got)
		}
		os.WriteFile(filepath.Join(dir, "release-h0"), nil, 0o600)
		waitFor(t, "the last to run", fileHas(log, "last"))
	}
}

// A helper built before the lane followed the machine knows the first two
// slots, and its simulator takes both. New holders leave them free as long
// as they can, a new holder runs beside it, and one that waits at the head
// of the queue for both is not passed.
func TestOldHelperSharesTheLane(t *testing.T) {
	dir := privateDir(t)
	lock, log := filepath.Join(dir, "heavy.lock"), filepath.Join(dir, "log")
	heavyOn(t, "18 64", lock, "new0")
	waitFor(t, "a new holder", fileHas(log, "new0"))
	var old []*os.File
	take := func() bool {
		for i, f := range old {
			if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
				for _, g := range old[:i] {
					syscall.Flock(int(g.Fd()), syscall.LOCK_UN)
				}
				return false
			}
		}
		return true
	}
	for i := 0; i < 2; i++ {
		f, err := openLock(slotPath(lock, i))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		old = append(old, f)
	}
	if !take() {
		t.Fatal("a single new holder took one of the first two slots")
	}
	// The old simulator holds both: the third slot's holder is beside it,
	// and one more waits.
	_, out := heavyOn(t, "18 64", lock, "new1")
	waitFor(t, "new1 to wait", func() bool { return strings.Contains(out.String(), "place 1 in the queue") })
	os.WriteFile(filepath.Join(dir, "release-new0"), nil, 0o600)
	waitFor(t, "new1 beside the old simulator", fileHas(log, "new1"))
	for _, f := range old {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	}
	heavyOn(t, "18 64", lock, "new2")
	waitFor(t, "new2 to run", fileHas(log, "new2"))
	// The old simulator at the head: a free slot stays free behind it, and
	// it gets both when new2 ends.
	starts, err := procStarts([]int{os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	self := entry{pid: os.Getpid(), start: starts[os.Getpid()], record: "an old simulator"}
	if err := os.WriteFile(lock+queueSuffix, []byte(self.line()), 0o600); err != nil {
		t.Fatal(err)
	}
	if take() {
		t.Fatal("new2 holds none of the first two slots")
	}
	_, behind := heavyOn(t, "18 64", lock, "new3")
	waitFor(t, "new3 behind the old simulator", func() bool { return strings.Contains(behind.String(), "place 2 in the queue") })
	os.WriteFile(filepath.Join(dir, "release-new2"), nil, 0o600)
	waitFor(t, "both slots for the old simulator", take)
	if got := strings.Join(lines(log), " "); strings.Contains(got, "new3") {
		t.Fatalf("log = %q: new3 passed the old simulator", got)
	}
	os.WriteFile(lock+queueSuffix, nil, 0o600)
	os.WriteFile(filepath.Join(dir, "release-new1"), nil, 0o600)
	waitFor(t, "new3 to run", fileHas(log, "new3"))
}

// An urgent waiter goes ahead of the normal waiters, after an urgent one
// that came first, and never stops the holder.
func TestUrgentWaiterGoesFirst(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	holder, _ := laneHelper(t, lock, "heavy", "race", nil, "sh", "-c", "echo holder >> "+log+"; "+waitRelease(release)+"; echo holder-end >> "+log)
	waitFor(t, "the holder", fileHas(log, "holder"))
	type waiter struct {
		name   string
		urgent bool
		place  int
	}
	// Arrival order and the place each has when it arrives.
	arrivals := []waiter{{"a", false, 1}, {"b", false, 2}, {"u1", true, 1}, {"u2", true, 2}, {"c", false, 5}}
	var cmds []*exec.Cmd
	var outs []*output
	for _, w := range arrivals {
		var extra []string
		if w.urgent {
			extra = []string{"-urgent"}
		}
		cmd, out := laneHelper(t, lock, "heavy", "test", extra, "sh", "-c", "echo "+w.name+" >> "+log)
		want := "place " + strconv.Itoa(w.place) + " in the queue"
		waitFor(t, w.name+"'s "+want, func() bool { return strings.Contains(out.String(), want) })
		cmds, outs = append(cmds, cmd), append(outs, out)
	}
	if !strings.Contains(outs[2].String(), "urgent: this waiter is ahead") {
		t.Errorf("the urgent waiter does not say so:\n%s", outs[2].String())
	}
	if got := lines(log); len(got) != 1 {
		t.Fatalf("log = %v: an urgent waiter stopped or passed the holder", got)
	}
	os.WriteFile(release, nil, 0o600)
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err, outs[i].String())
		}
	}
	want := []string{"holder", "holder-end", "u1", "u2", "a", "b", "c"}
	if got := lines(log); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("log = %v, want %v", got, want)
	}
}

// A killed light holder frees its slot for the head of the queue, and a
// killed waiter ahead is skipped.
func TestDeadLightHolderFreesItsSlot(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "light.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	var holders []*exec.Cmd
	for i := 0; i < 3; i++ {
		name := "l" + strconv.Itoa(i)
		cmd, _ := laneHelper(t, lock, "light", "check", nil, "sh", "-c", "echo "+name+" >> "+log+"; "+waitRelease(release))
		holders = append(holders, cmd)
		waitFor(t, name, fileHas(log, name))
	}
	dead, deadOut := laneHelper(t, lock, "light", "test", nil, "sh", "-c", "echo dead >> "+log)
	waitFor(t, "the first waiter", func() bool { return strings.Contains(deadOut.String(), "place 1 in the queue") })
	next, out := laneHelper(t, lock, "light", "test", nil, "sh", "-c", "echo next >> "+log)
	waitFor(t, "the second waiter", func() bool { return strings.Contains(out.String(), "place 2 in the queue") })
	dead.Process.Kill()
	dead.Wait()
	// The holder's command ends with its helper (waitRelease watches its parent).
	holders[0].Process.Kill()
	holders[0].Wait()
	if err := next.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
	if got := lines(log); strings.Join(got, " ") != "l0 l1 l2 next" {
		t.Fatalf("log = %v", got)
	}
}

// An entry that a helper built before lanes wrote (three fields) is a
// normal entry: an urgent waiter goes ahead of it, and the line itself is
// kept as it was read.
func TestEntryOfAnEarlierHelperIsNormal(t *testing.T) {
	q := &queue{self: entry{pid: 2, start: "s2", record: "me", urgent: true}}
	old, ok := parseEntry("1\t2026-11-14T00:00:00Z\t/w: make race (pid 1) since x")
	if !ok || old.urgent || old.record != "/w: make race (pid 1) since x" {
		t.Fatalf("old entry = %+v, %v", old, ok)
	}
	got := q.enqueue([]entry{old})
	if len(got) != 2 || got[0].pid != 2 || got[1].pid != 1 {
		t.Fatalf("queue = %+v, want the urgent waiter first", got)
	}
	// A record with a tab in a three-field-era line stays whole.
	tabbed, _ := parseEntry("3\ts\tdir\twith tab")
	if tabbed.urgent || tabbed.record != "dir\twith tab" {
		t.Fatalf("entry = %+v", tabbed)
	}
	if line := got[0].line(); line != "2\ts2\turgent\tme\n" {
		t.Fatalf("line = %q", line)
	}
}

func TestUnknownLaneIsRefused(t *testing.T) {
	cmd := helperCommand("-lane", "medium", "--", "true")
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 || !strings.Contains(string(out), "unknown lane") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

// A holder past its bound: heavyslot ends its own command group (the
// command and a child it left), frees the slot with status 124, says so,
// and a waiter learns why the slot came free.
func TestHoldBoundEndsTheCommandGroup(t *testing.T) {
	dir := privateDir(t)
	lock, pidFile := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "child.pid")
	holder, holderOut := laneHelper(t, lock, "heavy", "ios-shots", []string{"-max-hold", "2s"},
		"sh", "-c", "sleep 60 & echo $! > "+pidFile+"; wait")
	waitFor(t, "the holder's child", fileHas(pidFile, "\n"))
	child := identify(t, readPID(t, pidFile))
	t.Cleanup(func() { host.SignalIdentified([]host.Proc{child}, syscall.SIGKILL, false) })
	ran := filepath.Join(dir, "ran")
	waiter, waiterOut := laneHelper(t, lock, "heavy", "test", nil, "touch", ran)
	err := holder.Wait()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != boundStatus {
		t.Fatalf("holder: err = %v, want exit %d:\n%s", err, boundStatus, holderOut.String())
	}
	gone(t, 15*time.Second, child)
	if !strings.Contains(holderOut.String(), "passed its bound of 2s") {
		t.Errorf("the holder does not say why it ended:\n%s", holderOut.String())
	}
	if err := waiter.Wait(); err != nil {
		t.Fatal(err, waiterOut.String())
	}
	if !strings.Contains(waiterOut.String(), "ended at its hold bound of 2s") {
		t.Errorf("the waiter was not told why the slot came free:\n%s", waiterOut.String())
	}
}

// HEAVY_CHECK_PARALLEL=1, with and without -json (the in-place form left
// the child running).
func TestNoSlotRunEndsItsChildOnTerm(t *testing.T) {
	for _, json := range []bool{false, true} {
		dir := t.TempDir()
		pidFile, beat := filepath.Join(dir, "child.pid"), filepath.Join(dir, "beat")
		args := []string{"-target", "test"}
		if json {
			args = append(args, "-json")
		}
		args = append(args, "--", "sh", "-c", "sh -c 'echo $$ > "+pidFile+"; while :; do date +%s >> "+beat+"; sleep 0.2; done'; :")
		cmd := helperCommand(args...)
		cmd.Env = append(cmd.Env, parallelEnv+"=1")
		helperRun, out := start(t, cmd)
		waitFor(t, "the child", fileHas(pidFile, "\n"))
		child := identify(t, readPID(t, pidFile))
		t.Cleanup(func() { host.SignalIdentified([]host.Proc{child}, syscall.SIGKILL, false) })
		if err := helperRun.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if err := helperRun.Wait(); err == nil {
			t.Fatalf("json=%v: the helper passed after SIGTERM:\n%s", json, out.String())
		}
		gone(t, time.Second, child)
	}
}

// The command and its children yield; an urgent one keeps the caller's
// priority.
func TestCommandYieldsUnlessUrgent(t *testing.T) {
	dir := privateDir(t)
	column := "pri="
	if runtime.GOOS != "darwin" {
		column = "ni="
	}
	priority := func(prefix ...string) string {
		out, err := exec.Command("sh", append([]string{"-c", `"$@" sh -c 'ps -o ` + column + ` -p $$'`, "sh"}, prefix...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	want := map[string]string{"yield": priority(yielding()...), "urgent": priority("env")}
	for name, extra := range map[string][]string{"yield": nil, "urgent": {"-urgent"}} {
		path := filepath.Join(dir, name)
		cmd, out := laneHelper(t, filepath.Join(dir, "l.lock"), "light", name, extra, "sh", "-c", "sh -c 'ps -o "+column+" -p $$' > "+path)
		if err := cmd.Wait(); err != nil {
			t.Fatal(err, out.String())
		}
		if got := strings.Join(lines(path), ""); got != want[name] {
			t.Errorf("%s: %s%s, want %s", name, column, got, want[name])
		}
	}
}
