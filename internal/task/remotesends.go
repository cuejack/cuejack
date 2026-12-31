package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// Peer messages across machines (federation-messages.md). The sending
// machine (A) commits its copy of the message and a forward of kind send
// in one transaction before it sends anything; the other machine (B)
// commits the message from its link through the one receipt gate
// (Send with a receipt), and numbers each later state change of it in
// the link's stream (the trigger link_message_state), which A applies to
// its copy in order (applyMessageState).

// SendRemote commits a copy of a message to another machine's session and its
// forward of kind send in one transaction, before anything is sent: through
// the active pairing pairingID, whose name must be in.Remote.Machine, under
// the history epoch A accepts for it. The copy is refused as a local send is
// where the sender can know it (a replyTo it neither sent nor received), and
// goes to no notice stream here. A ledger in quarantine sends nothing
// (ErrQuarantine). A repeat of the request committed meanwhile is returned
// with existed set, with its forward when it has one. With queued the forward
// is queued, else sending (an interrupt, sent at once); either is checked
// against its line (lineCheck). scope is the submitting call's scope origin by
// reference (Forward.Scope). The copy's files get this machine's own uses
// (7 days, files.md), which keep the bytes until the drain pushed them.
func (s *Store) SendRemote(ctx context.Context, in SendIn, pairingID, originator, digest string, queued bool, scope Origin) (_ PeerMessage, _ Forward, existed bool, _ error) {
	if in.Remote == nil || in.Remote.Dir != RemoteTo || in.Unresolved != (in.Delivery != "" && in.Delivery != DeliveryQueue) ||
		!short(pairingID) || !short(originator) || len(digest) != 64 {
		return PeerMessage{}, Forward{}, false, ErrInvalid
	}
	id, err := identifier("fwd_")
	if err != nil {
		return PeerMessage{}, Forward{}, false, err
	}
	var out PeerMessage
	var f Forward
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if restored, err := restoredIn(ctx, tx); err != nil || restored {
			if err == nil {
				err = ErrQuarantine
			}
			return err
		}
		m, err := scanMachine(tx.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE pairing_id=?`, pairingID))
		if err != nil {
			return err
		}
		if m.State != "active" || len(m.AcceptedEpoch) != 36 || m.Name != in.Remote.Machine {
			return ErrNotActive
		}
		if out, existed, err = sendLocked(ctx, tx, in); err != nil || existed {
			if existed {
				f, err = messageForward(ctx, tx, out.ID)
				if errors.Is(err, ErrNotFound) {
					err = nil
				}
			}
			return err
		}
		state := ForwardSending
		if queued {
			state = ForwardQueued
		}
		if err := lineCheck(ctx, tx, pairingID, queued); err != nil {
			return err
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO forwards(id,pairing_id,machine_id,originator,kind,digest,epoch,state,message_id,created_at,updated_at,
origin_grant,origin_context) VALUES(?,?,?,?,'send',?,?,?,?,?,?,?,?)`, id, pairingID, m.MachineID, originator, digest, m.AcceptedEpoch, state, out.ID, at, at,
			scope.Grant, scope.Context); err != nil {
			return err
		}
		f, err = messageForward(ctx, tx, out.ID)
		return err
	})
	return out, f, existed, err
}

func messageForward(ctx context.Context, q querier, messageID string) (Forward, error) {
	return scanForward(q.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE message_id=?`, messageID))
}

// MessageForward returns the forward of a copy of a message to another
// machine.
func (s *Store) MessageForward(ctx context.Context, messageID string) (Forward, error) {
	return messageForward(ctx, s.db, messageID)
}

// CommitSent commits the other machine's receipt of a send: the forward
// becomes committed. The receipt must name the forward's message, under
// the forward's epoch, which must be the one A accepts for the machine
// now through a pairing still active (else ErrEpoch, ErrNotActive, and
// nothing changes). The copy keeps its state: the receipt is older than
// any state change the link's stream brings.
func (s *Store) CommitSent(ctx context.Context, id, epoch, messageID string) (Forward, error) {
	var out Forward
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
		switch {
		case err != nil:
			return err
		case f.Kind != ReceiptSend || f.MessageID != messageID:
			return ErrConflict
		case f.State == ForwardCommitted:
			out = f
			return nil
		case f.State != ForwardSending && f.State != ForwardUnknown:
			return ErrConflict
		case epoch != f.Epoch:
			return ErrEpoch
		}
		if err := currentPairing(ctx, tx, f.PairingID, f.MachineID, epoch); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE forwards SET state='committed',reason='',updated_at=? WHERE id=?`, now(), f.ID); err != nil {
			return err
		}
		out, err = scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE id=?`, id))
		return err
	})
	return out, err
}

// MessageState is one state change of a message from a link, as the
// link's stream carries it (the notice's detail, at most 4 KiB): the
// message's state, the mode in effect, its control and why.
type MessageState struct {
	State   string `json:"state"`
	Mode    string `json:"mode"`
	Control string `json:"control"`
	Note    string `json:"note"`
}

func (m MessageState) valid() bool {
	switch {
	case m.State != MessageQueued && m.State != MessageDelivered && m.State != MessageAcked && m.State != MessageUndeliverable:
		return false
	case m.Mode != DeliveryQueue && m.Mode != DeliverySteer && m.Mode != DeliveryInterrupt:
		return false
	case m.Control != "" && m.Control != ControlResolving && m.Control != ControlPending && m.Control != ControlSending &&
		m.Control != ControlEnded && m.Control != ControlStale:
		return false
	}
	return len(m.Note) <= 1024 && utf8.ValidString(m.Note)
}

// stateRank orders a message's states: a state change never moves a
// copy back.
var stateRank = map[string]int{MessageQueued: 0, MessageDelivered: 1, MessageAcked: 2, MessageUndeliverable: 2}

// applyMessageState applies an imported state change to this machine's copy of
// the message, sent through the pairing under epoch, and settles its forward
// as committed when its outcome was not known. It returns the outcome and the
// local notice, if any.
func applyMessageState(ctx context.Context, tx *sql.Tx, pairingID, epoch string, it Imported) (outcome string, local any, _ error) {
	var st MessageState
	if json.Unmarshal([]byte(it.Detail), &st) != nil || !st.valid() || it.Kind != NoticeState {
		return ImportUnmatched, nil, nil
	}
	f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardColumns+` FROM forwards WHERE message_id=? AND pairing_id=? AND kind='send'`,
		it.MessageID, pairingID))
	switch {
	case errors.Is(err, ErrNotFound):
		return ImportUnmatched, nil, nil
	case err != nil:
		return "", nil, err
	case f.Epoch != epoch:
		return ImportFrozen, nil, nil
	}
	m, err := peerMessageWhere(ctx, tx, `m.id=? AND m.remote='to'`, it.MessageID)
	if err != nil {
		return "", nil, err
	}
	if m.State == MessageRefused {
		return ImportUnmatched, nil, nil
	}
	if f.State != ForwardCommitted {
		// A state change of m on this link, under this pairing and epoch,
		// shows that the other machine committed m (it commits a message
		// with its receipt, and refuses an id it holds for another): the
		// forward settles as committed here, and a repeat asks nothing.
		if _, err := tx.ExecContext(ctx, `UPDATE forwards SET state='committed',reason='',updated_at=? WHERE id=? AND state IN ('sending','unknown')`,
			now(), f.ID); err != nil {
			return "", nil, err
		}
	}
	state := m.State
	if stateRank[st.State] > stateRank[m.State] {
		state = st.State
	}
	if _, err := tx.ExecContext(ctx, `UPDATE peer_messages SET state=?,mode=?,control=?,delivery_note=NULLIF(?,''),updated_at=? WHERE id=?`,
		state, st.Mode, st.Control, st.Note, now(), m.ID); err != nil {
		return "", nil, err
	}
	if state != MessageUndeliverable || m.State == MessageUndeliverable {
		return ImportApplied, nil, nil
	}
	var originator string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(originator,'') FROM agents WHERE handle=?`, m.From).Scan(&originator); err != nil &&
		!errors.Is(err, sql.ErrNoRows) {
		return "", nil, err
	}
	if originator == "" {
		return ImportApplied, nil, nil
	}
	if err := notifyMessage(ctx, tx, originator, NoticeUndeliverable, m.ID); err != nil {
		return "", nil, err
	}
	var notice string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM notices WHERE fact=?`, NoticeUndeliverable+":"+m.ID).Scan(&notice); err != nil {
		return "", nil, err
	}
	return ImportApplied, notice, nil
}
