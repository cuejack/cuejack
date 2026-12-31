package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// The notices and ack routes another machine calls through its machine
// grant, on the machine that runs the work (B).

// pullGap is the least time between two reads of a waiting pull.
const pullGap = 200 * time.Millisecond

// pageBytes bounds a page's encoded notices and tasks, well below
// federation.MaxBody; a page holds at least one notice.
const pageBytes = 512 << 10

// Bounds of a notice, its attempt's report and its task's snapshot. Every
// text field is cut to snapshotText bytes and a report's summary to
// snapshotSummary. A plan adds at most 16 KiB encoded. Even escaped at its
// worst (6 bytes a byte) one notice with its report and snapshot stays
// below ItemBytes, and a page, at most pageBytes after its first notice,
// below pageBytes+ItemBytes: 720 KiB of the client's 1 MiB.
const (
	snapshotText    = 256
	snapshotSummary = 8 << 10
	// ItemBytes bounds one encoded notice with its task's snapshot.
	ItemBytes = 208 << 10
)

// LinkNotices is the notices route: the link's stream after a sequence
// under the epoch, in order, waiting up to the pull's wait for the first
// notice, with each task it names as this machine reads it now. The epoch
// is checked in the transaction of every read.
func (s *Service) LinkNotices(ctx context.Context, g MachineGrant, epoch string, in federation.Pull) (federation.NoticePage, error) {
	if in.After < 0 || in.WaitSeconds < 0 || in.WaitSeconds > federation.MaxPullWait {
		return federation.NoticePage{}, fail(InvalidArgument, "Give after (0 or more) and waitSeconds (0 to 30).")
	}
	wait := task.Wait{Key: task.WakeCommit, Gap: pullGap, Until: time.Now().Add(time.Duration(in.WaitSeconds) * time.Second)}
	page, err := task.Await(ctx, s.store, wait, func(*task.Look) (task.ExportPage, bool, error) {
		page, err := s.store.LinkExports(ctx, g.ID, epoch, in.After, 100)
		return page, len(page.Exports) > 0, err
	})
	if err != nil {
		return federation.NoticePage{}, translate(err, messages{invalid: "Give the epoch and after."})
	}
	return s.noticePage(ctx, g, page)
}

// noticePage is the wire page of the exports: each task they name once,
// read after the exports (so at least as new as each notice), cut at
// pageBytes after the first notice.
func (s *Service) noticePage(ctx context.Context, g MachineGrant, page task.ExportPage) (federation.NoticePage, error) {
	return buildPage(page, func(id string) (snapshotted, error) { return s.linkSnapshot(ctx, g, id) })
}

// buildPage is noticePage with read giving each task's snapshot.
func buildPage(page task.ExportPage, read func(taskID string) (snapshotted, error)) (federation.NoticePage, error) {
	out := federation.NoticePage{Epoch: page.Epoch, Notices: []federation.Notice{}, Tasks: []federation.Task{}, Acked: page.Acked, Last: page.Last}
	read1 := map[string]snapshotted{}
	size := 0
	for _, e := range page.Exports {
		n := federation.Notice{Sequence: e.Sequence, ID: clip(e.NoticeID), Kind: clip(e.Kind), TaskID: clip(e.TaskID), AttemptID: clip(e.AttemptID),
			ApprovalID: clip(e.ApprovalID), QuestionID: clip(e.QuestionID), Detail: clipBytes(e.Detail, 4096), CreatedAt: clip(e.CreatedAt)}
		if e.MessageID != "" {
			// A message's state change names no task.
			n.MessageID = clip(e.MessageID)
			b, _ := json.Marshal(n)
			if size += len(b); size > pageBytes && len(out.Notices) > 0 {
				break
			}
			out.Notices = append(out.Notices, n)
			continue
		}
		var add *federation.Task
		t, seen := read1[e.TaskID]
		if !seen {
			var err error
			if t, err = read(e.TaskID); err != nil {
				return federation.NoticePage{}, err
			}
			add = &t.Task
		}
		n.Key = t.Key
		// A result or update carries the report of the attempt it names,
		// which may no longer be the task's.
		if r := t.reports[e.AttemptID]; r != nil && (e.Kind == task.NoticeResult || e.Kind == task.NoticeUpdate) {
			n.Report, _ = json.Marshal(boundReport(r))
			// Its files by hash, never a path: the other machine pulls the
			// bytes it lacks (LinkFilesPull).
			n.Files = t.files[e.AttemptID]
		}
		b, _ := json.Marshal(n)
		size += len(b)
		if add != nil {
			b, _ := json.Marshal(add)
			size += len(b)
		}
		if size > pageBytes && len(out.Notices) > 0 {
			break
		}
		if add != nil {
			read1[e.TaskID] = t
			out.Tasks = append(out.Tasks, *add)
		}
		out.Notices = append(out.Notices, n)
	}
	return out, nil
}

// snapshotted is one of the link's tasks as a notice carries it, with
// the request key that created it and the reports of its attempts by
// attempt id (whole: a notice carries one of them bounded).
type snapshotted struct {
	federation.Task
	Key     string
	reports map[string]*Report
	// files are each report's files, by attempt id.
	files map[string][]federation.NoticeFile
}

// linkSnapshot reads one of the link's tasks as a notice carries it
// (snapshot): its version, read first, and a bounded detail at least that
// new.
func (s *Service) linkSnapshot(ctx context.Context, g MachineGrant, id string) (snapshotted, error) {
	t, d, err := s.linkTask(ctx, g, id, false)
	if err != nil {
		return snapshotted{}, err
	}
	raw, err := json.Marshal(snapshot(d))
	if err != nil {
		return snapshotted{}, translate(err, messages{})
	}
	t.Detail = raw
	reports := map[string]*Report{}
	for _, a := range d.Attempts {
		if a.Report != nil {
			reports[a.ID] = a.Report
		}
	}
	if d.Report != nil {
		reports[d.Report.AttemptID] = d.Report
	}
	ids := make([]string, 0, len(reports))
	for id := range reports {
		ids = append(ids, id)
	}
	uses, err := s.store.Uses(ctx, task.OwnerReport, ids...)
	if err != nil {
		return snapshotted{}, translate(err, messages{})
	}
	fs := map[string][]federation.NoticeFile{}
	for id, u := range uses {
		fs[id] = noticeFilesOut(u)
	}
	return snapshotted{Task: t, Key: clip(d.Key), reports: reports, files: fs}, nil
}

// snapshot is the bounded view of a task that a notice carries: its
// identity, state, reason with the approval or question it waits on (a
// remote task line names them as a local one does), generation, current
// attempt with its phase and report, every text cut to a fixed size. It
// never carries the brief, messages, other attempts or activity: A reads them
// live with task. A report it cut is Partial.
func snapshot(d TaskDetail) TaskDetail {
	t := d.Task
	out := TaskDetail{Task: Task{LatestPlan: t.LatestPlan, ID: clip(t.ID), ContextID: clip(t.ContextID), Key: clip(t.Key), Profile: clip(t.Profile), Provider: clip(t.Provider),
		Title: clip(t.Title), ReferenceTaskIDs: []string{}, State: clip(t.State), Reason: clip(t.Reason), Refused: t.Refused, CancelRequested: t.CancelRequested,
		Generation: t.Generation, AttemptID: clip(t.AttemptID), ApprovalID: clip(t.ApprovalID), QuestionID: clip(t.QuestionID),
		CreatedAt: clip(t.CreatedAt), UpdatedAt: clip(t.UpdatedAt)},
		Attempts: []Attempt{}, Messages: []Message{}, Activity: []string{}}
	if t.Report != nil {
		out.Report = boundReport(t.Report)
	}
	if i := slices.IndexFunc(d.Attempts, func(a Attempt) bool { return a.ID == t.AttemptID }); i >= 0 {
		a := d.Attempts[i]
		out.Attempts = []Attempt{{ID: clip(a.ID), Generation: a.Generation, Phase: clip(a.Phase), CreatedAt: clip(a.CreatedAt), EndedAt: clip(a.EndedAt)}}
	}
	return out
}

// boundReport is a report cut as a notice carries it: every text to a
// fixed size, without its lists and typed findings; Partial when anything
// was left out.
func boundReport(r *Report) *Report {
	c := &Report{AttemptID: clip(r.AttemptID), Source: clip(r.Source), Outcome: clip(r.Outcome), Summary: clipBytes(r.Summary, snapshotSummary),
		Branch: clip(r.Branch), Commits: []string{}, Checks: []string{}, Questions: []string{}, Late: r.Late, CreatedAt: clip(r.CreatedAt),
		AcceptedAt: clip(r.AcceptedAt)}
	// The head keeps its verification mark.
	c.Verdict, c.Head, c.HeadUnverified = clip(r.Verdict), clip(r.Head), clip(r.HeadUnverified)
	c.Partial = len(c.Summary) < len(r.Summary) || len(c.Branch) < len(r.Branch) || len(c.HeadUnverified) < len(r.HeadUnverified) || len(r.Commits)+len(r.Checks)+len(r.Questions) > 0 ||
		len(r.Findings)+len(r.Run)+len(r.NotRun)+len(r.ToolFeedback) > 0
	return c
}

func clip(s string) string { return clipBytes(s, snapshotText) }

// clipBytes cuts s to at most n bytes, at a rune boundary.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// LinkAck is the ack route: the other machine committed the stream
// through a sequence under the epoch. The acknowledged prefix never moves
// back; past the last notice is invalid.
func (s *Service) LinkAck(ctx context.Context, g MachineGrant, epoch string, in federation.Ack) (federation.Acked, error) {
	n, err := s.store.AckExports(ctx, g.ID, epoch, in.Through)
	if errors.Is(err, task.ErrInvalid) {
		return federation.Acked{}, fail(InvalidArgument, "The ack must name a sequence of the stream under this epoch.")
	}
	if err != nil {
		return federation.Acked{}, translate(err, messages{})
	}
	return federation.Acked{Acked: n}, nil
}
