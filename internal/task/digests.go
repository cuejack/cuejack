package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Digest phases. A digest is one delivery of an originator's pending notices.
// Its send intent (sending) is committed before anything is sent, and only a
// confirmed receipt (delivered) acknowledges its notices. A digest whose
// receipt never shows stays sending and is never sent again; its notices
// remain readable through the notice stream.
const (
	DigestSending   = "sending"
	DigestDelivered = "delivered"
	// DigestClosed: every notice it carried was acknowledged, superseded or
	// claimed elsewhere without a confirmed receipt; nothing waits on it.
	DigestClosed = "closed"
	// DigestHanded: the row carries no push send, only the fact that Cuejack
	// gave its text to a pull read (HandedAt). It is no send intent and no
	// delivery: no route reads it as open or as delivered, so its notices
	// stay as the poll left them.
	DigestHanded = "handed"
)

// recordHanded records that a pull read hands this digest's text over, in the
// read's transaction: the id its footer names, the notices in their order at
// their routing versions. It looks for the id first: a new one gets a handed
// row; a push digest of the same id gets its handed_at, its push state
// untouched; one already handed is an exact repeat and nothing is written,
// not even the allocator.
func recordHanded(ctx context.Context, tx *sql.Tx, originator string, notices []Notice) (*Digest, error) {
	at := now()
	id := DigestID(originator, notices)
	var handedAt sql.NullString
	switch err := tx.QueryRowContext(ctx, `SELECT handed_at FROM digests WHERE id=?`, id).Scan(&handedAt); {
	case err == nil && handedAt.Valid:
	case err == nil:
		if _, err := tx.ExecContext(ctx, `UPDATE digests SET handed_at=? WHERE id=?`, at, id); err != nil {
			return nil, err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	default:
		if _, err := tx.ExecContext(ctx, `INSERT INTO digests(id,originator,phase,created_at,updated_at,handed_at) VALUES(?,?,?,?,?,?)`,
			id, originator, DigestHanded, at, at, at); err != nil {
			return nil, err
		}
		if err := insertMembers(ctx, tx, id, notices); err != nil {
			return nil, err
		}
	}
	// The text names the notices as this read took them, under the id
	// whose record the ledger now has.
	return &Digest{ID: id, Originator: originator, Notices: notices, recorded: true}, nil
}

func insertMembers(ctx context.Context, tx *sql.Tx, id string, notices []Notice) error {
	for i, n := range notices {
		if _, err := tx.ExecContext(ctx, `INSERT INTO digest_notices(digest_id,notice_id,route_version,position) VALUES(?,?,?,?)`, id, n.ID, n.RouteVersion, i); err != nil {
			return err
		}
	}
	return nil
}

// endPush ends a push send of id that a release or a subscription end gives
// up, so its notices can go out again under the same id: a row that was
// handed to a pull read keeps that fact and its members as a handed row; any
// other row goes.
func endPush(ctx context.Context, tx *sql.Tx, id string) error {
	res, err := tx.ExecContext(ctx, `UPDATE digests SET phase='handed',detail='',sent=0,updated_at=? WHERE id=? AND handed_at IS NOT NULL`, now(), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM digest_notices WHERE digest_id=?`, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM digests WHERE id=?`, id)
	return err
}

type Digest struct {
	// Sequence is the row's own incarnation: a digest made again under the
	// same id has another.
	Sequence   int64
	ID         string
	Originator string
	Phase      string
	Detail     string
	// Notices carry the routing version the digest was sent under.
	Notices   []Notice
	CreatedAt string
	UpdatedAt string
	// HandedAt is when a pull read was first given the digest's text, "" for
	// never.
	HandedAt string
	// Removed counts the notices the ledger deleted from the digest with
	// their table after it was made.
	Removed int
	// Sent: the push transport answered the digest's send without an
	// error (DigestSent); its receipt may still be missing.
	Sent bool
	// Order is the order of the digest's handoff (handoffOrder): the
	// sequence of its first row under its id, kept by a push takeover.
	Order int64
	// recorded: the ledger has this digest's row under ID; only the code that
	// writes or reads that row sets it.
	recorded bool
}

// Recorded says the ledger has a record of this digest that a read by its id
// finds. A digest made outside this package never is: its text carries no
// footer id (delivery.Tools.TextWith).
func (d Digest) Recorded() bool { return d.recorded }

// RecordedForTest marks d recorded for a test of a digest's text. No
// production code calls it (TestRecordedDigestGate).
func RecordedForTest(d Digest) Digest {
	d.recorded = true
	return d
}

// scanDigestRow reads the digests row of id.
func scanDigestRow(ctx context.Context, q querier, id string) (Digest, error) {
	d, err := scanDigest(q.QueryRowContext(ctx, `SELECT `+digestRowColumns+` FROM digests WHERE id=?`, id))
	if err != nil {
		return d, notFound(err)
	}
	d.recorded = true
	return d, nil
}

// digestRowColumns are a digests row as scanDigest reads it.
const digestRowColumns = `sequence,id,originator,phase,detail,created_at,updated_at,COALESCE(handed_at,''),removed,sent,` + handoffOrder

// scanDigest reads one digests row of digestRowColumns. It does not mark the
// digest recorded: only scanDigestRow, whose digest a text can name, does.
func scanDigest(row scanner) (Digest, error) {
	var d Digest
	err := row.Scan(&d.Sequence, &d.ID, &d.Originator, &d.Phase, &d.Detail, &d.CreatedAt, &d.UpdatedAt, &d.HandedAt, &d.Removed, &d.Sent, &d.Order)
	return d, err
}

// DigestID is deterministic in the originator and the notices with their
// routing versions, so the same delivery always has the same id.
func DigestID(originator string, notices []Notice) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", originator)
	for _, n := range notices {
		fmt.Fprintf(h, "%s@%d\x00", n.ID, n.RouteVersion)
	}
	return "dgt_" + hex.EncodeToString(h.Sum(nil)[:16])
}

// unsent selects a pending notice that is not delivered to its route: no open
// or withdrawn digest of its route carries it at its current routing version,
// and its session's own notices read did not return it at that version
// (notPulled). Only a withdrawn digest (WithdrawDigest) is closed while it
// carries a pending notice: a settled one (CloseSettledDigest) carries none.
const unsent = `n.acked_at IS NULL AND n.superseded_at IS NULL AND NOT EXISTS (
SELECT 1 FROM digest_notices dn JOIN digests d ON d.id=dn.digest_id
WHERE dn.notice_id=n.id AND dn.route_version=n.route_version AND d.originator=n.originator AND d.phase IN ('sending','closed'))` + notPulled

// notPulled selects a notice that its session's own notices read has not
// returned at the notice's current routing version. A claim moves a notice
// and raises its version, so the new session still gets it.
const notPulled = ` AND (n.read_route IS NULL OR n.read_route<>n.route_version)`

// settleAccepted acknowledges the originator's pending result and update
// notices whose own result the originator already accepted: it read the
// report, so delivering the notice would only start a turn with nothing to
// do. Each read that selects notices to deliver, push or pull, runs it first
// in its transaction. A notice of another attempt's result is not settled;
// a swarm parent's notice settles by the parent's own acceptance only.
func settleAccepted(ctx context.Context, tx *sql.Tx, originator string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notices SET acked_at=? WHERE originator=? AND acked_at IS NULL AND superseded_at IS NULL AND `+acceptedNotice("notices"),
		now(), originator)
	return err
}

// PushCandidates lists originators whose id starts with one of prefixes and
// that have pending notices no open digest carries.
func (s *Store) PushCandidates(ctx context.Context, prefixes []string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT n.originator FROM notices n WHERE `+unsent+`
AND EXISTS (SELECT 1 FROM json_each(?) p WHERE substr(n.originator,1,length(p.value))=p.value) ORDER BY n.originator`, jsonList(prefixes))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// NewestUnsent is the sequence of the originator's newest pending notice that
// BeginDigest would take (no open digest carries it; no steer or interrupt
// message), or 0 when there is none: a Ringer wakes once per newest notice. A
// result the originator accepted is settled first, so it rings nobody.
func (s *Store) NewestUnsent(ctx context.Context, originator string) (int64, error) {
	var seq int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := settleAccepted(ctx, tx, originator); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(n.sequence),0) FROM notices n LEFT JOIN peer_messages m ON m.id=n.message_id WHERE n.originator=? AND `+unsent+queueOnly, originator).Scan(&seq)
	})
	return seq, err
}

// notAccepted leaves out a result or update notice whose own result the
// originator accepted: the selection settleAccepted settles, for a read
// that writes nothing.
var notAccepted = ` AND NOT ` + acceptedNotice("n")

// acceptedNotice matches the result or update notice n whose own report
// its originator accepted: its attempt's result, or for a swarm parent's
// notice (no attempt) the parent's own acceptance of its publication.
// settleAccepted settles what it matches; a read that writes nothing
// leaves the same out (notAccepted).
func acceptedNotice(n string) string {
	return `(` + n + `.kind IN ('result','update') AND (EXISTS (SELECT 1 FROM results r WHERE r.attempt_id=` + n + `.attempt_id AND r.accepted_at IS NOT NULL)
  OR (` + n + `.attempt_id IS NULL AND EXISTS (SELECT 1 FROM swarm_publications p WHERE p.parent_task=` + n + `.task_id AND p.accepted_at IS NOT NULL))))`
}

// PendingFor counts the originator's notices not yet delivered that a digest
// of plugin's automatic routes would take: unsent, no steer or interrupt
// message, no accepted result; 0 while the settings hold that plugin's
// deliveries, as HandDigest. It reads one snapshot in a read-only transaction
// and writes nothing: no settlement, no hook record, no digest, no handed_at.
func (s *Store) PendingFor(ctx context.Context, originator, plugin string) (int, error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	settings, err := readSettings(ctx, tx)
	if err != nil || !settings.Delivers(plugin) {
		return 0, err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM notices n LEFT JOIN peer_messages m ON m.id=n.message_id WHERE n.originator=? AND `+
		unsent+queueOnly+notAccepted, originator).Scan(&count); err != nil {
		return 0, err
	}
	return count, tx.Commit()
}

// automaticNotices selects for an automatic route (a push digest or a hook
// handoff): the originator's pending task notices and queue messages that
// no open digest carries, oldest first, at most one page. Accepted results
// are settled first.
func automaticNotices(ctx context.Context, tx *sql.Tx, originator string) ([]Notice, error) {
	if err := settleAccepted(ctx, tx, originator); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, noticeSelect(`n.route_version`)+` WHERE n.originator=?1 AND `+unsent+queueOnly+` ORDER BY n.sequence LIMIT ?2`, originator, pageSize)
	if err != nil {
		return nil, err
	}
	return scanNotices(ctx, tx, rows)
}

// DigestOptions shape one digest. Fit, when set, returns how many of the
// leading notices fit one digest (at least one is always taken).
type DigestOptions struct {
	Fit func([]Notice) int
}

// BeginDigest commits the send intent for one digest of the originator's
// pending notices that no open digest carries (at most 100, oldest first,
// cut by opt.Fit): task notices and queue messages; a steer or interrupt
// message goes alone (BeginSolo). A result the originator accepted is
// settled, not sent (settleAccepted). It returns nil when there are none, or
// when the plugin's delivery is disabled, read in the same transaction. A send intent is not delivery: the peer messages it
// carries stay queued until the receipt acknowledges them (DeliverDigest).
func (s *Store) BeginDigest(ctx context.Context, originator, plugin string, opt DigestOptions) (*Digest, error) {
	if !short(originator) {
		return nil, ErrInvalid
	}
	var out *Digest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		settings, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !settings.Delivers(plugin) {
			return nil
		}
		notices, err := automaticNotices(ctx, tx, originator)
		if err != nil || len(notices) == 0 {
			return err
		}
		if opt.Fit != nil {
			notices = notices[:max(1, min(len(notices), opt.Fit(notices)))]
		}
		out, err = beginDigest(ctx, tx, originator, notices)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.handOverDigest(ctx, out), nil
}

// beginDigest records the send intent of a digest of these notices.
func beginDigest(ctx context.Context, tx *sql.Tx, originator string, notices []Notice) (*Digest, error) {
	if err := handed(ctx, tx, notices); err != nil {
		return nil, err
	}
	// From the send intent on, a peer attempt's delivery is unknown: a crash
	// after the send and before its outcome is recorded must not leave it
	// unsent. Only a proven refusal makes it refused again.
	for _, n := range notices {
		if n.Kind == NoticeAssigned && n.AttemptID != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE attempts SET delivery='unknown' WHERE id=? AND delivery IN ('unsent','refused')`, n.AttemptID); err != nil {
				return nil, err
			}
			if err := deliveryUnknown(ctx, tx, n.AttemptID); err != nil {
				return nil, err
			}
		}
	}
	at := now()
	d := &Digest{ID: DigestID(originator, notices), Originator: originator, Phase: DigestSending, Notices: notices, CreatedAt: at, UpdatedAt: at}
	// A handed row of the same delivery gives way to the send intent, a new
	// incarnation, which keeps its handed fact and the order of that handoff
	// (handoffOrder).
	var handedAt sql.NullString
	var first sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT handed_at,`+handoffOrder+` FROM digests WHERE id=? AND phase='handed'`, d.ID).Scan(&handedAt, &first); err == nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM digest_notices WHERE digest_id=?`, d.ID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM digests WHERE id=?`, d.ID); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	d.HandedAt = handedAt.String
	res, err := tx.ExecContext(ctx, `INSERT INTO digests(id,originator,phase,created_at,updated_at,handed_at,first_sequence) VALUES(?,?,?,?,?,?,?)`,
		d.ID, originator, d.Phase, at, at, handedAt, first)
	if err != nil {
		return nil, err
	}
	if d.Sequence, err = res.LastInsertId(); err != nil {
		return nil, err
	}
	if d.Order = d.Sequence; first.Valid {
		d.Order = first.Int64
	}
	if err := insertMembers(ctx, tx, d.ID, notices); err != nil {
		return nil, err
	}
	d.recorded = true
	return d, nil
}

// OpenDigests lists the sending digests of originators whose id starts with
// one of prefixes, oldest first.
func (s *Store) OpenDigests(ctx context.Context, prefixes []string) ([]Digest, error) {
	var out []Digest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM digests d WHERE phase='sending'
AND EXISTS (SELECT 1 FROM json_each(?) p WHERE substr(d.originator,1,length(p.value))=p.value) ORDER BY sequence`, jsonList(prefixes))
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			d, err := digestByID(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

// DigestByID returns a digest with the notices it carried.
func (s *Store) DigestByID(ctx context.Context, id string) (Digest, error) {
	return digestByID(ctx, s.db, id)
}

func digestByID(ctx context.Context, q querier, id string) (Digest, error) {
	d, err := scanDigestRow(ctx, q, id)
	if err != nil {
		return d, err
	}
	rows, err := q.QueryContext(ctx, noticeSelect(`dn.route_version`)+` JOIN digest_notices dn ON dn.notice_id=n.id
WHERE dn.digest_id=? ORDER BY dn.position,n.sequence`, id)
	if err != nil {
		return d, err
	}
	d.Notices, err = scanNotices(ctx, q, rows)
	return d, err
}

// DigestEntry is one notice of a digest as DigestEntries read it on its own:
// Notice is nil when its read failed (Err) or the ledger no longer has it.
type DigestEntry struct {
	NoticeID string
	Notice   *Notice
	Err      error
}

// DigestEntries reads a digest (its Notices left nil) and its notices in its
// order, in one read-only snapshot. The identities and the order come first,
// from the digest's own rows; then each notice, with its peer message, is
// read alone, so one that cannot be read fails only its entry. It writes
// nothing.
func (s *Store) DigestEntries(ctx context.Context, id string) (Digest, []DigestEntry, error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return Digest{}, nil, err
	}
	defer tx.Rollback()
	d, err := scanDigestRow(ctx, tx, id)
	if err != nil {
		return d, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT dn.notice_id FROM digest_notices dn LEFT JOIN notices n ON n.id=dn.notice_id
WHERE dn.digest_id=? ORDER BY dn.position,n.sequence`, id)
	if err != nil {
		return d, nil, err
	}
	var out []DigestEntry
	for rows.Next() {
		var e DigestEntry
		if err := rows.Scan(&e.NoticeID); err != nil {
			rows.Close()
			return d, nil, err
		}
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return d, nil, err
	}
	r := &entryReader{tx: tx}
	defer r.close()
	r.read(ctx, id, out)
	return d, out, tx.Commit()
}

// entryRead is the read of one digest member's notice with its peer message.
// A reader prepares it once per snapshot, at its first member (entryReader):
// the statement is large, and parsing it again for each notice was most of a
// session view's time.
const entryRead = `JOIN digest_notices dn ON dn.notice_id=n.id WHERE dn.digest_id=? AND dn.notice_id=?`

// entryReader reads digest members' notices in one snapshot.
type entryReader struct {
	tx   readTx
	stmt *sql.Stmt
	err  error
}

// read reads each entry's notice, with its peer message, alone: a failed read
// fails only its entry, and a notice the ledger lacks leaves its entry
// without one. The statement is prepared at the first member; when it cannot
// be, every member keeps its id and that error, unreadable, never absent.
func (r *entryReader) read(ctx context.Context, id string, out []DigestEntry) {
	if len(out) == 0 {
		return
	}
	if r.stmt == nil && r.err == nil {
		r.stmt, r.err = r.tx.PrepareContext(ctx, noticeSelect(`dn.route_version`)+" "+entryRead)
	}
	for i := range out {
		if r.err != nil {
			out[i].Err = r.err
			continue
		}
		rows, err := r.stmt.QueryContext(ctx, id, out[i].NoticeID)
		if err != nil {
			out[i].Err = err
			continue
		}
		list, err := scanNotices(ctx, r.tx, rows)
		switch {
		case err != nil:
			out[i].Err = err
		case len(list) == 1:
			out[i].Notice = &list[0]
		}
	}
}

func (r *entryReader) close() {
	if r.stmt != nil {
		r.stmt.Close()
	}
}

// DeliverDigest records the explicit acknowledgement of a digest by its
// originator: for a push plugin, the session's confirmed receipt. It
// acknowledges each carried notice still routed to the originator at the
// version the digest carried; a notice a claim moved since is left to its new
// route and counted as stale. A repeat is a no-op. turnID is the native
// turn that carries the digest, when the session knows it ("" if not): the
// peer task attempts it delivers are bound to that turn.
func (s *Store) DeliverDigest(ctx context.Context, originator, id, turnID string) (acked, stale int, _ error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		acked, stale, err = deliverDigest(ctx, tx, originator, id, turnID)
		return err
	})
	return acked, stale, err
}

// deliverDigest is DeliverDigest in the caller's transaction.
func deliverDigest(ctx context.Context, tx *sql.Tx, originator, id, turnID string) (acked, stale int, _ error) {
	d, err := digestByID(ctx, tx, id)
	if err != nil {
		return 0, 0, err
	}
	if d.Originator != originator || d.Phase == DigestHanded {
		// A handed record has no receipt to confirm.
		return 0, 0, ErrNotFound
	}
	if d.Phase == DigestDelivered {
		return 0, 0, nil
	}
	at := now()
	tasks := map[string]bool{}
	for _, n := range d.Notices {
		var owner string
		var version int64
		var ackedAt sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT originator,route_version,acked_at FROM notices WHERE id=?`, n.ID).Scan(&owner, &version, &ackedAt); err != nil {
			return 0, 0, err
		}
		switch {
		case owner != originator || version != n.RouteVersion:
			if !ackedAt.Valid {
				stale++
			}
		case !ackedAt.Valid:
			if _, err := tx.ExecContext(ctx, `UPDATE notices SET acked_at=? WHERE id=?`, at, n.ID); err != nil {
				return 0, 0, err
			}
			if err := messageAcked(ctx, tx, n.ID, at); err != nil {
				return 0, 0, err
			}
			if err := peerAcked(ctx, tx, n.ID, turnID, nil); err != nil {
				return 0, 0, err
			}
			acked++
			if n.TaskID != "" {
				tasks[n.TaskID] = true
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE digests SET phase='delivered',detail='',updated_at=? WHERE id=?`, at, id); err != nil {
		return 0, 0, err
	}
	for _, n := range d.Notices {
		if tasks[n.TaskID] {
			delete(tasks, n.TaskID)
			if err := event(ctx, tx, n.TaskID, "", "notice.delivered", id); err != nil {
				return 0, 0, err
			}
		}
	}
	return acked, stale, nil
}

// HandDigest gives one digest of the originator's pending notices to the
// session's own turn hook, in one transaction: the notices BeginDigest would
// take (none that an open push digest carries, none while the settings hold
// the plugin's delivery, a steer or interrupt message never), committed and
// delivered at once, bound to the hook's turn. The hook's call is the
// handoff, as an acknowledgement after a pull: nothing confirms it later. It
// records the call (HookAt) on an existing originator record even when
// nothing is pending, and returns nil then. A context that ends before the
// commit hands nothing.
func (s *Store) HandDigest(ctx context.Context, originator, plugin, turnID string, opt DigestOptions) (*Digest, error) {
	if !short(originator) || len(turnID) > 128 {
		return nil, ErrInvalid
	}
	var out *Digest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := hookCalled(ctx, tx, originator); err != nil {
			return err
		}
		settings, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !settings.Delivers(plugin) {
			return nil
		}
		notices, err := automaticNotices(ctx, tx, originator)
		if err != nil || len(notices) == 0 {
			return err
		}
		if opt.Fit != nil {
			notices = notices[:max(1, min(len(notices), opt.Fit(notices)))]
		}
		d, err := beginDigest(ctx, tx, originator, notices)
		if err != nil {
			return err
		}
		if _, _, err := deliverDigest(ctx, tx, originator, d.ID, turnID); err != nil {
			return err
		}
		d.Phase = DigestDelivered
		out = d
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.handOverDigest(ctx, out), nil
}

// hookCalled records the call on an originator that has a record: a
// session that only runs hooks (a desktop app's helper) gets none.
func hookCalled(ctx context.Context, tx *sql.Tx, originator string) error {
	_, err := tx.ExecContext(ctx, `UPDATE originators SET hook_at=? WHERE id=?`, now(), originator)
	return err
}

// ReleaseDigest withdraws a sending digest that the session proved it never
// accepted, so its notices go into the next digest. Never use it when the
// outcome of a send is unknown; that takes the owner (OwnerReleaseDigest).
func (s *Store) ReleaseDigest(ctx context.Context, id string, sequence int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if !isIncarnation(ctx, tx, id, sequence) {
			return nil
		}
		_, err := releaseDigest(ctx, tx, id)
		return err
	})
}

// isIncarnation says whether the row of id is still the incarnation sequence:
// a late outcome of a send names the incarnation that made it, and changes
// nothing on another one made since under the same id. A failed read is no
// proof either way, so nothing changes.
func isIncarnation(ctx context.Context, tx *sql.Tx, id string, sequence int64) bool {
	var seq int64
	return tx.QueryRowContext(ctx, `SELECT sequence FROM digests WHERE id=?`, id).Scan(&seq) == nil && seq == sequence
}

// OwnerReleaseDigest withdraws a sending digest on the owner's confirmation
// that its session never received it, so its pending notices go into the next
// digest, under the same deterministic id. The reason is recorded as a
// digest.released event on every task the digest carried, in the same
// transaction. It returns the released digest.
func (s *Store) OwnerReleaseDigest(ctx context.Context, id, reason string) (Digest, error) {
	if strings.TrimSpace(reason) == "" || len(reason) > 4096 {
		return Digest{}, ErrInvalid
	}
	var out Digest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		d, err := releaseDigest(ctx, tx, id)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, n := range d.Notices {
			if n.TaskID == "" || seen[n.TaskID] {
				continue
			}
			seen[n.TaskID] = true
			if err := event(ctx, tx, n.TaskID, "", "digest.released", "digest "+id+" released by the owner: "+reason); err != nil {
				return err
			}
		}
		out = d
		return nil
	})
	return out, err
}

// releaseDigest deletes a sending digest and its notice links, returning it
// as it was.
func releaseDigest(ctx context.Context, tx *sql.Tx, id string) (Digest, error) {
	d, err := digestByID(ctx, tx, id)
	if err != nil {
		return d, err
	}
	if d.Phase != DigestSending {
		return d, ErrConflict
	}
	if err := refused(ctx, tx, id); err != nil {
		return d, err
	}
	return d, endPush(ctx, tx, id)
}

// WithdrawDigest closes a sending digest without delivery, for good: its push
// was refused or gave up. Its notices stay pending for pull and go into no
// later digest; nothing sends it again, after a restart too. Ending the
// handle's subscription removes it, so a later subscription pushes them
// again. It changes only the incarnation sequence of id (Digest.Sequence), so
// a late answer for a digest made again under the same id changes nothing.
func (s *Store) WithdrawDigest(ctx context.Context, id string, sequence int64, detail string) error {
	if len(detail) > 1024 {
		detail = detail[:1024]
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE digests SET phase='closed',detail=?,updated_at=? WHERE id=? AND sequence=? AND phase='sending'`,
			detail, now(), id, sequence)
		return err
	})
}

// DeliverIncarnation is DeliverDigest for the incarnation sequence of id
// only: another incarnation is left as it is.
func (s *Store) DeliverIncarnation(ctx context.Context, originator, id string, sequence int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var seq int64
		var phase string
		err := tx.QueryRowContext(ctx, `SELECT sequence,phase FROM digests WHERE id=?`, id).Scan(&seq, &phase)
		// A released incarnation that stays as handed has no send to confirm.
		if errors.Is(err, sql.ErrNoRows) || err == nil && (seq != sequence || phase == DigestHanded) {
			return nil
		}
		if err != nil {
			return err
		}
		_, _, err = deliverDigest(ctx, tx, originator, id, "")
		return err
	})
}

// DigestDetail records why a sending digest is not yet delivered, on its
// incarnation sequence only.
func (s *Store) DigestDetail(ctx context.Context, id string, sequence int64, detail string) error {
	if len(detail) > 1024 {
		return ErrInvalid
	}
	_, err := s.exec(ctx, `UPDATE digests SET detail=?,updated_at=? WHERE id=? AND sequence=? AND phase='sending' AND detail!=?`, detail, now(), id, sequence, detail)
	return err
}

// CloseSettledDigest closes a sending digest none of whose notices is still
// pending at the routing version it carried: they were acknowledged,
// superseded or claimed elsewhere, so no receipt is needed any more. It
// reports whether the digest closed.
func (s *Store) CloseSettledDigest(ctx context.Context, id, detail string) (bool, error) {
	if len(detail) > 1024 {
		return false, ErrInvalid
	}
	var closed bool
	err := s.commit(ctx, func(tx *sql.Tx) (err error) {
		closed, err = closeSettled(ctx, tx, id, detail)
		return err
	})
	return closed, err
}

// closeSettled is CloseSettledDigest in tx.
func closeSettled(ctx context.Context, tx *sql.Tx, id, detail string) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE digests SET phase='closed',detail=?,updated_at=? WHERE id=? AND phase='sending'
AND NOT EXISTS (SELECT 1 FROM digest_notices dn JOIN notices n ON n.id=dn.notice_id
 WHERE dn.digest_id=digests.id AND n.originator=digests.originator AND n.route_version=dn.route_version
 AND n.acked_at IS NULL AND n.superseded_at IS NULL)`, detail, now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
