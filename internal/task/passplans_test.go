package task

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ledgerdb"
)

// The session listing of executor.Run may scan sessions, the table it lists,
// and no other. The list is the statements the connection ran while the test
// called the store's methods as the driver calls them; EXPLAIN QUERY PLAN
// checks each one. Plans do not depend on the rows (the ledger keeps no
// statistics), so a small ledger shows them.
func TestPassStatementsUseIndexes(t *testing.T) {
	path := freshPath(t)
	f := fixtureAt(t, path)
	// A session whose turn ended idle and one whose turn runs.
	idle := f.session(f.delegate("k1", "work"))
	f.idle(idle, f.start(idle))
	busy := f.session(f.delegate("k2", "work"))
	turn := f.turnOf(f.start(busy))
	f.observe(busy, Observation{Kind: ObsActivity, Turn: turn, Line: "output"})
	// A task waiting for one shell wake after its turn ended idle.
	waitTask, waiting, _ := f.waitingTask("k3", shellWake(time.Now().UTC(), 0, false))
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
	// The session listing, workspace cleanup and retirement of executor.Run.
	_, err := s.ActiveSessions(ctx)
	call("ActiveSessions", err)
	_, err = s.WorkspaceCleanups(ctx)
	call("WorkspaceCleanups", err)
	_, err = s.Unretired(ctx)
	call("Unretired", err)
	checkScans(t, s.writes, "the session listing", rec.take(), "sessions")

	// One pass of each session (executor step, relay, send, hibernate and
	// drive's wait), and the import of a record of a running turn.
	for _, ses := range []string{idle, busy} {
		_, err = s.SessionWanted(ctx, ses)
		call("SessionWanted", err)
		_, err = s.Session(ctx, ses)
		call("Session", err)
		_, err = s.Controls(ctx, ses)
		call("Controls", err)
		_, err = s.PendingAttempt(ctx, ses)
		call("PendingAttempt", err)
		_, err = s.NextAttempt(ctx, ses, compose)
		call("NextAttempt", err)
		_, err = s.SessionOwed(ctx, ses)
		call("SessionOwed", err)
		_, err = s.Settings(ctx)
		call("Settings", err)
		_, err = s.ExpireWaits(ctx, ses, time.Now(), DefaultWaitGrace)
		call("ExpireWaits", err)
	}
	cur, err := s.Session(ctx, busy)
	call("Session", err)
	call("Import", s.Import(ctx, busy, cur.JournalCursor, cur.JournalCursor+1,
		[]Observation{{Kind: ObsActivity, Seq: cur.JournalCursor + 1, Turn: turn, Line: "more", At: now()}}))
	checkScans(t, s.writes, "a driver pass", rec.take())

	// The import of the host's clear that ends that wait: what ended it
	// (waitLead) and the sleep's notice (sleepTold) read events by task.
	cur, err = s.Session(ctx, waiting)
	call("Session", err)
	rec.take()
	call("Import", s.Import(ctx, waiting, cur.JournalCursor, cur.JournalCursor+1,
		[]Observation{{Kind: ObsWakes, Seq: cur.JournalCursor + 1, Wakes: &ObservedWakes{Reason: "the adapter exited"}}}))
	checkScans(t, s.writes, "the import that ends a wait", rec.take())
	if tk, err := s.Get(ctx, waitTask.ID); err != nil || tk.Reason != ReasonNoReport {
		t.Fatalf("the wait did not end: %+v %v", tk, err)
	}
}

// A full read of tasks (a plan revision summed over every task's row and its
// brief's overflow pages) costs too much on a large ledger.
func TestStatusMarkReadsNoLargeTable(t *testing.T) {
	path := freshPath(t)
	f := fixtureAt(t, path)
	session := f.session(f.delegate("k1", "work"))
	f.start(session)
	moved := func(what string, change func()) {
		t.Helper()
		before, err := f.s.StatusMark(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		change()
		if after, _ := f.s.StatusMark(f.ctx); after == before {
			t.Fatalf("%s did not move the mark %q", what, before)
		}
	}
	p := testPlan()
	moved("a plan", func() { f.observe(session, Observation{Kind: ObsNote, Turn: 1, Line: "plan updated", Plan: &p}) })
	moved("a host condition", func() {
		if err := f.s.HostUnreachable(f.ctx, session, "no answer", time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	// A changed reason records no event; its wake key moves the mark.
	moved("a changed host reason", func() {
		if err := f.s.HostUnreachable(f.ctx, session, "another reason", time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	moved("the end of a host condition", func() {
		if err := f.s.EndHostCondition(f.ctx, session, HostAnswered); err != nil {
			t.Fatal(err)
		}
	})
	f.s.Close()

	rec := &recorder{seen: map[string]bool{}}
	s := recordedStore(t, path, rec)
	if _, err := s.StatusMark(context.Background()); err != nil {
		t.Fatal(err)
	}
	statements := rec.take()
	if len(statements) != 1 {
		t.Fatalf("the mark ran %d statements, want 1: %q", len(statements), statements)
	}
	if bad := largeScans(t, s.writes, statements); len(bad) > 0 {
		t.Fatalf("the status mark scans a large table:\n%s", strings.Join(bad, "\n"))
	}
}

// The writers are a second store on the same ledger and a plain connection
// without the wake triggers, as a sqlite3 process would write.
func TestStatusMarkSeesOtherWriters(t *testing.T) {
	path := freshPath(t)
	f := fixtureAt(t, path)
	tk := f.delegate("k1", "work")
	session := f.session(tk)
	f.start(session)
	other, err := OpenExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	mark := func() string {
		t.Helper()
		m, err := f.s.StatusMark(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	before := mark()
	if again := mark(); again != before {
		t.Fatalf("the mark moved without a commit: %q, %q", before, again)
	}
	p := testPlan()
	at := f.seq[session]
	if err := other.Import(f.ctx, session, at, at+1, []Observation{{Kind: ObsNote, Turn: 1, Seq: at + 1, Plan: &p, At: now()}}); err != nil {
		t.Fatal(err)
	}
	f.seq[session]++
	if rows, _, err := f.s.StatusTasks(f.ctx, false); err != nil || len(rows) != 1 || rows[0].Plan == nil {
		t.Fatal(rows, err)
	}
	after := mark()
	if after == before {
		t.Fatal("a plan that another store committed did not move the mark")
	}

	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if _, err := plain.Exec(`UPDATE tasks SET plan_revision=plan_revision+1 WHERE id=?`, tk.ID); err != nil {
		t.Fatal(err)
	}
	if mark() == after {
		t.Fatal("a commit of a connection without the wake triggers did not move the mark")
	}
}

func TestStatusReadsUseIndexes(t *testing.T) {
	path := freshPath(t)
	f := fixtureAt(t, path)
	tk := f.delegate("k1", "work")
	f.start(f.session(tk))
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
	_, err := s.StatusWaitingWork(ctx, []string{"agent-1", "agent-2"})
	call("StatusWaitingWork", err)
	_, err = s.StatusSteps(ctx, []string{tk.ContextID})
	call("StatusSteps", err)
	_, err = s.StatusContexts(ctx, []string{tk.ContextID})
	call("StatusContexts", err)
	_, err = s.StatusWorkspaces(ctx, []string{"ws"})
	call("StatusWorkspaces", err)
	_, _, err = s.StatusTasks(ctx, false)
	call("StatusTasks", err)
	_, err = s.StatusAttention(ctx)
	call("StatusAttention", err)
	_, err = s.StatusNow(ctx, []string{tk.ID})
	call("StatusNow", err)
	_, err = s.StatusChains(ctx, []string{"ws"})
	call("StatusChains", err)
	checkScans(t, s.writes, "a status snapshot", rec.take())
}

// An interrupt of another session's running turn, or a cancel of another
// session's task whose turn ended idle.
func TestControlsNameOnlyTheSessionsAttempts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	running := f.session(f.delegate("k1", "work"))
	r := f.start(running)
	ended := f.session(f.delegate("k2", "work"))
	e := f.start(ended)
	f.idle(ended, e)
	quiet := f.session(f.delegate("k3", "work"))
	f.idle(quiet, f.start(quiet))
	for _, q := range []string{
		`UPDATE attempts SET interrupt_requested=1 WHERE id='` + r.ID + `'`,
		`UPDATE tasks SET cancel_requested=1 WHERE id='` + e.TaskID + `'`,
	} {
		if _, err := f.s.write(q); err != nil {
			t.Fatal(err)
		}
	}
	for ses, want := range map[string]string{running: r.ID, ended: e.ID, quiet: ""} {
		c, err := f.s.Controls(f.ctx, ses)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if c.Cancel != nil {
			got = c.Cancel.ID
		}
		if got != want {
			t.Errorf("session %s: cancel %q, want %q", ses, got, want)
		}
	}
}

// checkScans fails when a plan of the statements reads a large table in
// full, other than the tables allowed.
func checkScans(t *testing.T, db *sql.DB, what string, statements []string, allowed ...string) {
	t.Helper()
	if len(statements) < 3 {
		t.Fatalf("%s: recorded %d statements; the recorder missed them", what, len(statements))
	}
	if bad := largeScans(t, db, statements, allowed...); len(bad) > 0 {
		t.Fatalf("%d statements of %s scan a large table:\n%s", len(bad), what, strings.Join(bad, "\n"))
	}
}

// largeScans returns each statement whose plan reads a large table in
// full, other than the tables allowed, with the step that does.
func largeScans(t *testing.T, db *sql.DB, statements []string, allowed ...string) []string {
	t.Helper()
	large := []string{"tasks", "attempts", "sessions", "activity", "events", "results",
		"notices", "owner_inputs", "forwards", "remote_tasks"}
	var bad []string
	for _, q := range statements {
		plan, err := explain(db, q)
		if err != nil {
			t.Fatalf("explain %q: %v", q, err)
		}
		aliases := tableAliases(q)
		for _, step := range plan {
			name, ok := scanned(step)
			table := aliases[name]
			if ok && slices.Contains(large, table) && !slices.Contains(allowed, table) {
				bad = append(bad, fmt.Sprintf("%s\n  plan: %s", q, step))
			}
		}
	}
	return bad
}

// scanned returns the table or alias that a plan step reads in full: a
// SCAN without a search key, also one through an index (a full index scan
// reads every row too).
func scanned(step string) (string, bool) {
	rest, ok := strings.CutPrefix(step, "SCAN ")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, " ")
	return name, true
}

var fromAlias = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+(?:main\.)?([a-z_]+)(?:\s+(?:AS\s+)?([a-z_]+))?`)

// tableAliases maps each table and alias a statement names to its table.
func tableAliases(q string) map[string]string {
	out := map[string]string{}
	for _, m := range fromAlias.FindAllStringSubmatch(q, -1) {
		out[m[1]] = m[1]
		if alias := m[2]; alias != "" && !slices.Contains([]string{"WHERE", "JOIN", "ON", "LEFT", "INNER", "ORDER", "GROUP", "LIMIT", "USING", "SET", "AND"}, strings.ToUpper(alias)) {
			out[alias] = m[1]
		}
	}
	return out
}

// explain returns the detail of each step of the statement's query plan.
func explain(db *sql.DB, q string) ([]string, error) {
	n := strings.Count(q, "?")
	rows, err := db.Query("EXPLAIN QUERY PLAN "+q, make([]any, max(n, maxNumbered(q)))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return nil, err
		}
		out = append(out, detail)
	}
	return out, rows.Err()
}

var numbered = regexp.MustCompile(`\?(\d+)`)

// maxNumbered is the highest ?N of a statement, the count of its
// arguments when it numbers them.
func maxNumbered(q string) int {
	n := 0
	for _, m := range numbered.FindAllStringSubmatch(q, -1) {
		var v int
		fmt.Sscan(m[1], &v)
		n = max(n, v)
	}
	return n
}

// recordedStore opens the migrated ledger at path through a driver that
// records every statement its connection prepares or runs.
func recordedStore(t *testing.T, path string, rec *recorder) *Store {
	t.Helper()
	plain, err := sql.Open(ledgerDriver, "")
	if err != nil {
		t.Fatal(err)
	}
	inner := plain.Driver()
	plain.Close()
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(recConnector{dsn: dsn, d: inner, rec: rec})
	db.SetMaxOpenConns(1)
	s, err := newStore(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	rec.take()
	return s
}

type recorder struct {
	mu   sync.Mutex
	seen map[string]bool
	list []string
	// on, when set, is called with each statement before it runs, on the
	// goroutine that holds the store's connection.
	on func(q string)
}

func (r *recorder) add(q string) {
	q = strings.TrimSpace(q)
	if r.on != nil {
		r.on(q)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	upper := strings.ToUpper(q)
	// The checks themselves, transaction control, pragmas and the wake
	// drain are not statements of the code under test.
	for _, skip := range []string{"EXPLAIN", "BEGIN", "COMMIT", "ROLLBACK", "PRAGMA", "SAVEPOINT", "RELEASE", "CREATE TEMP"} {
		if strings.HasPrefix(upper, skip) {
			return
		}
	}
	if q == drainQuery || q == changesQuery || r.seen[q] {
		return
	}
	r.seen[q] = true
	r.list = append(r.list, q)
}

// take returns the statements recorded since the last take, and starts
// a new list.
func (r *recorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.list
	r.seen, r.list = map[string]bool{}, nil
	return out
}

type recConnector struct {
	dsn string
	d   driver.Driver
	rec *recorder
}

func (c recConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.d.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return recConn{conn.(ledgerConn), c.rec}, nil
}

func (c recConnector) Driver() driver.Driver { return c.d }

// ledgerConn is what database/sql uses of the SQLite driver's connection.
type ledgerConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.SessionResetter
	driver.Validator
}

type recConn struct {
	ledgerConn
	rec *recorder
}

func (c recConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	c.rec.add(q)
	return c.ledgerConn.PrepareContext(ctx, q)
}

func (c recConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.rec.add(q)
	return c.ledgerConn.ExecContext(ctx, q, args)
}

func (c recConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.rec.add(q)
	return c.ledgerConn.QueryContext(ctx, q, args)
}

// tableMark is the status mark that read the tables before the trigger count:
// the test's oracle of what the status shows.
const tableMark = `SELECT
  (SELECT COALESCE(max(sequence),0) FROM events)||'/'||
  (SELECT COALESCE(max(sequence),0)||':'||count(*) FILTER (WHERE state='pending' AND decision IS NULL) FROM approvals)||'/'||
  (SELECT count(*)||':'||COALESCE(max(updated_at),'') FROM workspaces)||'/'||
  (SELECT count(*)||':'||COALESCE(SUM(closed),0) FROM contexts)||'/'||
  (SELECT count(*)||':'||COALESCE(max(updated_at),'')||':'||count(*) FILTER (WHERE state='active') FROM agents)||'/'||
  (SELECT COALESCE(max(observed_at),'') FROM agents WHERE generation<>'' AND observed_at IS NOT NULL)||'/'||
  (SELECT count(*)||':'||COALESCE(max(updated_at),'') FROM originators)||'/'||
  (SELECT count(*)||':'||COALESCE(max(updated_at),'') FROM provider_limits)||'/'||
  (SELECT count(*)||':'||count(revoked_at)||':'||count(relay_key) FROM devices)||'/'||
  (SELECT count(*)||':'||count(confirmed_at)||':'||COALESCE(max(created_at),'') FROM relay_key_requests)||'/'||
  COALESCE((SELECT sum(plan_revision) FROM tasks),0)||'/'||COALESCE((SELECT group_concat(unreachable) FROM sessions),'')`

// Every watched column exists, so no trigger waits on a misspelled one.
func TestStatusMarkCountsWatchedChanges(t *testing.T) {
	f := newFixture(t)
	for _, m := range statusMarks {
		for _, col := range strings.Split(m.update, ",") {
			if col == "" {
				continue
			}
			var n int
			if err := f.s.db.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name=?`, m.table, col).Scan(&n); err != nil || n != 1 {
				t.Fatalf("%s.%s is not a column: %d %v", m.table, col, n, err)
			}
		}
	}
	marks := func() (mark, oracle string) {
		t.Helper()
		var err error
		if mark, err = f.s.StatusMark(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := f.s.db.QueryRow(tableMark).Scan(&oracle); err != nil {
			t.Fatal(err)
		}
		return mark, oracle
	}
	step := func(what string, moves bool, change func()) {
		t.Helper()
		mark, oracle := marks()
		change()
		mark2, oracle2 := marks()
		if (oracle2 != oracle) != moves {
			t.Fatalf("%s: the tables moved %v, want %v", what, oracle2 != oracle, moves)
		}
		if (mark2 != mark) != moves {
			t.Fatalf("%s: the mark moved %v, want %v (%q, %q)", what, mark2 != mark, moves, mark, mark2)
		}
	}
	exec := func(q string, args ...any) func() {
		return func() {
			t.Helper()
			if _, err := f.s.exec(f.ctx, q, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	var tk Task
	step("a delegation", true, func() { tk = f.delegate("k1", "work") })
	session := f.session(tk)
	var a *Attempt
	step("a start", true, func() { a = f.start(session) })
	step("an activity line", false, func() {
		f.observe(session, Observation{Kind: ObsActivity, AttemptID: a.ID, Line: "message: going"})
	})
	p := testPlan()
	step("a plan", true, func() { f.observe(session, Observation{Kind: ObsNote, Turn: f.turnOf(a), Line: "plan", Plan: &p}) })
	step("a host condition", true, func() {
		if err := f.s.HostUnreachable(f.ctx, session, "no answer", time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	step("a report", true, func() { f.report(session, a, "succeeded", false) })
	// Writes outside a store transaction, as the roster's own writes are.
	step("a roster entry's update", true, exec(`UPDATE agents SET updated_at='2099-01-01T00:00:00Z'`))
	step("a roster sighting", false, exec(`UPDATE agents SET sighting='{}'`))
	step("a session report", true, exec(`UPDATE agents SET generation='g',observed_at='2099-01-01T00:00:00Z'`))
	step("an originator", true, exec(`INSERT INTO originators(id,address,status,created_at,updated_at) VALUES('o2','{}','active','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`))
	step("a waiter's contact", false, exec(`UPDATE originators SET seen_at='2099-01-01T00:00:00Z'`))
	step("a context close", true, exec(`UPDATE contexts SET closed=1,closed_at='2099-01-01T00:00:00Z'`))
	step("a rolled back write", false, func() {
		tx, err := f.s.unlocked().BeginTx(f.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`UPDATE contexts SET closed=0,closed_at=NULL`); err != nil {
			t.Fatal(err)
		}
		tx.Rollback()
	})
}
