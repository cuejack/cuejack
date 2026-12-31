package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// Watch bounds. A page carries at most MaxWatchLines new lines, below the
// ledger's retention of 200 lines per attempt, so lines the retention
// trimmed always surface as an overflow rather than a silent gap.
const (
	MaxWatchWait      = 30 * time.Second
	MaxWatchLines     = 100
	defaultWatchLines = 50
	watchTail         = 20
	// watchStatuses caps the other tasks a context watch shows (besides
	// every working or waiting one): the most recently updated.
	watchStatuses = 50
	// watchPageBytes bounds the lines of one full page as EncodeJSON
	// writes them (an entry is at most host.EntryLimit; a page always holds
	// one line).
	watchPageBytes = 256 << 10
)

type WatchRequest struct {
	Originator string
	TaskID     string
	ContextID  string
	// Cursor is the previous page's; empty joins now with a snapshot.
	Cursor string
	Wait   time.Duration
	Limit  int
	// Full attaches each line's transcript entry (detail "full").
	Full bool
}

// WatchPage is one read of a watch: a snapshot (on joining, after an
// overflow, or when the retention cut the activity since the cursor) or
// the deltas since the cursor. Deltas are new timeline lines
// and, when any changed, the statuses of the watched tasks.
type WatchPage struct {
	Cursor   string         `json:"cursor"`
	Snapshot *WatchSnapshot `json:"snapshot,omitempty"`
	// Reset: more lines arrived than one page holds; the backlog (Dropped
	// lines) was dropped and Snapshot is fresh.
	Reset   bool        `json:"reset,omitempty"`
	Dropped int         `json:"dropped,omitempty"`
	Tasks   []WatchTask `json:"tasks,omitempty"`
	Lines   []WatchLine `json:"lines"`
	// More: a full page reached its byte bound; the next lines are ready
	// for the next read.
	More bool `json:"more,omitempty"`
	// Closed: the watched context is closed; nothing more will run in it.
	Closed bool `json:"closed,omitempty"`
}

// WatchSnapshot is the current state: the watched tasks' statuses (for a
// context, every working or waiting task and the 50 most recently updated
// others; Truncated when tasks were left out) and the most recent timeline
// lines. Joining never replays older deltas.
type WatchSnapshot struct {
	Tasks     []WatchTask `json:"tasks"`
	Truncated bool        `json:"truncated,omitempty"`
	// Lines start with the item of a retention cut when the watched closed
	// context has one.
	Lines []WatchLine `json:"lines"`
}

type WatchTask struct {
	TaskID          string `json:"taskId"`
	State           string `json:"state"`
	Reason          string `json:"reason,omitempty"`
	CancelRequested bool   `json:"cancelRequested,omitempty"`
	Generation      int64  `json:"generation"`
	AttemptID       string `json:"attemptId,omitempty"`
	Outcome         string `json:"outcome,omitempty"`
	Summary         string `json:"summary,omitempty"`
	// HostUnreachable is why the task's executor host cannot be reached
	// (Task.HostUnreachable), while the task is not terminal.
	HostUnreachable string `json:"hostUnreachable,omitempty"`
	// Options is the task's options in one line: requested, then effective
	// once applied (OptionsLine), so their arrival is a status change.
	Options string `json:"options,omitempty"`
	// Turn is the read model's task.TurnNote; its change is a status change.
	Turn string `json:"turn,omitempty"`
	// Sends and SendCount are the task view's, so a new send or a change of
	// its delivery state is a status change.
	Sends     []Send `json:"sends,omitempty"`
	SendCount int    `json:"sendCount,omitempty"`
}

type WatchLine struct {
	// TaskID is empty on an agent read's line of a task the caller does not
	// hold.
	TaskID string `json:"taskId,omitempty"`
	At     string `json:"at,omitempty"`
	Text   string `json:"text"`
	// Tool is set on a tool call's line, so a viewer can show each call once.
	Tool *WatchTool `json:"tool,omitempty"`
	// Part is set on a line of a streamed message or thought, so a viewer
	// can join a message's lines that came in different reads.
	Part *WatchPart `json:"part,omitempty"`
	// Entry is the line's transcript entry, on a full page.
	Entry *TranscriptEntry `json:"entry,omitempty"`
	// Deleted is set on the item that stands at the place of a retention cut:
	// Text is its statement, and it is no line of the executor. A full page
	// has it as an entry of kind activity_deleted.
	Deleted *DeletedActivity `json:"deletedActivity,omitempty"`
}

// WatchPart is a line's streamed text: its kind (message or thought), its
// preview (host.Preview: one safe line keeping its boundary spaces,
// bounded) and whether text was left out, and whether it continues the
// message of the line before it, which a read shows only when that line
// came in an earlier read.
type WatchPart struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Cut  bool   `json:"cut,omitempty"`
	Cont bool   `json:"cont,omitempty"`
}

// WatchTool identifies a tool call's line: the call's id, its title without
// a status (the executor's text, not made safe), the status the update
// carried (empty: unchanged) and whether it carried no input, as when an
// adapter announces a call before its input is complete.
type WatchTool struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Status  string `json:"status,omitempty"`
	NoInput bool   `json:"noInput,omitempty"`
}

// TranscriptEntry is a line in full: the host's transcript entry, with the
// ledger approval a permission line concerns and who decided it (agent or
// owner). Its text is whatever the executor printed, bounded, with control
// characters intact; renderers make it safe.
type TranscriptEntry struct {
	host.Entry
	ApprovalID string `json:"approvalId,omitempty"`
	DecidedBy  string `json:"decidedBy,omitempty"`
}

var watchMessages = messages{notFound: "task or context not found for this originator"}

// Watch reads one task's or one context's progress for a live view: a
// snapshot on joining, then bounded deltas, waiting up to wait for the next.
// When more new lines arrived than one page holds, the backlog is dropped and
// a fresh snapshot returned. Full pages carry each line's transcript entry
// within a byte bound. It is read-only and scoped like task reads.
func (s *Service) Watch(ctx context.Context, role Role, in WatchRequest) (WatchPage, error) {
	if err := require(role, Agent, "watch"); err != nil {
		return WatchPage{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return WatchPage{}, err
	}
	if (in.TaskID == "") == (in.ContextID == "") {
		return WatchPage{}, fail(InvalidArgument, "watch needs exactly one of a task or a context")
	}
	if in.Wait < 0 || in.Wait > MaxWatchWait {
		return WatchPage{}, fail(InvalidArgument, "wait must be between 0s and 30s")
	}
	if in.Limit == 0 {
		in.Limit = defaultWatchLines
	}
	if in.Limit < 1 || in.Limit > MaxWatchLines {
		return WatchPage{}, fail(InvalidArgument, fmt.Sprintf("limit must be between 1 and %d lines", MaxWatchLines))
	}
	sc := task.Scope{TaskID: in.TaskID, ContextID: in.ContextID}
	// holds checks that the caller still holds the task or context: a claim
	// can move it while a watch waits. Each read checks it again after
	// reading its data and before returning it. Commits are serialized and
	// every statement sees what was committed before it began, so a line or
	// status written after a claim is never returned to the former holder:
	// the later holder read sees the claim.
	holds := func() error {
		holder, err := s.store.Holder(ctx, sc)
		if err == nil && who != "" && holder != who {
			err = task.ErrNotFound
		}
		return translate(err, watchMessages)
	}
	if err := holds(); err != nil {
		return WatchPage{}, err
	}
	if in.Cursor == "" {
		page, err := s.watchSnapshot(ctx, sc, in.Full)
		if err == nil {
			err = holds()
		}
		return page, err
	}
	after, known, err := parseCursor(in.Cursor)
	if err != nil {
		return WatchPage{}, err
	}
	page, err := task.Await(ctx, s.store, reads(in.Wait), func(l *task.Look) (WatchPage, bool, error) {
		// A joined caller's binding holds at every re-read (WithJoined).
		if err := s.store.CheckFence(ctx); err != nil {
			return WatchPage{}, false, err
		}
		tasks, _, err := s.watchTasks(ctx, sc)
		if err != nil {
			return WatchPage{}, false, err
		}
		closed, err := s.watchClosed(ctx, sc)
		if err != nil {
			return WatchPage{}, false, err
		}
		lines, err := s.store.ActivityAfter(ctx, sc, after, in.Limit+1)
		if err != nil {
			return WatchPage{}, false, err
		}
		if len(lines) > in.Limit {
			dropped, err := s.store.ActivityCount(ctx, sc, after)
			if err != nil {
				return WatchPage{}, false, err
			}
			page, err := s.watchSnapshot(ctx, sc, in.Full)
			if err == nil {
				err = holds()
			}
			if err != nil {
				return WatchPage{}, false, err
			}
			page.Reset, page.Dropped = true, dropped
			return page, true, nil
		}
		var wire []WatchLine
		more := false
		if in.Full && len(lines) > 0 {
			if lines, wire, more, err = s.withEntries(ctx, sc, lines, false); err != nil {
				return WatchPage{}, false, err
			}
		} else {
			wire = wireLines(foldParts(lines))
		}
		if err := holds(); err != nil {
			return WatchPage{}, false, err
		}
		cut, err := s.store.ActivityDeletedAt(ctx, sc)
		if err != nil {
			return WatchPage{}, false, err
		}
		status := digestTasks(tasks, closed, cut)
		if cut.At != "" && status != known {
			// The cursor is from before the retention's cut, so it points
			// into deleted lines: the watcher gets what a new watch gets, the
			// statement beside the lines that remain, and a cursor that has
			// seen this cut.
			page, err := s.watchSnapshot(ctx, sc, in.Full)
			if err == nil {
				err = holds()
			}
			return page, true, err
		}
		if len(lines) > 0 || status != known || l.Last {
			page := WatchPage{Lines: wire, More: more, Closed: closed}
			if len(lines) > 0 {
				after = lines[len(lines)-1].Sequence
			}
			if status != known {
				page.Tasks = tasks
			}
			page.Cursor = cursor(after, status)
			return page, true, nil
		}
		return WatchPage{}, false, nil
	})
	return page, translate(err, watchMessages)
}

// watchSnapshot reads the head first, so every line after it is a delta of
// the next read and none is lost between the two.
func (s *Service) watchSnapshot(ctx context.Context, sc task.Scope, full bool) (WatchPage, error) {
	head, err := s.store.ActivityHead(ctx, sc)
	if err != nil {
		return WatchPage{}, translate(err, watchMessages)
	}
	var wire []WatchLine
	var cut task.ActivityDeleted
	if full {
		tail, err := s.store.ActivityTail(ctx, sc, head, watchTail)
		if err != nil {
			return WatchPage{}, translate(err, watchMessages)
		}
		wire = []WatchLine{}
		if len(tail) > 0 {
			if _, wire, _, err = s.withEntries(ctx, sc, tail, true); err != nil {
				return WatchPage{}, err
			}
		}
		if cut, err = s.store.ActivityDeletedAt(ctx, sc); err != nil {
			return WatchPage{}, translate(err, watchMessages)
		}
		wire = withCut(wire, cut, true)
	} else if wire, cut, err = tailWire(ctx, s.store, sc, head, watchTail); err != nil {
		return WatchPage{}, translate(err, watchMessages)
	}
	tasks, more, err := s.watchTasks(ctx, sc)
	if err != nil {
		return WatchPage{}, translate(err, watchMessages)
	}
	closed, err := s.watchClosed(ctx, sc)
	if err != nil {
		return WatchPage{}, err
	}
	return WatchPage{Cursor: cursor(head, digestTasks(tasks, closed, cut)), Snapshot: &WatchSnapshot{Tasks: tasks, Truncated: more, Lines: wire},
		Lines: []WatchLine{}, Closed: closed}, nil
}

// withEntries attaches transcript entries to consecutive lines while the
// lines, encoded as the transport sends them (EncodeJSON), stay within
// watchPageBytes: counted from the oldest for deltas, whose remaining lines
// are the next read's (more), or from the newest for a snapshot, whose older
// lines are left out. The ledger read stops at the same budget in stored
// bytes, which bounds memory. It returns the lines kept.
func (s *Service) withEntries(ctx context.Context, sc task.Scope, lines []task.Line, newest bool) ([]task.Line, []WatchLine, bool, error) {
	entries, err := s.store.ActivityEntries(ctx, sc, lines[0].Sequence-1, lines[len(lines)-1].Sequence, watchPageBytes, newest)
	if err != nil {
		return nil, nil, false, translate(err, watchMessages)
	}
	var kept []task.Line
	var wire []WatchLine
	size := 0
	for i := range lines {
		l := lines[i]
		if newest {
			l = lines[len(lines)-1-i]
		}
		stored, ok := entries[l.Sequence]
		if !ok {
			break
		}
		w := wireLines([]task.Line{l})[0]
		w.Part = nil // the entry has it
		e := TranscriptEntry{ApprovalID: stored.ApprovalID, DecidedBy: stored.DecidedBy}
		// A line imported before entries were kept is a note.
		if stored.Entry == "" || json.Unmarshal([]byte(stored.Entry), &e.Entry) != nil {
			e.Entry = host.Entry{Kind: "note", Text: l.Text}
		}
		w.Entry = &e
		var b bytes.Buffer
		if err := EncodeJSON(&b, w); err != nil {
			return nil, nil, false, translate(err, watchMessages)
		}
		if size += b.Len(); i > 0 && size > watchPageBytes {
			break
		}
		kept, wire = append(kept, l), append(wire, w)
	}
	if newest {
		slices.Reverse(kept)
		slices.Reverse(wire)
	}
	return kept, wire, len(kept) < len(lines), nil
}

// EncodeJSON writes v as the local transport sends every response: JSON
// without HTML escaping (orig.Marshal's encoding), newline-terminated. Watch
// pages are measured in it.
func EncodeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// watchClosed reads whether a watched context is closed.
func (s *Service) watchClosed(ctx context.Context, sc task.Scope) (bool, error) {
	if sc.ContextID == "" {
		return false, nil
	}
	closed, err := s.store.ContextClosed(ctx, sc.ContextID)
	return closed, translate(err, watchMessages)
}

// watchTasks reads the statuses a watch shows in one bounded query, and
// their sends in one more.
func (s *Service) watchTasks(ctx context.Context, sc task.Scope) ([]WatchTask, bool, error) {
	list, more, err := s.store.ScopeStatuses(ctx, sc, watchStatuses)
	if err != nil {
		return nil, false, err
	}
	ids := make([]string, 0, len(list))
	for _, t := range list {
		ids = append(ids, t.ID)
	}
	sends, counts, err := s.store.Sends(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	out := make([]WatchTask, 0, len(list))
	for _, t := range list {
		v := WatchTask{TaskID: t.ID, State: t.State, Reason: t.Reason, CancelRequested: t.CancelRequested, Generation: t.Generation,
			AttemptID: t.AttemptID, Outcome: t.Outcome, Options: OptionsLine(wireOptions(t.OptionFacts)), Turn: t.Turn}
		if t.HostUnreachable != "" {
			v.HostUnreachable = host.OneLine(t.HostUnreachable, host.LineLimit)
		}
		if t.Summary != "" {
			v.Summary = host.OneLine(t.Summary, host.LineLimit)
		}
		v.Sends, v.SendCount = wireSends(sends[t.ID]), counts[t.ID]
		out = append(out, v)
	}
	return out, more, nil
}

func wireLines(lines []task.Line) []WatchLine {
	out := make([]WatchLine, 0, len(lines))
	for _, l := range lines {
		w := WatchLine{TaskID: l.TaskID, At: l.At, Text: l.Text}
		if t := l.Tool; t != nil {
			w.Tool = &WatchTool{ID: t.ID, Title: t.Title, Status: t.Status, NoInput: !t.Input}
		}
		if p := l.Part; p != nil {
			w.Part = &WatchPart{Kind: p.Kind, Text: p.Text, Cut: p.Cut, Cont: p.Cont}
		}
		out = append(out, w)
	}
	return out
}

// activityScan bounds the stored lines read for a tail of folded lines.
const activityScan = 2 * MaxActivity

// foldParts joins a streamed message's parts. The host stores a message as
// parts (it journals buffered text every 200 ms), and each part has its own
// line, cut to the line limit. Each part's text becomes its preview
// (host.Preview: normalized first, then bounded, with an explicit cut). A
// part that continues (Cont) the line right before it, a part of the same
// kind, task and attempt, is folded into that line: the previews join, the
// line is drawn from the joined preview within the line limit, and it takes
// the last part's sequence, so a cursor past it is past every part. A line
// that folds nothing keeps its stored text. Lines are only joined, never
// held back or dropped.
func foldParts(lines []task.Line) []task.Line {
	out := make([]task.Line, 0, len(lines))
	for _, l := range lines {
		if l.Part != nil {
			p := host.NewPreview(l.Part.Text, l.Part.Cut)
			part := *l.Part
			part.Text, part.Cut = p.Text, p.Cut
			l.Part = &part
		}
		if n := len(out); n > 0 && continues(out[n-1], l) {
			prev := &out[n-1]
			joined := *prev.Part
			p := host.Preview{Text: joined.Text, Cut: joined.Cut}.Join(host.Preview{Text: l.Part.Text, Cut: l.Part.Cut})
			joined.Text, joined.Cut = p.Text, p.Cut
			prev.Part, prev.Sequence = &joined, l.Sequence
			prev.Text, _ = p.Line(joined.Kind)
			continue
		}
		out = append(out, l)
	}
	return out
}

func continues(prev, l task.Line) bool {
	return l.Part != nil && l.Part.Cont && prev.Part != nil && prev.Part.Kind == l.Part.Kind &&
		prev.TaskID == l.TaskID && prev.AttemptID == l.AttemptID
}

// foldedTaskTail returns the scope's last n lines up to a sequence, oldest
// first, with a streamed message's parts folded into one line.
func foldedTaskTail(ctx context.Context, r task.TaskReader, sc task.Scope, upTo int64, n int) ([]task.Line, error) {
	lines, err := r.ActivityTail(ctx, sc, upTo, max(n, activityScan))
	if err != nil {
		return nil, err
	}
	lines = foldParts(lines)
	return lines[max(0, len(lines)-n):], nil
}

// digestTasks digests what a watcher has seen beside the lines: the
// statuses, a context's closing and the retention's cut of its activity
// (nothing for no cut, so a cursor of work that was never cut stays good).
func digestTasks(tasks []WatchTask, closed bool, cut task.ActivityDeleted) string {
	b, _ := json.Marshal(tasks)
	if closed {
		b = append(b, " closed"...)
	}
	if cut.At != "" {
		b = fmt.Appendf(b, " cut %s %s %t", cut.At, cut.By, cut.Remains)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// A cursor is opaque to clients: the last line's sequence and a digest of
// the statuses the client has seen.
func cursor(after int64, status string) string { return fmt.Sprintf("w1.%d.%s", after, status) }

func parseCursor(c string) (int64, string, error) {
	var after int64
	var status string
	if n, err := fmt.Sscanf(c, "w1.%d.%s", &after, &status); err != nil || n != 2 || after < 0 || len(status) != 16 {
		return 0, "", fail(InvalidArgument, "cursor is not a watch cursor; start again without one")
	}
	return after, status, nil
}
