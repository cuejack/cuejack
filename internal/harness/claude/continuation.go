package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// continuationTail is how much of a transcript's end the continuation
// check reads.
const continuationTail = 256 << 10

// The reverse lookup's bounds: the parent writes its continued-in row 1.2 to 4
// s before the successor's first registration, so it is among the most
// recently modified transcripts of the project directory.
const (
	parentCandidates = 32
	parentAge        = 10 * time.Minute
)

// projectEntries bounds the lookup's directory work: a project directory
// with more entries is not read further (no link). A variable for tests.
var projectEntries = 10000

// ContinuedFrom finds the parent of a continuation by reverse lookup
// (harness.Continuations) in the child's project directory: the one recent
// transcript whose last own conversation row is a continued-in row naming the
// child. None or more than one is no parent.
func (Plugin) ContinuedFrom(ctx context.Context, child harness.Target) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	config, ok := InstalledConfigDir(child.StateDir)
	if !ok {
		return "", false, nil
	}
	// The child's project directory: beside its transcript, else named
	// after its cwd as Claude Code names it. The Mod can register before
	// the hook that names its transcript (36-93 ms in the probe), so the
	// first registration may carry only the cwd.
	project := ""
	if a, err := address(child.Address); err == nil && filepath.Base(a.TranscriptPath) == child.Native+".jsonl" {
		project = filepath.Dir(a.TranscriptPath)
	} else if filepath.IsAbs(child.Cwd) && filepath.Clean(child.Cwd) == child.Cwd {
		project = filepath.Join(config, "projects", projectName(child.Cwd))
	} else {
		return "", false, nil
	}
	// The directory is checked before it is read: inside the installed
	// config's projects folder, no symlink.
	if !projectDir(config, project) {
		return "", false, nil
	}
	dir, err := os.Open(project)
	if err != nil {
		return "", false, nil
	}
	entries, err := dir.ReadDir(projectEntries + 1)
	dir.Close()
	if (err != nil && !errors.Is(err, io.EOF)) || len(entries) > projectEntries {
		return "", false, nil
	}
	type candidate struct {
		native string
		at     time.Time
	}
	var found []candidate
	since := time.Now().Add(-parentAge)
	for _, e := range entries {
		native, isTranscript := strings.CutSuffix(e.Name(), ".jsonl")
		if !isTranscript || native == child.Native || !nativeID(native) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().Before(since) {
			continue
		}
		found = append(found, candidate{native, info.ModTime()})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].at.After(found[j].at) })
	parent := ""
	for _, c := range found[:min(len(found), parentCandidates)] {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		f, err := openTranscript(config, c.native, filepath.Join(project, c.native+".jsonl"))
		if err != nil {
			continue
		}
		end, next, err := lastRow(f, c.native)
		f.Close()
		if err != nil || end != endContinued || next != child.Native {
			continue
		}
		if parent != "" {
			return "", false, nil // two records name the child: no link
		}
		parent = c.native
	}
	return parent, parent != "", nil
}

// endClass classifies how a transcript ends.
type endClass int

const (
	// endUnknown: no own conversation row in the bounded tail, or the
	// transcript is missing, unreadable or unnamed. It is no evidence.
	endUnknown endClass = iota
	// endOrdinary: the last own conversation row is a user or assistant row.
	endOrdinary
	// endContinued: the last own conversation row is a continued-in row.
	endContinued
)

// lastRow classifies session's transcript by its last own conversation row
// in the last 256 KiB: a user or assistant row is ordinary, a continued-in
// row naming a plain session id is continued (with that id). Metadata rows
// are neutral; rows of other sessions are skipped. A tail with no own
// conversation row, or a malformed marker, is unknown.
func lastRow(f *os.File, session string) (endClass, string, error) {
	st, err := f.Stat()
	if err != nil {
		return endUnknown, "", err
	}
	off := max(int64(0), st.Size()-continuationTail)
	b, err := io.ReadAll(io.NewSectionReader(f, off, continuationTail))
	if err != nil {
		return endUnknown, "", err
	}
	lines := bytes.Split(b, []byte{'\n'})
	start := 0
	if off > 0 {
		start = 1 // a cut first line is not a row
	}
	for i := len(lines) - 1; i >= start; i-- {
		// The row's kind and identity first, from its raw fields: a payload
		// of the wrong type never turns a known row into a neutral one.
		var row map[string]json.RawMessage
		if json.Unmarshal(lines[i], &row) != nil {
			continue
		}
		var kind string
		_ = json.Unmarshal(row["type"], &kind)
		own, foreign := rowSession(row["sessionId"], session)
		if foreign {
			continue
		}
		switch kind {
		case "user", "assistant":
			return endOrdinary, "", nil
		case "continued-in":
			// A native id is a path component, never a path: a marker that
			// is not this session's, or names no valid successor (missing,
			// of another type, its own id, a path), classifies nothing.
			var next string
			if !own || json.Unmarshal(row["continuedInSessionId"], &next) != nil || next == session || !nativeID(next) {
				return endUnknown, "", nil
			}
			return endContinued, next, nil
		}
	}
	return endUnknown, "", nil
}

// rowSession reads a row's sessionId as the Mod does (continuedOf): own
// when it is session; foreign when it is any other truthy value (another
// id, a number, true, an array or an object); neither when it is missing,
// null, empty, false or 0.
func rowSession(raw json.RawMessage, session string) (own, foreign bool) {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return false, false
	}
	switch v := v.(type) {
	case nil:
		return false, false
	case string:
		return v == session, v != "" && v != session
	case bool:
		return false, v
	case float64:
		return false, v != 0
	}
	return false, true // an array or an object
}

// classifyEnd classifies t's own transcript. Only a positively read ordinary
// end is end evidence: a missing, unreadable or unnamed transcript is unknown.
func classifyEnd(t harness.Target) endClass {
	a, err := address(t.Address)
	if err != nil {
		return endUnknown
	}
	dir, ok := InstalledConfigDir(t.StateDir)
	if !ok {
		return endUnknown
	}
	f, err := openTranscript(dir, t.Native, a.TranscriptPath)
	if err != nil {
		return endUnknown
	}
	defer f.Close()
	end, _, err := lastRow(f, t.Native)
	if err != nil {
		return endUnknown
	}
	return end
}

// projectName is the directory Claude Code keeps a cwd's transcripts in,
// under <config>/projects: the path with every character that is not a
// letter or a digit replaced by "-".
func projectName(cwd string) string {
	return nonAlnum.ReplaceAllString(cwd, "-")
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// nativeID is a Claude Code session id that can name a transcript file:
// the Mod's nativeId (logic.js) accepts the same ids.
var nativeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,199}$`).MatchString
