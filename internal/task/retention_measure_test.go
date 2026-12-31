package task

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMeasureRetention measures, on a synthetic ledger shaped like the
// owner's (LEDGER_MEASURE_LINES timeline lines, 220,000 by default, about
// 110 an attempt, 600 B entries, two thirds of them of contexts closed
// more than 7 days ago), the readers of a scope's lines, the retention's
// first run and a compact after it. It runs only with LEDGER_MEASURE_OUT
// (a file for the result); the program that drives it
// adds the bytes written for each phase, which the test marks on
// stderr. It uses only what the store had before the index by task went,
// so the same file measures the readers on an older commit.
func TestMeasureRetention(t *testing.T) {
	out := os.Getenv("LEDGER_MEASURE_OUT")
	if out == "" {
		t.Skip("set LEDGER_MEASURE_OUT to measure")
	}
	lines := 220000
	if n, err := strconv.Atoi(os.Getenv("LEDGER_MEASURE_LINES")); err == nil {
		lines = n
	}
	oldShare := 0.66
	if v, err := strconv.ParseFloat(os.Getenv("LEDGER_MEASURE_OLD"), 64); err == nil {
		oldShare = v
	}
	phase := func(name string) {
		fmt.Fprintln(os.Stderr, "PHASE "+name)
		time.Sleep(500 * time.Millisecond) // the driver samples the disk counter
	}
	result := map[string]any{"lines": lines}
	f := fixtureAt(t, t.TempDir()+"/tasks.db")
	ctx := f.ctx

	phase("build")
	const perAttempt = 110
	entry, _ := json.Marshal(map[string]any{"kind": "tool", "tool": map[string]string{"id": "call_1", "kind": "read", "title": "Read a file",
		"status": "completed", "output": strings.Repeat("x", 520)}})
	type scope struct {
		task, context string
		old, open     bool
	}
	var scopes []scope
	var wide []string // contexts with ten tasks
	contexts := lines / perAttempt
	at := now()
	left := lines
	for i := 0; left > 0; i++ {
		tasks := 1
		if i%100 == 0 {
			tasks = 10
		}
		var first Task
		for k := 0; k < tasks && left > 0; k++ {
			tk := f.delegate(fmt.Sprintf("k%d-%d", i, k), "brief", func(d *Delegate) {
				if k > 0 {
					d.ContextID = first.ContextID
				}
			})
			if k == 0 {
				first = tk
			}
			ses := f.session(tk)
			a := f.start(ses)
			tx, err := f.s.unlocked().Begin()
			if err != nil {
				t.Fatal(err)
			}
			n := min(perAttempt, left)
			for j := 0; j < n; j++ {
				if _, err := tx.Exec(`INSERT INTO activity(task_id,attempt_id,line,at,entry) VALUES(?,?,?,?,?)`, tk.ID, a.ID,
					"tool: Read a file (completed)", at, string(entry)); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			left -= n
			f.report(ses, a, "succeeded", false)
			f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
			open := i < 7
			old := !open && float64(i%100) < oldShare*100
			scopes = append(scopes, scope{tk.ID, tk.ContextID, old, open})
		}
		if tasks > 1 {
			wide = append(wide, first.ContextID)
		}
		if i >= 7 {
			if _, err := f.s.CloseContext(ctx, "orig", first.ContextID); err != nil {
				t.Fatal(err)
			}
			age := 3
			if float64(i%100) < oldShare*100 {
				age = 8 + i%30
			}
			if _, err := f.s.write(`UPDATE contexts SET closed_at=? WHERE id=?`, Stamp(time.Now().AddDate(0, 0, -age)), first.ContextID); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = contexts
	size := func() (pages, free int64) {
		_ = f.s.db.QueryRow(`PRAGMA page_count`).Scan(&pages)
		_ = f.s.db.QueryRow(`PRAGMA freelist_count`).Scan(&free)
		return pages * 4096, free * 4096
	}
	if _, err := f.s.write(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	built, _ := size()
	result["fileBytes"] = built
	var indexes int
	_ = f.s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name='activity'`).Scan(&indexes)
	result["activityIndexes"] = indexes

	phase("readers")
	timed := func(n int, fn func(i int)) map[string]float64 {
		d := make([]float64, n)
		for i := range d {
			began := time.Now()
			fn(i)
			d[i] = float64(time.Since(began).Microseconds())
		}
		sort.Float64s(d)
		return map[string]float64{"medianUs": d[n/2], "p99Us": d[n*99/100], "maxUs": d[n-1]}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pick := func(i int) scope { return scopes[(i*7919)%len(scopes)] }
	readers := map[string]any{}
	for _, kind := range []string{"task", "context of 10 tasks"} {
		sc := func(i int) Scope {
			if kind == "task" {
				return Scope{TaskID: pick(i).task}
			}
			return Scope{ContextID: wide[i%len(wide)]}
		}
		heads := make([]int64, 300)
		readers["head, "+kind] = timed(300, func(i int) {
			h, err := f.s.ActivityHead(ctx, sc(i))
			must(err)
			heads[i] = h
		})
		readers["tail of 20, "+kind] = timed(300, func(i int) {
			_, err := f.s.ActivityTail(ctx, sc(i), heads[i], 20)
			must(err)
		})
		readers["100 lines after a cursor, "+kind] = timed(300, func(i int) {
			_, err := f.s.ActivityAfter(ctx, sc(i), heads[i]-50, 100)
			must(err)
		})
		readers["count after a cursor, "+kind] = timed(300, func(i int) {
			_, err := f.s.ActivityCount(ctx, sc(i), heads[i]-50)
			must(err)
		})
		readers["entries of the last 20, "+kind] = timed(300, func(i int) {
			_, err := f.s.ActivityEntries(ctx, sc(i), heads[i]-20, heads[i], 256<<10, true)
			must(err)
		})
	}
	readers["conversation attempts, context of 10 tasks"] = timed(300, func(i int) {
		_, err := f.s.ConversationAttempts(ctx, wide[i%len(wide)], 0, 8)
		must(err)
	})
	readers["status tasks (the status page)"] = timed(50, func(int) {
		_, _, err := f.s.StatusTasks(ctx, true)
		must(err)
	})
	result["readers"] = readers
	result["extra"] = measureExtra(t, f)

	phase("delete")
	// The first run of the period rule, as the daemon runs it: a batch a
	// transaction, a pause, and a reader beside it.
	stop, waits := make(chan struct{}), make(chan []float64)
	go func() {
		var d []float64
		for {
			select {
			case <-stop:
				waits <- d
				return
			default:
			}
			began := time.Now()
			_, err := f.s.ActivityTail(ctx, Scope{TaskID: scopes[0].task}, 1<<60, 20)
			if err != nil {
				waits <- nil
				return
			}
			d = append(d, float64(time.Since(began).Microseconds()))
			time.Sleep(2 * time.Millisecond)
		}
	}()
	cutoff := ActivityCutoff(7, time.Now())
	began := time.Now()
	deleted, commits := measureDelete(t, f, cutoff)
	took := time.Since(began)
	close(stop)
	reads := <-waits
	sort.Float64s(commits)
	sort.Float64s(reads)
	_, free := size()
	if len(commits) == 0 {
		commits = []float64{0} // nothing was in its period (LEDGER_MEASURE_OLD=0)
	}
	if len(reads) == 0 {
		reads = []float64{0}
	}
	result["delete"] = map[string]any{"lines": deleted, "transactions": len(commits), "seconds": took.Seconds(),
		"commitMedianUs": commits[len(commits)/2], "commitP99Us": commits[len(commits)*99/100], "commitMaxUs": commits[len(commits)-1],
		"readerReads": len(reads), "readerMedianUs": reads[len(reads)/2], "readerMaxUs": reads[len(reads)-1], "freeBytesAfter": free}

	// The budget rule on what the period left: each batch sums the kept
	// bytes in its transaction. LEDGER_MEASURE_BUDGET sets the budget in
	// bytes; with LEDGER_MEASURE_OLD=0 the period deletes nothing and the
	// budget does the whole first run.
	phase("budget")
	budget := ActivityBudget
	if n, err := strconv.ParseInt(os.Getenv("LEDGER_MEASURE_BUDGET"), 10, 64); err == nil {
		budget = n
	}
	result["budget"] = measureBudget(t, f, budget)

	phase("compact")
	before, free := size()
	b := time.Now()
	_, after, err := f.s.Compact(context.Background())
	must(err)
	result["compact"] = map[string]any{"beforeBytes": before, "freeBytes": free, "afterBytes": after, "seconds": time.Since(b).Seconds()}
	phase("end")
	body, _ := json.MarshalIndent(result, "", " ")
	must(os.WriteFile(out, body, 0o600))
}
