// Command heavyslot runs a development check in a lane of machine-wide
// slots that every checkout and worktree of this repository shares. The
// heavy lane (whole-module tests, race, smoke, the iOS app, simulators)
// has as many slots as the machine carries (heavyHolders); the light lane
// has more (lightHolders: make check, targeted go test without -race,
// ios-kit, the daemon fixtures). Every hold takes one slot. With two heavy slots or
// more, a heavy command runs with GOMAXPROCS and go's -p set to half of
// the CPUs. A slot is an exclusive flock(2)
// on a fixed file in a private directory of the user's configuration
// directory. The command runs in a process group of its own, and the slot
// is held until every process of that group has exited. The kernel
// releases the lock when its holder exits, killed or not.
// Waiters of a lane take its slots in arrival order: each appends itself to
// the lane's queue file, and only the first in the queue tries the slots.
// An urgent waiter joins after the urgent waiters already queued, ahead of
// every other; it never stops a holder. A waiter drops an entry of a
// process proved gone (by pid and start time), never one that only waited
// long. A waiter whose own entry was removed says so and queues again.
//
//	bin/heavyslot -target test -lane light -- go test ./internal/task
//
// With -json the command prints go test -json events: heavyslot shows them
// as go test shows its text, and marks a failed package with the load
// average at its start and end (report.go).
//
// HEAVY_CHECK_PARALLEL=1 runs the command without a slot.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	parallelEnv = "HEAVY_CHECK_PARALLEL"
	laneEnv     = "HEAVYSLOT_LANE"
	lockDir     = "cuejack-dev"
	queueSuffix = ".queue"
	mutexSuffix = ".queue-mutex"
	endedSuffix = ".ended"
	// endGrace is how long the command group has after SIGTERM at the
	// hold bound before SIGKILL.
	endGrace = 10 * time.Second
	// boundStatus is the exit status of a command ended at its bound.
	boundStatus = 124
	poll        = 200 * time.Millisecond
)

// lane is a set of slots with one queue. The heavy lane keeps the file
// name of the single slot that came before lanes, so helpers of every age
// share its first slot.
type lane struct {
	name    string
	file    string
	holders int
}

func findLane(name string) (lane, bool) {
	cpus, memory := machine()
	switch name {
	case "heavy":
		return lane{name: name, file: "heavy-check.lock", holders: heavyHolders(cpus, memory)}, true
	case "light":
		return lane{name: name, file: "light-check.lock", holders: lightHolders(cpus)}, true
	}
	return lane{}, false
}

// One heavy hold for each cpusPerHolder CPUs and each memoryPerHolder of
// installed memory, whichever allows fewer, and never less than one. The
// costliest hold, a simulator with its build, uses about 6 GB; the rest of
// a place is for the agents that wait beside it.
const (
	cpusPerHolder   = 6
	memoryPerHolder = 20 << 30
)

func heavyHolders(cpus int, memory uint64) int {
	return max(1, min(cpus/cpusPerHolder, int(memory/memoryPerHolder)))
}

// The light holds measured used 0.2 to 0.7 of a core on average.
const cpusPerLightHolder = 3

func lightHolders(cpus int) int { return max(3, cpus/cpusPerLightHolder) }

// machine is this machine's CPUs and bytes of memory; tests give their
// own. Unreadable memory is 0, so the lane has one slot.
var machine = func() (cpus int, memory uint64) {
	memory, err := memoryBytes()
	if err != nil {
		fmt.Fprintf(os.Stderr, "heavyslot: cannot read the machine's memory (%v); the heavy lane has one slot\n", err)
	}
	return runtime.NumCPU(), memory
}

// slotPath is slot i's lock file of a lane whose first slot is base: the
// first is base itself, the others base.1, base.2.
func slotPath(base string, i int) string {
	if i == 0 {
		return base
	}
	return base + "." + strconv.Itoa(i)
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	flags := flag.NewFlagSet("heavyslot", flag.ContinueOnError)
	target := flags.String("target", "", "make target, for the holder record")
	laneName := flags.String("lane", "heavy", "the lane: heavy (its holders follow the machine) or light (more of them)")
	urgent := flags.Bool("urgent", false, "wait ahead of every waiter that is not urgent (the orchestrator's gate, a task whose brief says urgent)")
	lockPath := flags.String("lock", "", "the lane's first slot file (default: the lane's file in the user configuration directory's "+lockDir+")")
	interval := flags.Duration("interval", time.Minute, "how often a waiter reports its wait")
	jsonEvents := flags.Bool("json", false, "the command prints go test -json events: show them as text and mark failures under load")
	rerun := flags.String("rerun", "", "with -json, the command that reruns one package in the heavy lane; the package is appended")
	loadBound := flags.Float64("load-bound", defaultLoadBound(), "with -json, a failure at a higher 1-minute load average is marked as under load")
	maxHold := flags.Duration("max-hold", 30*time.Minute, "the longest the command may hold its slot; past it heavyslot ends the command's process group and frees the slot")
	cacheMax := flags.Int64("gocache-max-mib", 0, "in the heavy lane, before the command: when the Go build cache is above this many MiB, remove its entries not used for 12 hours (0: no check)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	command := flags.Args()
	if len(command) == 0 {
		fmt.Fprintln(os.Stderr, "heavyslot: no command")
		return 2
	}
	ln, ok := findLane(*laneName)
	if !ok {
		fmt.Fprintf(os.Stderr, "heavyslot: unknown lane %q (heavy or light)\n", *laneName)
		return 2
	}
	if !*urgent {
		command = append(yielding(), command...)
	}
	var events *reporter
	if *jsonEvents {
		events = newReporter(os.Stdout, os.Stderr, *rerun, *loadBound, loadAverage)
	}
	if os.Getenv(parallelEnv) == "1" {
		fmt.Fprintf(os.Stderr, "heavyslot: %s=1, running without a slot\n", parallelEnv)
		return runCommand(command, events, nil, 0, nil).status
	}
	if *lockPath == "" {
		path, err := defaultLockPath(ln)
		if err != nil {
			fmt.Fprintln(os.Stderr, "heavyslot:", err)
			return 1
		}
		*lockPath = path
	}
	held, slot, enqueued, err := acquire(*lockPath, ln, *target, *urgent, *interval)
	if err != nil {
		fmt.Fprintln(os.Stderr, "heavyslot:", err)
		return 1
	}
	got := time.Now()
	dir, _ := os.Getwd()
	record := fmt.Sprintf("%s: make %s (pid %d) since %s, bound %s", dir, *target, os.Getpid(), time.Now().Format(time.RFC3339), *maxHold)
	// A waiter may read between the truncate and the write; it then reports
	// an unknown holder once.
	if err := held.Truncate(0); err == nil {
		held.WriteAt([]byte(record+"\n"), 0)
	}
	if ln.name == "heavy" && ln.holders > 1 {
		shareCPUs(runtime.NumCPU() / 2)
	}
	if ln.name == "heavy" && *cacheMax > 0 {
		boundGoCache(os.Stderr, *cacheMax<<20)
	}
	// The mark tells a script under this command that it is in the lane
	// already (scripts/heavy-lane.sh), so it does not wait for itself.
	os.Setenv(laneEnv, ln.name)
	// Past the bound the slot's waiters learn why it came free.
	ended := func() {
		note := fmt.Sprintf("%s ended at its hold bound of %s at %s", record, *maxHold, time.Now().Format(time.RFC3339))
		if f, err := openLock(*lockPath + endedSuffix); err == nil {
			if f.Truncate(0) == nil {
				f.WriteAt([]byte(note+"\n"), 0)
			}
			f.Close()
		}
	}
	// A go test -json run prints each package's test ID for the run log
	// (runs.go) on a standard error that the helper captures. Without the
	// capture the command runs with the caller's environment and standard
	// error, and the run has no run lines: a record never fails or
	// changes a run.
	var capture *stderrFile
	if events != nil {
		f, err := newStderrFile(os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "heavyslot: run log: cannot capture the command's standard error (%v); this run's packages are not recorded\n", err)
		} else {
			defer f.close()
			capture = f
			os.Setenv("GODEBUG", withCacheDebug(os.Getenv("GODEBUG")))
		}
	}
	// The loads are read from the kernel without a child process
	// (loadAverage), and outside the hold's measured time.
	loadStart := readLoad()
	result := runCommand(command, events, capture, *maxHold, ended)
	endedAt := time.Now()
	loadEnd := readLoad()
	// The slot is free before the hold is logged: a log can never extend a
	// hold.
	held.Close()
	h := newHold(*target, ln, *urgent, slot, enqueued, got, endedAt, result.status)
	h.CPUUser, h.CPUSystem, h.LoadStart, h.LoadEnd = result.user, result.system, loadStart, loadEnd
	fmt.Fprintf(os.Stderr, "heavyslot: %s lane: waited %s, ran %s\n", ln.name,
		got.Sub(enqueued).Round(time.Second), endedAt.Sub(got).Round(time.Second))
	recordHold(*lockPath, h)
	if capture != nil && !capture.cut {
		recordRuns(*lockPath, ln.name, os.Getpid(), events.packages, capture.filter.testIDs())
	}
	return result.status
}

// readLoad is the 1-minute load average, nil when unreadable.
func readLoad() *float64 {
	value, err := loadAverage()
	if err != nil {
		return nil
	}
	return &value
}

// shareCPUs bounds the command's Go to n CPUs: GOMAXPROCS for every Go
// program it starts (go itself and test binaries, whose -test.parallel
// follows it), and -p, the packages that go builds and tests at once,
// appended to GOFLAGS so that it wins over an earlier -p.
func shareCPUs(n int) {
	if n < 1 {
		n = 1
	}
	os.Setenv("GOMAXPROCS", strconv.Itoa(n))
	flags := strings.TrimSpace(os.Getenv("GOFLAGS"))
	if flags != "" {
		flags += " "
	}
	os.Setenv("GOFLAGS", flags+"-p="+strconv.Itoa(n))
	fmt.Fprintf(os.Stderr, "heavyslot: the heavy lane is shared: GOMAXPROCS=%d, go -p=%d\n", n, n)
}

// defaultLockPath is one fixed file per lane for every checkout on the
// machine (the holder record says which holds a slot), in a private
// directory of the user's configuration directory, outside caches that
// cleaners may remove while a check holds the lock. A predictable name in
// shared /tmp could be planted.
func defaultLockPath(ln lane) (string, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(config, lockDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, ln.file), nil
}

// openLock opens the lock file without following a symlink and refuses it
// unless it and its directory are the user's own and private: the holder
// truncates and writes the file it opens.
func openLock(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	var st syscall.Stat_t
	if err := syscall.Lstat(dir, &st); err != nil {
		return nil, &os.PathError{Op: "lstat", Path: dir, Err: err}
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || int(st.Uid) != os.Getuid() || st.Mode&0o077 != 0 {
		return nil, fmt.Errorf("lock directory %s must be a directory of user %d with mode 0700", dir, os.Getuid())
	}
	// O_NONBLOCK: a FIFO planted at the path is opened without waiting
	// for a reader, and refused below.
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if err := syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return nil, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || int(st.Uid) != os.Getuid() || st.Mode&0o777 != 0o600 {
		syscall.Close(fd)
		return nil, fmt.Errorf("lock file %s must be a regular file of user %d with mode 0600", path, os.Getuid())
	}
	return os.NewFile(uintptr(fd), path), nil
}

// acquire queues in the lane and, when first in the queue, takes one of its
// slots; it returns the slot's file, locked, its index and when it joined
// the queue. It says its place at the start. A waiter reports who holds the
// lane and its place when it starts to wait and when either changes, and
// both with the time waited every interval.
func acquire(base string, ln lane, target string, urgent bool, interval time.Duration) (*os.File, int, time.Time, error) {
	// Close-on-exec: the command never inherits a lock, so the lock is
	// this process's alone and ends with it.
	var slots []*os.File
	closeExcept := func(keep int) {
		for i, f := range slots {
			if i != keep {
				f.Close()
			}
		}
	}
	for i := 0; i < ln.holders; i++ {
		file, err := openLock(slotPath(base, i))
		if err != nil {
			closeExcept(-1)
			return nil, 0, time.Time{}, err
		}
		slots = append(slots, file)
	}
	q, err := openQueue(base, target, urgent)
	if err != nil {
		closeExcept(-1)
		return nil, 0, time.Time{}, err
	}
	defer q.mutex.Close()
	start := time.Now()
	if err := q.join(); err != nil {
		closeExcept(-1)
		return nil, 0, time.Time{}, err
	}
	what := "the " + ln.name + " lane"
	endedNote := readNote(base + endedSuffix)
	lastReport := start
	report := ""
	for {
		got, ahead, requeued, err := q.tryHead(slots)
		if err != nil {
			closeExcept(-1)
			return nil, 0, time.Time{}, fmt.Errorf("lock %s: %w", base, err)
		}
		// Said also when a slot is free at once: the entry was lost all
		// the same.
		if requeued {
			fmt.Fprintf(os.Stderr, "heavyslot: this waiter's queue entry was removed; it queued again\n")
		}
		if note := readNote(base + endedSuffix); note != endedNote {
			fmt.Fprintf(os.Stderr, "heavyslot: %s\n", note)
			endedNote = note
		}
		if got >= 0 {
			closeExcept(got)
			if report != "" {
				fmt.Fprintf(os.Stderr, "heavyslot: got a slot in %s after %s\n", what, waited(start))
			} else {
				fmt.Fprintf(os.Stderr, "heavyslot: place 1 in the queue of %s; a slot is free\n", what)
			}
			return slots[got], got, start, nil
		}
		place := len(ahead) + 1
		holders := readHolders(slots)
		if current := fmt.Sprintf("held by %s; place %d in the queue", holders, place); current != report {
			fmt.Fprintf(os.Stderr, "heavyslot: waiting for %s (%s), %s\n", what, base, current)
			if report == "" {
				if urgent {
					fmt.Fprintf(os.Stderr, "heavyslot: urgent: this waiter is ahead of every waiter that is not urgent\n")
				}
				fmt.Fprintf(os.Stderr, "heavyslot: set %s=1 to run without a slot\n", parallelEnv)
			}
			report = current
			lastReport = time.Now()
		} else if time.Since(lastReport) >= interval {
			fmt.Fprintf(os.Stderr, "heavyslot: waited %s for %s, place %d in the queue; held by %s\n", waited(start), what, place, holders)
			lastReport = time.Now()
		}
		// Only entries ahead can hold this waiter up; a dead one is dropped
		// so that the next one moves up.
		if err := q.dropGone(ahead); err != nil {
			closeExcept(-1)
			return nil, 0, time.Time{}, err
		}
		time.Sleep(poll)
	}
}

// queue is a lane's waiters' queue: one line per waiter, in arrival order
// with the urgent ones first, "pid<TAB>start<TAB>class<TAB>record", in the
// lane's first slot path plus queueSuffix. The class is "urgent" or
// "normal". A line of three fields was written by a helper before lanes: a
// normal entry whose record is the third field (that helper keeps a
// four-field line whole, as pid, start and the rest). The start is the
// process's start time in RFC 3339 UTC (procStarts), the same text whatever
// the writer's locale or time zone. A start in another form (a helper
// before that change wrote ps's local text) is unknown: such an entry goes
// only when its pid is free. An exclusive flock(2) on a separate mutex
// file, never replaced, guards each transaction; a change writes the whole
// new queue to a temporary file and renames it over the queue, so a
// process that dies at any point leaves the previous or the new queue
// complete.
type queue struct {
	mutex      *os.File
	data, temp string
	self       entry
}

// beforeCommit runs between writing the new queue and renaming it into
// place; tests make it exit.
var beforeCommit = func() {}

type entry struct {
	pid           int
	start, record string
	urgent        bool
}

const (
	classUrgent = "urgent"
	classNormal = "normal"
)

func (e entry) line() string {
	class := classNormal
	if e.urgent {
		class = classUrgent
	}
	return fmt.Sprintf("%d\t%s\t%s\t%s\n", e.pid, e.start, class, e.record)
}

func (e entry) same(o entry) bool { return e.pid == o.pid && e.start == o.start }

// parseEntry reads one queue line; ok is false for a line that is not an
// entry.
func parseEntry(line string) (e entry, ok bool) {
	fields := strings.SplitN(line, "\t", 4)
	if len(fields) < 3 {
		return entry{}, false
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		return entry{}, false
	}
	e = entry{pid: pid, start: fields[1], record: strings.Join(fields[2:], "\t")}
	if len(fields) == 4 && (fields[2] == classUrgent || fields[2] == classNormal) {
		e.urgent, e.record = fields[2] == classUrgent, fields[3]
	}
	return e, true
}

func openQueue(base, target string, urgent bool) (*queue, error) {
	file, err := openLock(base + mutexSuffix)
	if err != nil {
		return nil, err
	}
	// The start time tells this process from a later one with its pid.
	starts, _ := procStarts([]int{os.Getpid()})
	start, ok := starts[os.Getpid()]
	if !ok {
		file.Close()
		return nil, errors.New("cannot read this process's start time")
	}
	dir, _ := os.Getwd()
	self := entry{pid: os.Getpid(), start: start, urgent: urgent,
		record: fmt.Sprintf("%s: make %s (pid %d) since %s", dir, target, os.Getpid(), time.Now().Format(time.RFC3339))}
	data := base + queueSuffix
	return &queue{mutex: file, data: data, temp: data + ".tmp", self: self}, nil
}

// update runs change on the entries under the queue's lock and writes back
// what it returns.
func (q *queue) update(change func([]entry) []entry) error {
	if err := flockEx(q.mutex); err != nil {
		return err
	}
	defer syscall.Flock(int(q.mutex.Fd()), syscall.LOCK_UN)
	// Reopened in each transaction: the last commit replaced the file.
	file, err := openLock(q.data)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	file.Close()
	if err != nil {
		return err
	}
	var entries []entry
	for _, line := range strings.Split(string(data), "\n") {
		if e, ok := parseEntry(line); ok {
			entries = append(entries, e)
		}
	}
	var out strings.Builder
	for _, e := range change(entries) {
		out.WriteString(e.line())
	}
	if out.String() == string(data) {
		return nil
	}
	return q.commit(out.String())
}

// commit replaces the queue with text. The temporary file is only ever
// written under the mutex, so its fixed name is safe; one a dead writer
// left is overwritten.
func (q *queue) commit(text string) error {
	temp, err := openLock(q.temp)
	if err != nil {
		return err
	}
	defer temp.Close()
	if err := temp.Truncate(0); err != nil {
		return err
	}
	if _, err := temp.WriteAt([]byte(text), 0); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	beforeCommit()
	return os.Rename(q.temp, q.data)
}

// enqueue puts self in entries: a normal waiter at the end, an urgent one
// after the last urgent entry.
func (q *queue) enqueue(entries []entry) []entry {
	if !q.self.urgent {
		return append(entries, q.self)
	}
	i := 0
	for j, e := range entries {
		if e.urgent {
			i = j + 1
		}
	}
	return append(entries[:i:i], append([]entry{q.self}, entries[i:]...)...)
}

// join puts this waiter in the queue.
func (q *queue) join() error {
	return q.update(q.enqueue)
}

// tryHead takes a free slot if this waiter is first in the queue, and then
// leaves the queue; got is the slot's index, -1 when it took none.
// Otherwise it returns the entries ahead. A waiter whose entry is gone
// (another waiter or a person removed it) queues again and reports
// requeued. The last free slot goes first: a helper built before the lane
// followed the machine knows only the first two, and its simulator waits at
// the head of the queue for both.
func (q *queue) tryHead(slots []*os.File) (got int, ahead []entry, requeued bool, err error) {
	got = -1
	err = q.update(func(entries []entry) []entry {
		find := func() int {
			i := 0
			for i < len(entries) && !entries[i].same(q.self) {
				i++
			}
			return i
		}
		i := find()
		if i == len(entries) {
			entries = q.enqueue(entries)
			requeued = true
			i = find()
		}
		ahead = append(ahead, entries[:i]...)
		if i > 0 {
			return entries
		}
		for i := len(slots) - 1; i >= 0; i-- {
			lockErr := syscall.Flock(int(slots[i].Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if lockErr == nil {
				got = i
				return entries[1:]
			}
			if !errors.Is(lockErr, syscall.EWOULDBLOCK) && !errors.Is(lockErr, syscall.EINTR) {
				err = lockErr
				break
			}
		}
		return entries
	})
	return got, ahead, requeued, err
}

// dropGone removes the entries of processes proved gone: no process has
// the pid, or ps shows the pid's process started at another time. An entry
// whose start is unknown (ps failed, or the entry's start is in an older
// form) stays while its pid is in use.
func (q *queue) dropGone(entries []entry) error {
	var gone, check []entry
	var pids []int
	for _, e := range entries {
		if errors.Is(syscall.Kill(e.pid, 0), syscall.ESRCH) {
			gone = append(gone, e)
		} else if _, err := time.Parse(time.RFC3339, e.start); err == nil {
			check = append(check, e)
			pids = append(pids, e.pid)
		}
	}
	if len(pids) > 0 {
		starts, _ := procStarts(pids)
		for _, e := range check {
			if start, ok := starts[e.pid]; ok && start != e.start {
				gone = append(gone, e)
			}
		}
	}
	if len(gone) == 0 {
		return nil
	}
	return q.update(func(entries []entry) []entry {
		kept := entries[:0]
		for _, e := range entries {
			dead := false
			for _, g := range gone {
				dead = dead || e.same(g)
			}
			if !dead {
				kept = append(kept, e)
			}
		}
		return kept
	})
}

// psStartLayout is ps's lstart text in the C locale.
const psStartLayout = "Mon Jan 2 15:04:05 2006"

// procStarts reads the start time of each listed pid that ps lists, in
// RFC 3339 UTC. ps runs in the C locale and UTC, so the text does not
// depend on the caller's environment (the shell of a waiter may set
// another locale, and ps then prints localized names). ps exits nonzero
// when a pid is missing; each row it printed is still a real observation.
// A pid without a row is unknown, not gone.
func procStarts(pids []int) (map[int]string, error) {
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "pid=,lstart=", "-p", strings.Join(list, ","))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	starts := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 6 {
			continue
		}
		pid, perr := strconv.Atoi(f[0])
		t, terr := time.ParseInLocation(psStartLayout, strings.Join(f[1:], " "), time.UTC)
		if perr != nil || terr != nil {
			continue
		}
		starts[pid] = t.UTC().Format(time.RFC3339)
	}
	return starts, err
}

// readHolders reads the slots' records through the checked descriptors. A
// record stays in its file after its holder ends; a waiter reads them while
// no slot is free, so each names a live holder or one that just ended. A
// simulator's record from a helper built before the lane followed the
// machine is in two slots and is named once.
func readHolders(slots []*os.File) string {
	var names []string
	for _, file := range slots {
		data := make([]byte, 4096)
		n, _ := file.ReadAt(data, 0)
		text := strings.TrimSpace(string(data[:n]))
		if text == "" {
			text = "an unknown holder"
		}
		if len(names) == 0 || names[len(names)-1] != text {
			names = append(names, text)
		}
	}
	return strings.Join(names, "; ")
}

// readNote reads a lane's small note file through the checked open; a
// missing or unreadable one is empty.
func readNote(path string) string {
	f, err := openLock(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data := make([]byte, 4096)
	n, _ := f.ReadAt(data, 0)
	return strings.TrimSpace(string(data[:n]))
}

func waited(start time.Time) time.Duration {
	return time.Since(start).Round(time.Second)
}

// runCommand runs the check as the leader of a process group of its own
// and passes on its exit status. A signal this process gets (the
// terminal's interrupt reaches it in make's group, or one sent to it
// alone) goes to the whole command group, so a wrapper's children get it
// too. The slot stays held until every process of the group has exited,
// not only the command: a wrapper that dies first cannot leave its
// children running outside the slot. The group is not the terminal's
// foreground group, so the command reads standard input from /dev/null
// instead of stopping on a terminal read. With events, the command's
// standard output goes through them.
//
// With a bound, a hold that lasts longer (a hung simulator recording, a
// test that waits for ever) is ended: SIGTERM to the command's group, and
// SIGKILL after endGrace; ended runs, and the status is boundStatus. Only
// this group is signalled, and never after the wait saw it gone. With
// errs, the command's standard error goes to that temporary file, which
// reaches stderr once the command's group has ended (stderrFile).
//
// The result has the CPU time of the command and of the children it
// waited for, from wait4 (absent when the command did not start).
func runCommand(command []string, events *reporter, errs *stderrFile, bound time.Duration, ended func()) commandResult {
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	var stdout io.ReadCloser
	if events != nil {
		cmd.Stdout = nil
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			fmt.Fprintln(os.Stderr, "heavyslot:", err)
			return commandResult{status: 1}
		}
		stdout = pipe
	}
	if errs != nil {
		cmd.Stderr = errs.w
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "heavyslot:", err)
		return commandResult{status: 1}
	}
	// The group id is the command's pid. No new process takes that pid
	// while any process of the group lives, so the id stays the group's
	// until the wait below sees the group gone; g.gone then stops every
	// later signal.
	g := &group{id: cmd.Process.Pid}
	go func() {
		for sig := range signals {
			g.signal(sig.(syscall.Signal))
		}
	}()
	if bound > 0 {
		term := time.AfterFunc(bound, func() {
			if g.endAtBound() {
				fmt.Fprintf(os.Stderr, "heavyslot: the hold passed its bound of %s; ending its command group %d and freeing the slot\n", bound, g.id)
			}
		})
		kill := time.AfterFunc(bound+endGrace, func() { g.signal(syscall.SIGKILL) })
		defer term.Stop()
		defer kill.Stop()
	}
	if stdout != nil {
		// Read to the end before Wait, which closes the pipe.
		events.read(stdout)
	}
	err := cmd.Wait()
	result := commandResult{status: 1}
	if code := cmd.ProcessState.ExitCode(); code >= 0 {
		result.status = code
	} else if err != nil {
		fmt.Fprintln(os.Stderr, "heavyslot:", err)
	}
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		user, system := timevalSeconds(ru.Utime), timevalSeconds(ru.Stime)
		result.user, result.system = &user, &system
	}
	g.wait()
	if errs != nil {
		errs.forward(stderrMax)
	}
	if events != nil {
		events.summary()
	}
	if g.atBound() {
		if ended != nil {
			ended()
		}
		result.status = boundStatus
	}
	return result
}

// stderrMax bounds what the helper reads of the command's standard error.
// Past it the first test ID of a package is no longer certain, so the
// run has no run lines (stderrFile.cut).
const stderrMax = 64 << 20

// stderrFile is the command's standard error: a temporary regular file,
// so exec starts no copier, the wait never waits for a reader, and a
// process that left the group and still writes to it blocks nothing.
// The command writes with O_APPEND; the helper reads with pread, so the
// two never share an offset. The name is removed at once: the file goes
// with its last descriptor. filter takes the test IDs out on the way to
// the caller; cut says that the read reached its bound.
type stderrFile struct {
	r, w   *os.File
	filter *testcacheFilter
	cut    bool
}

func newStderrFile(out io.Writer) (*stderrFile, error) {
	r, err := os.CreateTemp("", "heavyslot-stderr-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(r.Name())
	w, err := os.OpenFile(r.Name(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		r.Close()
		return nil, err
	}
	return &stderrFile{r: r, w: w, filter: newTestcacheFilter(out)}, nil
}

// forward reads what the command wrote, up to max bytes, through the
// filter in order. Past max it keeps the newest whole lines, says so and
// marks the capture cut: the incomplete first line is dropped, never
// shown or read for a test ID. A later write of a process that left the
// group is not read.
func (f *stderrFile) forward(max int64) {
	info, err := f.r.Stat()
	if err != nil {
		f.cut = true
		fmt.Fprintln(os.Stderr, "heavyslot: the command's standard error:", err)
		return
	}
	from := info.Size() - max
	var in io.Reader
	if from > 0 {
		f.cut = true
		fmt.Fprintf(os.Stderr, "heavyslot: the command's standard error had %d bytes; only its last whole lines within %d bytes are shown, and this run's packages are not recorded\n", info.Size(), max)
		br := bufio.NewReader(io.NewSectionReader(f.r, from, max))
		// The first line began before the cut: drop it to its end.
		for {
			_, err := br.ReadSlice('\n')
			if err == nil {
				break
			}
			if !errors.Is(err, bufio.ErrBufferFull) {
				return
			}
		}
		in = br
	} else {
		in = io.NewSectionReader(f.r, 0, info.Size())
	}
	if _, err := io.Copy(f.filter, in); err != nil {
		f.cut = true
		fmt.Fprintln(os.Stderr, "heavyslot: the command's standard error:", err)
	}
	f.filter.flush()
}

func (f *stderrFile) close() {
	f.r.Close()
	f.w.Close()
}

// commandResult is the command's exit status and its CPU time.
type commandResult struct {
	status       int
	user, system *float64
}

func timevalSeconds(tv syscall.Timeval) float64 {
	return float64(tv.Sec) + float64(tv.Usec/1000)/1000
}

// group is the command's process group.
type group struct {
	id      int
	mu      sync.Mutex
	gone    bool
	bounded bool
}

// signal sends sig to the whole group unless the wait saw it gone.
func (g *group) signal(sig syscall.Signal) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.gone {
		syscall.Kill(-g.id, sig)
	}
}

// endAtBound sends SIGTERM to the group at the hold bound; false when
// the group was gone already.
func (g *group) endAtBound() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gone {
		return false
	}
	g.bounded = true
	syscall.Kill(-g.id, syscall.SIGTERM)
	return true
}

func (g *group) atBound() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bounded
}

// wait returns when no process of the group is left. It says once that
// it waits, so that a stray process that holds the slot can be found.
func (g *group) wait() {
	said := false
	for {
		g.mu.Lock()
		if syscall.Kill(-g.id, 0) == syscall.ESRCH {
			g.gone = true
			g.mu.Unlock()
			return
		}
		g.mu.Unlock()
		if !said {
			fmt.Fprintf(os.Stderr, "heavyslot: the command exited; the slot stays held until the rest of its process group %d exits (pgrep -g %d)\n", g.id, g.id)
			said = true
		}
		time.Sleep(poll)
	}
}
