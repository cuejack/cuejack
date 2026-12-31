package testenv

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// EnvOwned names the file in which a test's processes record their identity.
// Tests pass it to every process they start; it is unset outside tests.
const EnvOwned = "CUEJACK_TEST_OWNED"

// Owned is one process a test owns, identified (pid, group, start time) at a
// moment it was known to be the test's.
type Owned struct {
	Role string `json:"role"`
	host.Proc
}

// Record appends pid's identity under role to the file named by EnvOwned,
// when set. Record only a process known to be the test's: the caller itself,
// or a child it started and has not reaped. A later read of a pid proves
// nothing about whose it is. The identity is read with the system ps, so a
// test that stubs ps on PATH for the host does not hide its processes. PATH
// is pinned process-wide for that one call: callers record at process start,
// before anything else spawns, or (the fake agent's escaped child) while no
// other spawn is in flight; the bridge is spawned only on a report.
func Record(role string, pid int) error {
	path := os.Getenv(EnvOwned)
	if path == "" {
		return nil
	}
	old := os.Getenv("PATH")
	os.Setenv("PATH", "/usr/bin:/bin")
	ids, err := host.Identify(pid)
	os.Setenv("PATH", old)
	if err != nil {
		return err
	}
	if len(ids) != 1 {
		return fmt.Errorf("pid %d is gone before it was recorded", pid)
	}
	line, err := json.Marshal(Owned{Role: role, Proc: ids[0]})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// ReadOwned lists the processes recorded in path, in order.
func ReadOwned(path string) ([]Owned, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Owned
	s := bufio.NewScanner(f)
	for s.Scan() {
		var o Owned
		if err := json.Unmarshal(s.Bytes(), &o); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, s.Err()
}

// Find returns the identity recorded for pid.
func Find(path string, pid int) (host.Proc, bool) {
	list, _ := ReadOwned(path)
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].PID == pid {
			return list[i].Proc, true
		}
	}
	return host.Proc{}, false
}

// Signal sends sig to the processes recorded in path under roles (every role
// when none is given), and to the groups they lead, through the host's
// identity check: a process that is gone, changed or cannot be read is never
// signalled. It returns how many were skipped.
func Signal(path string, sig syscall.Signal, roles ...string) (int, error) {
	list, err := ReadOwned(path)
	if err != nil {
		return 0, err
	}
	var procs []host.Proc
	for _, o := range list {
		if len(roles) == 0 || slices.Contains(roles, o.Role) {
			procs = append(procs, o.Proc)
		}
	}
	return host.SignalIdentified(procs, sig, true)
}

// StopHosts SIGKILLs the hosts recorded in path, re-reading the records on
// every pass, until none holds the ownership lock of dirs, and fails naming a
// dir still locked after limit. One pass is not enough: a host started just
// before the caller stopped launching may record itself only after that
// pass read the file. A test host records itself before it takes the lock
// (its role dispatch runs before host.Run), so a held lock is a recorded
// host's, which a later pass kills. limit bounds only a starting host's
// record and lock and the kernel's release after the kill.
func StopHosts(path string, dirs []string, limit time.Duration) error {
	for deadline := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		if _, err := Signal(path, syscall.SIGKILL, "host"); err != nil {
			return err
		}
		locked := ""
		for _, dir := range dirs {
			running, err := host.Running(dir)
			if err != nil {
				return err
			}
			if running {
				locked = dir
				break
			}
		}
		if locked == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the host of %s still holds its lock after %s", locked, limit)
		}
	}
}

// HoldLock is the main of a process that stands in for a host still exiting:
// it takes the flock on path, prints "locked", and holds it until its stdin
// closes. It returns the exit status. A daemon that asks whether a host runs
// (host.Running) has the lock for a moment, so a held lock is tried again for
// up to 5 s.
func HoldLock(path string) int {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(end) {
				break
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "locker:", err)
		return 1
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	// f is unreachable after the flock otherwise: a GC during the copy
	// finalized it, closing the descriptor and so releasing the lock.
	runtime.KeepAlive(f)
	return 0
}

// StopWithParent calls stop once the process that started this one has
// gone (this process was reparented), and exits with status 3 if stop has
// not ended it within grace. A test's session host is a detached child of
// the test binary (setsid), so it outlives the binary by design; when a
// package timeout kills the binary, t.Cleanup never runs and the host would
// run on forever. Test hosts call this; product hosts never do, since they
// must outlive the daemon.
func StopWithParent(stop func(), grace time.Duration) {
	parent := os.Getppid()
	go func() {
		for os.Getppid() == parent && parent != 1 {
			time.Sleep(100 * time.Millisecond)
		}
		stop()
		time.Sleep(grace)
		fmt.Fprintln(os.Stderr, "testenv: the test process is gone and the host did not stop")
		os.Exit(3)
	}()
}

// SignalRecorded sends sig to pid only as a process recorded in the owned
// file path, with the identity it had then.
func SignalRecorded(t testing.TB, path string, pid int, sig syscall.Signal) {
	t.Helper()
	p, ok := Find(path, pid)
	if !ok {
		t.Fatalf("pid %d is not a process this test recorded", pid)
	}
	if skipped, err := host.SignalIdentified([]host.Proc{p}, sig, false); skipped != 0 || err != nil {
		t.Fatalf("signal %d: identity changed (%d) %v", pid, skipped, err)
	}
}
