package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/procrun"
)

// The CLIs run tool commands outside the adapter's process group (probe
// evidence: Claude's Bash shell and Codex's commands get their own groups, and
// a sandboxed Codex command survived a group kill). The adapter's process group
// alone is therefore not termination evidence. The host also tracks the
// adapter's descendants by parent pid, identified by pid and start time so a
// reused pid is never taken for the original.

// Proc identifies one process. Start is its start time in UTC, RFC 3339 to
// the second: every process reads it the same way whatever its locale and
// time zone. Empty means unknown.
type Proc struct {
	PID   int    `json:"pid"`
	PGID  int    `json:"pgid"`
	Start string `json:"start"`
	// Seen is the time of the journal record that holds p (State.Apply):
	// p ran then. Zero for a reading taken now.
	Seen time.Time `json:"-"`
}

// takenAfter reports whether now, the current reading of p's pid, shows a
// process that started after p was seen running (by more than reuseMargin):
// another process, so p is gone. It is how a record without a comparable
// start (Proc.known) still shows a reused pid, as a leader record without a
// start does (adapterLeader.replacedBy).
func (p Proc) takenAfter(now Proc) bool {
	t, err := time.Parse(time.RFC3339, now.Start)
	return err == nil && !p.Seen.IsZero() && t.After(p.Seen.Add(reuseMargin))
}

// known reports whether p's start time is in the form ps reads now. Any
// other value (empty, or the local-time text an older Cuejack recorded) is
// unknown: it never matches a reading, and it never shows a process gone.
func (p Proc) known() bool {
	_, err := time.Parse(time.RFC3339, p.Start)
	return err == nil
}

type psRow struct {
	Proc
	ppid int
	name string // its program, for a message only
}

// Bounds on one process enumeration. A stalled ps must not hold up a stop:
// callers treat a failed enumeration as unverifiable and still kill what they
// can identify without it. A timeout is never evidence that a process is
// gone, stopped or not ours, only that nothing is known.
//
// ps itself answers in milliseconds, but under machine load starting it
// from a busy process takes longer, and listings at once slow each other:
// with 8 busy loops (load 13-16) the executor and host tests made about
// 2,200 calls, the slowest 325 ms. With 40 listings at once at load 22-27
// (as many hosts read at a turn start) the slowest took 0.9 s, 2.0 s under
// -race, and at load 60-80, normal with ten agents at work, a 3 s bound
// failed. The bound is about five times that tail; it delays a stop only
// when ps really stalls.
// Reading the output is part of the listing and shares its bound
// (procrun.StartDrained): under load the read can run over 100 ms after ps exits.
var (
	psTimeout  = 10 * time.Second
	psMaxBytes = 8 << 20
)

type cappedBuffer struct {
	b   []byte
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if len(c.b)+len(p) > c.max {
		return 0, errors.New("ps output exceeds limit")
	}
	c.b = append(c.b, p...)
	return len(p), nil
}

// ps runs one bounded ps listing. Both macOS and Linux ps support these
// fields. Every process start time in this package has this one form, also
// from the other reader (watchedTable): ps
// runs in the C locale and UTC, whatever the caller's, and each start is kept
// as RFC 3339 UTC. In another locale ps prints another text, and
// in another zone another time, so two processes would not agree on one
// identity.
func ps(args ...string) (map[int]psRow, error) {
	ctx, cancel := context.WithTimeout(context.Background(), psTimeout)
	defer cancel()
	out, errOut := &cappedBuffer{max: psMaxBytes}, &cappedBuffer{max: 64 << 10}
	cmd := exec.CommandContext(ctx, "ps", append(args, "-o", "pid=,ppid=,pgid=,lstart=,comm=")...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC0") // the last value of a name wins
	cmd.Stdout, cmd.Stderr = out, errOut
	d, err := procrun.StartDrained(cmd)
	if err == nil {
		err = d.Wait(ctx, nil)
	}
	if errors.Is(err, procrun.ErrOutputIncomplete) || (err != nil && ctx.Err() != nil) {
		return nil, fmt.Errorf("ps: timed out after %s", psTimeout)
	}
	rows := map[int]psRow{}
	for _, line := range strings.Split(string(out.b), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		var r psRow
		if _, err := fmt.Sscan(f[0], &r.PID); err != nil {
			continue
		}
		fmt.Sscan(f[1], &r.ppid)
		fmt.Sscan(f[2], &r.PGID)
		if t, err := parseStart(strings.Join(f[3:min(8, len(f))], " ")); err == nil {
			r.Start = t.Format(time.RFC3339)
		} // else unknown
		if len(f) > 8 {
			r.name = filepath.Base(strings.Join(f[8:], " "))
		}
		rows[r.PID] = r
	}
	if err != nil {
		if msg := bytes.TrimSpace(errOut.b); len(msg) > 0 {
			err = fmt.Errorf("ps: %w: %s", err, msg)
		} else {
			err = fmt.Errorf("ps: %w", err)
		}
		// An exit status comes after the output was read whole, so each
		// row is a real observation; any other failure may cut a line.
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, err
		}
	}
	return rows, err
}

// leaderStart is a process's start, read so that it cannot drift with the
// reader's timezone, a DST fold or a later clock step: on macOS the kernel's
// absolute start time (whole seconds, UTC, as ps reads it); on Linux the
// boot id and the start in clock ticks since boot.
type leaderStart struct {
	UTC   time.Time // macOS
	Boot  string    // Linux
	Ticks uint64    // Linux
}

// readLeaderStart reads pid's start; other platforms have none.
func readLeaderStart(pid int) (leaderStart, error) {
	switch runtime.GOOS {
	case "darwin":
		rows, err := ps("-p", strconv.Itoa(pid))
		if err != nil {
			return leaderStart{}, fmt.Errorf("ps start of %d: %w", pid, err)
		}
		t, err := time.Parse(time.RFC3339, rows[pid].Start)
		if err != nil {
			return leaderStart{}, fmt.Errorf("ps start of %d: unreadable", pid)
		}
		return leaderStart{UTC: t}, nil
	case "linux":
		return linuxStart(os.ReadFile, pid)
	}
	return leaderStart{}, fmt.Errorf("no process start time on %s", runtime.GOOS)
}

// parseStart reads the lstart text ps prints in the C locale and UTC. The
// kernel keeps the start as an absolute time; in UTC its text has no zone
// to lose and no repeated hour.
func parseStart(s string) (time.Time, error) {
	return time.ParseInLocation("Mon Jan 2 15:04:05 2006", strings.Join(strings.Fields(s), " "), time.UTC)
}

// linuxStart reads the boot id and pid's start ticks (field 22 of
// /proc/<pid>/stat, after the parenthesized command name). Neither moves
// when the wall clock is set.
func linuxStart(read func(string) ([]byte, error), pid int) (leaderStart, error) {
	boot, err := read("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return leaderStart{}, err
	}
	stat, err := read(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return leaderStart{}, err
	}
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return leaderStart{}, fmt.Errorf("/proc/%d/stat: no command name", pid)
	}
	f := strings.Fields(string(stat[i+1:])) // from field 3
	if len(f) < 20 {
		return leaderStart{}, fmt.Errorf("/proc/%d/stat: %d fields", pid, len(f)+2)
	}
	ticks, err := strconv.ParseUint(f[19], 10, 64)
	if err != nil {
		return leaderStart{}, fmt.Errorf("/proc/%d/stat: %w", pid, err)
	}
	id := strings.TrimSpace(string(boot))
	if id == "" {
		return leaderStart{}, errors.New("empty boot id")
	}
	return leaderStart{Boot: id, Ticks: ticks}, nil
}

func psTable() (map[int]psRow, error) {
	rows, err := ps("-A")
	if err == nil && len(rows) == 0 {
		err = errors.New("ps listed no processes")
	}
	return rows, err
}

// psPIDs reads the identity of the listed pids that exist. ps output never
// shows that a pid is gone: procps skips a /proc entry it cannot read, and
// then exits 1 with no output, as it does when no pid exists. Only the
// kernel's answer (ESRCH) shows that. So a pid is left out of the result only
// once kill(pid, 0) says it is gone; a pid that exists but that ps did not
// list, or a failed ps for a pid that exists, is an error, and the caller
// acts on nothing.
func psPIDs(list []Proc) (map[int]psRow, error) {
	var live []Proc
	for _, p := range list {
		ok, err := pidExists(p.PID)
		if err != nil {
			return nil, err
		}
		if ok {
			live = append(live, p)
		}
	}
	if len(live) == 0 {
		return map[int]psRow{}, nil
	}
	rows, psErr := ps("-p", pidList(live))
	if psErr != nil {
		// A failed check: no identity from it is used. A pid that went
		// away meanwhile (ps exits 1 for it) is still gone.
		rows = map[int]psRow{}
	}
	for _, p := range live {
		if _, ok := rows[p.PID]; ok {
			continue
		}
		// Not listed: gone only if the kernel says so now.
		ok, err := pidExists(p.PID)
		switch {
		case err != nil:
			return nil, err
		case ok && psErr != nil:
			return nil, psErr
		case ok:
			return nil, unlisted(p.PID)
		}
	}
	return rows, nil
}

// programs names those of procs that still run with their recorded identity,
// by pid and name, for a person or an agent; "" when none is known to.
func programs(procs []Proc) string {
	const most = 5
	rows, _ := psTable()
	var out []string
	for _, p := range procs {
		if r, ok := rows[p.PID]; ok && p.known() && r.Start == p.Start {
			out = append(out, fmt.Sprintf("%d (%s)", p.PID, OneLine(r.name, 40)))
			delete(rows, p.PID) // a program can be recorded more than once
		}
	}
	if n := len(out); n > most {
		out = append(out[:most], fmt.Sprintf("and %d more", n-most))
	}
	return strings.Join(out, ", ")
}

func pidList(list []Proc) string {
	pids := make([]string, len(list))
	for i, p := range list {
		pids[i] = strconv.Itoa(p.PID)
	}
	return strings.Join(pids, ",")
}

func unlisted(pid int) error {
	return fmt.Errorf("ps: pid %d exists but was not listed", pid)
}

// classify reads, for each recorded process, whether it is visible (it
// exists with its recorded start time), gone (no process has the pid, or
// the pid has another start time) or unreadable (it exists but its
// identity cannot be read, as when ps fails or leaves it out, or its record
// has no start in the current form: Proc.known). why is the reason for the
// first unreadable one. Each process is judged alone: a
// failure to read one never hides another that ps showed.
func classify(list []Proc) (visible, unreadable []Proc, why error) {
	mark := func(p Proc, err error) {
		unreadable = append(unreadable, p)
		if why == nil {
			why = err
		}
	}
	var live []Proc
	for _, p := range list {
		ok, err := pidExists(p.PID)
		switch {
		case err != nil:
			mark(p, err)
		case ok:
			live = append(live, p)
		}
	}
	if len(live) == 0 {
		return visible, unreadable, why
	}
	rows, psErr := ps("-p", pidList(live))
	for _, p := range live {
		r, listed := rows[p.PID]
		if listed && p.known() && r.Proc.known() {
			if r.Start == p.Start {
				visible = append(visible, p)
			}
			continue
		}
		if listed && p.takenAfter(r.Proc) {
			continue // gone: another process took the pid after p was seen
		}
		ok, err := pidExists(p.PID)
		switch {
		case err != nil:
			mark(p, err)
		case ok && listed:
			mark(p, fmt.Errorf("pid %d: no start time in the current form to compare", p.PID))
		case ok && psErr != nil:
			mark(p, psErr)
		case ok:
			mark(p, unlisted(p.PID))
		}
	}
	return visible, unreadable, why
}

// pidExists asks the kernel whether a process has pid. kill(pid, 0) sends
// nothing: nil or EPERM means a process has it (not that it is ours, which
// only the start-time identity shows), ESRCH means none has, and any other
// result is unknown.
func pidExists(pid int) (bool, error) {
	if pid <= 0 {
		return false, fmt.Errorf("invalid pid %d", pid)
	}
	switch err := syscall.Kill(pid, 0); {
	case err == nil, errors.Is(err, syscall.EPERM):
		return true, nil
	case errors.Is(err, syscall.ESRCH):
		return false, nil
	default:
		return false, fmt.Errorf("kill(%d, 0): %w", pid, err)
	}
}

// descendants lists the processes under root now (root excluded).
func descendants(root int) ([]Proc, error) {
	rows, err := psTable()
	if err != nil {
		return nil, err
	}
	return under(root, rows), nil
}

// under walks rows by parent pid down from root (root excluded).
func under(root int, rows map[int]psRow) []Proc {
	children := map[int][]int{}
	for pid, r := range rows {
		children[r.ppid] = append(children[r.ppid], pid)
	}
	var out []Proc
	queue := []int{root}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, c := range children[pid] {
			if !seen[c] {
				seen[c] = true
				out = append(out, rows[c].Proc)
				queue = append(queue, c)
			}
		}
	}
	return out
}

// remaining lists the processes in list that still exist with the same start
// time (classify). It only looks; it never signals. A process it cannot
// read is an error: no evidence either way.
func remaining(list []Proc) ([]Proc, error) {
	visible, unreadable, why := classify(list)
	if len(unreadable) > 0 {
		return visible, fmt.Errorf("%d processes cannot be read: %w", len(unreadable), why)
	}
	return visible, nil
}

// waitGone polls until none of list remains, within d.
func waitGone(list []Proc, d time.Duration) ([]Proc, error) {
	deadline := time.Now().Add(d)
	for {
		left, err := remaining(list)
		if err != nil || len(left) == 0 || time.Now().After(deadline) {
			return left, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Identify reads the identity of each listed pid that exists now. Record it
// only while the process is known to be the caller's own (itself, or a child
// it has not reaped): a later read of a pid proves nothing about whose it is.
func Identify(pids ...int) ([]Proc, error) {
	list := make([]Proc, len(pids))
	for i, pid := range pids {
		list[i].PID = pid
	}
	rows, err := psPIDs(list)
	if err != nil {
		return nil, err
	}
	var out []Proc
	for _, pid := range pids {
		if r, ok := rows[pid]; ok {
			out = append(out, r.Proc)
		}
	}
	return out, nil
}

// SignalIdentified sends sig to each process recorded in list, and with
// groups to the group it leads. Immediately before signalling it re-reads
// each target's start time and group; a target that is gone is passed over,
// and one whose identity no longer matches, or cannot be read, is skipped and
// counted.
func SignalIdentified(list []Proc, sig syscall.Signal, groups bool) (skipped int, err error) {
	if len(list) == 0 {
		return 0, nil
	}
	rows, err := psPIDs(list)
	if err != nil {
		return len(list), err
	}
	for _, p := range list {
		r, ok := rows[p.PID]
		if !ok {
			continue // already gone
		}
		if !p.known() || r.Start != p.Start || r.PGID != p.PGID {
			skipped++
			continue
		}
		if groups && p.PGID == p.PID {
			_ = syscall.Kill(-p.PID, sig)
		}
		_ = syscall.Kill(p.PID, sig)
	}
	return skipped, nil
}

// pidFree reports whether no process has pid.
func pidFree(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// signalGroup signals a process group (the adapter's); tests record its calls.
var signalGroup = func(pgid int, sig syscall.Signal) error { return syscall.Kill(-pgid, sig) }
