package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/files"
)

// The owners of a use.
const (
	OwnerBrief     = "brief"
	OwnerMessage   = "message"
	OwnerPeer      = "peer"
	OwnerReport    = "report"
	OwnerReference = "reference"
	// OwnerInputUse is an owner input's file.
	OwnerInputUse = "input"
)

// Why a use ended.
const (
	EndedClosed   = "closed"
	EndedExpired  = "expired"
	EndedUnknown  = "unknown"
	EndedMissing  = "missing"
	EndedRestored = "restored"
)

// FileTTL is how long a use not bound to a context lives, and how long one
// whose owner became unknown waits.
const FileTTL = 7 * 24 * time.Hour

// File is a file a request carries: what request identity has (name,
// sha256, size, in order) and its sniffed type.
type File struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Media  string `json:"-"`
	// Path is the read-only file its recipients share, as the files folder
	// gave it (files.Object.Path).
	Path string `json:"-"`
	// Ended is why the file has no path: lost before the import
	// (EndedMissing), or a referenced report's use that ended (its
	// reason). Its use is recorded ended.
	Ended string `json:"-"`
	// Spool is the host spool file an executor's file was imported from.
	Spool string `json:"-"`
}

// FileKey is what request identity keeps of a file.
type FileKey struct {
	Name   string
	SHA256 string
	Size   int64
}

// Keys gives the identity of files, in order.
func Keys(fs []File) []FileKey {
	if len(fs) == 0 {
		return nil
	}
	out := make([]FileKey, len(fs))
	for i, f := range fs {
		out[i] = FileKey{f.Name, f.SHA256, f.Size}
	}
	return out
}

// FileUse is one use of a file.
type FileUse struct {
	ID        string
	Name      string
	SHA256    string
	Size      int64
	Media     string
	OwnerKind string
	OwnerID   string
	Ordinal   int
	ContextID string
	Source    string
	EndsAt    time.Time
	CreatedAt time.Time
	EndedAt   time.Time
	EndedWhy  string
	// Path is the read-only file the use grants while it is live.
	Path string
	// Listed is that path also after the use ended: what an earlier text
	// may still list.
	Listed string
	// Unread is set by HandOver: the file could not be read now, so nothing
	// is known of its bytes. Not in the ledger.
	Unread bool
}

// Live reports whether the use grants its file.
func (u FileUse) Live() bool { return u.EndedWhy == "" }

// SetFiles gives the ledger the files folder whose files its uses grant.
// Without it a request with files is refused.
func (s *Store) SetFiles(f *files.Store) { s.files = f }

// Files is the files folder; nil when the ledger has none.
func (s *Store) Files() *files.Store { return s.files }

// ErrNoFiles refuses files where the ledger has no folder.
var ErrNoFiles = errors.New("this Cuejack keeps no files")

// errNotStored refuses a use of a file that the files folder gave no path:
// only its Ingest, IngestSpool, Take and Granted give one, after the bytes
// and the path are durable and held (I1).
var errNotStored = errors.New("files: a file with no stored path")

// insertUses records a use of each file, owned by (kind, owner), with the
// path its recipients share: rows only, the bytes were stored before the
// transaction. context binds the use's end; with none it ends FileTTL from
// now. A file with Ended is recorded ended, with no path.
func insertUses(ctx context.Context, tx *sql.Tx, kind, owner, contextID string, fs []File, source []string) ([]FileUse, error) {
	if len(fs) == 0 {
		return nil, nil
	}
	var first int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(ordinal)+1,0) FROM file_uses WHERE owner_kind=? AND owner_id=?`, kind, owner).Scan(&first); err != nil {
		return nil, err
	}
	at := time.Now()
	var ends any
	if contextID == "" {
		ends = Stamp(at.Add(FileTTL))
	}
	out := make([]FileUse, 0, len(fs))
	for i, f := range fs {
		id, err := files.NewUseID()
		if err != nil {
			return nil, err
		}
		u := FileUse{ID: id, Name: f.Name, SHA256: f.SHA256, Size: f.Size, Media: f.Media, OwnerKind: kind, OwnerID: owner, Ordinal: first + i, ContextID: contextID, CreatedAt: at}
		var endedAt any
		switch {
		case f.Ended != "":
			endedAt, u.EndedWhy, u.EndedAt = Stamp(at), f.Ended, at
		case f.Path == "":
			return nil, errNotStored
		default:
			u.Path, u.Listed = f.Path, f.Path
		}
		var src any
		if source != nil {
			src = source[i]
		}
		if u.Media == "" {
			u.Media = "application/octet-stream"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_uses(id,sha256,size,name,media,owner_kind,owner_id,ordinal,context_id,source,ends_at,created_at,ended_at,ended_why,path)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, f.SHA256, f.Size, f.Name, u.Media, kind, owner, u.Ordinal, nullable(contextID), src, ends, Stamp(at), endedAt, nullable(u.EndedWhy), nullable(u.Path)); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

const useColumns = `id,name,sha256,size,media,owner_kind,owner_id,ordinal,COALESCE(context_id,''),COALESCE(source,''),COALESCE(ends_at,''),created_at,COALESCE(ended_at,''),COALESCE(ended_why,''),COALESCE(path,'')`

func scanUse(r scanner) (FileUse, error) {
	var u FileUse
	var ends, created, ended, path string
	if err := r.Scan(&u.ID, &u.Name, &u.SHA256, &u.Size, &u.Media, &u.OwnerKind, &u.OwnerID, &u.Ordinal, &u.ContextID, &u.Source, &ends, &created, &ended, &u.EndedWhy, &path); err != nil {
		return u, err
	}
	u.EndsAt, _ = time.Parse(time.RFC3339Nano, ends)
	u.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	u.EndedAt, _ = time.Parse(time.RFC3339Nano, ended)
	u.Listed = path
	if u.Live() {
		u.Path = path
	}
	return u, nil
}

// usesOf reads the uses of owners of one kind, in order, by owner.
func usesOf(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, kind string, owners ...string) (map[string][]FileUse, error) {
	out := map[string][]FileUse{}
	for len(owners) > 0 {
		n := min(len(owners), 500)
		batch := owners[:n]
		owners = owners[n:]
		args := make([]any, 0, n+1)
		args = append(args, kind)
		for _, o := range batch {
			args = append(args, o)
		}
		rows, err := q.QueryContext(ctx, `SELECT `+useColumns+` FROM file_uses WHERE owner_kind=? AND owner_id IN (?`+strings.Repeat(",?", n-1)+`) ORDER BY owner_id,ordinal`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			u, err := scanUse(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[u.OwnerID] = append(out[u.OwnerID], u)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Uses reads the uses of owners of one kind, by owner, in order.
func (s *Store) Uses(ctx context.Context, kind string, owners ...string) (map[string][]FileUse, error) {
	return usesOf(ctx, s.db, kind, owners...)
}

// sourceFiles gives the files of an owner's uses, as a request carries
// them, with their use ids: the sources of reference uses. An ended use
// carries its reason, so its reference is recorded ended, with no bytes.
func sourceFiles(ctx context.Context, tx *sql.Tx, kind, owner string) ([]File, []string, error) {
	uses, err := usesOf(ctx, tx, kind, owner)
	if err != nil {
		return nil, nil, err
	}
	var fs []File
	var ids []string
	for _, u := range uses[owner] {
		fs = append(fs, File{Name: u.Name, SHA256: u.SHA256, Size: u.Size, Media: u.Media, Path: u.Path, Ended: u.EndedWhy})
		ids = append(ids, u.ID)
	}
	return fs, ids, nil
}

// sameFiles reports whether an owner's recorded uses are the files of a
// request, in order.
func sameFiles(ctx context.Context, tx interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, kind, owner string, want []File) (bool, error) {
	uses, err := usesOf(ctx, tx, kind, owner)
	if err != nil {
		return false, err
	}
	got := uses[owner]
	if len(got) != len(want) {
		return false, nil
	}
	for i, u := range got {
		if u.Name != want[i].Name || u.SHA256 != want[i].SHA256 || u.Size != want[i].Size {
			return false, nil
		}
	}
	return true, nil
}

// EndFileUses ends every live use whose end came: its context
// closed; its ends_at passed (a file of an input that waits for its session
// stays: its time starts at the hand-over, but endForgottenInputs is first); or its context's task has waited 7 days for
// the owner's resolution, whose outcome is unknown. Ending a use changes
// no task, message or forward (I8). It returns the count ended.
func (s *Store) EndFileUses(ctx context.Context, at time.Time) (int64, error) {
	var n int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		stamp := Stamp(at)
		if err := endForgottenInputs(ctx, tx, at); err != nil {
			return err
		}
		for _, q := range []struct {
			why, sql string
			args     []any
		}{
			{EndedClosed, `context_id IN (SELECT id FROM contexts WHERE closed=1)`, nil},
			{EndedExpired, `ends_at IS NOT NULL AND ends_at<=? AND NOT (owner_kind='input' AND EXISTS(SELECT 1 FROM owner_inputs i WHERE i.id=owner_id AND i.state='recorded'))`, []any{stamp}},
			{EndedUnknown, `unknown_at IS NOT NULL AND unknown_at<=?`, []any{Stamp(at.Add(-FileTTL))}},
		} {
			args := append([]any{stamp, q.why}, q.args...)
			res, err := tx.ExecContext(ctx, `UPDATE file_uses SET ended_at=?,ended_why=? WHERE ended_at IS NULL AND `+q.sql, args...)
			if err != nil {
				return err
			}
			c, err := res.RowsAffected()
			if err != nil {
				return err
			}
			n += c
		}
		return nil
	})
	return n, err
}

// Unknown delivery: a use's
// 7-day timer (unknown_at) starts when a delivery that carries it becomes
// unknown and stops when that delivery is confirmed or refused. A delivery
// is an attempt, whose files (attempts.files) are the uses it carries: an
// executor turn's, a peer attempt's brief or message. A steer is the one
// delivery that is not an attempt: its item is its message. An ended use
// is never changed. Other uses of the same context keep their own rule.

// deliveryUnknown starts the timer of the live uses an attempt carries,
// unless the attempt has delivery evidence already: a recorded report of
// it, or a confirmed peer receipt. That stronger fact stays: a later
// uncertain stop is about the processes, not about the delivery.
func deliveryUnknown(ctx context.Context, tx *sql.Tx, attemptID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE file_uses SET unknown_at=?1 WHERE ended_at IS NULL AND unknown_at IS NULL
AND id IN (SELECT value FROM json_each((SELECT files FROM attempts WHERE id=?2)))
AND NOT EXISTS(SELECT 1 FROM results WHERE attempt_id=?2)
AND NOT EXISTS(SELECT 1 FROM attempts WHERE id=?2 AND delivery='delivered')`, now(), attemptID)
	return err
}

// deliveryKnown stops the timer of the live uses an attempt carries: its
// delivery was confirmed (a receipt, a report of that attempt) or refused.
func deliveryKnown(ctx context.Context, tx *sql.Tx, attemptID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE file_uses SET unknown_at=NULL WHERE ended_at IS NULL AND unknown_at IS NOT NULL
AND id IN (SELECT value FROM json_each((SELECT files FROM attempts WHERE id=?)))`, attemptID)
	return err
}

// steerUnknown starts the timer of a message whose steer is unknown: it is
// never sent again, so nothing confirms it later.
func steerUnknown(ctx context.Context, tx *sql.Tx, messageID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE file_uses SET unknown_at=? WHERE owner_kind=? AND owner_id=? AND ended_at IS NULL AND unknown_at IS NULL`,
		now(), OwnerMessage, messageID)
	return err
}

// endRestored ends every live use of a restored ledger: a backup carries
// no files.
func endRestored(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE file_uses SET ended_at=?,ended_why=? WHERE ended_at IS NULL`, now(), EndedRestored)
	return err
}

// LiveFiles reads what the files folder must keep (files.Collect): the
// hash of every live use and of every message forward to another machine
// that may still go, and the folder of every live use's path (a use of
// an older build has a folder of its own).
func (s *Store) LiveFiles(ctx context.Context) (map[string]bool, error) {
	live := map[string]bool{}
	// A message to another machine's task that may still go keeps its
	// files here: its request (kept only while queued or sending) names
	// them, and the drain pushes them before it sends the request.
	rows, err := s.db.QueryContext(ctx, `SELECT sha256,COALESCE(path,'') FROM file_uses WHERE ended_at IS NULL
UNION SELECT json_extract(j.value,'$.sha256'),'' FROM forwards f, json_each(f.request,'$.files') j WHERE f.request<>'' AND f.state IN ('queued','sending')
AND json_type(j.value,'$.sha256')='text'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sha, path string
		if err := rows.Scan(&sha, &path); err != nil {
			return nil, err
		}
		live[sha] = true
		if path != "" {
			live[filepath.Base(filepath.Dir(path))] = true
		}
	}
	return live, rows.Err()
}

// bindReferences gives a task, bound to its context, its own use of each
// live file of each referenced report its brief turn shows, in the
// transaction that builds that brief: refs are the references
// that turn read, so a reference whose holder changed shows unavailable and
// gets nothing. A reviewer delegated before the referenced report
// committed gets its files when its first turn starts; a turn that started
// gets nothing new. A report use already copied for the task is not copied
// again.
func bindReferences(ctx context.Context, tx *sql.Tx, taskID, contextID string, refs []Reference) error {
	have, err := usesOf(ctx, tx, OwnerReference, taskID)
	if err != nil {
		return err
	}
	copied := map[string]bool{}
	for _, u := range have[taskID] {
		copied[u.Source] = true
	}
	var fs []File
	var src []string
	for _, r := range refs {
		if r.Unavailable || r.Result == nil {
			continue
		}
		f, ids, err := sourceFiles(ctx, tx, OwnerReport, r.Result.AttemptID)
		if err != nil {
			return err
		}
		for i := range f {
			if !copied[ids[i]] {
				copied[ids[i]] = true
				fs, src = append(fs, f[i]), append(src, ids[i])
			}
		}
	}
	_, err = insertUses(ctx, tx, OwnerReference, taskID, contextID, fs, src)
	return err
}

// FrameFiles are the files of a turn's items, as its text shows them.
type FrameFiles struct {
	Brief    []FileUse
	Messages map[string][]FileUse
	// References are the task's reference uses by referenced task.
	References map[string][]FileUse
	// shown collects what compose shows (Show).
	shown *[]string
}

// Show records uses as the turn's text names them, in that order, and
// returns them: compose shows each item's files through it, so the
// turn's native delivery (attempts.files) follows the text's order, from
// the one traversal that writes the text.
func (f FrameFiles) Show(uses []FileUse) []FileUse {
	if f.shown != nil {
		for _, u := range uses {
			if u.Live() {
				*f.shown = append(*f.shown, u.ID)
			}
		}
	}
	return uses
}

// frameFiles reads the files of a turn: its brief's and references'
// on a brief turn, and its messages'.
func frameFiles(ctx context.Context, tx *sql.Tx, t Task, brief bool, refs []Reference, msgs []Message) (FrameFiles, error) {
	var out FrameFiles
	if brief {
		uses, err := usesOf(ctx, tx, OwnerBrief, t.ID)
		if err != nil {
			return out, err
		}
		out.Brief = uses[t.ID]
		bySource, err := referenceUses(ctx, tx, t.ID)
		if err != nil {
			return out, err
		}
		out.References = map[string][]FileUse{}
		for _, r := range refs {
			if r.Result != nil && !r.Unavailable {
				out.References[r.TaskID] = bySource[r.Result.AttemptID]
			}
		}
	}
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	var err error
	out.Messages, err = usesOf(ctx, tx, OwnerMessage, ids...)
	return out, err
}

// referenceUses reads a task's reference uses by the report attempt of
// each source.
func referenceUses(ctx context.Context, q querier, taskID string) (map[string][]FileUse, error) {
	rows, err := q.QueryContext(ctx, `SELECT u.id,u.name,u.sha256,u.size,u.media,u.owner_kind,u.owner_id,u.ordinal,COALESCE(u.context_id,''),COALESCE(u.source,''),
COALESCE(u.ends_at,''),u.created_at,COALESCE(u.ended_at,''),COALESCE(u.ended_why,''),COALESCE(u.path,''),s.owner_id
FROM file_uses u JOIN file_uses s ON s.id=u.source
WHERE u.owner_kind='reference' AND u.owner_id=? ORDER BY u.ordinal`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]FileUse{}
	for rows.Next() {
		var ref string
		u, err := scanUse(scanWith{rows, &ref})
		if err != nil {
			return nil, err
		}
		out[ref] = append(out[ref], u)
	}
	return out, rows.Err()
}

// scanWith scans one more column after a use's.
type scanWith struct {
	r     scanner
	extra *string
}

func (s scanWith) Scan(dest ...any) error { return s.r.Scan(append(dest, s.extra)...) }

// TurnFiles reads the uses a turn's text shows, in its order: what the
// driver gives the executor natively.
func (s *Store) TurnFiles(ctx context.Context, attemptID string) ([]FileUse, error) {
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT files FROM attempts WHERE id=?`, attemptID).Scan(&raw); err != nil {
		return nil, notFound(err)
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil || len(ids) == 0 {
		return nil, err
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+useColumns+` FROM file_uses WHERE id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]FileUse{}
	for rows.Next() {
		u, err := scanUse(rows)
		if err != nil {
			return nil, err
		}
		by[u.ID] = u
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]FileUse, 0, len(ids))
	for _, id := range ids {
		if u, ok := by[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

// filesSigMessage and filesSigPeer are SQL for the identity of a message's
// files in order, as filesSig writes it: the keyless window compares it.
const (
	filesSigMessage = `COALESCE((SELECT group_concat(name||char(31)||sha256||char(31)||size,char(30) ORDER BY ordinal) FROM file_uses f
WHERE f.owner_kind='message' AND f.owner_id=messages.id),'')`
	filesSigPeer = `COALESCE((SELECT group_concat(name||char(31)||sha256||char(31)||size,char(30) ORDER BY ordinal) FROM file_uses f
WHERE f.owner_kind='peer' AND f.owner_id=peer_messages.id),'')`
	filesSigPeerM = `COALESCE((SELECT group_concat(name||char(31)||sha256||char(31)||size,char(30) ORDER BY ordinal) FROM file_uses f
WHERE f.owner_kind='peer' AND f.owner_id=m.id),'')`
)

// filesSig is the identity of files in order (filesSigOf).
func filesSig(fs []File) string {
	parts := make([]string, len(fs))
	for i, f := range fs {
		parts[i] = f.Name + "\x1f" + f.SHA256 + "\x1f" + strconv.FormatInt(f.Size, 10)
	}
	return strings.Join(parts, "\x1e")
}

// FileLines is how a view shows an item's files after its body:
// to a recipient, each file by its read-only path, which ends with the name
// the sender gave (files.SharedPath), or its name and why it was removed,
// under a line that says how long the files stay; to the sender (paths
// false), name, type and size only. No uses is "". Claude Code's row of an
// owner input reads this form back (fileBlock in notices/hooks/register.js).
func FileLines(uses []FileUse, paths bool) string {
	if len(uses) == 0 {
		return ""
	}
	var b strings.Builder
	if paths {
		b.WriteString("Files (" + FilesNote(uses) + "):\n")
	} else {
		b.WriteString("Files:\n")
	}
	for _, u := range uses {
		switch {
		case !paths:
			fmt.Fprintf(&b, "- %s, %s, %s\n", u.Name, u.Media, FileSize(u.Size))
		case u.Live() && u.Path != "":
			fmt.Fprintf(&b, "- %s (%s)\n", u.Path, FileSize(u.Size))
		default:
			fmt.Fprintf(&b, "- %s: removed (%s)\n", u.Name, EndedText(u.EndedWhy))
		}
	}
	return b.String()
}

// FilesNote says that a recipient's files are read-only and how long they
// stay: until their context closes, or until a date, by this Mac's clock.
func FilesNote(uses []FileUse) string {
	for _, u := range uses {
		if u.ContextID == "" && !u.EndsAt.IsZero() {
			return "read-only, kept until " + u.EndsAt.Local().Format("2006-01-02")
		}
	}
	return "read-only, kept until this task's context closes"
}

// EndedText says why a use ended, as views show it.
func EndedText(why string) string {
	switch why {
	case EndedClosed:
		return "the task's context closed"
	case EndedExpired:
		return "7 days passed"
	case EndedUnknown:
		return "7 days passed while the outcome was unknown"
	case EndedMissing:
		return "the file was lost or changed"
	case EndedRestored:
		return "Cuejack was restored from a backup, which carries no files"
	case "":
		return "the file is not on this computer"
	}
	return why
}

// FileSize is a size as views show it.
func FileSize(n int64) string {
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10) + " bytes"
	case n < 1000*1000:
		return strconv.FormatInt((n+500)/1000, 10) + " KB"
	}
	return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + " MB"
}

// noticeFiles fills each notice's files: a result's or
// update's report, a peer message's (the sender's own for an undeliverable
// one), an assigned peer task's brief or message.
func noticeFiles(ctx context.Context, q querier, list []Notice) error {
	for i := range list {
		n := &list[i]
		kind, owner := "", ""
		switch {
		case n.Message != nil:
			kind, owner, n.Sent = OwnerPeer, n.Message.ID, n.Kind == NoticeUndeliverable
			var carried string
			if err := q.QueryRowContext(ctx, `SELECT COALESCE(task_message,'') FROM peer_messages WHERE id=?`, n.Message.ID).Scan(&carried); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			} else if carried != "" {
				kind, owner = OwnerMessage, carried
			}
		case (n.Kind == NoticeResult || n.Kind == NoticeUpdate) && n.AttemptID != "" && (n.LocalTaskID != "" || n.Machine != ""):
			// Of an imported notice, this machine's own uses of the
			// other machine's report (importReportFiles).
			kind, owner = OwnerReport, n.AttemptID
		case n.Kind == NoticeResult && n.LocalTaskID != "":
			// A swarm's result: the report of the attempt its publication
			// names, whose id the notice does not show.
			var published sql.NullString
			err := q.QueryRowContext(ctx, `SELECT attempt_id FROM swarm_publications WHERE parent_task=?`, n.LocalTaskID).Scan(&published)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && !published.Valid) {
				continue
			} else if err != nil {
				return err
			}
			kind, owner = OwnerReport, published.String
		case n.Kind == NoticeAssigned && n.AttemptID != "" && n.LocalTaskID != "":
			var message string
			if err := q.QueryRowContext(ctx, `SELECT COALESCE(message_id,'') FROM attempts WHERE id=?`, n.AttemptID).Scan(&message); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return err
			}
			kind, owner = OwnerBrief, n.LocalTaskID
			if message != "" {
				kind, owner = OwnerMessage, message
			}
		default:
			continue
		}
		uses, err := usesOf(ctx, q, kind, owner)
		if err != nil {
			return err
		}
		n.Files = uses[owner]
	}
	return nil
}

// ReportFileLive reports whether a report of task taskID, a task of
// originator, has a live use of the file sha: what a paired machine may
// pull of the link's tasks (a hash grants nothing).
func (s *Store) ReportFileLive(ctx context.Context, originator, taskID, sha string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM file_uses u JOIN attempts a ON a.id=u.owner_id JOIN tasks t ON t.id=a.task_id
WHERE u.owner_kind='report' AND u.ended_at IS NULL AND u.sha256=? AND t.id=? AND t.originator=?`, sha, taskID, originator).Scan(&n)
	return n > 0, err
}
