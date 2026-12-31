package task

import (
	"math"
	"sort"
	"testing"
	"time"
)

// measureDelete runs the period's deletion as DeleteAllOldActivity does
// (a list of closed contexts, then a batch a transaction with a
// pause) and returns the lines deleted and each transaction's time in
// microseconds. It is apart from TestMeasureRetention so that an older
// commit measures its own loop with the same test.
func measureDelete(t *testing.T, f *fixture, cutoff string) (deleted int, commits []float64) {
	for {
		ids, err := f.s.closedWithActivity(f.ctx, cutoff, cutList)
		if err != nil {
			t.Fatal(err)
		}
		if len(ids) == 0 {
			return deleted, commits
		}
		for len(ids) > 0 {
			began := time.Now()
			cut, _, finished, _, err := f.s.cutContexts(f.ctx, ids, DeletedByPeriod, ActivityBatch, noBudget, false)
			if err != nil {
				t.Fatal(err)
			}
			commits = append(commits, float64(time.Since(began).Microseconds()))
			deleted += cut.Lines
			ids = ids[finished:]
			time.Sleep(ActivityBatchPause)
		}
	}
}

// measureExtra times what only this commit has: a retention run within
// the budget (one transaction with one sum of the kept bytes), five times.
func measureExtra(t *testing.T, f *fixture) map[string]any {
	var kept ActivityKept
	var times []float64
	for range 5 {
		began := time.Now()
		var err error
		if _, kept, _, err = f.s.TrimActivity(f.ctx, math.MaxInt64); err != nil {
			t.Fatal(err)
		}
		times = append(times, float64(time.Since(began).Microseconds())/1000)
	}
	return map[string]any{"keptLines": kept.Lines, "keptBytes": kept.Bytes, "sumMs": times}
}

// measureBudget runs the budget's deletion as TrimActivity does (a batch a
// transaction that sums the kept bytes and deletes, then a pause) and
// returns what it deleted and each transaction's time in microseconds.
func measureBudget(t *testing.T, f *fixture, budget int64) map[string]any {
	var ids []string
	var commits []float64
	var total ActivityCut
	var kept ActivityKept
	begun, start := false, time.Now()
	for {
		var err error
		if len(ids) == 0 {
			if ids, err = f.s.closedWithActivity(f.ctx, "", cutList); err != nil {
				t.Fatal(err)
			}
		}
		began := time.Now()
		cut, now, finished, partial, err := f.s.cutContexts(f.ctx, ids, DeletedByBudget, ActivityBatch, budget, begun)
		if err != nil {
			t.Fatal(err)
		}
		commits = append(commits, float64(time.Since(began).Microseconds()))
		total.add(cut)
		kept = now
		if (!partial && kept.Bytes <= budget) || len(ids) == 0 {
			break
		}
		ids, begun = ids[finished:], partial
		time.Sleep(ActivityBatchPause)
	}
	took := time.Since(start)
	sort.Float64s(commits)
	return map[string]any{"budget": budget, "lines": total.Lines, "bytes": total.Bytes, "keptLines": kept.Lines, "keptBytes": kept.Bytes,
		"transactions": len(commits), "seconds": took.Seconds(), "commitMedianUs": commits[len(commits)/2],
		"commitP99Us": commits[len(commits)*99/100], "commitMaxUs": commits[len(commits)-1]}
}
