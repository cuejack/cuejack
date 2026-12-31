package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// ActivityRetentionInterval is how often the daemon runs the activity
// retention, after once at its start.
const ActivityRetentionInterval = 24 * time.Hour

// MaxActivityRetentionDays bounds the activityRetentionDays setting.
const MaxActivityRetentionDays = task.MaxActivityRetentionDays

// ActivityRetention is the activityRetentionDays setting: 7 when unset,
// 0 for forever.
func (s Settings) ActivityRetention() int { return task.Settings(s).ActivityRetention() }

// RetentionRun is what one run of the activity retention did.
type RetentionRun struct {
	At         time.Time
	Period     task.ActivityCut
	Budget     task.ActivityCut
	Kept       task.ActivityKept
	OverBudget bool
}

// RunActivityRetention runs the retention at the start, then once per
// interval and after each change of the setting, until ctx ends,
// reporting each run.
func (s *Service) RunActivityRetention(ctx context.Context, report func(RetentionRun, error)) {
	for {
		report(s.DeleteOldActivity(ctx, time.Now()))
		timer := time.NewTimer(ActivityRetentionInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-s.retentionWake:
			timer.Stop()
		}
	}
}

// wakeRetention asks the retention loop for a run now; a run already asked
// for covers it.
func (s *Service) wakeRetention() {
	select {
	case s.retentionWake <- struct{}{}:
	default:
	}
}

// DeleteOldActivity is one run of the retention. Each step is a short
// transaction with a pause after it; a run that stops in the middle loses
// nothing, and the next run goes on. The result is kept for the runtime view
// (Runtime).
func (s *Service) DeleteOldActivity(ctx context.Context, now time.Time) (RetentionRun, error) {
	run := RetentionRun{At: now}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return run, err
	}
	if cutoff := task.ActivityCutoff(settings.ActivityRetention(), now); cutoff != "" {
		if run.Period, err = s.store.DeleteAllOldActivity(ctx, cutoff); err != nil {
			return run, err
		}
	}
	if run.Budget, run.Kept, run.OverBudget, err = s.store.TrimActivity(ctx, s.activityBudget); err != nil {
		return run, err
	}
	s.retentionMu.Lock()
	s.retentionRun = &run
	s.retentionMu.Unlock()
	return run, nil
}

// KindActivityDeleted is the kind of the item that stands in a stream of
// activity at the place of a retention cut.
const KindActivityDeleted = "activity_deleted"

// DeletedActivity is the typed part of that item: when the retention last
// deleted lines of the context (RFC 3339), by which rule (period or
// budget), and whether lines remain after the cut.
type DeletedActivity struct {
	At      string `json:"at"`
	By      string `json:"by"`
	Remains bool   `json:"remains"`
}

func deletedActivity(d task.ActivityDeleted) *DeletedActivity {
	if d.At == "" {
		return nil
	}
	return &DeletedActivity{At: d.At, By: d.By, Remains: d.Remains}
}

// withCut puts the cut's item before lines, the lines that remain. A full page
// also has it as an entry of its own kind. Lines are returned as they are when
// the context has no cut.
func withCut(lines []WatchLine, d task.ActivityDeleted, full bool) []WatchLine {
	if d.At == "" {
		return lines
	}
	item := WatchLine{At: d.At, Text: activityDeletedLine(d), Deleted: deletedActivity(d)}
	if full {
		item.Entry = &TranscriptEntry{Entry: host.Entry{Kind: KindActivityDeleted, Text: item.Text}}
	}
	return append([]WatchLine{item}, lines...)
}

// tailWire reads a scope's last n lines up to a sequence, folded, with the
// cut's item before them when the retention deleted lines of the context:
// the one path of a task read, a watch snapshot and an agent view.
func tailWire(ctx context.Context, r task.TaskReader, sc task.Scope, upTo int64, n int) ([]WatchLine, task.ActivityDeleted, error) {
	lines, err := foldedTaskTail(ctx, r, sc, upTo, n)
	if err != nil {
		return nil, task.ActivityDeleted{}, err
	}
	cut, err := r.ActivityDeletedAt(ctx, sc)
	if err != nil {
		return nil, task.ActivityDeleted{}, err
	}
	return withCut(wireLines(lines), cut, false), cut, nil
}

// activityDeletedLine is the statement of a cut, the text of its item; "" for
// no cut.
func activityDeletedLine(d task.ActivityDeleted) string {
	if d.At == "" {
		return ""
	}
	at := d.At
	if len(at) > 10 {
		at = at[:10]
	}
	line := "The activity of this closed work was deleted on " + at
	if d.Remains {
		line = "Earlier activity of this closed work was deleted on " + at
	}
	if d.By == task.DeletedByBudget {
		return line + ": the ledger was over its limit for kept activity."
	}
	return line + "."
}

// Compaction is the ledger file's size before and after a compact.
type Compaction struct {
	Before int64 `json:"before"`
	After  int64 `json:"after"`
}

// Compact rebuilds the ledger file without its free pages, for the owner only.
// The daemon waits for it: every other operation stops until it ends.
func (s *Service) Compact(ctx context.Context, role Role) (Compaction, error) {
	if err := require(role, Owner, "compact"); err != nil {
		return Compaction{}, err
	}
	before, after, err := s.store.Compact(ctx)
	return Compaction{Before: before, After: after}, translate(err, messages{})
}

// megabytes writes bytes as megabytes with one decimal.
func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }

// RetentionLine is a run's line for the daemon's log; "" when the run
// deleted nothing and the kept lines are within the budget.
func RetentionLine(run RetentionRun) string {
	var parts []string
	if n := run.Period.Lines; n > 0 {
		parts = append(parts, fmt.Sprintf("deleted %d activity lines (%s) of contexts closed longer than the period", n, megabytes(run.Period.Bytes)))
	}
	if n := run.Budget.Lines; n > 0 {
		parts = append(parts, fmt.Sprintf("deleted %d activity lines (%s) of the oldest closed contexts, over the limit of %s", n, megabytes(run.Budget.Bytes), megabytes(task.ActivityBudget)))
	}
	if run.OverBudget {
		parts = append(parts, fmt.Sprintf("the kept activity is over the limit of %s with lines of open contexts only, which are not deleted", megabytes(task.ActivityBudget)))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ") + fmt.Sprintf("; %d lines (%s) are kept", run.Kept.Lines, megabytes(run.Kept.Bytes))
}

// LedgerHealth is the ledger's size and what the retention keeps.
type LedgerHealth struct {
	FileBytes     int64     `json:"fileBytes"`
	FreeBytes     int64     `json:"freeBytes"`
	RetentionDays int       `json:"retentionDays"`
	BudgetBytes   int64     `json:"budgetBytes"`
	KeptLines     int64     `json:"keptLines"`
	KeptBytes     int64     `json:"keptBytes"`
	Measured      time.Time `json:"measured,omitzero"`
	OverBudget    bool      `json:"overBudget,omitempty"`
	LastCut       time.Time `json:"lastCut,omitzero"`
}

func (s *Service) ledgerHealth(ctx context.Context) (LedgerHealth, error) {
	space, err := s.store.Space(ctx)
	if err != nil {
		return LedgerHealth{}, err
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return LedgerHealth{}, err
	}
	out := LedgerHealth{FileBytes: space.Size, FreeBytes: space.Free, RetentionDays: settings.ActivityRetention(), BudgetBytes: s.activityBudget}
	if out.LastCut, err = s.store.LastActivityCut(ctx); err != nil {
		return LedgerHealth{}, err
	}
	s.retentionMu.Lock()
	if run := s.retentionRun; run != nil {
		out.KeptLines, out.KeptBytes, out.Measured, out.OverBudget = run.Kept.Lines, run.Kept.Bytes, run.At.UTC(), run.OverBudget
	}
	s.retentionMu.Unlock()
	return out, nil
}
