package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// The hold log: one JSON line per ended hold, in the lane's
// first slot path plus holdsSuffix, so that a later reader can say where
// the lane's time went. A hold
// whose helper was killed with SIGKILL, and one that still runs, has no
// line. holdsEnv names one more file that gets a copy of each line: a
// caller that runs several steps gives each its own and sums the waits.
const (
	holdsSuffix = ".holds"
	holdsEnv    = "HEAVYSLOT_HOLDS"
	// holdsMax bounds the log. Past it an append keeps the newest lines
	// that fill holdsKeep and puts a cut line first.
	holdsMax  = 2 << 20
	holdsKeep = holdsMax * 3 / 4
)

// hold is one ended hold. Slots has the index of the slot it held (0 is
// the lane's first slot file; lines of earlier helpers can have two), and
// LaneSlots is how many the lane had. Times are RFC 3339 UTC in milliseconds; durations are seconds.
// CPUUser and CPUSystem are the CPU time of the command and the children
// it waited for (wait4's rusage); a process of the group that outlived the
// command, or that its parent never waited for, is not in them. Absent:
// the command did not start. LoadStart and LoadEnd are the 1-minute load
// average when the hold got its slot and when its command ended; absent
// when unreadable.
type hold struct {
	Target    string   `json:"target"`
	Lane      string   `json:"lane"`
	Worktree  string   `json:"worktree"`
	PID       int      `json:"pid"`
	Urgent    bool     `json:"urgent"`
	Slots     []int    `json:"slots"`
	LaneSlots int      `json:"laneSlots"`
	Enqueued  string   `json:"enqueued"`
	Got       string   `json:"got"`
	Ended     string   `json:"ended"`
	Wait      float64  `json:"waitSeconds"`
	Hold      float64  `json:"holdSeconds"`
	Exit      int      `json:"exit"`
	CPUUser   *float64 `json:"cpuUserSeconds,omitempty"`
	CPUSystem *float64 `json:"cpuSystemSeconds,omitempty"`
	LoadStart *float64 `json:"loadStart,omitempty"`
	LoadEnd   *float64 `json:"loadEnd,omitempty"`
}

// cutLine is the first line of a log that a bound cut: it counts the
// lines dropped so far and names the newest dropped end.
type cutLine struct {
	Dropped     int    `json:"dropped"`
	DroppedTill string `json:"droppedTill"`
}

const holdTime = "2006-01-02T15:04:05.000Z07:00"

func newHold(target string, ln lane, urgent bool, slot int, enqueued, got, ended time.Time, exit int) hold {
	dir, _ := os.Getwd()
	return hold{Target: target, Lane: ln.name, Worktree: dir, PID: os.Getpid(), Urgent: urgent,
		Slots: []int{slot}, LaneSlots: ln.holders,
		Enqueued: enqueued.UTC().Format(holdTime), Got: got.UTC().Format(holdTime),
		Ended: ended.UTC().Format(holdTime),
		Wait:  seconds(got.Sub(enqueued)), Hold: seconds(ended.Sub(got)), Exit: exit}
}

func seconds(d time.Duration) float64 { return float64(d.Milliseconds()) / 1000 }

// recordHold appends h to the lane's log under the queue's mutex (the
// lane's one lock for its shared files) and to the file holdsEnv names. A
// failure is said and does not change the command's status.
func recordHold(base string, h hold) {
	line, err := json.Marshal(h)
	if err != nil {
		fmt.Fprintln(os.Stderr, "heavyslot: hold log:", err)
		return
	}
	line = append(line, '\n')
	if err := appendHold(base, line); err != nil {
		fmt.Fprintln(os.Stderr, "heavyslot: hold log:", err)
	}
	if path := os.Getenv(holdsEnv); path != "" {
		if err := appendCopy(path, line); err != nil {
			fmt.Fprintf(os.Stderr, "heavyslot: %s: %v\n", holdsEnv, err)
		}
	}
}

// appendCopy appends line to the user's regular file at path, made if
// missing. It opens without following a symlink and without waiting for a
// FIFO's reader, and refuses anything else, so the write cannot block.
func appendCopy(path string, line []byte) error {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_APPEND|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s must be a regular file of user %d", path, os.Getuid())
	}
	_, err = f.Write(line)
	return err
}

func appendHold(base string, line []byte) error {
	return appendBounded(base+mutexSuffix, base+holdsSuffix, line, holdsMax, holdsKeep, 0)
}

// appendBounded appends lines to the log at path under the flock of the
// file mutexPath. Past max it rewrites the log with the newest whole
// lines that fit keep, after a cut line (cutHolds). With wait, a mutex
// that another holds longer is an error and the lines are not written;
// without, the append waits for the mutex.
func appendBounded(mutexPath, path string, line []byte, max, keep int64, wait time.Duration) error {
	mutex, err := openLock(mutexPath)
	if err != nil {
		return err
	}
	defer mutex.Close()
	if wait > 0 {
		err = flockWithin(mutex, wait)
	} else {
		err = flockEx(mutex)
	}
	if err != nil {
		return err
	}
	defer syscall.Flock(int(mutex.Fd()), syscall.LOCK_UN)
	log, err := openLock(path)
	if err != nil {
		return err
	}
	defer log.Close()
	info, err := log.Stat()
	if err != nil {
		return err
	}
	if info.Size()+int64(len(line)) <= max {
		_, err = log.WriteAt(line, info.Size())
		return err
	}
	// Only the newest max bytes are read; a log that grew past the
	// bound otherwise (an edit by hand) loses its partial first line.
	from := info.Size() - max
	if from < 0 {
		from = 0
	}
	data, err := io.ReadAll(io.NewSectionReader(log, from, max))
	if err != nil {
		return err
	}
	if from > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	text := cutHolds(append(data, line...), int(keep))
	// Replaced by rename under the mutex, as the queue: a crash leaves the
	// old log or the new one whole.
	temp, err := openLock(path + ".tmp")
	if err != nil {
		return err
	}
	defer temp.Close()
	if err := temp.Truncate(0); err != nil {
		return err
	}
	if _, err := temp.WriteAt(text, 0); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// cutHolds keeps the newest whole lines of data that fit in keep, after a
// cut line that adds the dropped lines to the count of an earlier cut. A
// hold line and a run line both name their end as "ended".
func cutHolds(data []byte, keep int) []byte {
	lines := bytes.SplitAfter(data, []byte("\n"))
	var cut cutLine
	if len(lines) > 0 {
		var earlier cutLine
		if json.Unmarshal(lines[0], &earlier) == nil && earlier.Dropped > 0 {
			cut = earlier
			lines = lines[1:]
		}
	}
	size, first := 0, len(lines)
	for first > 0 && size+len(lines[first-1]) <= keep {
		first--
		size += len(lines[first])
	}
	for _, l := range lines[:first] {
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		cut.Dropped++
		var h hold
		if json.Unmarshal(l, &h) == nil && h.Ended != "" {
			cut.DroppedTill = h.Ended
		}
	}
	head, _ := json.Marshal(cut)
	out := append(head, '\n')
	for _, l := range lines[first:] {
		out = append(out, l...)
	}
	return out
}

func flockEx(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			if err != nil {
				return fmt.Errorf("lock %s: %w", f.Name(), err)
			}
			return nil
		}
	}
}

// flockWithin takes the flock of f, or fails when another holds it
// for longer than wait.
func flockWithin(f *os.File, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return nil
		case err == syscall.EINTR:
			continue
		case err != syscall.EWOULDBLOCK:
			return fmt.Errorf("lock %s: %w", f.Name(), err)
		case !time.Now().Before(deadline):
			return fmt.Errorf("lock %s: another process held it for %s", f.Name(), wait)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
