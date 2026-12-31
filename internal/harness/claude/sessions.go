package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// sighting is what Observe saw of a session's own process: a checked record
// that held the session id while its pid was alive with that procStart. It is
// the only thing that makes a later missing record or dead process end
// evidence.
type sighting struct {
	PID       int    `json:"pid"`
	ProcStart string `json:"procStart"`
}

// recordSet is one config dir's records, read once per roster pass, with
// the process checks made in that pass.
type recordSet struct {
	records []record
	// ok: the directory was listed; complete: no record was left out.
	ok, complete bool
	mu           sync.Mutex
	checks       map[sighting]processState
}

func passRecords(pass *harness.Pass, dir string) *recordSet {
	return pass.Get("claude.records:"+dir, func() any {
		records, ok, complete := readRecords(dir)
		return &recordSet{records: records, ok: ok, complete: complete, checks: map[sighting]processState{}}
	}).(*recordSet)
}

func (s *recordSet) process(ctx context.Context, pid int, start string) processState {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sighting{pid, start}
	st, ok := s.checks[key]
	if !ok {
		st = checkProcess(ctx, pid, start)
		s.checks[key] = st
	}
	return st
}

// nativeView is what the session records say of one session: a live
// checked record that holds its id, or why it ended, or neither (no
// evidence either way).
type nativeView struct {
	live     *record
	ended    string
	sighting json.RawMessage
	// gone: the sighted process is gone and the scan proves no live
	// holder (complete, every record excluded).
	gone bool
}

// End reasons.
const (
	endedProcess = "Its Claude Code process ended."
	endedRecord  = "Its Claude Code process removed its session record."
	endedMoved   = "Its Claude Code process moved to another session (/clear or a resume)."
)

// holding is how one record of the scan bears on whether a live process holds a
// session.
type holding int

const (
	// unresolved: the record may be a live holder; nothing proves it is
	// not. The zero value, so any case not proven is unresolved.
	unresolved holding = iota
	// excluded: proven not a live holder of the session.
	excluded
	// holder: a checked record of a live process that holds the session.
	holder
)

// classify is the one place a record is judged.
func (s *recordSet) classify(ctx context.Context, r record, session string) holding {
	if r.PID > 0 && errors.Is(syscall.Kill(r.PID, 0), syscall.ESRCH) {
		return excluded
	}
	if !r.checked() || r.SessionID == "" || s.process(ctx, r.PID, r.ProcStart) != processSame {
		return unresolved
	}
	if r.SessionID == session {
		return holder
	}
	return excluded
}

// viewRecords reads the target's session from the records of the config
// dir integrate installed into. A live holder (classify) gives the state
// and the sighting, whatever else the scan holds. End evidence needs
// positive proof that no process holds the session: the scan is complete
// with every record excluded, the session was sighted under its current
// waiter, and the sighted process is gone (dead, or its pid now holds a
// process with another start time), or it lives and has no record (an
// exit in progress) or an excluded record naming another session (/clear,
// a resume). Anything else gives no evidence.
func viewRecords(ctx context.Context, pass *harness.Pass, t harness.Target) nativeView {
	if !recordsOS || t.StateDir == "" {
		return nativeView{}
	}
	dir, ok := InstalledConfigDir(t.StateDir)
	if !ok || dir == "" {
		return nativeView{}
	}
	set := passRecords(pass, dir)
	if !set.ok {
		return nativeView{}
	}
	proven := set.complete
	byPID := map[int]record{}
	for i := range set.records {
		r := set.records[i]
		byPID[r.PID] = r
		switch set.classify(ctx, r, t.Native) {
		case holder:
			b, _ := json.Marshal(sighting{r.PID, r.ProcStart})
			return nativeView{live: &r, sighting: b}
		case unresolved:
			proven = false
		}
	}
	var seen sighting
	if len(t.Sighting) == 0 || json.Unmarshal(t.Sighting, &seen) != nil || seen.PID <= 0 || seen.ProcStart == "" {
		return nativeView{}
	}
	// The sighted process is gone only on the scan end evidence needs:
	// complete, every record excluded.
	if !proven {
		return nativeView{}
	}
	switch set.process(ctx, seen.PID, seen.ProcStart) {
	case processGone:
		return nativeView{ended: endedProcess, gone: true}
	case processUnknown:
		return nativeView{}
	}
	// The sighted process still runs, and every record is excluded.
	r, recorded := byPID[seen.PID]
	switch {
	case !recorded:
		return nativeView{ended: endedRecord}
	case r.ProcStart == seen.ProcStart && r.SessionID != t.Native:
		return nativeView{ended: endedMoved}
	}
	return nativeView{}
}

// recordStatus is a live record's status as a roster status, with what it
// waits on and when Claude Code wrote it; "" for a status it does not know
// (a first write has none). shell is idle with a background shell task.
func recordStatus(r record) (status, why string, at time.Time) {
	if r.StatusUpdatedAt > 0 {
		at = time.UnixMilli(r.StatusUpdatedAt)
	}
	switch r.Status {
	case "busy":
		return task.StatusWorking, "", at
	case "idle", "shell":
		return task.StatusIdle, "", at
	case "waiting":
		why = "It waits for the user."
		if w := strings.TrimSpace(r.WaitingFor); w != "" && len(w) <= 64 && !strings.ContainsAny(w, "\x00\n\r") {
			why = "It waits for the user: " + w + "."
		}
		return task.StatusWaitingOnUser, why, at
	}
	return "", "", time.Time{}
}
