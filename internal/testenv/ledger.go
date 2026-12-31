package testenv

import (
	"bytes"
	"database/sql"
	"os"
	"testing"

	"github.com/cuejack/cuejack/internal/ledgerdb"
	_ "modernc.org/sqlite"
)

// OpenLedger opens a raw fixture connection with the store's DSN policy.
// It does not migrate the file or install the store's wake triggers.
// The caller closes the connection.
func OpenLedger(path string) (*sql.DB, error) { return openLedger(path, false) }

// OpenLedgerReadOnly applies the same policy but refuses writes.
func OpenLedgerReadOnly(path string) (*sql.DB, error) { return openLedger(path, true) }

func openLedger(path string, readOnly bool) (*sql.DB, error) {
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		return nil, err
	}
	if readOnly {
		// SQLite applies mode=ro only to a file URI.
		dsn = "file:" + dsn + "&mode=ro"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// CopyLedger writes a copy of a migrated-ledger template to path and gives
// it its own machine id and history epoch, made as the identity step of the
// migrations makes them. So each copy is a distinct machine, as each fresh
// ledger is, and the ledgers of one test can pair.
func (tp *Template) CopyLedger(t testing.TB, path string) {
	t.Helper()
	tp.Copy(t, path)
	db, err := OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	res, err := db.Exec(`UPDATE federation SET machine_id='mch_'||lower(hex(randomblob(16))),
history_epoch='hep_'||lower(hex(randomblob(16))) WHERE id=1`)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("identity rows: %d %v", n, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// HotJournal writes to dst a copy of the SQLite database at src with a
// hot rollback journal, as a writer that crashed in a transaction leaves
// it. It puts src in rollback-journal mode, runs uncommitted in a
// transaction with a page cache of a few pages, so changed pages spill
// into the main file before the commit, and copies the database and its
// -journal while the transaction is open; then it rolls back, so src keeps
// its committed state. It fails unless the copied journal starts with
// SQLite's journal magic and the copied main file differs from src.
func HotJournal(t testing.TB, src, dst, uncommitted string) {
	t.Helper()
	db, err := OpenLedger(src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=DELETE; PRAGMA cache_size=4`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// The filler pushes the changed pages out of the small cache.
	if _, err := tx.Exec(uncommitted + `;
CREATE TABLE hot_filler(x BLOB);
WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<400) INSERT INTO hot_filler SELECT randomblob(4000) FROM n`); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-journal"} {
		b, err := os.ReadFile(src + suffix)
		if err != nil {
			t.Fatal(suffix, err)
		}
		if err := os.WriteFile(dst+suffix, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	journal, _ := os.ReadFile(dst + "-journal")
	if !bytes.HasPrefix(journal, []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}) {
		t.Fatal("the copied journal is not a hot journal")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	committed, _ := os.ReadFile(src)
	torn, _ := os.ReadFile(dst)
	if bytes.Equal(committed, torn) {
		t.Fatal("no uncommitted page reached the main file")
	}
}

// UnknownCleanup makes the cleanup facts of every session at path unknown
// where its journal was imported, as a ledger holds them for a session
// that a Cuejack without these facts recorded: a delete that ended without
// success is kept, its count of tries is NULL when the context asked for
// deletion, and so is harness_seen. harness_seen moves only forward, so
// its trigger is dropped for the write and made again.
func UnknownCleanup(t testing.TB, path string) {
	t.Helper()
	db, err := OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var forward string
	if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='trigger' AND name='sessions_harness_seen_forward'`).Scan(&forward); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`BEGIN IMMEDIATE; DROP TRIGGER sessions_harness_seen_forward;
UPDATE sessions SET cleanup=CASE cleanup WHEN 'pending' THEN 'kept' ELSE cleanup END, harness_seen=NULL,
  cleanup_tries=CASE WHEN cleanup IN ('pending','kept') AND (SELECT keep_session FROM contexts WHERE id=context_id) IS 0 THEN NULL ELSE 0 END
WHERE journal_cursor>0;
` + forward + `; COMMIT`); err != nil {
		t.Fatal(err)
	}
}
