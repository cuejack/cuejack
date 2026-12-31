package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// The machine that runs another machine's work (B) keeps a receipt per request
// key of a machine grant.

// LinkOriginator is the link handle of a machine grant: the originator of
// every task the paired machine delegates through it. It is no roster entry:
// no call binds as it, nothing sends to it, and its tasks belong to its grant,
// so no other caller can claim them.
func LinkOriginator(grantID string) string { return linkPrefix + grantID }

const linkPrefix = "link:"

// IsLink reports whether originator is a machine grant's link handle.
func IsLink(originator string) bool { return strings.HasPrefix(originator, linkPrefix) }

// Receipt outcomes and kinds.
const (
	ReceiptCommitted = "committed"
	ReceiptRefused   = "refused"
	// ReceiptSettle is a refusal written by settle: the request never
	// committed here, and now never will.
	ReceiptSettle = "settle"
)

// A Receipt is B's record of one request of a machine grant. A
// committed pairback names the pairing it made instead of a task, and a
// send the message it committed.
type Receipt struct {
	Key       string
	Kind      string
	Outcome   string
	TaskID    string
	PairingID string
	MessageID string
	Epoch     string
	CreatedAt string
}

// ReceiptIn is what a federation request carries into the transaction of
// its effect: the grant, the request key, the digest of the request and
// the history epoch the caller expects.
type ReceiptIn struct {
	Grant  string
	Key    string
	Digest string
	Epoch  string
	// Carried is the request's carried level (service-grants.md): recorded
	// on its task's chain root only when the request is accepted.
	Carried *Carried
}

var (
	// ErrEpoch: a federation request named another history epoch than
	// this ledger's.
	ErrEpoch = fmt.Errorf("this machine's history changed: %w", ErrConflict)
	// ErrSettled: the request key was settled as refused; the request is
	// never applied.
	ErrSettled = fmt.Errorf("the request was settled as refused: %w", ErrConflict)
	// ErrKeyUsed: the request key's receipt is of another request.
	ErrKeyUsed = fmt.Errorf("the request key was used for another request: %w", ErrConflict)
)

func (r ReceiptIn) valid() bool {
	return short(r.Grant) && short(r.Key) && len(r.Digest) == 64 && len(r.Epoch) == 36
}

// checkReceipt runs first in the transaction of a federation request's
// effect: the epoch must be this ledger's and outside quarantine; then a
// committed receipt with the same digest is the original outcome (found),
// a settled key is ErrSettled and another digest ErrKeyUsed.
func checkReceipt(ctx context.Context, tx *sql.Tx, in ReceiptIn) (_ Receipt, found bool, _ error) {
	if err := checkEpoch(ctx, tx, in.Epoch); err != nil {
		return Receipt{}, false, err
	}
	r, digest, err := receiptIn(ctx, tx, in.Grant, in.Key)
	switch {
	case errors.Is(err, ErrNotFound):
		return Receipt{}, false, nil
	case err != nil:
		return Receipt{}, false, err
	case r.Kind == ReceiptSettle:
		return Receipt{}, false, ErrSettled
	case digest != in.Digest:
		return Receipt{}, false, ErrKeyUsed
	case r.Epoch != in.Epoch:
		return Receipt{}, false, ErrEpoch
	}
	return r, true, nil
}

func checkEpoch(ctx context.Context, tx *sql.Tx, epoch string) error {
	var current string
	var restored sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT history_epoch,restored_at FROM federation WHERE id=1`).Scan(&current, &restored); err != nil {
		return err
	}
	switch {
	case restored.Valid:
		return ErrQuarantine
	case epoch != current:
		return ErrEpoch
	}
	return nil
}

func receiptIn(ctx context.Context, q querier, grant, key string) (Receipt, string, error) {
	var r Receipt
	var digest string
	var taskID, pairingID, messageID sql.NullString
	err := q.QueryRowContext(ctx, `SELECT request_key,kind,digest,outcome,task_id,pairing_id,message_id,epoch,created_at FROM receipts WHERE grant_id=? AND request_key=?`,
		grant, key).Scan(&r.Key, &r.Kind, &digest, &r.Outcome, &taskID, &pairingID, &messageID, &r.Epoch, &r.CreatedAt)
	r.TaskID, r.PairingID, r.MessageID = taskID.String, pairingID.String, messageID.String
	return r, digest, notFound(err)
}

// insertReceipt records a committed request in the transaction of its
// effect: id is its task, for a pairback its pairing, for a send its
// message.
func insertReceipt(ctx context.Context, tx *sql.Tx, in ReceiptIn, kind, id string) error {
	var taskID, pairingID, messageID any = id, nil, nil
	switch kind {
	case ReceiptPairBack:
		taskID, pairingID = nil, id
	case ReceiptSend:
		taskID, messageID = nil, id
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO receipts(grant_id,request_key,kind,digest,outcome,task_id,pairing_id,message_id,epoch,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		in.Grant, in.Key, kind, in.Digest, ReceiptCommitted, taskID, pairingID, messageID, in.Epoch, now())
	return err
}

// Receipt kinds of a committed request: a delegate, a control of a link's
// task, a pairback, or a peer message.
const (
	ReceiptDelegate = "delegate"
	ReceiptMessage  = "message"
	ReceiptCancel   = "cancel"
	ReceiptAccept   = "accept"
	ReceiptPairBack = "pairback"
	ReceiptSend     = "send"
)

// linked is the one receipt gate of a machine's request, in the transaction of
// its effect: with in, checkReceipt runs first; a committed receipt of the
// same request is returned (found) and nothing applies again. Only then does
// effect run, and its receipt commits with it. Without in, effect runs alone.
// No local repeat may answer a request with a receipt before it.
func linked(ctx context.Context, tx *sql.Tx, in *ReceiptIn, kind string, effect func() (id string, err error)) (_ Receipt, found bool, _ error) {
	if in == nil {
		_, err := effect()
		return Receipt{}, false, err
	}
	r, found, err := checkReceipt(ctx, tx, *in)
	if err != nil || found {
		return r, found, err
	}
	id, err := effect()
	if err != nil {
		return Receipt{}, false, err
	}
	// Only an accepted request (its fence held and its effect applied)
	// records its carried level; a refused one rolls back with its effect.
	if in.Carried != nil {
		if err := recordCarried(ctx, tx, *in.Carried); err != nil {
			return Receipt{}, false, err
		}
	}
	return Receipt{}, false, insertReceipt(ctx, tx, *in, kind, id)
}

// fenced checks a control against its fence: with a generation, the task must
// still be at attempt ("" before its first) and generation, else ErrMovedOn.
func fenced(t Task, attempt string, generation *int64) error {
	if generation != nil && (t.AttemptID != attempt || t.Generation != *generation) {
		return ErrMovedOn
	}
	return nil
}

// closeLast closes the context of t, in the transaction of a control of
// t, only when t is its context's last task and no task in it is open
// (openTask); closed reports whether the context is closed now.
func closeLast(ctx context.Context, tx *sql.Tx, t Task) (closed bool, _ error) {
	c, err := contextByID(ctx, tx, t.ContextID)
	if err != nil || c.Closed {
		return c.Closed, err
	}
	var last string
	var open bool
	if err := tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE context_id=? ORDER BY sequence DESC LIMIT 1`, c.ID).Scan(&last); err != nil {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t WHERE t.context_id=? AND `+openTask+`)`, c.ID).Scan(&open); err != nil {
		return false, err
	}
	if last != t.ID || open {
		return false, nil
	}
	_, err = closeContext(ctx, tx, c, false)
	return err == nil, err
}

// CheckReceipt runs a request's receipt check (checkReceipt) in its own
// transaction: the epoch and quarantine, then a committed receipt with
// the same digest is the original (found), a settled key ErrSettled and
// another digest ErrKeyUsed.
func (s *Store) CheckReceipt(ctx context.Context, in ReceiptIn) (out Receipt, found bool, err error) {
	if !in.valid() {
		return Receipt{}, false, ErrInvalid
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, found, err = checkReceipt(ctx, tx, in)
		return err
	})
	return out, found, err
}

// Settle resolves a request key of a grant in one transaction: its receipt
// when there is one; otherwise, when epoch is this ledger's, a refusal.
// Another epoch is ErrEpoch and quarantine ErrQuarantine: nothing is written.
func (s *Store) Settle(ctx context.Context, grant, key, epoch string) (Receipt, error) {
	if !short(grant) || !short(key) || len(epoch) != 36 {
		return Receipt{}, ErrInvalid
	}
	var out Receipt
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkEpoch(ctx, tx, epoch); err != nil {
			return err
		}
		r, _, err := receiptIn(ctx, tx, grant, key)
		if !errors.Is(err, ErrNotFound) {
			out = r
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO receipts(grant_id,request_key,kind,digest,outcome,epoch,created_at) VALUES(?,?,?,'',?,?,?)`,
			grant, key, ReceiptSettle, ReceiptRefused, epoch, now()); err != nil {
			return err
		}
		out, _, err = receiptIn(ctx, tx, grant, key)
		return err
	})
	return out, err
}
