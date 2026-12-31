package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/testenv"
)

// closedWith runs a task to a report with n activity lines and closes its
// context.
func (f *fixture) closedWith(key string, n int) Task {
	f.t.Helper()
	tk := f.delegate(key, "brief "+key)
	ses := f.session(tk)
	a := f.start(ses)
	for i := range n {
		f.observe(ses, Observation{Kind: ObsActivity, AttemptID: a.ID, Line: fmt.Sprintf("%s line %d", key, i)})
	}
	f.report(ses, a, "succeeded", false)
	if _, err := f.s.CloseContext(f.ctx, "orig", tk.ContextID); err != nil {
		f.t.Fatal(err)
	}
	return f.get(tk.ID)
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.s.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) lineCount(tk Task) int {
	return f.count(`SELECT count(*) FROM activity WHERE task_id=?`, tk.ID)
}

func TestDeleteOldActivityKeepsOpenAndRecent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old := f.closedWith("old", 5)
	recent := f.closedWith("recent", 5)
	open := f.delegate("open", "brief open")
	ses := f.session(open)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsActivity, AttemptID: a.ID, Line: "open line"})
	if c := f.count(`SELECT count(*) FROM contexts WHERE closed=1 AND closed_at IS NOT NULL`); c != 2 {
		t.Fatalf("closed contexts with a close time = %d", c)
	}
	// The old context closed 40 days ago.
	if _, err := f.s.write(`UPDATE contexts SET closed_at=? WHERE id=?`, Stamp(time.Now().AddDate(0, 0, -40)), old.ContextID); err != nil {
		t.Fatal(err)
	}
	others := func() int {
		return f.count(`SELECT (SELECT count(*) FROM tasks)+(SELECT count(*) FROM attempts)+(SELECT count(*) FROM events)+
(SELECT count(*) FROM results)+(SELECT count(*) FROM messages)+(SELECT count(*) FROM notices)`)
	}
	before, oldLines := others(), f.lineCount(old)
	cut, err := f.s.DeleteAllOldActivity(f.ctx, ActivityCutoff(30, time.Now()))
	n := cut.Lines
	if err != nil || n != oldLines || n == 0 || cut.Bytes == 0 {
		t.Fatalf("deleted %+v of %d, %v", cut, oldLines, err)
	}
	if f.lineCount(old) != 0 || f.lineCount(recent) == 0 || f.lineCount(open) != 1 || others() != before {
		t.Fatalf("lines old %d recent %d open %d; other records %d, were %d", f.lineCount(old), f.lineCount(recent), f.lineCount(open), others(), before)
	}
	for _, c := range []struct {
		sc   Scope
		mark bool
	}{{Scope{TaskID: old.ID}, true}, {Scope{ContextID: old.ContextID}, true}, {Scope{TaskID: recent.ID}, false}, {Scope{TaskID: open.ID}, false}} {
		at, err := f.s.ActivityDeletedAt(f.ctx, c.sc)
		if err != nil || (at.At != "") != c.mark || (c.mark && (at.By != DeletedByPeriod || at.Remains)) {
			t.Fatalf("%+v: cut %+v, %v", c.sc, at, err)
		}
	}
	if _, err := f.s.ActivityDeletedAt(f.ctx, Scope{TaskID: "task_missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing scope: %v", err)
	}
	// A second run finds nothing: the old context has no lines left.
	if n, more, err := f.s.DeleteOldActivity(f.ctx, ActivityCutoff(30, time.Now()), ActivityBatch); n != 0 || more || err != nil {
		t.Fatalf("second run = %d %t %v", n, more, err)
	}
}

func TestDeleteOldActivityInBatches(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old := f.closedWith("old", 1)
	if _, err := f.s.write(`UPDATE contexts SET closed_at=? WHERE id=?`, Stamp(time.Now().AddDate(0, 0, -8)), old.ContextID); err != nil {
		t.Fatal(err)
	}
	// More lines than the per-attempt limit keeps, written directly.
	for range 249 {
		if _, err := f.s.write(`INSERT INTO activity(task_id,attempt_id,line,at) VALUES(?,?,'x',?)`, old.ID, old.AttemptID, now()); err != nil {
			t.Fatal(err)
		}
	}
	total := f.lineCount(old)
	if total < 250 {
		t.Fatalf("lines = %d", total)
	}
	if ActivityCutoff(0, time.Now()) != "" {
		t.Fatal("0 days has a cutoff")
	}
	if _, _, err := f.s.DeleteOldActivity(f.ctx, "", 100); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no cutoff: %v", err)
	}
	// Kept for 30 days: nothing yet.
	if n, more, err := f.s.DeleteOldActivity(f.ctx, ActivityCutoff(30, time.Now()), 100); n != 0 || more || err != nil {
		t.Fatalf("30 days = %d %t %v", n, more, err)
	}
	first := f.count(`SELECT min(sequence) FROM activity WHERE task_id=?`, old.ID)
	var got []int
	for {
		if len(got) == 1 {
			// A deletion stopped here.
			at, err := f.s.ActivityDeletedAt(f.ctx, Scope{TaskID: old.ID})
			if err != nil || at.At == "" || !at.Remains || at.By != DeletedByPeriod {
				t.Fatalf("mid-deletion cut %+v %v", at, err)
			}
			if kept := f.count(`SELECT count(*) FROM activity WHERE task_id=? AND sequence<=?`, old.ID, first+99); kept != 0 {
				t.Fatalf("%d of the 100 oldest lines are left after the first batch", kept)
			}
		}
		n, more, err := f.s.DeleteOldActivity(f.ctx, ActivityCutoff(7, time.Now()), 100)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
		got = append(got, n)
	}
	want := []int{100, 100, total - 200}
	if fmt.Sprint(got) != fmt.Sprint(want) || f.lineCount(old) != 0 {
		t.Fatalf("batches = %v, want %v; %d left", got, want, f.lineCount(old))
	}
	if at, err := f.s.ActivityDeletedAt(f.ctx, Scope{TaskID: old.ID}); at.At == "" || at.Remains || err != nil {
		t.Fatalf("cut after deletion %+v %v", at, err)
	}
}

// The setting is 7 days by default, 0 for forever, at most 3650.
func TestActivityRetentionSetting(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	s, err := f.s.Settings(f.ctx)
	if err != nil || s.ActivityRetention() != DefaultActivityRetentionDays || s.ActivityRetentionDays != nil {
		t.Fatalf("default = %+v %v", s, err)
	}
	for _, bad := range []int{-1, MaxActivityRetentionDays + 1} {
		if _, err := f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &s.Revision, ActivityRetentionDays: &bad}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%d days: %v", bad, err)
		}
	}
	for _, days := range []int{0, 7, MaxActivityRetentionDays} {
		s, err = f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &s.Revision, ActivityRetentionDays: &days})
		if err != nil || s.ActivityRetention() != days {
			t.Fatalf("%d days: %+v %v", days, s, err)
		}
	}
}

// The status page may read tasks in full, as before; the retention's choice of
// a context reads contexts.
func TestActivityReadersUseTheAttemptIndex(t *testing.T) {
	path := freshPath(t)
	f := fixtureAt(t, path)
	done := f.closedWith("done", 5)
	f.closedWith("late", 5) // the budget's batch cuts it after the period cut done
	open := f.delegate("open", "brief open")
	ses := f.session(open)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsActivity, AttemptID: a.ID, Line: "open line"})
	if n := f.count(`SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name='activity'`); n != 1 {
		t.Fatalf("activity has %d indexes, want activity_attempt alone", n)
	}
	f.s.Close()

	rec := &recorder{seen: map[string]bool{}}
	s := recordedStore(t, path, rec)
	ctx := context.Background()
	call := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, sc := range []Scope{{TaskID: done.ID}, {ContextID: open.ContextID}} {
		head, err := s.ActivityHead(ctx, sc)
		call("ActivityHead", err)
		_, err = s.ActivityAfter(ctx, sc, 0, 10)
		call("ActivityAfter", err)
		_, err = s.ActivityCount(ctx, sc, 0)
		call("ActivityCount", err)
		_, err = s.ActivityTail(ctx, sc, head, 10)
		call("ActivityTail", err)
		_, err = s.ActivityEntries(ctx, sc, 0, head, 1<<20, true)
		call("ActivityEntries", err)
		_, err = s.ActivityDeletedAt(ctx, sc)
		call("ActivityDeletedAt", err)
	}
	_, err := s.ConversationAttempts(ctx, done.ContextID, 0, 8)
	call("ConversationAttempts", err)
	_, err = s.ConversationAttemptsAfter(ctx, done.ContextID, 0, 8)
	call("ConversationAttemptsAfter", err)
	_, err = s.AttemptLines(ctx, done.AttemptID, 0)
	call("AttemptLines", err)
	_, err = s.ToolEntries(ctx, done.ContextID, 1)
	call("ToolEntries", err)
	_, err = s.StatusSteps(ctx, []string{open.ContextID})
	call("StatusSteps", err)
	_, err = s.StatusNow(ctx, []string{open.ID})
	call("StatusNow", err)
	_, err = s.ActivityTimes(ctx, []string{open.ID, done.ID})
	call("ActivityTimes", err)
	checkScans(t, s.writes, "the readers of activity", rec.take())

	_, _, err = s.StatusTasks(ctx, true)
	call("StatusTasks", err)
	_, _, err = s.DeleteOldActivity(ctx, ActivityCutoff(7, time.Now().AddDate(0, 0, 30)), ActivityBatch)
	call("DeleteOldActivity", err)
	checkScans(t, s.writes, "the status page and the period's retention", rec.take(), "tasks")
	// A budget batch: its sum of the kept bytes is the one statement that
	// reads activity in full.
	cut, _, _, err := s.TrimActivity(ctx, 0)
	call("TrimActivity", err)
	if cut.Lines == 0 {
		t.Fatal("the budget batch deleted nothing")
	}
	var sums, rest []string
	for _, q := range rec.take() {
		if strings.HasPrefix(q, "SELECT count(*),COALESCE(sum(") {
			sums = append(sums, q)
		} else {
			rest = append(rest, q)
		}
	}
	if len(sums) != 1 {
		t.Fatalf("the budget's sum is %d statements, want one: %q", len(sums), sums)
	}
	checkScans(t, s.writes, "the status page and the budget's retention", rest, "tasks")
}

func TestActivityBudgetCutsTheOldestClosedWorkFirst(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := f.closedWith("first", 5)
	second := f.closedWith("second", 5)
	third := f.closedWith("third", 5)
	open := f.delegate("open", "brief open")
	ses := f.session(open)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsActivity, AttemptID: a.ID, Line: "open line", Entry: json.RawMessage(`{"kind":"message","text":"open"}`)})
	for i, tk := range []Task{first, second, third} {
		if _, err := f.s.write(`UPDATE contexts SET closed_at=? WHERE id=?`, Stamp(time.Now().Add(time.Duration(i-3)*time.Hour)), tk.ContextID); err != nil {
			t.Fatal(err)
		}
	}
	bytesOf := func(where string, args ...any) int64 {
		return int64(f.count(`SELECT COALESCE(sum(length(CAST(line AS BLOB))+length(CAST(COALESCE(entry,'') AS BLOB))),0) FROM activity `+where, args...))
	}
	kept, err := f.kept()
	if err != nil || kept.Bytes != bytesOf("") || kept.Lines != int64(f.count(`SELECT count(*) FROM activity`)) || kept.Lines < 16 {
		t.Fatalf("measured %+v, the table has %d bytes: %v", kept, bytesOf(""), err)
	}
	others := func() int {
		return f.count(`SELECT (SELECT count(*) FROM tasks)+(SELECT count(*) FROM attempts)+(SELECT count(*) FROM events)+
(SELECT count(*) FROM results)+(SELECT count(*) FROM messages)+(SELECT count(*) FROM notices)`)
	}
	before := others()
	// Within the budget: nothing goes.
	if cut, now, over, err := f.s.TrimActivity(f.ctx, kept.Bytes); cut.Lines != 0 || over || err != nil || now != kept {
		t.Fatalf("within the budget = %+v %+v %t %v", cut, now, over, err)
	}
	// One byte over: the context that closed first, whole, and no other.
	firstBytes, firstLines := bytesOf("WHERE task_id=?", first.ID), f.lineCount(first)
	cut, now, over, err := f.s.TrimActivity(f.ctx, kept.Bytes-1)
	if err != nil || over || cut.Lines != firstLines || cut.Bytes != firstBytes || now.Bytes != kept.Bytes-firstBytes || now.Bytes != bytesOf("") {
		t.Fatalf("one byte over = %+v %t %v, the first context has %d lines, %d bytes", cut, over, err, firstLines, firstBytes)
	}
	if f.lineCount(first) != 0 || f.lineCount(second) == 0 || f.lineCount(third) == 0 || f.lineCount(open) != 1 || others() != before {
		t.Fatalf("lines first %d second %d third %d open %d; other records %d, were %d", f.lineCount(first), f.lineCount(second), f.lineCount(third), f.lineCount(open), others(), before)
	}
	if d, err := f.s.ActivityDeletedAt(f.ctx, Scope{TaskID: first.ID}); err != nil || d.At == "" || d.By != DeletedByBudget || d.Remains {
		t.Fatalf("cut of the first context = %+v %v", d, err)
	}
	if d, err := f.s.ActivityDeletedAt(f.ctx, Scope{TaskID: second.ID}); err != nil || d.At != "" {
		t.Fatalf("cut of the second context = %+v %v", d, err)
	}
	// A budget below the open context's line: every closed context goes,
	// the open one stays, and the result says that it is still over.
	cut, now, over, err = f.s.TrimActivity(f.ctx, 0)
	if err != nil || !over || now.Lines != 1 || f.lineCount(second) != 0 || f.lineCount(third) != 0 || f.lineCount(open) != 1 {
		t.Fatalf("budget 0 = %+v %t %v; lines second %d third %d open %d", cut, over, err, f.lineCount(second), f.lineCount(third), f.lineCount(open))
	}
	if left, err := f.kept(); err != nil || left.Lines != 1 || left.Bytes != bytesOf("") {
		t.Fatalf("left %+v %v", left, err)
	}
	if at, err := f.s.LastActivityCut(f.ctx); err != nil || at.IsZero() {
		t.Fatalf("last cut %v %v", at, err)
	}
}

// Space reads the file's size and its free pages.
func TestCompactThresholds(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	for _, c := range []struct {
		size, free int64
		due        bool
	}{{300 * mib, 150 * mib, true}, {256 * mib, 64 * mib, true}, {256 * mib, 64*mib - 4096, false}, {400 * mib, 99 * mib, false},
		{100 * mib, 60 * mib, false}, {0, 0, false}} {
		if got := (LedgerSpace{Size: c.size, Free: c.free}).Compactable(); got != c.due {
			t.Fatalf("%d MiB with %d MiB free: due %v, want %v", c.size/mib, c.free/mib, got, c.due)
		}
	}
	f := newFixture(t)
	old := f.closedWith("old", 5)
	sp, err := f.s.Space(f.ctx)
	if err != nil || sp.Size == 0 || sp.Free >= sp.Size/2 {
		t.Fatalf("space = %+v %v", sp, err)
	}
	free := sp.Free
	// Enough lines to free whole pages when they go.
	for range 200 {
		if _, err := f.s.write(`INSERT INTO activity(task_id,attempt_id,line,at) VALUES(?,?,?,?)`, old.ID, old.AttemptID, strings.Repeat("x", 2000), now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.write(`UPDATE contexts SET closed_at=? WHERE id=?`, Stamp(time.Now().AddDate(0, 0, -8)), old.ContextID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeleteAllOldActivity(f.ctx, ActivityCutoff(7, time.Now())); err != nil {
		t.Fatal(err)
	}
	if sp, err = f.s.Space(f.ctx); err != nil || sp.Free < free+50*4096 || sp.Free >= sp.Size {
		t.Fatalf("space after the deletion = %+v %v", sp, err)
	}
}

func TestRetentionBatchesSpanContexts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	var tasks []Task
	for i := range 5 {
		tk := f.closedWith(fmt.Sprintf("c%d", i), 3)
		for range 396 {
			if _, err := f.s.write(`INSERT INTO activity(task_id,attempt_id,line,at) VALUES(?,?,'0123456789',?)`, tk.ID, tk.AttemptID, now()); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.s.write(`UPDATE contexts SET closed_at=? WHERE id=?`, Stamp(time.Now().Add(time.Duration(i-10)*time.Hour)), tk.ContextID); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, tk)
	}
	per := f.lineCount(tasks[0])
	if per < 399 || per*5 < 2*ActivityBatch-100 {
		t.Fatalf("%d lines a context", per)
	}
	ids, err := f.s.closedWithActivity(f.ctx, "", cutList)
	if err != nil || len(ids) != 5 || ids[0] != tasks[0].ContextID || ids[4] != tasks[4].ContextID {
		t.Fatalf("closed contexts, oldest first = %v %v", ids, err)
	}
	// One batch: two whole contexts and a part of the third.
	cut, _, finished, partial, err := f.s.cutContexts(f.ctx, ids, DeletedByBudget, ActivityBatch, noBudget, false)
	if err != nil || cut.Lines != ActivityBatch || finished != 2 || !partial || f.lineCount(tasks[2]) != 3*per-ActivityBatch || f.lineCount(tasks[3]) != per {
		t.Fatalf("one batch = %+v finished %d partial %v %v; third has %d lines", cut, finished, partial, err, f.lineCount(tasks[2]))
	}
	// A batch of a budget cut that began on the third context finishes it
	// though the kept bytes are within the budget, and takes no other.
	kept, err := f.kept()
	if err != nil {
		t.Fatal(err)
	}
	trim, _, finished, partial, err := f.s.cutContexts(f.ctx, ids[2:], DeletedByBudget, ActivityBatch, kept.Bytes, true)
	if err != nil || finished != 1 || partial || trim.Lines != 3*per-ActivityBatch || f.lineCount(tasks[2]) != 0 || f.lineCount(tasks[3]) != per || f.lineCount(tasks[4]) != per {
		t.Fatalf("trim = %+v finished %d %v; lines third %d fourth %d fifth %d", trim, finished, err, f.lineCount(tasks[2]), f.lineCount(tasks[3]), f.lineCount(tasks[4]))
	}
	// A larger need than one context: both go, in whole.
	if trim, _, over, err := f.s.TrimActivity(f.ctx, 1); err != nil || over || trim.Lines != 2*per || f.lineCount(tasks[4]) != 0 || f.lineCount(tasks[3]) != 0 {
		t.Fatalf("trim to 1 byte = %+v %t %v", trim, over, err)
	}
}

// kept reads the kept lines and bytes as a retention run within its budget
// does: one transaction, nothing deleted.
func (f *fixture) kept() (ActivityKept, error) {
	_, kept, _, err := f.s.TrimActivity(f.ctx, math.MaxInt64)
	return kept, err
}

// A full ring of an open attempt replaces its oldest line by a shorter one; an
// import that starts between the sum and the deletion (the store's test seam)
// waits for the connection. Every wait is bounded.
func TestBudgetSumAndDeleteAreOneTransaction(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"no import", "import before the run", "import after the sum"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			path := freshPath(t)
			f := fixtureAt(t, path)
			closed := f.closedWith("recent", 6)
			open := f.delegate("open", "brief open")
			ses := f.session(open)
			a := f.start(ses)
			for i := range ActivityRetention {
				f.observe(ses, Observation{Kind: ObsActivity, AttemptID: a.ID, Line: fmt.Sprintf("a long line of the open attempt %d", i)})
			}
			if n := f.lineCount(open); n != ActivityRetention {
				t.Fatalf("the open attempt has %d lines, want its full ring", n)
			}
			closedLines := f.lineCount(closed)
			before, err := f.kept()
			if err != nil {
				t.Fatal(err)
			}
			short := []Observation{{Kind: ObsActivity, AttemptID: a.ID, Line: "x", Seq: f.seq[ses] + 1, At: now()}}
			shrink := func() error { return f.s.Import(f.ctx, ses, f.seq[ses], f.seq[ses]+1, short) }
			imported := make(chan error, 1)
			switch when {
			case "import before the run":
				if err := shrink(); err != nil {
					t.Fatal(err)
				}
			case "import after the sum":
				// The import starts where the run has summed the kept
				// bytes and not yet deleted, and must wait for the store's
				// connection: had the sum been outside the deletion's
				// transaction, the import would take the free connection
				// and run there.
				bound := time.Now().Add(testenv.Scale(10 * time.Second))
				ran := make(chan struct{})
				var once sync.Once
				f.s.afterBudgetSum = func() {
					once.Do(func() {
						waits := f.s.writes.Stats().WaitCount
						go func() {
							err := shrink()
							close(ran)
							imported <- err
						}()
						for f.s.writes.Stats().WaitCount == waits {
							select {
							case <-ran:
								t.Errorf("the import ran between the sum and the deletion")
								return
							default:
							}
							if time.Now().After(bound) {
								t.Errorf("the import neither waited for the connection nor ran")
								return
							}
							time.Sleep(time.Millisecond)
						}
					})
				}
			}
			cut, kept, over, err := f.s.TrimActivity(f.ctx, before.Bytes-1)
			if err != nil || over {
				t.Fatalf("trim = %+v %+v %t %v", cut, kept, over, err)
			}
			switch when {
			case "import before the run":
				if cut.Lines != 0 || f.lineCount(closed) != closedLines || kept.Bytes >= before.Bytes-1 {
					t.Fatalf("within the budget after the import: cut %+v, kept %+v of %+v, closed lines %d", cut, kept, before, f.lineCount(closed))
				}
			default:
				// The sum was one byte over: the closed work goes, whole.
				if cut.Lines != closedLines || f.lineCount(closed) != 0 || kept.Bytes != before.Bytes-cut.Bytes {
					t.Fatalf("one byte over: cut %+v, kept %+v of %+v, closed lines %d", cut, kept, before, f.lineCount(closed))
				}
			}
			if when == "import after the sum" {
				select {
				case err := <-imported:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(testenv.Scale(10 * time.Second)):
					t.Fatal("the run never reached the point between its sum and its deletion, or the import did not end")
				}
				if after, err := f.kept(); err != nil || after.Bytes >= kept.Bytes || after.Lines != kept.Lines {
					t.Fatalf("after the import that waited: %+v, the batch left %+v: %v", after, kept, err)
				}
			}
		})
	}
}
