package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/testenv"
)

// atFloor is a raw connection to a new ledger at the floor: the baseline
// and no later step. A test of a later step fills it with rows; Open then
// migrates it.
func atFloor(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := migrateTo(context.Background(), conn, floor); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

// In rollback-journal and WAL mode and as a crash-leftover WAL.
func TestOpenRefusesWhatItDoesNotOpen(t *testing.T) {
	t.Parallel()
	// The shape of a database that is not a ledger, and of a ledger below
	// the floor (application id set, user_version one below it).
	shapes := map[string]struct{ sql, says string }{
		"other": {`CREATE TABLE tasks(id TEXT); INSERT INTO tasks VALUES('old'); PRAGMA user_version=10;`, "is not a Cuejack ledger"},
		"older": {fmt.Sprintf(`PRAGMA application_id=%d; CREATE TABLE tasks(id TEXT); INSERT INTO tasks VALUES('old'); PRAGMA user_version=%d;`, applicationID, floor-1),
			fmt.Sprintf("was made by an older Cuejack (ledger step %d)", floor-1)},
	}
	for name, shape := range shapes {
		for _, mode := range []string{"DELETE", "WAL"} {
			t.Run(name+"-"+mode, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "tasks.db")
				db, err := testenv.OpenLedger(path)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`PRAGMA journal_mode=` + mode + `; ` + shape.sql); err != nil {
					t.Fatal(err)
				}
				db.Close()
				before := snapshot(t, filepath.Dir(path))
				_, err = Open(path)
				if !errors.Is(err, ErrNotLedger) || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), shape.says) ||
					!strings.Contains(err.Error(), "Nothing was changed") {
					t.Fatalf("open = %v", err)
				}
				if after := snapshot(t, filepath.Dir(path)); !reflect.DeepEqual(before, after) {
					t.Fatalf("the file was changed: %v -> %v", keys(before), keys(after))
				}
			})
		}
		// Left by a crash: its tables live only in the WAL. Opening it would
		// recover and checkpoint the WAL into the main file.
		t.Run(name+"-crash-wal", func(t *testing.T) {
			live := filepath.Join(t.TempDir(), "live.db")
			db, err := testenv.OpenLedger(live)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; ` + shape.sql); err != nil {
				t.Fatal(err)
			}
			// Copy the files while the writer is still open: the crash state.
			dir := t.TempDir()
			for _, suffix := range []string{"", "-wal", "-shm"} {
				b, err := os.ReadFile(live + suffix)
				if err != nil {
					t.Fatal(suffix, err)
				}
				os.WriteFile(filepath.Join(dir, "tasks.db"+suffix), b, 0o600)
			}
			before := snapshot(t, dir)
			if len(before) != 3 || len(before["tasks.db-wal"]) == 0 {
				t.Fatalf("fixture = %v", keys(before))
			}
			_, err = Open(filepath.Join(dir, "tasks.db"))
			if !errors.Is(err, ErrNotLedger) || !strings.Contains(err.Error(), filepath.Join(dir, "tasks.db")) || !strings.Contains(err.Error(), shape.says) {
				t.Fatalf("open = %v", err)
			}
			if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
				t.Fatalf("the crash-leftover file was changed: %v -> %v", keys(before), keys(after))
			}
		})
	}
	junk := filepath.Join(t.TempDir(), "tasks.db")
	os.WriteFile(junk, []byte("not a database"), 0o600)
	if _, err := Open(junk); !errors.Is(err, ErrNotLedger) || !strings.Contains(err.Error(), "not a SQLite file") {
		t.Fatalf("open junk = %v", err)
	}
}

// snapshot reads every file in dir, so a change to the database or a new
// journal file shows.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func keys(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, fmt.Sprintf("%s:%d", k, len(v)))
	}
	return out
}

func TestFailedMigrationStepRollsBack(t *testing.T) {
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	saved := steps
	defer func() { steps = saved }()
	// The step's first statement succeeds, its second fails.
	steps = append(append([]migration{}, saved...), migration{sql: `CREATE TABLE added(id TEXT); CREATE TABLE settings(id TEXT);`})
	if _, err := Open(path); err == nil {
		t.Fatal("conflicting migration succeeded")
	}
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, added int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != floor+len(saved) {
		t.Fatal(version, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='added'`).Scan(&added); err != nil || added != 0 {
		t.Fatal("partial migration step committed", added, err)
	}
	if _, err := db.Exec(`BEGIN; ROLLBACK;`); err != nil {
		t.Fatal(err)
	}
}

// A synthetic step rebuilds a parent table, with a check and a note. The
// check refuses before anything changes, and a rebuild that breaks a
// reference rolls back. Then every row stays, the note is given once, and
// foreign keys hold on that connection.
func TestStepRebuildsWithItsCheckAndNote(t *testing.T) {
	path := freshPath(t)
	saved := steps
	defer func() { steps = saved }()
	made := append(append([]migration{}, saved...), migration{sql: `CREATE TABLE syn_parent(id TEXT PRIMARY KEY);
CREATE TABLE syn_child(parent TEXT NOT NULL REFERENCES syn_parent(id));
INSERT INTO syn_parent(id) VALUES('a'),('b'); INSERT INTO syn_child(parent) VALUES('a'),('b');`})
	steps = made
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	at := ledgerVersion()
	step := func(rows string) migration {
		return migration{
			check: func(ctx context.Context, tx *sql.Tx) error {
				var n int
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM syn_child`).Scan(&n); err != nil {
					return err
				}
				if n > 2 {
					return fmt.Errorf("%d children", n)
				}
				_, err := tx.ExecContext(ctx, `CREATE TEMP TABLE syn_values(id TEXT PRIMARY KEY, extra INTEGER); INSERT INTO syn_values(id,extra) VALUES('a',1),('b',2)`)
				return err
			},
			sql: `CREATE TABLE syn_parent_new(id TEXT PRIMARY KEY, extra INTEGER NOT NULL);
INSERT INTO syn_parent_new(id,extra) SELECT p.id,v.extra FROM syn_parent p JOIN temp.syn_values v ON v.id=p.id` + rows + `;
DROP TABLE temp.syn_values; DROP TABLE syn_parent; ALTER TABLE syn_parent_new RENAME TO syn_parent;`,
			note: func(ctx context.Context, tx *sql.Tx) (string, error) {
				var n int
				err := tx.QueryRowContext(ctx, `SELECT count(*) FROM syn_parent`).Scan(&n)
				return fmt.Sprintf("%d parents", n), err
			}}
	}
	unchanged := func(want string) {
		t.Helper()
		if s, err := Open(path); err == nil || !strings.Contains(err.Error(), want) {
			if s != nil {
				s.Close()
			}
			t.Fatalf("open = %v, want %q", err, want)
		}
		db, err := openDB(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var version, parents, extra int
		if err := db.QueryRow(`SELECT (SELECT user_version FROM pragma_user_version),(SELECT count(*) FROM syn_parent),
(SELECT count(*) FROM pragma_table_info('syn_parent') WHERE name='extra')`).Scan(&version, &parents, &extra); err != nil || version != at || parents != 2 || extra != 0 {
			t.Fatalf("after the refusal: version %d, %d parents, extra %d, %v", version, parents, extra, err)
		}
	}
	change := func(q string) {
		t.Helper()
		db, err := openDB(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	steps = append(append([]migration{}, made...), step(` WHERE p.id='a'`))
	unchanged("foreign key check failed")
	steps = append(append([]migration{}, made...), step(""))
	change(`INSERT INTO syn_child(parent) VALUES('a')`)
	unchanged("3 children")
	change(`DELETE FROM syn_child WHERE rowid=3`)
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if notes := s.MigrationNotes(); len(notes) != 1 || notes[0] != fmt.Sprintf("ledger step %d: 2 parents", at+1) {
		t.Fatalf("notes = %q", notes)
	}
	var sum int
	if err := s.db.QueryRow(`SELECT sum(extra) FROM syn_child c JOIN syn_parent p ON p.id=c.parent`).Scan(&sum); err != nil || sum != 3 {
		t.Fatal(sum, err)
	}
	if _, err := s.write(`INSERT INTO syn_child(parent) VALUES('none')`); err == nil {
		t.Fatal("foreign keys are off after the rebuild")
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if notes := s.MigrationNotes(); len(notes) != 0 {
		t.Fatalf("notes of an open that ran no step = %q", notes)
	}
}

func TestOpenRejectsNewerSchema(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.write(`PRAGMA user_version=999`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "unsupported database version") {
		t.Fatal(err)
	}
}

func TestEveryConnectionGetsDurabilitySettings(t *testing.T) {
	t.Parallel()
	if _, err := Open(filepath.Join(t.TempDir(), "tasks.db") + "?_pragma=journal_mode(DELETE)"); err == nil {
		t.Fatal("DSN injection through the store path was accepted")
	}
	for _, tc := range []struct {
		name string
		open func(string) (*sql.DB, error)
	}{{"store", openDB}, {"fixture", testenv.OpenLedger}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tasks.db")
			if _, err := tc.open(path + "?_pragma=journal_mode(DELETE)"); err == nil {
				t.Fatal("DSN injection through the path was accepted")
			}
			db, err := tc.open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(2)
			ctx := context.Background()
			var conns []*sql.Conn
			for range 2 {
				c, err := db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				conns = append(conns, c)
			}
			for _, conn := range conns {
				got := map[string]string{}
				for _, pragma := range []string{"foreign_keys", "synchronous", "busy_timeout", "journal_mode", "secure_delete", "journal_size_limit"} {
					var value string
					if err := conn.QueryRowContext(ctx, `PRAGMA `+pragma).Scan(&value); err != nil {
						t.Fatal(err)
					}
					got[pragma] = value
				}
				if want := map[string]string{"foreign_keys": "1", "synchronous": "2", "busy_timeout": "5000", "journal_mode": "wal", "secure_delete": "1",
					"journal_size_limit": strconv.Itoa(ledgerdb.WALLimit)}; !reflect.DeepEqual(got, want) {
					t.Fatal(got)
				}
			}
		})
	}
}

// Checked after a fresh ledger's migration and after a floor ledger's, on
// that connection (the store's only one, never closed since).
func TestMigrationLeavesItsConnectionReady(t *testing.T) {
	t.Parallel()
	scratch := filepath.Join(t.TempDir(), "tasks.db")
	old := filepath.Join(t.TempDir(), "tasks.db")
	atFloor(t, old).Close()
	for _, path := range []string{scratch, old} {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		got := map[string]string{}
		for _, pragma := range []string{"foreign_keys", "synchronous", "busy_timeout", "journal_mode"} {
			var value string
			if err := s.db.QueryRow(`PRAGMA ` + pragma).Scan(&value); err != nil {
				t.Fatal(err)
			}
			got[pragma] = value
		}
		temp := tempObjects(t, s.writes)
		reopened, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		want := tempObjects(t, reopened.writes)
		reopened.Close()
		st := s.writes.Stats()
		if st.OpenConnections != 1 || st.MaxIdleClosed+st.MaxIdleTimeClosed+st.MaxLifetimeClosed != 0 {
			t.Fatalf("not the migrating connection: %+v", st)
		}
		if want := map[string]string{"foreign_keys": "1", "synchronous": "2", "busy_timeout": "5000", "journal_mode": "wal"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s after migration: %v", path, got)
		}
		if len(want) == 0 || !reflect.DeepEqual(temp, want) {
			t.Fatalf("%s after migration: temporary objects %v, reopened %v", path, temp, want)
		}
	}
}

// tempObjects lists the temporary objects of the store's connection.
func tempObjects(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT type||' '||name FROM sqlite_temp_master ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Pin two connections so database/sql cannot queue the contender in Go. Its
// test-local zero busy timeout exposes the lock directly, without requiring a
// scheduler or writer to make progress inside the production 5 s budget.
func TestImmediateTransactionsSerializeWriters(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "transactions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	ctx := context.Background()
	first, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := first.ExecContext(ctx, `CREATE TABLE tx_probe(value INTEGER NOT NULL); INSERT INTO tx_probe VALUES(0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := second.ExecContext(ctx, `PRAGMA busy_timeout=0`); err != nil {
		t.Fatal(err)
	}

	writer, err := first.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	// No query has run in writer. DEFERRED would let this BEGIN succeed.
	contender, err := second.BeginTx(ctx, nil)
	if err == nil {
		contender.Rollback()
		t.Fatal("another writer began before the first transaction's first read")
	}
	var busy interface{ Code() int }
	if !errors.As(err, &busy) || busy.Code() != 5 { // SQLITE_BUSY, not a stale read snapshot.
		t.Fatalf("contender BEGIN: want SQLITE_BUSY (5), got %v", err)
	}
	var value int
	if err := writer.QueryRowContext(ctx, `SELECT value FROM tx_probe`).Scan(&value); err != nil || value != 0 {
		t.Fatal(value, err)
	}
	if _, err := writer.ExecContext(ctx, `UPDATE tx_probe SET value=value+1`); err != nil {
		t.Fatal(err)
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}

	// A later writer must read the committed value before updating it.
	contender, err = second.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer contender.Rollback()
	if err := contender.QueryRowContext(ctx, `SELECT value FROM tx_probe`).Scan(&value); err != nil || value != 1 {
		t.Fatal(value, err)
	}
	if _, err := contender.ExecContext(ctx, `UPDATE tx_probe SET value=value+1`); err != nil {
		t.Fatal(err)
	}
	if err := contender.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := first.QueryRowContext(ctx, `SELECT value FROM tx_probe`).Scan(&value); err != nil || value != 2 {
		t.Fatal(value, err)
	}
}

// The schema itself rejects states the code must never write.
// Each case is one write with one parameter. Every good value is taken (and
// rolled back), so the row, its parents and its other columns are valid; a
// bad value then breaks only the constraint that the error names.
func TestSchemaConstraints(t *testing.T) {
	t.Parallel()
	f := newScratchFixture(t)
	at, machine := "2026-11-01T00:00:00.000000000Z", "mch_"+strings.Repeat("b", 32)
	epoch, hash := "hep_"+strings.Repeat("e", 32), strings.Repeat("d", 64)
	f.delegate("k1", "work") // open, submitted
	f.closedWith("k2", 1)
	if _, err := f.s.write(`
INSERT INTO devices(id,name,created_at,used_at) VALUES('dev_enrolled','first','T','T'),('dev_free0000','second','T','T');
INSERT INTO enrollments(code_hash,name,created_at,expires_at,used_at,device_id) VALUES(?1,'first','T','T','T','dev_enrolled');
INSERT INTO machines(pairing_id,name,machine_id,address,pin,fingerprint,code_hash,state,accepted_epoch,created_at,updated_at)
VALUES('pai_00001','b',?2,'127.0.0.1:1',?1,?1,?1,'active',?3,'T','T');
INSERT INTO forwards(id,pairing_id,machine_id,originator,request_key,kind,digest,epoch,state,task_id,created_at,updated_at) VALUES
('fwd_'||substr(?1,1,32),'pai_00001',?2,'o','k1','delegate',?1,?3,'unknown',NULL,'T','T'),
('fwd_'||substr(?1,1,31)||'e','pai_00001',?2,'o','k2','message',?1,?3,'sending','tsk_x','T','T');
INSERT INTO usage_declarations(id,not_counted,includes,model_unknown,as_observed,created_at) VALUES(1,'[]','[]','[]',1,'T');
INSERT INTO usage_series(session,harness,role,created_at) VALUES('claude:s1','claude','r','T');`, hash, machine, epoch); err != nil {
		t.Fatal(err)
	}
	const foreign = "FOREIGN KEY constraint failed"
	const (
		setSeq      = `UPDATE devices SET push_seq=?`
		setTyped    = `UPDATE machines SET typed_addresses=?`
		sendRequest = `UPDATE forwards SET request='{"text":"x"}',state=? WHERE kind='message'`
		addPush     = `INSERT INTO pushes(device_id,item,kind,state,created_at,updated_at,next_at,since) `
		addItem     = `INSERT INTO usage_items(session,key,state,received_at,origin,partial,declaration) `
		addTurn     = `INSERT INTO usage_turns(session_id,seq,host_turn,ended_at,state,partial,declaration) `
	)
	partials := []any{"", harness.PartialSubagents, harness.PartialNestedCalls}
	for _, c := range []struct {
		write     string
		good, bad []any
		want      string // in the error
	}{
		// Tasks.
		{`UPDATE tasks SET state='input-required',reason=?`, []any{"no-report"}, []any{nil}, "(state='input-required') = (reason IS NOT NULL)"},
		{`UPDATE tasks SET state='working',reason=?`, []any{nil}, []any{"no-report"}, "(state='input-required') = (reason IS NOT NULL)"},
		{`UPDATE tasks SET state='input-required',reason=?`, []any{"question"}, []any{"idle"}, "reason IN ("},
		{`UPDATE tasks SET reason=NULL,state=?`, []any{"working"}, []any{"queued"}, "state IN ("},
		{`UPDATE tasks SET current_attempt=?`, []any{nil}, []any{"att_missing"}, foreign},
		// Contexts: a close or a cut has its time, and a cut its rule.
		{`UPDATE contexts SET closed_at=? WHERE closed=1`, []any{at}, []any{nil}, "(closed=0) = (closed_at IS NULL)"},
		{`UPDATE contexts SET closed_at=? WHERE closed=0`, []any{nil}, []any{at}, "(closed=0) = (closed_at IS NULL)"},
		{`UPDATE contexts SET activity_deleted_at='T',activity_deleted_by=?`, []any{"period", "budget"}, []any{nil}, "(activity_deleted_at IS NULL) = "},
		{`UPDATE contexts SET activity_deleted_at=NULL,activity_deleted_by=?`, []any{nil}, []any{"period"}, "(activity_deleted_at IS NULL) = "},
		// Sessions and attempts.
		{`UPDATE sessions SET retired_at=? WHERE state='open'`, []any{nil}, []any{at}, "retired_at IS NULL OR state='closed'"},
		{`UPDATE sessions SET cleanup=? WHERE state='open'`, []any{""}, []any{"kept"}, "cleanup='' OR state<>'open'"},
		{`UPDATE attempts SET tools_failed=?`, []any{0, 3}, []any{-1}, "tools_failed>=0"},
		// Devices, their enrollments and their pushes.
		{setSeq, []any{0, MaxPushSeq}, []any{-1, MaxPushSeq + 1}, "push_seq BETWEEN 0 AND 9007199254740992"},
		{setSeq, []any{0}, []any{nil}, "NOT NULL constraint failed: devices.push_seq"},
		{`UPDATE devices SET push_env=?`, []any{nil, "production", "sandbox"}, []any{"staging"}, "push_env IN ("},
		{`UPDATE devices SET push_token=?`, []any{nil, strings.Repeat("a", 64)}, []any{"short"}, "length(push_token) BETWEEN 64 AND 400"},
		{`UPDATE devices SET activity_env=?`, []any{nil, "production", "sandbox"}, []any{"staging"}, "activity_env IN ("},
		{`UPDATE devices SET activity_token=?`, []any{nil, strings.Repeat("a", 64)}, []any{"short"}, "length(activity_token) BETWEEN 64 AND 400"},
		{`UPDATE devices SET activity_id=?`, []any{nil, "a"}, []any{"", strings.Repeat("a", 65)}, "length(activity_id) BETWEEN 1 AND 64"},
		{`UPDATE enrollments SET device_id=?`, []any{"dev_free0000"}, []any{"dev_missing0"}, foreign},
		{`DELETE FROM devices WHERE id=?`, []any{"dev_free0000"}, []any{"dev_enrolled"}, foreign},
		{addPush + `VALUES('dev_free0000','a','approval',?,'T','T','T','T')`, []any{"queued"}, []any{"sending"}, "state IN ("},
		{addPush + `VALUES(?,'a','approval','queued','T','T','T','T')`, []any{"dev_free0000"}, []any{"dev_missing0"}, foreign},
		// Forwards: only a send or message queues, and only a message that
		// is queued or sending holds its request.
		{`UPDATE forwards SET state=? WHERE kind='delegate'`, []any{"sending", "unknown"}, []any{"queued"}, "state<>'queued' OR kind IN ("},
		{sendRequest, []any{"queued", "sending"}, []any{"unknown", "committed", "refused"}, "request='' OR (kind='message' AND state IN ("},
		{`UPDATE forwards SET state='sending',request=? WHERE kind='delegate'`, []any{""}, []any{"{}"}, "request='' OR (kind='message' AND state IN ("},
		// Typed addresses: at most 8, in 4096 bytes.
		{setTyped, []any{`[1,2,3,4,5,6,7,8]`, strings.Repeat(" ", 4094) + "[]"}, []any{`[1,2,3,4,5,6,7,8,9]`, strings.Repeat(" ", 4095) + "[]"}, "json_array_length(typed_addresses)<=8"},
		// Usage.
		{`UPDATE usage_capture SET id=?`, []any{1}, []any{2}, "id=1"}, // one capture start
		{addItem + `VALUES('claude:s1','k','recorded','T','spool',?,1)`, partials, []any{"advisor"}, "partial IN ("},
		{addTurn + `VALUES('ses_1',0,0,'T','reported',?,1)`, partials, []any{"advisor"}, "partial IN ("},
		{addItem + `VALUES('claude:s1','k','recorded','T','spool','',?)`, []any{1, nil}, []any{99}, foreign},
		{addTurn + `VALUES('ses_1',0,0,'T','reported','',?)`, []any{1, nil}, []any{99}, foreign},
	} {
		run := func(v any) error {
			t.Helper()
			tx, err := f.s.unlocked().Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			r, err := tx.Exec(c.write, v)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err != nil || n == 0 {
				t.Errorf("%s: no row to write (%v)", c.write, err)
			}
			return nil
		}
		for _, v := range c.good {
			if err := run(v); err != nil {
				t.Errorf("%s with %.40s: %v", c.write, fmt.Sprint(v), err)
			}
		}
		for _, v := range c.bad {
			if err := run(v); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s with %.40s: %v, want %q", c.write, fmt.Sprint(v), err, c.want)
			}
		}
	}
	var app int
	if err := f.s.db.QueryRow(`PRAGMA application_id`).Scan(&app); err != nil || app != applicationID {
		t.Fatal("baseline application id", app, err)
	}
}

// A baseline ledger left by a crash, whose main-file header still lags its
// WAL, is recognized on the copy and opens with its data.
func TestCrashLeftoverBaselineLedgerOpens(t *testing.T) {
	t.Parallel()
	live := filepath.Join(t.TempDir(), "tasks.db")
	s, err := Open(live)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.write(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	d, _, err := s.Delegate(context.Background(), Delegate{Originator: "o", Key: "k", Profile: "fake", Brief: "b", Cwd: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(live + suffix)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, "tasks.db"+suffix), b, 0o600)
	}
	header, _ := os.ReadFile(filepath.Join(dir, "tasks.db"))
	if len(header) >= 72 && header[68]|header[69]|header[70]|header[71] != 0 {
		t.Skip("the main file was checkpointed; the lagging-header case did not arise")
	}
	reopened, err := Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Get(context.Background(), d.ID); err != nil || got.ID != d.ID {
		t.Fatal(got, err)
	}
}

func TestNewLedgerStartsAtTheBaseline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := atFloor(t, filepath.Join(dir, "floor.db"))
	defer db.Close()
	var app, version, settings int
	var machine, epoch, since string
	if err := db.QueryRow(`SELECT (SELECT application_id FROM pragma_application_id),(SELECT user_version FROM pragma_user_version),
(SELECT count(*) FROM settings WHERE id=1 AND revision=0 AND body='{}'),machine_id,history_epoch,(SELECT since FROM usage_capture) FROM federation WHERE id=1`).Scan(&app, &version, &settings, &machine, &epoch, &since); err != nil {
		t.Fatal(err)
	}
	if app != applicationID || version != floor || settings != 1 || !strings.HasPrefix(machine, "mch_") || !strings.HasPrefix(epoch, "hep_") {
		t.Fatal(app, version, settings, machine, epoch)
	}
	// Usage is captured from the ledger's creation.
	if made, err := time.Parse(TimeLayout, since); err != nil || len(since) != len(TimeLayout) || time.Since(made) < 0 || time.Since(made) > time.Hour {
		t.Fatalf("usage capture starts at %q: %v", since, err)
	}
	s, err := Open(filepath.Join(dir, "new.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != ledgerVersion() {
		t.Fatal(version, err)
	}
}

// A ledger at the floor with a conflict record: its own copy of the
// winning entry goes, and the record reads as before.
func TestConflictCopiesStep(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	other := "mch_" + strings.Repeat("b", 32)
	_, err := db.Exec(`INSERT INTO owner_entries(key,value,wall,count,machine_id) VALUES('relayURL','"wss://theirs"',5,0,?);
INSERT INTO owner_conflicts(key,mine,theirs,machine_id,at) VALUES('relayURL','"wss://mine"','"wss://theirs"',?,'2026-12-01T00:00:00.000000000Z')`, other, other)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.OwnerConflicts(context.Background())
	if err != nil || len(got) != 1 || string(got[0].Mine) != `"wss://mine"` || string(got[0].Theirs) != `"wss://theirs"` || got[0].Machine != other || got[0].At != "2026-12-01T00:00:00.000000000Z" {
		t.Fatalf("conflicts = %+v %v", got, err)
	}
	var columns string
	if err := s.db.QueryRow(`SELECT group_concat(name, ',') FROM pragma_table_info('owner_conflicts')`).Scan(&columns); err != nil || columns != "key,mine,at" {
		t.Fatalf("columns = %s %v", columns, err)
	}
}

// A ledger at step 122: the entries of each session take the order of their
// last update, equal ones that of their rows; a joined handle and an
// executor take none. The next registration goes after them.
func TestRegistrationStep(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for at := floor; at < 122; at++ {
		if _, err := migrateTo(t.Context(), conn, at+1); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close()
	_, err = db.Exec(`INSERT INTO agents(handle,kind,harness,surface,native_key,originator,state,created_at,updated_at) VALUES
('a-cli','session','claude','cli','a','claude:a','active','2026-12-01T00:00:00.000000000Z','2026-12-03T00:00:00.000000000Z'),
('b-cli','session','claude','cli','b','claude:b','active','2026-12-01T00:00:00.000000000Z','2026-12-01T00:00:00.000000000Z'),
('a-web','session','claude','web','a','claude:a','gone','2026-12-02T00:00:00.000000000Z','2026-12-02T00:00:00.000000000Z'),
('b-web','session','claude','web','b','claude:b','active','2026-12-01T00:00:00.000000000Z','2026-12-01T00:00:00.000000000Z'),
('joined','joined','desk','app','c/k','joined:joined','active','2026-12-01T00:00:00.000000000Z','2026-12-01T00:00:00.000000000Z'),
('worker','executor','claude','','ctx_1',NULL,'active','2026-12-01T00:00:00.000000000Z','2026-12-01T00:00:00.000000000Z')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	order := func(want string) {
		t.Helper()
		var got string
		if err := s.db.QueryRow(`SELECT group_concat(handle||' '||registered, ', ') FROM (SELECT * FROM agents ORDER BY handle)`).Scan(&got); err != nil || got != want {
			t.Fatalf("order = %s %v, want %s", got, err, want)
		}
	}
	order("a-cli 2, a-web 1, b-cli 1, b-web 2, joined 0, worker 0")
	if a, err := s.CurrentAgent(t.Context(), "joined:joined"); err != nil || a == nil || a.Handle != "joined" {
		t.Fatal(a, err)
	}
	if _, err := s.RegisterAgent(t.Context(), AgentRegistration{Harness: "claude", Surface: "web", NativeKey: "a"}); err != nil {
		t.Fatal(err)
	}
	order("a-cli 2, a-web 3, b-cli 1, b-web 2, joined 0, worker 0")
}

func TestOpenExistingRefusesAnEmptyDatabase(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"DELETE", "WAL"} {
		path := filepath.Join(t.TempDir(), "empty.db")
		db, err := testenv.OpenLedger(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`PRAGMA journal_mode=` + mode); err != nil {
			t.Fatal(err)
		}
		db.Close()
		before := snapshot(t, filepath.Dir(path))
		if s, err := OpenExisting(path); !errors.Is(err, ErrNotLedger) || !strings.Contains(err.Error(), "is not a Cuejack ledger") {
			if s != nil {
				s.Close()
			}
			t.Fatalf("%s: OpenExisting = %v", mode, err)
		}
		if after := snapshot(t, filepath.Dir(path)); !reflect.DeepEqual(before, after) {
			t.Fatalf("%s: the file was changed: %v -> %v", mode, keys(before), keys(after))
		}
	}
}

// A hot rollback journal holds the version the crash did not commit: a
// ledger committed below the floor is refused, and one committed at the
// current step opens, through Open and OpenExisting.
func TestHotJournalIsJudgedByItsCommittedState(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		committed, uncommitted int
	}{"older ledger": {floor - 1, ledgerVersion()}, "good ledger": {ledgerVersion(), floor - 1}} {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s existing=%v", name, existing), func(t *testing.T) {
				src := freshPath(t)
				db, err := testenv.OpenLedger(src)
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, c.committed))
				db.Close()
				if err != nil {
					t.Fatal(err)
				}
				dir := t.TempDir()
				path := filepath.Join(dir, "tasks.db")
				testenv.HotJournal(t, src, path, fmt.Sprintf(`PRAGMA user_version=%d`, c.uncommitted))
				before := snapshot(t, dir)
				open := Open
				if existing {
					open = OpenExisting
				}
				s, err := open(path)
				if c.committed < floor {
					if s != nil {
						s.Close()
					}
					if !errors.Is(err, ErrNotLedger) || !strings.Contains(err.Error(), "older Cuejack") {
						t.Fatalf("open = %v", err)
					}
					if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
						t.Fatalf("the refused ledger was changed: %v -> %v", keys(before), keys(after))
					}
					return
				}
				if err != nil {
					t.Fatalf("a good ledger was refused: %v", err)
				}
				defer s.Close()
				var version, filler int
				if err := s.db.QueryRow(`SELECT (SELECT user_version FROM pragma_user_version),(SELECT count(*) FROM sqlite_master WHERE name='hot_filler')`).Scan(&version, &filler); err != nil || version != ledgerVersion() || filler != 0 {
					t.Fatalf("not the committed state: version=%d filler=%d %v", version, filler, err)
				}
			})
		}
	}
}

// In a WAL behind the current version's header (the header alone would pass)
// and in rollback mode.
func TestFutureVersionIsRefusedWithoutAWrite(t *testing.T) {
	t.Parallel()
	future := ledgerVersion() + 1
	for _, mode := range []string{"wal-behind-header", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "tasks.db")
			live := filepath.Join(t.TempDir(), "live.db")
			s, err := Open(live)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			db, err := testenv.OpenLedger(live)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if mode == "rollback" {
				if _, err := db.Exec(fmt.Sprintf(`PRAGMA journal_mode=DELETE; PRAGMA user_version=%d`, future)); err != nil {
					t.Fatal(err)
				}
				db.Close()
			} else if _, err := db.Exec(fmt.Sprintf(`PRAGMA wal_autocheckpoint=0; PRAGMA user_version=%d`, future)); err != nil {
				t.Fatal(err)
			}
			// The files as they are now (a crash state for the WAL).
			for _, suffix := range []string{"", "-wal", "-shm"} {
				if b, err := os.ReadFile(live + suffix); err == nil {
					os.WriteFile(path+suffix, b, 0o600)
				}
			}
			before := snapshot(t, dir)
			header := before["tasks.db"][60:64]
			if mode == "wal-behind-header" && (len(before["tasks.db-wal"]) == 0 || header != string([]byte{0, 0, 0, byte(ledgerVersion())})) {
				t.Fatalf("fixture: %v header %x", keys(before), header)
			}
			for _, open := range []func(string) (*Store, error){Open, OpenExisting} {
				if s, err := open(path); !errors.Is(err, ErrNotLedger) || !strings.Contains(err.Error(), fmt.Sprintf("unsupported database version %d", future)) {
					if s != nil {
						s.Close()
					}
					t.Fatalf("open = %v", err)
				}
				if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
					t.Fatalf("the refused ledger was changed: %v -> %v", keys(before), keys(after))
				}
			}
		})
	}
}

// With no temporary directory to copy into, it still opens.
func TestCleanLedgerOpensWithoutACopy(t *testing.T) {
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	for _, suffix := range Sidecars {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a closed ledger kept %s", suffix)
		}
	}
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	if err := preflight(path, false); err == nil {
		t.Fatal("the preflight copied without a temporary directory")
	}
	s, err = Open(path)
	if err != nil {
		t.Fatalf("a clean ledger needed the preflight: %v", err)
	}
	s.Close()
}

func TestWALFileIsCutBackToItsLimit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	size := func() int64 {
		info, err := os.Stat(path + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	if _, err := db.Exec(`CREATE TABLE big(x BLOB); INSERT INTO big VALUES(zeroblob(?))`, 2*ledgerdb.WALLimit); err != nil {
		t.Fatal(err)
	}
	if grown := size(); grown <= ledgerdb.WALLimit {
		t.Fatalf("the log is %d bytes after a transaction of twice the limit", grown)
	}
	// The commit above passed 1000 pages, so it ran a checkpoint; the next
	// write starts the log again and cuts the file.
	if _, err := db.Exec(`INSERT INTO big VALUES(x'00')`); err != nil {
		t.Fatal(err)
	}
	if now := size(); now > ledgerdb.WALLimit {
		t.Fatalf("the log is %d bytes after the next write, over the limit of %d", now, ledgerdb.WALLimit)
	}
}

// An upgrade over several steps that fails at its last one leaves the ledger and
// its backup at the step of the build before, and the retry keeps that backup.
func TestCutUpgradeKeepsTheFirstLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	defer db.Close()
	backups := filepath.Join(t.TempDir(), "backups")
	saved := steps
	defer func() { steps = saved }()
	steps = append(append([]migration{}, saved...), migration{sql: `CREATE TABLE settings(id TEXT)`})
	step := func(db *sql.DB) (n int) {
		t.Helper()
		if err := db.QueryRow(`PRAGMA user_version`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := OpenKeeping(path, backups); err == nil || step(db) != floor {
		t.Fatalf("the cut upgrade: step %d, %v", step(db), err)
	}
	steps = saved
	s, err := OpenKeeping(path, backups)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	entries, err := os.ReadDir(backups)
	if err != nil || len(entries) != 1 || entries[0].Name() != fmt.Sprintf("step-%d.db", floor) || step(db) != ledgerVersion() {
		t.Fatalf("after the retry: %v %v, step %d", entries, err, step(db))
	}
}

// A migration keeps the ledger from before it, alone, and a copy of a ledger
// that a store has open has what was committed.
func TestOpenKeepingKeepsTheLedgerFromBefore(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE marker(x)`); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"step-7.db", "step-7 copy.db", "pre-old.db", "mine.txt"} {
		if err := os.WriteFile(filepath.Join(backups, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	copied := filepath.Join(t.TempDir(), "copy.db")
	if err := Copy(path, copied); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second open migrates nothing and keeps it
		s, err := OpenKeeping(path, backups)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	kept := filepath.Join(backups, fmt.Sprintf("step-%d.db", floor))
	entries, _ := os.ReadDir(backups)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"mine.txt", "pre-old.db", filepath.Base(kept), "step-7 copy.db"}; !slices.Equal(names, want) {
		t.Fatalf("backups %q, want %q", names, want)
	}
	for _, p := range []string{copied, kept} {
		db, err := testenv.OpenLedger(p)
		if err != nil {
			t.Fatal(err)
		}
		var version, markers int
		if err := errors.Join(db.QueryRow(`PRAGMA user_version`).Scan(&version), db.QueryRow(`SELECT count(*) FROM marker`).Scan(&markers), db.Close()); err != nil || version != floor {
			t.Fatalf("%s: step %d %v", p, version, err)
		}
	}
}
