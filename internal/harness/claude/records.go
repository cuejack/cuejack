package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// Session records: Claude Code writes
// <config dir>/sessions/<pid>.json for each session process it runs and removes
// it on a normal exit or SIGTERM; after a crash or SIGKILL the file stays until
// another Claude Code start sweeps it. Cuejack only reads these files: never
// the .key file beside each one, never the socket. The layout is undocumented,
// so it is a capability of the versions checked.

// recordsChecked is the Claude Code release whose session records were
// read from the binary and probed live (macOS). Records written
// by a release in [recordsChecked, recordsBelow) are used; any other
// release's, or any record on another OS, give no evidence at all.
var (
	recordsChecked = Version{2, 1, 302}
	recordsBelow   = Version{2, 2, 0}
	recordsOS      = runtime.GOOS == "darwin"
)

// The bounds of one read: records in the directory and bytes in one.
const (
	maxRecords    = 256
	maxRecordSize = 64 << 10
)

// record is the part of a session record Cuejack reads; unknown fields are
// ignored and a missing one is unknown.
type record struct {
	PID             int    `json:"pid"`
	ProcStart       string `json:"procStart"`
	SessionID       string `json:"sessionId"`
	Version         string `json:"version"`
	PIDDomain       string `json:"pidDomain"`
	Status          string `json:"status"`
	WaitingFor      string `json:"waitingFor"`
	StatusUpdatedAt int64  `json:"statusUpdatedAt"`
}

// checked reports whether a record comes from a checked release on this OS.
func (r record) checked() bool {
	v, err := ParseVersion(r.Version)
	return err == nil && recordsOS && r.PIDDomain == "darwin" && !v.Less(recordsChecked) && v.Less(recordsBelow)
}

// errNoRecord: the record file does not exist.
var errNoRecord = errors.New("no session record")

// readRecord reads one record file. errNoRecord is only a missing file;
// any other error (a partial write, a bad shape) is no evidence.
func readRecord(path string) (record, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, errNoRecord
	}
	if err != nil {
		return record{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxRecordSize+1))
	if err != nil {
		return record{}, err
	}
	if len(b) > maxRecordSize {
		return record{}, errors.New("session record too large")
	}
	var r record
	if err := json.Unmarshal(b, &r); err != nil {
		return record{}, err
	}
	if r.PID <= 0 || strconv.Itoa(r.PID)+".json" != filepath.Base(path) {
		return record{}, errors.New("the session record does not name its own pid")
	}
	return r, nil
}

// recordsDir is the sessions directory of a Claude Code config dir.
func recordsDir(configDir string) string { return filepath.Join(configDir, "sessions") }

// recordPath is the record file of a pid.
func recordPath(configDir string, pid int) string {
	return filepath.Join(recordsDir(configDir), strconv.Itoa(pid)+".json")
}

// readRecords reads the records of a config dir, at most maxRecords. ok is
// false when the directory cannot be listed; complete is false when a
// record was left out (past the bound, or unreadable: perhaps a partial
// write), so the absence of a record in out is not proven.
func readRecords(configDir string) (out []record, ok, complete bool) {
	entries, err := os.ReadDir(recordsDir(configDir))
	if err != nil {
		return nil, false, false
	}
	complete = true
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if len(out) == maxRecords || !e.Type().IsRegular() {
			complete = false
			continue
		}
		r, err := readRecord(filepath.Join(recordsDir(configDir), e.Name()))
		if err != nil {
			complete = false
			continue
		}
		out = append(out, r)
	}
	return out, true, complete
}

// The process check is shared; these names keep the plugin's reading.
type processState = harness.ProcessState

const (
	processUnknown = harness.ProcessUnknown
	processSame    = harness.ProcessSame
	processGone    = harness.ProcessGone
)

func checkProcess(ctx context.Context, pid int, start string) processState {
	return harness.CheckProcess(ctx, pid, start)
}
