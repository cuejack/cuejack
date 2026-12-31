package main

import (
	"encoding/json"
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

// The test binary runs as the helper when this is set. Every test names its
// own lock in a temporary directory: these tests run inside make test,
// which holds the real slot.
const helperEnv = "HEAVYSLOT_TEST_HELPER"

// machineEnv gives the helper a machine, "CPUs GiB"; helperCommand names a
// small one, whose heavy lane has one slot.
const machineEnv = "HEAVYSLOT_TEST_MACHINE"

// A helper with crashEnv set exits with crashStatus between writing a new
// queue and committing it.
const (
	crashEnv    = "HEAVYSLOT_TEST_CRASH_BEFORE_COMMIT"
	crashStatus = 99
)

// A test binary with detachEnv set leaves its process group, writes its
// pid to that file and sleeps: a process outside the command's group.
const detachEnv = "HEAVYSLOT_TEST_DETACH_PID"

func TestMain(m *testing.M) {
	if path := os.Getenv(detachEnv); path != "" {
		syscall.Setpgid(0, 0)
		os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	if os.Getenv(helperEnv) == "1" {
		if os.Getenv(crashEnv) == "1" {
			beforeCommit = func() { os.Exit(crashStatus) }
		}
		if text := os.Getenv(machineEnv); text != "" {
			var cpus int
			var gib uint64
			if _, err := fmt.Sscan(text, &cpus, &gib); err != nil {
				panic(err)
			}
			machine = func() (int, uint64) { return cpus, gib << 30 }
		}
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// helper starts the helper; its stderr goes to a file, read while it runs.
// Its machine is small, so the heavy lane has one slot: the tests of the
// queue, the lock and the hold need one holder at a time. Lanes with more
// holders are in lanes_test.go.
func helper(t *testing.T, lock, target string, command ...string) (*exec.Cmd, *output) {
	t.Helper()
	args := append([]string{"-target", target, "-lock", lock, "-interval", "100ms", "--"}, command...)
	return start(t, helperCommand(args...))
}

func helperCommand(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), helperEnv+"=1", machineEnv+"=8 16", parallelEnv+"=", laneEnv+"=", holdsEnv+"=")
	return cmd
}

func start(t *testing.T, cmd *exec.Cmd) (*exec.Cmd, *output) {
	t.Helper()
	stderr := &output{filepath.Join(t.TempDir(), "stderr")}
	file, err := os.Create(stderr.path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cmd.Stderr = file
	// The helper leads its own group, and the cleanup kills the group: the
	// command and its children outlive a helper killed alone. Only an
	// unreaped helper keeps its pid, and so the group id, from reuse: the
	// cleanup signals the group only then. Every Wait runs on the test's
	// goroutine, before the cleanup. A test process that aborts runs no
	// cleanup; its waiters end by their bound (waitRelease).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			cmd.Wait()
		}
	})
	return cmd, stderr
}

func heavyFile(t *testing.T) string {
	t.Helper()
	ln, ok := findLane("heavy")
	if !ok {
		t.Fatal("no heavy lane")
	}
	return ln.file
}

// waitBound is how long a test's waiting command waits at most, longer
// than any correct test needs.
const waitBound = 60 * time.Second

// waitRelease is a shell loop that waits for release. It also ends when
// release's directory is gone (the test's cleanups may write release and
// remove the directory before the loop looks again), when its parent, the
// helper, is gone, and after waitBound (a test process that aborts runs no
// cleanup). A reused parent pid only leaves the bound.
func waitRelease(release string) string {
	return waitReleaseWithin(release, waitBound)
}

// waitReleaseWithin bounds the loop by the clock: a 50 ms sleep can take
// several times as long.
func waitReleaseWithin(release string, bound time.Duration) string {
	return "end=$(($(date +%s) + " + strconv.Itoa(int(bound/time.Second)) + ")); while [ ! -e " + release + " ] && [ -d " + filepath.Dir(release) +
		" ] && kill -0 $PPID 2>/dev/null && [ $(date +%s) -lt $end ]; do sleep 0.05; done"
}

// identify reads pid's identity. Call it only while the process is known to
// be the test's own.
func identify(t *testing.T, pid int) host.Proc {
	t.Helper()
	ids, err := host.Identify(pid)
	if err != nil || len(ids) != 1 {
		t.Fatalf("identify %d: %v %v", pid, ids, err)
	}
	return ids[0]
}

// readPID reads the pid a command wrote into path.
func readPID(t *testing.T, path string) int {
	t.Helper()
	data, _ := os.ReadFile(path)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// gone waits up to within for each recorded process to end; one still alive
// is killed by its identity and fails the test.
func gone(t *testing.T, within time.Duration, procs ...host.Proc) {
	t.Helper()
	var alive []host.Proc
	for deadline := time.Now().Add(within); ; time.Sleep(20 * time.Millisecond) {
		alive = alive[:0]
		for _, p := range procs {
			ids, err := host.Identify(p.PID)
			if err != nil {
				t.Fatalf("identify %d: %v", p.PID, err)
			}
			if len(ids) == 1 && ids[0].Start == p.Start {
				alive = append(alive, p)
			}
		}
		if len(alive) == 0 {
			return
		}
		if time.Now().After(deadline) {
			break
		}
	}
	host.SignalIdentified(alive, syscall.SIGKILL, false)
	t.Fatalf("outlived their test: %+v", alive)
}

// privateDir is a temporary directory the helper accepts for its lock
// (t.TempDir's directories are 0755 under the usual umask).
func privateDir(t *testing.T) string {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

type output struct{ path string }

func (o *output) String() string {
	data, _ := os.ReadFile(o.path)
	return string(data)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	if !waitUntil(30*time.Second, ok) {
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitUntil(within time.Duration, ok func() bool) bool {
	for deadline := time.Now().Add(within); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

func fileHas(path, text string) func() bool {
	return func() bool {
		data, _ := os.ReadFile(path)
		return strings.Contains(string(data), text)
	}
}

func TestTwoHoldersSerialize(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	step := func(name string) string {
		return "echo " + name + " start >> " + log + "; " + waitRelease(release) + "; echo " + name + " end >> " + log
	}
	first, _ := helper(t, lock, "race", "sh", "-c", step("first"))
	waitFor(t, "the first holder to start", fileHas(log, "first start"))
	second, stderr := helper(t, lock, "test", "sh", "-c", step("second"))
	// The second waits while the first holds the slot and reports it.
	waitFor(t, "the waiter's report", func() bool { return strings.Contains(stderr.String(), "waited") })
	if data, _ := os.ReadFile(log); strings.Contains(string(data), "second") {
		t.Fatalf("second ran while the first held the slot: %q", data)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := second.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
	data, _ := os.ReadFile(log)
	if got, want := string(data), "first start\nfirst end\nsecond start\nsecond end\n"; got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
	report := stderr.String()
	for _, want := range []string{"held by ", "make race (pid " + strconv.Itoa(first.Process.Pid) + ")", parallelEnv + "=1", "slot in the heavy lane after"} {
		if !strings.Contains(report, want) {
			t.Errorf("waiter's report lacks %q:\n%s", want, report)
		}
	}
	// The first report and each periodic one name the holder and the place.
	if strings.Count(report, "waiting for the heavy lane") != 1 {
		t.Errorf("the start of the wait reported more than once:\n%s", report)
	}
	for _, line := range strings.Split(report, "\n") {
		// Periodic reports only, not the end line "heavy lane: waited X, ran Y".
		if strings.HasPrefix(line, "heavyslot: waited ") && (!strings.Contains(line, "held by ") || !strings.Contains(line, "place 1")) {
			t.Errorf("a periodic report lacks the holder or the place: %q", line)
		}
	}
}

func TestKilledHolderReleases(t *testing.T) {
	dir := privateDir(t)
	lock, pidFile := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "child.pid")
	holder, _ := helper(t, lock, "race", "sh", "-c", "echo $$ > "+pidFile+"; exec sleep 60")
	waitFor(t, "the holder's command", fileHas(pidFile, "\n"))
	waitFor(t, "the holder record", fileHas(lock, "make race"))
	// The command outlives its killed helper; it is signalled by the
	// identity recorded while its sleep made it surely this test's.
	child := identify(t, readPID(t, pidFile))
	t.Cleanup(func() { host.SignalIdentified([]host.Proc{child}, syscall.SIGKILL, false) })
	if err := holder.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	holder.Wait()
	ran := filepath.Join(dir, "ran")
	next, stderr := helper(t, lock, "test", "touch", ran)
	if !waitUntil(30*time.Second, func() bool { _, err := os.Stat(ran); return err == nil }) {
		t.Fatalf("the slot stayed held after its holder was killed:\n%s", stderr.String())
	}
	if err := next.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
}

func TestParallelEscapeSkipsTheSlot(t *testing.T) {
	dir := privateDir(t)
	lock, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	helper(t, lock, "race", "sh", "-c", waitRelease(release))
	waitFor(t, "the holder record", fileHas(lock, "make race"))
	cmd := exec.Command(os.Args[0], "-target", "test", "-lock", lock, "--", "sh", "-c", "exit 3")
	cmd.Env = append(os.Environ(), helperEnv+"=1", parallelEnv+"=1")
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Fatalf("err = %v, want the command's exit status 3; output:\n%s", err, out)
	}
	if !strings.Contains(string(out), "without a slot") {
		t.Errorf("no note of the parallel run:\n%s", out)
	}
}

// The slot is one fixed file in the user's configuration directory, whatever
// the checkout: two runs from different directories (two clones) serialize,
// even when a cleaner removes the cache directory while the first runs.
func TestCheckoutsShareOneSlot(t *testing.T) {
	home, log, release := t.TempDir(), filepath.Join(t.TempDir(), "log"), filepath.Join(t.TempDir(), "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	cmds := make([]*exec.Cmd, 2)
	outputs := make([]*output, 2)
	for i, name := range []string{"first", "second"} {
		cmd := helperCommand("-target", "test", "-interval", "100ms", "--", "sh", "-c",
			"echo "+name+" >> "+log+"; "+waitRelease(release))
		cmd.Dir = t.TempDir()
		cmd.Env = append(cmd.Env, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
			"XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
		cmds[i], outputs[i] = start(t, cmd)
		if i == 0 {
			waitFor(t, "the first holder", fileHas(log, "first"))
			config, cache := filepath.Join(home, ".config"), filepath.Join(home, ".cache")
			if runtime.GOOS == "darwin" {
				config, cache = filepath.Join(home, "Library", "Application Support"), filepath.Join(home, "Library", "Caches")
			}
			for _, suffix := range []string{"", queueSuffix, mutexSuffix} {
				if _, err := os.Stat(filepath.Join(config, lockDir, heavyFile(t)+suffix)); err != nil {
					t.Fatalf("slot state outside cache (%s): %v", suffix, err)
				}
			}
			if err := os.MkdirAll(filepath.Join(cache, lockDir), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(cache); err != nil {
				t.Fatal(err)
			}
		}
	}
	waitFor(t, "the second to wait", func() bool { return strings.Contains(outputs[1].String(), "held by ") })
	// The record names the holder's directory (macOS may resolve /var to /private/var).
	if report := outputs[1].String(); !strings.Contains(report, cmds[0].Dir+": make test") && !strings.Contains(report, "/private"+cmds[0].Dir+": make test") {
		t.Errorf("the waiter does not name the holding checkout %s:\n%s", cmds[0].Dir, report)
	}
	if data, _ := os.ReadFile(log); strings.Contains(string(data), "second") {
		t.Fatalf("the second checkout ran while the first held the slot: %q", data)
	}
	os.WriteFile(release, nil, 0o600)
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err, outputs[i].String())
		}
	}
	if data, _ := os.ReadFile(log); string(data) != "first\nsecond\n" {
		t.Fatalf("log = %q", data)
	}
}

// A test's waiting command ends with the test: its cleanups write release
// and remove the directory at once, after killing the helper.
func TestWaiterEndsWithItsTest(t *testing.T) {
	var waiter host.Proc
	t.Run("holder", func(t *testing.T) {
		dir := privateDir(t)
		lock, release, pidFile := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "release"), filepath.Join(dir, "waiter.pid")
		t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
		helper(t, lock, "race", "sh", "-c", "echo $$ > "+pidFile+"; "+waitRelease(release))
		waitFor(t, "the waiter", fileHas(pidFile, "\n"))
		// The waiter cannot exit before release exists, so its pid is still
		// its own here.
		waiter = identify(t, readPID(t, pidFile))
	})
	if waiter.PID == 0 {
		t.Fatal("no waiter recorded")
	}
	gone(t, 5*time.Second, waiter)
}

// abortEnv names the file in which TestAbortedHolder, run by
// TestWaiterEndsWhenItsTestAborts, records its helper and waiter.
const abortEnv = "HEAVYSLOT_TEST_ABORT_RECORD"

// A test process killed before its cleanups leaves its helper and waiter;
// the waiter ends by its bound, and the helper with its command.
func TestWaiterEndsWhenItsTestAborts(t *testing.T) {
	if os.Getenv(abortEnv) != "" {
		t.Skip("inside the aborted test process")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	cmd := exec.Command(os.Args[0], "-test.run=^TestAbortedHolder$", "-test.count=1")
	// TMPDIR keeps the aborted process's temporary files in this test's.
	cmd.Env = append(os.Environ(), abortEnv+"="+record, "TMPDIR="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if !waitUntil(30*time.Second, func() bool { _, err := os.Stat(record); return err == nil }) {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal("the aborted test recorded nothing")
	}
	// SIGKILL: no cleanup of the test process runs.
	cmd.Process.Kill()
	cmd.Wait()
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var procs []host.Proc
	if err := json.Unmarshal(data, &procs); err != nil || len(procs) != 2 {
		t.Fatalf("record %q: %v", data, err)
	}
	gone(t, abortBound+5*time.Second, procs...)
}

const abortBound = 2 * time.Second

func TestAbortedHolder(t *testing.T) {
	record := os.Getenv(abortEnv)
	if record == "" {
		t.Skip("run by TestWaiterEndsWhenItsTestAborts")
	}
	dir := privateDir(t)
	release, pidFile := filepath.Join(dir, "release"), filepath.Join(dir, "waiter.pid")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	cmd, _ := helper(t, filepath.Join(dir, "slot.lock"), "race", "sh", "-c", "echo $$ > "+pidFile+"; "+waitReleaseWithin(release, abortBound))
	waitFor(t, "the waiter", fileHas(pidFile, "\n"))
	// Recorded at once: the waiter waits at least abortBound, and the
	// helper is this process's unreaped child.
	data, err := json.Marshal([]host.Proc{identify(t, cmd.Process.Pid), identify(t, readPID(t, pidFile))})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record+".tmp", data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(record+".tmp", record); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute) // killed by TestWaiterEndsWhenItsTestAborts
}

// refused runs the helper on lock and wants it to refuse before running
// its command.
func refused(t *testing.T, lock string) string {
	t.Helper()
	ran := filepath.Join(t.TempDir(), "ran")
	out, err := helperCommand("-target", "test", "-lock", lock, "--", "touch", ran).CombinedOutput()
	if err == nil {
		t.Fatalf("the helper accepted %s:\n%s", lock, out)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the command ran without the slot")
	}
	return string(out)
}

func TestSymlinkAtLockPathIsRefused(t *testing.T) {
	dir := privateDir(t)
	victim, lock := filepath.Join(dir, "victim"), filepath.Join(dir, "slot.lock")
	if err := os.WriteFile(victim, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, lock); err != nil {
		t.Fatal(err)
	}
	refused(t, lock)
	if data, _ := os.ReadFile(victim); string(data) != "keep\n" {
		t.Fatalf("the symlink's target changed: %q", data)
	}
}

func TestWrongModeLockIsRefused(t *testing.T) {
	dir := privateDir(t)
	lock := filepath.Join(dir, "slot.lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lock, 0o666); err != nil {
		t.Fatal(err)
	}
	if out := refused(t, lock); !strings.Contains(out, "mode 0600") {
		t.Errorf("no reason given:\n%s", out)
	}
	// A directory others can enter is refused too.
	open := filepath.Join(dir, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if out := refused(t, filepath.Join(open, "slot.lock")); !strings.Contains(out, "mode 0700") {
		t.Errorf("no reason given:\n%s", out)
	}
}

func TestExitStatusPassesThrough(t *testing.T) {
	cmd, stderr := helper(t, filepath.Join(privateDir(t), "slot.lock"), "test", "sh", "-c", "exit 37")
	err := cmd.Wait()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 37 {
		t.Fatalf("err = %v, want exit status 37:\n%s", err, stderr.String())
	}
}

// A SIGTERM sent to the helper alone reaches the command.
func TestTermReachesTheCommand(t *testing.T) {
	dir := privateDir(t)
	ready, got := filepath.Join(dir, "ready"), filepath.Join(dir, "got")
	cmd, stderr := helper(t, filepath.Join(dir, "slot.lock"), "test", "sh", "-c",
		"trap 'echo term > "+got+"; exit 5' TERM; echo ok > "+ready+"; end=$(($(date +%s) + 30)); while [ $(date +%s) -lt $end ]; do sleep 0.05; done")
	waitFor(t, "the command", fileHas(ready, "ok"))
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 5 {
		t.Fatalf("err = %v, want the command's exit status 5:\n%s", err, stderr.String())
	}
	if data, _ := os.ReadFile(got); string(data) != "term\n" {
		t.Fatalf("the command did not get SIGTERM: %q", data)
	}
}

// Waiters take the slot in the order they came, each reporting its place;
// a waiter's exit status passes through as well.
func TestWaitersTakeTheSlotInArrivalOrder(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	holder, _ := helper(t, lock, "race", "sh", "-c", "echo holder >> "+log+"; "+waitRelease(release))
	waitFor(t, "the holder", fileHas(log, "holder"))
	names := []string{"a", "b", "c"}
	waiters := make([]*exec.Cmd, len(names))
	outputs := make([]*output, len(names))
	for i, name := range names {
		waiters[i], outputs[i] = helper(t, lock, "test", "sh", "-c", "echo "+name+" >> "+log+"; exit "+strconv.Itoa(10+i))
		place := "place " + strconv.Itoa(i+1) + " in the queue"
		waitFor(t, name+"'s "+place, func() bool { return strings.Contains(outputs[i].String(), place) })
	}
	os.WriteFile(release, nil, 0o600)
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range waiters {
		err := cmd.Wait()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 10+i {
			t.Fatalf("waiter %s: err = %v, want exit status %d:\n%s", names[i], err, 10+i, outputs[i].String())
		}
	}
	if data, _ := os.ReadFile(log); string(data) != "holder\na\nb\nc\n" {
		t.Fatalf("log = %q, want arrival order", data)
	}
	if data, _ := os.ReadFile(lock + queueSuffix); len(data) != 0 {
		t.Errorf("queue not empty: %q", data)
	}
}

// A killed waiter first in the queue and a killed holder do not block the
// queue: the next waiter drops the dead entry and takes the slot.
func TestDeadWaiterAndHolderAreSkipped(t *testing.T) {
	dir := privateDir(t)
	lock, ran, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "ran"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	// The holder's command ends with the helper (waitRelease watches its parent).
	holder, _ := helper(t, lock, "race", "sh", "-c", waitRelease(release))
	waitFor(t, "the holder record", fileHas(lock, "make race"))
	first, firstOut := helper(t, lock, "test", "touch", ran)
	waitFor(t, "the first waiter", func() bool { return strings.Contains(firstOut.String(), "place 1 in the queue") })
	second, secondOut := helper(t, lock, "smoke", "sh", "-c", "echo second > "+ran)
	waitFor(t, "the second waiter", func() bool { return strings.Contains(secondOut.String(), "place 2 in the queue") })
	// Reaped: a zombie still has its pid and start time.
	first.Process.Kill()
	first.Wait()
	waitFor(t, "the second waiter to move up", func() bool { return strings.Contains(secondOut.String(), "place 1 in the queue") })
	holder.Process.Kill()
	holder.Wait()
	if err := second.Wait(); err != nil {
		t.Fatal(err, secondOut.String())
	}
	if data, _ := os.ReadFile(ran); string(data) != "second\n" {
		t.Fatalf("ran = %q, want the second waiter's command alone", data)
	}
	if data, _ := os.ReadFile(lock + queueSuffix); len(data) != 0 {
		t.Errorf("queue not empty: %q", data)
	}
}

// A waiter that dies between writing a new queue and committing it leaves
// the previous queue whole: the live waiters keep their places ahead of a
// later arrival.
func TestCrashBeforeCommitKeepsTheQueue(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	holder, _ := helper(t, lock, "race", "sh", "-c", "echo holder >> "+log+"; "+waitRelease(release))
	waitFor(t, "the holder", fileHas(log, "holder"))
	var waiters []*exec.Cmd
	queued := func(name string, place int) {
		cmd, out := helper(t, lock, "test", "sh", "-c", "echo "+name+" >> "+log)
		want := "place " + strconv.Itoa(place) + " in the queue"
		waitFor(t, name+"'s "+want, func() bool { return strings.Contains(out.String(), want) })
		waiters = append(waiters, cmd)
	}
	queued("a", 1)
	queued("b", 2)
	before, err := os.ReadFile(lock + queueSuffix)
	if err != nil || strings.Count(string(before), "\n") != 2 {
		t.Fatalf("queue = %q, %v", before, err)
	}
	crash := helperCommand("-target", "smoke", "-lock", lock, "--", "sh", "-c", "echo crashed >> "+log)
	crash.Env = append(crash.Env, crashEnv+"=1")
	out, err := crash.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != crashStatus {
		t.Fatalf("err = %v, want the injected exit %d:\n%s", err, crashStatus, out)
	}
	if after, _ := os.ReadFile(lock + queueSuffix); string(after) != string(before) {
		t.Fatalf("queue after the crash = %q, want %q", after, before)
	}
	queued("newcomer", 3)
	os.WriteFile(release, nil, 0o600)
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range waiters {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	if data, _ := os.ReadFile(log); string(data) != "holder\na\nb\nnewcomer\n" {
		t.Fatalf("log = %q, want arrival order", data)
	}
}

// A SIGTERM sent to the holder alone (make or a user that kills the pid in
// the holder record) reaches the whole command group, and the slot stays
// held while any process of it lives. Here the wrapper dies of the signal
// and its child ignores it, as a long build that stops slowly: a second
// check waits until the child ends, and never overlaps it.
func TestTermToHolderKeepsTheSlotUntilTheGroupEnds(t *testing.T) {
	dir := privateDir(t)
	lock, log, gate := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "gate")
	pidFile := filepath.Join(dir, "child.pid")
	t.Cleanup(func() { os.WriteFile(gate, nil, 0o600) })
	// The child waits for the gate without watching its parent, which dies
	// first; the directory check and the bound end it after the test.
	child := "trap '' TERM; echo $$ > " + pidFile + "; echo child-start >> " + log +
		"; end=$(($(date +%s) + " + strconv.Itoa(int(waitBound/time.Second)) + ")); while [ ! -e " + gate + " ] && [ -d " + dir +
		" ] && [ $(date +%s) -lt $end ]; do sleep 0.05; done; echo child-end >> " + log
	script := filepath.Join(dir, "child.sh")
	if err := os.WriteFile(script, []byte(child+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrapperFile := filepath.Join(dir, "wrapper.pid")
	holder, holderOut := helper(t, lock, "ios-kit", "sh", "-c", "echo $$ > "+wrapperFile+"; sh "+script+" & wait")
	waitFor(t, "the child", fileHas(pidFile, "\n"))
	proc, wrapper := identify(t, readPID(t, pidFile)), identify(t, readPID(t, wrapperFile))
	t.Cleanup(func() { host.SignalIdentified([]host.Proc{proc}, syscall.SIGKILL, false) })
	if err := holder.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	gone(t, 10*time.Second, wrapper)
	second, secondOut := helper(t, lock, "ios-kit", "sh", "-c", "echo second >> "+log)
	if !waitUntil(10*time.Second, func() bool { return strings.Contains(secondOut.String(), "place 1 in the queue") }) {
		data, _ := os.ReadFile(log)
		t.Fatalf("the second check did not wait for the slot; log = %q:\n%s", data, secondOut.String())
	}
	time.Sleep(500 * time.Millisecond)
	if data, _ := os.ReadFile(log); string(data) != "child-start\n" {
		t.Fatalf("log = %q before the gate opened, want the child alone", data)
	}
	if !strings.Contains(holderOut.String(), "the slot stays held") {
		t.Errorf("the holder did not say why it holds the slot:\n%s", holderOut.String())
	}
	os.WriteFile(gate, nil, 0o600)
	if err := holder.Wait(); err == nil {
		t.Fatalf("the holder passed after its command died of SIGTERM:\n%s", holderOut.String())
	}
	if err := second.Wait(); err != nil {
		t.Fatal(err, secondOut.String())
	}
	if data, _ := os.ReadFile(log); string(data) != "child-start\nchild-end\nsecond\n" {
		t.Fatalf("log = %q, want the second check after the child", data)
	}
}

// Waiters whose shells set different locales keep their places: each reads
// a start time in one form (ps in the C locale and UTC), so none takes
// another for a gone process.
func TestWaitersInDifferentLocalesKeepTheirOrder(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	holder, _ := helper(t, lock, "race", "sh", "-c", "echo holder >> "+log+"; "+waitRelease(release))
	waitFor(t, "the holder", fileHas(log, "holder"))
	names := []string{"zh", "en", "zh2"}
	locales := []string{"zh_CN.UTF-8", "en_US.UTF-8", "zh_CN.UTF-8"}
	waiters := make([]*exec.Cmd, len(names))
	outputs := make([]*output, len(names))
	for i, name := range names {
		cmd := helperCommand("-target", "test", "-lock", lock, "-interval", "100ms", "--", "sh", "-c", "echo "+name+" >> "+log)
		cmd.Env = append(cmd.Env, "LC_ALL="+locales[i], "LANG="+locales[i], "TZ=Asia/Shanghai")
		waiters[i], outputs[i] = start(t, cmd)
		place := "place " + strconv.Itoa(i+1) + " in the queue"
		waitFor(t, name+"'s "+place, func() bool { return strings.Contains(outputs[i].String(), place) })
	}
	// Many polls, each of which checks the entries ahead.
	time.Sleep(time.Second)
	data, _ := os.ReadFile(lock + queueSuffix)
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != len(names) {
		t.Fatalf("queue = %q, want %d entries", data, len(names))
	}
	for _, line := range lines {
		if f := strings.Split(line, "\t"); len(f) != 4 || f[2] != classNormal || !strings.HasSuffix(f[1], "Z") {
			t.Fatalf("entry %q: start not in RFC 3339 UTC", line)
		} else if _, err := time.Parse(time.RFC3339, f[1]); err != nil {
			t.Fatalf("entry %q: %v", line, err)
		}
	}
	os.WriteFile(release, nil, 0o600)
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range waiters {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err, outputs[i].String())
		}
		if strings.Contains(outputs[i].String(), "queued again") {
			t.Errorf("waiter %s lost its entry:\n%s", names[i], outputs[i].String())
		}
	}
	if data, _ := os.ReadFile(log); string(data) != "holder\nzh\nen\nzh2\n" {
		t.Fatalf("log = %q, want arrival order", data)
	}
}

// replaceQueue writes text as the queue under its mutex, as a waiter does.
func replaceQueue(t *testing.T, lock, text string) {
	t.Helper()
	unlock := lockQueue(t, lock)
	defer unlock()
	writeQueue(t, lock, text)
}

// lockQueue takes the queue's mutex; the returned func frees it.
func lockQueue(t *testing.T, lock string) func() {
	t.Helper()
	mutex, err := os.OpenFile(lock+mutexSuffix, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(mutex.Fd()), syscall.LOCK_EX); err != nil {
		mutex.Close()
		t.Fatal(err)
	}
	return func() { mutex.Close() }
}

// writeQueue replaces the queue with text; the caller holds the mutex.
func writeQueue(t *testing.T, lock, text string) {
	t.Helper()
	temp := lock + queueSuffix + ".test"
	if err := os.WriteFile(temp, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp, lock+queueSuffix); err != nil {
		t.Fatal(err)
	}
}

// A waiter whose entry is removed says so and queues again; it still gets
// the slot.
func TestRemovedEntryQueuesAgain(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	holder, _ := helper(t, lock, "race", "sh", "-c", "echo holder >> "+log+"; "+waitRelease(release))
	waitFor(t, "the holder", fileHas(log, "holder"))
	waiter, out := helper(t, lock, "test", "sh", "-c", "echo waiter >> "+log)
	waitFor(t, "the waiter", func() bool { return strings.Contains(out.String(), "place 1 in the queue") })
	replaceQueue(t, lock, "")
	waitFor(t, "the waiter to queue again", func() bool { return strings.Contains(out.String(), "queued again") })
	waitFor(t, "the waiter's entry", fileHas(lock+queueSuffix, strconv.Itoa(waiter.Process.Pid)+"\t"))
	os.WriteFile(release, nil, 0o600)
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := waiter.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
	if data, _ := os.ReadFile(log); string(data) != "holder\nwaiter\n" {
		t.Fatalf("log = %q", data)
	}
}

// A waiter that loses its entry and then finds the slot free at once still
// says that it lost the entry. The waiter is stopped outside a queue
// transaction (the test holds the mutex), the queue is emptied and the
// holder ends; on resume the waiter queues again and takes the slot in one
// transaction.
func TestRemovedEntryWithFreeSlotStillReports(t *testing.T) {
	dir := privateDir(t)
	lock, log, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "log"), filepath.Join(dir, "release")
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	holder, _ := helper(t, lock, "race", "sh", "-c", "echo holder >> "+log+"; "+waitRelease(release))
	waitFor(t, "the holder", fileHas(log, "holder"))
	waiter, out := helper(t, lock, "test", "sh", "-c", "echo waiter >> "+log)
	waitFor(t, "the waiter", func() bool { return strings.Contains(out.String(), "place 1 in the queue") })
	unlock := lockQueue(t, lock)
	if err := waiter.Process.Signal(syscall.SIGSTOP); err != nil {
		unlock()
		t.Fatal(err)
	}
	t.Cleanup(func() { waiter.Process.Signal(syscall.SIGCONT) })
	waitFor(t, "the waiter to stop", func() bool {
		state, _ := exec.Command("ps", "-o", "state=", "-p", strconv.Itoa(waiter.Process.Pid)).Output()
		return strings.Contains(string(state), "T")
	})
	writeQueue(t, lock, "")
	unlock()
	os.WriteFile(release, nil, 0o600)
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := waiter.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	if err := waiter.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
	if !strings.Contains(out.String(), "queued again") {
		t.Fatalf("the waiter ran without saying it lost its entry:\n%s", out.String())
	}
	if data, _ := os.ReadFile(log); string(data) != "holder\nwaiter\n" {
		t.Fatalf("log = %q", data)
	}
}

// An entry in the older form (ps's local text as its start) is unknown: it
// stays while its pid is in use, and goes when the pid is free.
func TestOldFormatEntryIsUnknown(t *testing.T) {
	dir := privateDir(t)
	lock, ran := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "ran")
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	live := exec.Command("sleep", "60")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { live.Process.Kill(); live.Wait() })
	replaceQueue(t, lock, strconv.Itoa(dead.Process.Pid)+"\tTue Nov  3 14:30:38 2026\told dead\n"+
		strconv.Itoa(live.Process.Pid)+"\t二 11月/ 3 14:32:55 2026\told live\n")
	waiter, out := helper(t, lock, "test", "touch", ran)
	waitFor(t, "the dead entry to go", func() bool { return strings.Contains(out.String(), "place 2 in the queue") })
	time.Sleep(time.Second)
	if _, err := os.Stat(ran); err == nil {
		t.Fatalf("the waiter passed a live entry of unknown start:\n%s", out.String())
	}
	if data, _ := os.ReadFile(lock + queueSuffix); !strings.Contains(string(data), "old live") || strings.Contains(string(data), "old dead") {
		t.Fatalf("queue = %q, want the live old entry alone ahead", data)
	}
	live.Process.Kill()
	live.Wait()
	if err := waiter.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
}
