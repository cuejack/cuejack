package task

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// The activity retention setting, in days.
const (
	DefaultActivityRetentionDays = 7
	MaxActivityRetentionDays     = 3650
)

// ActivityBudget bounds the kept timeline lines of all contexts, in bytes of
// their line and entry.
const ActivityBudget int64 = 100_000_000

// The retention deletes ActivityBatch lines per transaction and pauses
// ActivityBatchPause between them, so other work of the daemon's one
// connection runs in between.
const (
	ActivityBatch      = 1000
	ActivityBatchPause = 20 * time.Millisecond
)

// Why a context's lines were deleted (contexts.activity_deleted_by).
const (
	DeletedByPeriod = "period"
	DeletedByBudget = "budget"
)

// lineBytes is the size of activity line a that the budget counts: the
// bytes of its line and of its entry.
const lineBytes = `(length(CAST(a.line AS BLOB))+length(CAST(COALESCE(a.entry,'') AS BLOB)))`

// ActivityCutoff is the close time before which a closed context's
// activity is deleted, for a retention of days at now; "" for 0 (never).
func ActivityCutoff(days int, now time.Time) string {
	if days <= 0 {
		return ""
	}
	return Stamp(now.AddDate(0, 0, -days))
}

// DeleteOldActivity deletes up to batch activity lines, the oldest first, of
// the context that closed first before cutoff and still has display data, in
// one short transaction, and records the deletion on that context. more
// reports that such a context was found: the caller calls again until it is
// false.
func (s *Store) DeleteOldActivity(ctx context.Context, cutoff string, batch int) (deleted int, more bool, err error) {
	if cutoff == "" || batch < 1 {
		return 0, false, ErrInvalid
	}
	ids, err := s.closedWithActivity(ctx, cutoff, 1)
	if err != nil || len(ids) == 0 {
		return 0, false, err
	}
	cut, _, _, _, err := s.cutContexts(ctx, ids, DeletedByPeriod, batch, noBudget, false)
	return cut.Lines, true, err
}

// ActivityCut is what a retention deleted: lines and their bytes
// (lineBytes).
type ActivityCut struct {
	Lines int
	Bytes int64
}

func (c *ActivityCut) add(o ActivityCut) { c.Lines += o.Lines; c.Bytes += o.Bytes }

// cutList is how many closed contexts one read lists for the cuts that
// follow it (closedWithActivity).
const cutList = 200

// closedWithActivity lists up to limit closed contexts that still have lines,
// the one that closed first before the others: those closed before cutoff, or
// every closed one when cutoff is "". It writes nothing. A closed context gets
// no new line and does not open again, so the list stays true until its
// contexts are cut.
func (s *Store) closedWithActivity(ctx context.Context, cutoff string, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id FROM contexts c WHERE c.closed=1 AND (?1='' OR c.closed_at<?1)
AND (EXISTS(SELECT 1 FROM tasks t JOIN attempts x ON x.task_id=t.id JOIN activity a ON a.attempt_id=x.id WHERE t.context_id=c.id)
OR (?1<>'' AND EXISTS(SELECT 1 FROM tasks t WHERE t.context_id=c.id AND t.latest_plan IS NOT NULL)))
ORDER BY c.closed_at,c.sequence LIMIT ?2`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// noBudget is cutContexts' budget for a cut that no byte total decides
// (the period's).
const noBudget int64 = -1

// cutContexts deletes, in one short transaction, the oldest lines of the
// closed contexts ids, one context after the other, until it deleted batch
// lines or the contexts have no line left. partial says that the batch was
// full and the last context it took lines from may have more. finished is how
// many of them, from the first, have none left. The same transaction records
// when and by which rule on each context it took lines from.
//
// With a budget (not noBudget) the transaction first sums the kept bytes and
// that sum decides. The store has one connection, so no import changes a line
// between the sum and the delete. begun says that the run already took lines
// from ids[0]: that context is finished whatever the sum is. kept is the kept
// lines and bytes when the transaction ended.
func (s *Store) cutContexts(ctx context.Context, ids []string, by string, batch int, budget int64, begun bool) (cut ActivityCut, kept ActivityKept, finished int, partial bool, err error) {
	if batch < 1 {
		return cut, kept, 0, false, ErrInvalid
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		cut, kept, finished, partial = ActivityCut{}, ActivityKept{}, 0, false
		if budget != noBudget {
			if err := tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(`+lineBytes+`),0) FROM activity a`).Scan(&kept.Lines, &kept.Bytes); err != nil {
				return err
			}
			if s.afterBudgetSum != nil {
				s.afterBudgetSum()
			}
		}
		at := now()
		for i, id := range ids {
			if budget != noBudget && kept.Bytes <= budget && !(begun && i == 0) {
				return nil
			}
			quota := batch - cut.Lines
			rows, err := tx.QueryContext(ctx, `DELETE FROM activity WHERE sequence IN (SELECT d.sequence FROM tasks t
JOIN attempts x ON x.task_id=t.id JOIN activity d INDEXED BY activity_attempt ON d.attempt_id=x.id
WHERE t.context_id=?1 ORDER BY d.sequence LIMIT ?2)
RETURNING length(CAST(line AS BLOB))+length(CAST(COALESCE(entry,'') AS BLOB))`, id, quota)
			if err != nil {
				return err
			}
			n := 0
			for rows.Next() {
				var b int64
				if err := rows.Scan(&b); err != nil {
					rows.Close()
					return err
				}
				n++
				cut.Bytes += b
				kept.Bytes -= b
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if err := rows.Err(); err != nil {
				return err
			}
			cut.Lines += n
			kept.Lines -= int64(n)
			if by == DeletedByPeriod {
				if _, err := tx.ExecContext(ctx, `UPDATE tasks SET latest_plan=NULL,plan_revision=plan_revision+1 WHERE context_id=? AND latest_plan IS NOT NULL`, id); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE contexts SET activity_deleted_at=?,activity_deleted_by=? WHERE id=?`, at, by, id); err != nil {
				return err
			}
			if n == quota {
				partial = true // the batch is full; this context may have more
				return nil
			}
			finished++
		}
		return nil
	})
	return cut, kept, finished, partial, err
}

// pause waits ActivityBatchPause, or less when ctx ends.
func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(ActivityBatchPause):
		return nil
	}
}

// DeleteAllOldActivity deletes the activity of every context closed before
// cutoff, a batch a transaction with a pause after each, and returns what
// it deleted.
func (s *Store) DeleteAllOldActivity(ctx context.Context, cutoff string) (total ActivityCut, err error) {
	if cutoff == "" {
		return total, ErrInvalid
	}
	for {
		ids, err := s.closedWithActivity(ctx, cutoff, cutList)
		if err != nil || len(ids) == 0 {
			return total, err
		}
		for len(ids) > 0 {
			cut, _, finished, _, err := s.cutContexts(ctx, ids, DeletedByPeriod, ActivityBatch, noBudget, false)
			total.add(cut)
			if err != nil {
				return total, err
			}
			ids = ids[finished:]
			if err := pause(ctx); err != nil {
				return total, err
			}
		}
	}
}

// ActivityKept is the kept timeline lines of all contexts and their bytes.
type ActivityKept struct {
	Lines int64
	Bytes int64
}

// TrimActivity deletes the lines of closed contexts, the one that closed first
// before the others, while the kept bytes are over budget. Each batch is one
// transaction that sums the kept bytes and then deletes, so a line that an
// import made shorter or replaced before the batch is counted as it is. When
// no closed context has lines and the kept bytes are still over, over reports
// it. kept is the last batch's sum less what it deleted: a number to report.
func (s *Store) TrimActivity(ctx context.Context, budget int64) (total ActivityCut, kept ActivityKept, over bool, err error) {
	if budget < 0 {
		return total, kept, false, ErrInvalid
	}
	var ids []string
	begun := false
	for {
		if len(ids) == 0 {
			if ids, err = s.closedWithActivity(ctx, "", cutList); err != nil {
				return total, kept, false, err
			}
		}
		cut, now, finished, partial, err := s.cutContexts(ctx, ids, DeletedByBudget, ActivityBatch, budget, begun)
		total.add(cut)
		if err != nil {
			return total, kept, false, err
		}
		kept = now
		if !partial && kept.Bytes <= budget {
			return total, kept, false, nil
		}
		if len(ids) == 0 {
			return total, kept, true, nil
		}
		ids, begun = ids[finished:], partial
		if err := pause(ctx); err != nil {
			return total, kept, false, err
		}
	}
}

// LastActivityCut returns when the retention last deleted lines of any
// context, or the zero time.
func (s *Store) LastActivityCut(ctx context.Context) (time.Time, error) {
	var at sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT max(activity_deleted_at) FROM contexts`).Scan(&at); err != nil || !at.Valid {
		return time.Time{}, err
	}
	t, err := time.Parse(TimeLayout, at.String)
	if err != nil {
		return time.Time{}, fmt.Errorf("activity_deleted_at %q: %w", at.String, err)
	}
	return t, nil
}

// LedgerSpace is the ledger file's size and the part of it that is free
// pages, in bytes.
type LedgerSpace struct {
	Size int64
	Free int64
}

// The start compact's thresholds.
const (
	CompactFreeShare       = 0.25
	CompactFreeBytes int64 = 64 << 20
)

// Compactable reports whether a compact at the daemon's start is due:
// the file has both thresholds of free pages.
func (sp LedgerSpace) Compactable() bool {
	return sp.Free >= CompactFreeBytes && float64(sp.Free) >= CompactFreeShare*float64(sp.Size)
}

// Space reads the ledger file's size and free pages. It writes nothing.
func (s *Store) Space(ctx context.Context) (LedgerSpace, error) {
	var pages, free, pageSize int64
	for pragma, v := range map[string]*int64{"page_count": &pages, "freelist_count": &free, "page_size": &pageSize} {
		if err := s.db.QueryRowContext(ctx, `PRAGMA `+pragma).Scan(v); err != nil {
			return LedgerSpace{}, err
		}
	}
	return LedgerSpace{Size: pages * pageSize, Free: free * pageSize}, nil
}

// Compact rebuilds the ledger file without its free pages (VACUUM) and then
// empties the write-ahead log, which the rebuild fills to the ledger's size.
// It holds the store's one connection until it ends. It returns the ledger's
// size in bytes before and after.
func (s *Store) Compact(ctx context.Context) (before, after int64, err error) {
	conn, done, err := s.writable(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer done()
	size := func() (int64, error) {
		var pages, pageSize int64
		if err := conn.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
			return 0, err
		}
		err := conn.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize)
		return pages * pageSize, err
	}
	if before, err = size(); err != nil {
		return 0, 0, err
	}
	if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
		return before, 0, err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return before, 0, err
	}
	after, err = size()
	return before, after, err
}

// ActivityDeleted is the retention's cut of the scope's context: when it last
// deleted lines and by which rule, and whether the scope still has lines (the
// cut left newer ones, or the scope got new ones). The zero value: it never
// deleted any.
type ActivityDeleted struct {
	At      string
	By      string // DeletedByPeriod or DeletedByBudget
	Remains bool
}

// ActivityDeletedAt returns the retention's cut of the scope's context.
func (s *Store) ActivityDeletedAt(ctx context.Context, sc Scope) (ActivityDeleted, error) {
	return readActivityDeletedAt(ctx, s.db, sc)
}

func readActivityDeletedAt(ctx context.Context, q querier, sc Scope) (ActivityDeleted, error) {
	var d ActivityDeleted
	err := q.QueryRowContext(ctx, `SELECT COALESCE(activity_deleted_at,''),COALESCE(activity_deleted_by,''),
EXISTS(SELECT 1 FROM activity a WHERE `+scopeWhere+`) FROM contexts
WHERE id=COALESCE((SELECT context_id FROM tasks WHERE ?1<>'' AND id=?1),?2)`, sc.TaskID, sc.ContextID).Scan(&d.At, &d.By, &d.Remains)
	if d.At == "" {
		d = ActivityDeleted{}
	}
	return d, notFound(err)
}
