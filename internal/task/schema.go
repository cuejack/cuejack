package task

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cuejack/cuejack/internal/ledgerdb"
)

// applicationID marks a Cuejack ledger ("CjB3").
const applicationID = 0x436a4233

// floor is the ledger version that the baseline creates. A ledger below it was
// made by an older Cuejack, which must open it first.
const floor = 120

func Open(path string) (*Store, error) { return open(path, false, "") }

// ErrNotLedger: a file is not a ledger that this Cuejack opens: not a
// Cuejack ledger, one below the floor, or, where an existing ledger must
// be given, a missing, empty or damaged file. Nothing in it is changed.
var ErrNotLedger = errors.New("not a ledger that this Cuejack opens")

// OpenKeeping opens as Open does. Before a migration it keeps the ledger as it is
// in the folder backups, as step-N.db; once the migration ended, only that one.
func OpenKeeping(path, backups string) (*Store, error) { return open(path, false, backups) }

// Copy writes the committed ledger at from into the new file to. It changes
// nothing at from, which a daemon may have open.
func Copy(from, to string) error {
	db, err := sql.Open(ledgerDriver, (&url.URL{Scheme: "file", Path: from, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	// The file at from is open read-only; the copy is the write.
	_, err = db.Exec(`PRAGMA query_only=OFF; VACUUM INTO ?`, to)
	return err
}

// keepBefore puts the ledger of a step below this build's into the folder
// backups and returns the file's name; "" when no migration comes.
func keepBefore(db *sql.DB, backups string) (string, error) {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || backups == "" || version == 0 || version == ledgerVersion() {
		return "", err
	}
	if err := os.MkdirAll(backups, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("step-%d.db", version)
	part := filepath.Join(backups, name+".part")
	if err := os.Remove(part); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if _, err := db.Exec(`VACUUM INTO ?`, part); err != nil {
		return "", err
	}
	f, err := os.OpenFile(part, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	if err := errors.Join(f.Chmod(0o600), f.Sync(), f.Close()); err != nil {
		return "", err
	}
	return name, os.Rename(part, filepath.Join(backups, name))
}

// ownBackup is a name that keepBefore gives.
var ownBackup = regexp.MustCompile(`^step-\d+\.db$`)

// keepOnly removes the backups that keepBefore made for earlier migrations.
func keepOnly(backups, name string) {
	all, _ := os.ReadDir(backups)
	for _, e := range all {
		if n := e.Name(); n != name && ownBackup.MatchString(n) {
			_ = os.Remove(filepath.Join(backups, n))
		}
	}
}

// OpenExisting opens a ledger that must already exist (a restore's backup): a
// missing or empty file, a file that Open refuses or one that fails SQLite's
// integrity check is ErrNotLedger, and nothing is created. Then it migrates as
// Open does.
func OpenExisting(path string) (*Store, error) { return open(path, true, "") }

func open(path string, existing bool, backups string) (*Store, error) {
	if existing {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("%w: %s is missing, empty or not a regular file", ErrNotLedger, path)
		}
	}
	if err := checkHeader(path, existing); err != nil {
		return nil, err
	}
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	if err := checkVersion(db, path, existing); err != nil {
		db.Close()
		return nil, err
	}
	if existing {
		if err := checkIntegrity(db, path); err != nil {
			db.Close()
			return nil, err
		}
	}
	kept, err := keepBefore(db, backups)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("the ledger stays as it is, because its backup in %s failed: %w", backups, err)
	}
	notes, err := migrate(context.Background(), db)
	if err != nil {
		db.Close()
		return nil, err
	}
	if kept != "" {
		keepOnly(backups, kept)
		notes = append(notes, "the ledger from before this build is kept: "+filepath.Join(backups, kept))
	}
	// The connection opened before the migration has no wake triggers yet.
	if _, err := db.Exec(wakeSchema()); err != nil {
		db.Close()
		return nil, err
	}
	s, err := newStore(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	s.notes = notes
	return s, nil
}

// newStore is a store on db with what each transaction runs prepared.
func newStore(db *sql.DB) (*Store, error) {
	drain, err := db.Prepare(drainQuery)
	if err != nil {
		return nil, err
	}
	changes, err := db.Prepare(changesQuery)
	return &Store{db: readerOf(db), writes: db, drain: drain, changes: changes}, err
}

func openDB(path string) (*sql.DB, error) {
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open(ledgerDriver, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		db.Close()
		return nil, err
	}
	if !strings.EqualFold(mode, "wal") {
		db.Close()
		return nil, fmt.Errorf("database journal mode is %q, not WAL", mode)
	}
	return db, nil
}

// checkHeader decides, without opening the database for writes, whether
// opening it is safe: opening applies the WAL setting, which rewrites a
// rollback-journal file, and recovers a leftover WAL or a hot journal into the
// main file. With nothing to recover the header is the committed version; any
// other SQLite file goes through the preflight first.
func checkHeader(path string, existing bool) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	h := make([]byte, 100)
	n, err := io.ReadFull(f, h)
	if n == 0 && errors.Is(err, io.EOF) && !existing {
		return nil
	}
	if err != nil || string(h[:16]) != "SQLite format 3\x00" {
		return fmt.Errorf("%w: %s is not a SQLite file; nothing was changed", ErrNotLedger, path)
	}
	app, version := binary.BigEndian.Uint32(h[68:72]), binary.BigEndian.Uint32(h[60:64])
	// Opening sets WAL: only a header already in WAL (read and write
	// versions 2) with no sidecar opens unchanged. A rollback-mode
	// header goes through the preflight, so a refusal leaves its bytes as
	// they were.
	wal := h[18] == 2 && h[19] == 2
	if app == applicationID && version >= floor && int(version) <= ledgerVersion() && wal && !hasSidecar(path) {
		return nil
	}
	return preflight(path, existing)
}

// Sidecars are the files SQLite keeps beside a ledger image: its WAL, its
// rollback journal and the WAL's shared memory. Every copy, move, retirement
// and check of a ledger takes them with it, or SQLite recovers one image from
// another's sidecar.
var Sidecars = []string{"-wal", "-journal", "-shm"}

// hasSidecar reports whether a sidecar of the image at path exists (or
// cannot be ruled out).
func hasSidecar(path string) bool {
	for _, suffix := range Sidecars {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// preflight copies the database and its sidecars into a private directory,
// opens the copy as the store does, so SQLite recovers the committed state
// there, and checks the ledger on it. The original files are only read. Its
// cost is one copy of the ledger.
func preflight(path string, existing bool) error {
	dir, err := os.MkdirTemp("", "cuejack-ledger-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	copyPath := filepath.Join(dir, "tasks.db")
	for _, suffix := range append([]string{""}, Sidecars...) {
		err := copyFile(path+suffix, copyPath+suffix)
		if errors.Is(err, os.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			return err
		}
	}
	db, err := openDB(copyPath)
	if err != nil {
		return fmt.Errorf("%s could not be checked (on a copy; nothing was changed): %w", path, err)
	}
	defer db.Close()
	return checkVersion(db, path, existing)
}

// copyFile copies the file from to the new file to.
func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// refuse is the error for a file that holds schema but is not a ledger at the
// floor or above.
func refuse(path string, app, version int) error {
	if app == applicationID {
		return fmt.Errorf("%w: %s was made by an older Cuejack (ledger step %d). This Cuejack opens ledger step %d and later. Open it first with a Cuejack release that upgrades it to step %d. Nothing was changed", ErrNotLedger, path, version, floor, floor)
	}
	return fmt.Errorf("%w: %s is not a Cuejack ledger (application_id %d, user_version %d). Nothing was changed. Move the file aside to start a new ledger", ErrNotLedger, path, app, version)
}

// checkVersion refuses any database that is not a ledger at the floor or
// above. An empty database is new and gets the baseline, except where an
// existing ledger must be given (a restore): then it is refused.
func checkVersion(db *sql.DB, path string, existing bool) error {
	var app, version, objects int
	if err := db.QueryRow(`PRAGMA application_id`).Scan(&app); err != nil {
		return err
	}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&objects); err != nil {
		return err
	}
	if app == applicationID && version > ledgerVersion() {
		return fmt.Errorf("%w: %s has ledger step %d, newer than this Cuejack (step %d): unsupported database version %d. Open it with the newer Cuejack. Nothing was changed", ErrNotLedger, path, version, ledgerVersion(), version)
	}
	if (app == applicationID && version >= floor) || (!existing && app == 0 && version == 0 && objects == 0) {
		return nil
	}
	return refuse(path, app, version)
}

// checkIntegrity refuses a restore's file that fails SQLite's integrity
// check.
func checkIntegrity(db *sql.DB, path string) error {
	var result string
	if err := db.QueryRow(`PRAGMA integrity_check(1)`).Scan(&result); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrNotLedger, path, err)
	}
	if result != "ok" {
		return fmt.Errorf("%w: %s fails the integrity check: %s", ErrNotLedger, path, result)
	}
	return nil
}

// ledgerVersion is the ledger version this Cuejack migrates to.
func ledgerVersion() int { return floor + len(steps) }

// LedgerStep is the ledger step this build brings a ledger to: a ledger
// below it is changed when this build opens it.
func LedgerStep() int { return ledgerVersion() }

// migrate brings a new database to the baseline and a ledger at the floor or
// above through the steps after it, all in one transaction with user_version: an
// upgrade that fails or is cut off leaves the ledger of the build before. It
// returns the notes of the steps it applied (migration.note), in order.
func migrate(ctx context.Context, db *sql.DB) ([]string, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return migrateTo(ctx, conn, ledgerVersion())
}

func migrateTo(ctx context.Context, conn *sql.Conn, target int) (notes []string, resultErr error) {
	var at int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&at); err != nil || at == target {
		return nil, err
	}
	// foreign_keys is per connection and changes only outside a transaction.
	// Foreign-key names stay while a rebuild replaces their parent tables.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return nil, err
	}
	defer func() {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`); err != nil && resultErr == nil {
			resultErr = err
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&at); err != nil {
		return nil, err
	}
	if at > target || at != 0 && at < floor {
		return nil, fmt.Errorf("unsupported database version %d", at)
	}
	for at != target {
		step := baselineStep
		if at == 0 {
			at = floor
		} else {
			step, at = steps[at-floor], at+1
		}
		note, err := step.apply(ctx, tx)
		if err != nil {
			return nil, fmt.Errorf("schema migration to version %d: %w", at, err)
		}
		if note != "" {
			notes = append(notes, fmt.Sprintf("ledger step %d: %s", at, note))
		}
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return nil, err
	}
	bad := rows.Next()
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if bad {
		return nil, fmt.Errorf("foreign key check failed")
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version=%d`, at)); err != nil {
		return nil, err
	}
	return notes, tx.Commit()
}

func (m migration) apply(ctx context.Context, tx *sql.Tx) (note string, _ error) {
	if m.check != nil {
		if err := m.check(ctx, tx); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, m.sql); err != nil || m.note == nil {
		return "", err
	}
	return m.note(ctx, tx)
}

// migration is one step. It runs with foreign keys off, so that it can rebuild a
// parent table; no cascade runs, and the references are checked before the commit.
type migration struct {
	sql string
	// check, when set, runs first in the transaction and refuses the step
	// before anything changes. It may write a TEMP table for sql to read;
	// sql drops it.
	check func(context.Context, *sql.Tx) error
	// note, when set, runs after sql in the same transaction and says what
	// the step changed; the daemon logs it at open.
	note func(context.Context, *sql.Tx) (string, error)
}

// baselineStep makes a new database a ledger at the floor.
var baselineStep = migration{sql: fmt.Sprintf(`PRAGMA application_id=%d;`, applicationID) + baseline}

// steps[n] upgrades user_version floor+n to floor+n+1. Never edit a
// released step.
var steps = []migration{
	{sql: conflictCopiesStep},   // step 121
	{sql: approvalEndsStep},     // step 122
	{sql: registrationStep},     // step 123
	{sql: relayRouteStep},       // step 124
	{sql: phoneConnectionsStep}, // step 125
	{sql: inputFilesStep},       // step 126
	{sql: grantToldStep},        // step 127
	{sql: messageSettingsStep},  // step 128
	{sql: adminMarkStep},        // step 129
}

// conflictCopiesStep drops the two copies of the winning entry that a
// conflict record held: a read takes them from the entry itself
// (OwnerConflicts).
const conflictCopiesStep = `
ALTER TABLE owner_conflicts DROP COLUMN theirs;
ALTER TABLE owner_conflicts DROP COLUMN machine_id;
`

// approvalEndsStep gives an approval its end: ended is the sequence of the
// event at which it stopped waiting for a decision, decided_role the agent
// that decided it. An approval that ended before this step has neither.
const approvalEndsStep = `
ALTER TABLE approvals ADD COLUMN ended INTEGER;
ALTER TABLE approvals ADD COLUMN decided_role TEXT;
CREATE INDEX approvals_ended ON approvals(ended) WHERE ended IS NOT NULL;
`

// registrationStep gives a session's roster entry its place among the
// registrations of its originator (currentAgentSQL); 0 is an entry that is
// always its binding's only one (a joined handle) or has none (an
// executor). The entries there are take the order of their last update, the
// one used before this step. The ledger did not record the order itself: a
// clock that went back, or an update that was no registration, keeps its
// wrong place until the next registration.
const registrationStep = `
ALTER TABLE agents ADD COLUMN registered INTEGER NOT NULL DEFAULT 0 CHECK(registered>=0);
UPDATE agents SET registered=(SELECT count(*) FROM agents b WHERE b.originator=agents.originator
  AND (b.updated_at,b.rowid)<=(agents.updated_at,agents.rowid)) WHERE kind='session';
DROP INDEX agents_originator;
CREATE INDEX agents_originator ON agents(originator, registered) WHERE originator IS NOT NULL;
`

// relayRouteStep drops this Mac's registered relay route and the generation
// of its ticket key from the settings: phones use the Mac's room.
const relayRouteStep = `
UPDATE settings SET body=json_remove(body, '$.relayRoute', '$.relayTicketGeneration');
`

// phoneConnectionsStep keeps the connection records that phones send: id is
// their order of arrival, start names a record among its device's.
const phoneConnectionsStep = `
CREATE TABLE phone_connections (
  id INTEGER PRIMARY KEY,
  device_id TEXT NOT NULL REFERENCES devices(id),
  start INTEGER NOT NULL CHECK(start>0),
  body TEXT NOT NULL CHECK(length(body) BETWEEN 2 AND 4096),
  UNIQUE(device_id, start)
);
`

// grantToldStep keeps when the other machine last learned that its machine grant
// is revoked; NULL while it did not. An older revocation is one it did not
// hear of, until its next call.
const grantToldStep = `
ALTER TABLE grants ADD COLUMN told_at TEXT;
`

// messageSettingsStep drops the settings that a message could carry: a
// message has only its text and files.
const messageSettingsStep = `
DROP TABLE message_settings;
`

// adminMarkStep gives a worktree's recorded identity the mark that Cuejack
// writes into its admin directory; ” is one recorded before this step, whose
// directory has no mark.
const adminMarkStep = `
ALTER TABLE workspaces ADD COLUMN admin_mark TEXT NOT NULL DEFAULT '' CHECK(length(admin_mark)<=64);
`

// inputFilesStep lets an owner input carry files: a use may be an input's,
// and an input with files may have no text. The rowids stay: inputs go in
// their order.
const inputFilesStep = `
CREATE TABLE file_uses_next (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE CHECK(length(id)=27 AND substr(id,1,3)='fu_'),
  sha256 TEXT NOT NULL CHECK(length(sha256)=64),
  size INTEGER NOT NULL CHECK(size BETWEEN 0 AND 8388608),
  name TEXT NOT NULL CHECK(length(CAST(name AS BLOB)) BETWEEN 1 AND 128),
  media TEXT NOT NULL CHECK(length(media) BETWEEN 1 AND 128),
  owner_kind TEXT NOT NULL CHECK(owner_kind IN ('brief','message','peer','report','reference','input')),
  owner_id TEXT NOT NULL CHECK(length(owner_id) BETWEEN 1 AND 256),
  ordinal INTEGER NOT NULL CHECK(ordinal>=0),
  context_id TEXT REFERENCES contexts(id),
  source TEXT REFERENCES file_uses(id),
  ends_at TEXT,
  created_at TEXT NOT NULL,
  ended_at TEXT,
  ended_why TEXT CHECK(ended_why IS NULL OR ended_why IN ('closed','expired','unknown','missing','restored')),
  path TEXT CHECK(path IS NULL OR substr(path,1,1)='/'),
  unknown_at TEXT,
  UNIQUE(owner_kind, owner_id, ordinal),
  CHECK((ended_at IS NULL) = (ended_why IS NULL)),
  CHECK((context_id IS NULL) = (ends_at IS NOT NULL)),
  CHECK((owner_kind='reference') = (source IS NOT NULL))
);
INSERT INTO file_uses_next(sequence,id,sha256,size,name,media,owner_kind,owner_id,ordinal,context_id,source,ends_at,created_at,ended_at,ended_why,path,unknown_at)
  SELECT sequence,id,sha256,size,name,media,owner_kind,owner_id,ordinal,context_id,source,ends_at,created_at,ended_at,ended_why,path,unknown_at FROM file_uses ORDER BY sequence;
DROP TABLE file_uses;
ALTER TABLE file_uses_next RENAME TO file_uses;
CREATE INDEX file_uses_owner ON file_uses(owner_kind, owner_id, ordinal);
CREATE INDEX file_uses_context ON file_uses(context_id) WHERE ended_at IS NULL;
CREATE INDEX file_uses_ends ON file_uses(ends_at) WHERE ended_at IS NULL;
CREATE INDEX file_uses_unknown ON file_uses(unknown_at) WHERE ended_at IS NULL AND unknown_at IS NOT NULL;
CREATE TABLE owner_inputs_next (
  id TEXT PRIMARY KEY,
  key TEXT NOT NULL UNIQUE CHECK(length(key) BETWEEN 1 AND 256),
  device_id TEXT REFERENCES devices(id),
  recipient TEXT NOT NULL REFERENCES agents(handle),
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  body TEXT NOT NULL CHECK(length(CAST(body AS BLOB))<=16384),
  state TEXT NOT NULL CHECK(state IN ('recorded','unknown','delivered','refused')),
  reason TEXT NOT NULL DEFAULT '' CHECK(length(reason)<=1024),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  timing TEXT NOT NULL DEFAULT '' CHECK(timing IN ('','queue','steer','interrupt')),
  turn_id TEXT NOT NULL DEFAULT '',
  item_at TEXT CHECK(item_at IS NULL OR length(item_at) BETWEEN 1 AND 64)
);
INSERT INTO owner_inputs_next(rowid,id,key,device_id,recipient,originator,body,state,reason,created_at,updated_at,timing,turn_id,item_at)
  SELECT rowid,id,key,device_id,recipient,originator,body,state,reason,created_at,updated_at,timing,turn_id,item_at FROM owner_inputs;
DROP TABLE owner_inputs;
ALTER TABLE owner_inputs_next RENAME TO owner_inputs;
CREATE INDEX owner_inputs_pending ON owner_inputs(originator,state,created_at);
`
