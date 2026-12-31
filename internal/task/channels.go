package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Subscription is a connected agent's channel subscription
// (remote-channels.md): pushes about the notices of one joined handle go
// to the target its channel plugin recorded. The ledger keeps the target
// as it is; only the plugin reads it.
type Subscription struct {
	ID         string
	Grant      string
	Originator string
	Target     json.RawMessage
	ExpiresAt  string
	LastPushAt string
	CreatedAt  string
	UpdatedAt  string
}

const subscriptionColumns = `id,grant_id,originator,target,expires_at,last_push_at,created_at,updated_at`

func scanSubscription(row scanner) (Subscription, error) {
	var e Subscription
	var target string
	err := row.Scan(&e.ID, &e.Grant, &e.Originator, &target, &e.ExpiresAt, &e.LastPushAt, &e.CreatedAt, &e.UpdatedAt)
	e.Target = json.RawMessage(target)
	return e, notFound(err)
}

// channelAddress is the delivery address of a subscribed handle: it makes
// the handle a push target of the channels' pusher (internal/delivery).
func channelAddress(id string) string {
	b, _ := json.Marshal(map[string]string{"channel": id})
	return string(b)
}

// Subscribe records in as the subscription of its originator, a joined
// handle of grant in.Grant. The caller's fence (WithFence) must name that
// handle, so in the same transaction the handle is active and the grant's,
// and the grant is active. A subscription with the same id is refreshed:
// its target and expiry become in's. One with another id for the same
// handle is replaced, and ends as an unsubscribe ends it: a handle has
// one. The id of another grant's
// subscription is ErrOtherGrant. The handle's delivery address names the
// subscription.
func (s *Store) Subscribe(ctx context.Context, in Subscription) (Subscription, error) {
	if _, ok := FenceFrom(ctx); !ok || !short(in.ID) || len(in.ID) > 64 || !short(in.Grant) || !short(in.Originator) ||
		!json.Valid(in.Target) || len(in.Target) > 8192 || in.ExpiresAt == "" {
		return Subscription{}, ErrInvalid
	}
	var out Subscription
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		at := now()
		same, err := scanSubscription(tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM channel_subscriptions WHERE id=?`, in.ID))
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return err
		case same.Grant != in.Grant:
			return ErrOtherGrant
		}
		// Another id for the handle replaces its subscription: the old one
		// ends as an unsubscribe ends it, its open and withdrawn digests
		// dropped, so a digest made again has another incarnation.
		var other string
		err = tx.QueryRowContext(ctx, `SELECT id FROM channel_subscriptions WHERE originator=? AND id!=? AND terminated_at IS NULL`, in.Originator, in.ID).Scan(&other)
		switch {
		case errors.Is(err, sql.ErrNoRows) && same.Originator != in.Originator:
			// The handle takes its first route by webhook. Its open digests
			// are a poll's, sent and not yet confirmed by a later cursor:
			// the switch would send them by a second route, so it waits
			// for that poll (one route per originator).
			var open int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM digests WHERE originator=? AND phase='sending'`, in.Originator).Scan(&open); err != nil {
				return err
			}
			if open > 0 {
				return ErrRouted
			}
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			if err := endSubscriptions(ctx, tx, in.Originator); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_subscriptions(id,grant_id,originator,target,expires_at,created_at,updated_at)
VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET originator=excluded.originator,target=excluded.target,
expires_at=excluded.expires_at,updated_at=excluded.updated_at,terminated_at=NULL`, in.ID, in.Grant, in.Originator, string(in.Target), in.ExpiresAt, at, at); err != nil {
			return err
		}
		if same.Originator != "" && same.Originator != in.Originator {
			// The id moved to another handle: the old one pulls again.
			if err := releaseHandle(ctx, tx, same.Originator); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO originators(id,address,status,created_at,updated_at) VALUES(?,?,'',?,?)
ON CONFLICT(id) DO UPDATE SET address=excluded.address,updated_at=excluded.updated_at WHERE address!=excluded.address`,
			in.Originator, channelAddress(in.ID), at, at); err != nil {
			return err
		}
		out, err = scanSubscription(tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM channel_subscriptions WHERE id=?`, in.ID))
		return err
	})
	return out, err
}

// GrantSubscription returns grant's subscription id.
func (s *Store) GrantSubscription(ctx context.Context, grant, id string) (Subscription, error) {
	return scanSubscription(s.db.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM channel_subscriptions WHERE id=? AND grant_id=? AND terminated_at IS NULL`, id, grant))
}

// Unsubscribe ends grant's subscription id, if it has one; it is
// idempotent, and another grant's subscription is left alone.
func (s *Store) Unsubscribe(ctx context.Context, grant, id string) error {
	if !short(grant) || !short(id) {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var originator string
		err := tx.QueryRowContext(ctx, `SELECT originator FROM channel_subscriptions WHERE id=? AND grant_id=? AND terminated_at IS NULL`, id, grant).Scan(&originator)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return endSubscriptions(ctx, tx, originator)
	})
}

// endSubscriptions ends the subscription of originator and clears its
// delivery address, so its notices are read by pull again. A handle that
// ends (leaves, or its grant is revoked) terminates it instead
// (terminateSubscriptions). A terminated row waiting for its envelope is
// left to the pusher.
func endSubscriptions(ctx context.Context, tx *sql.Tx, originator string) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM channel_subscriptions WHERE originator=? AND terminated_at IS NULL`, originator)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	return releaseHandle(ctx, tx, originator)
}

// releaseHandle makes a handle without a subscription read by pull again.
func releaseHandle(ctx context.Context, tx *sql.Tx, originator string) error {
	at := now()
	if _, err := tx.ExecContext(ctx, `UPDATE originators SET address='{}',updated_at=? WHERE id=?`, at, originator); err != nil {
		return err
	}
	// Its open and withdrawn digests are no longer followed: their notices
	// are pending again, for pull or a later subscription, which sends them
	// under the same digest id; one a pull read was given stays as handed
	// (endPush). A peer attempt keeps its delivery state.
	const followed = `SELECT d.id FROM digests d WHERE d.originator=?1 AND (d.phase='sending' OR (d.phase='closed' AND EXISTS (
SELECT 1 FROM digest_notices dn JOIN notices n ON n.id=dn.notice_id WHERE dn.digest_id=d.id AND n.originator=d.originator
AND n.route_version=dn.route_version AND n.acked_at IS NULL AND n.superseded_at IS NULL)))`
	rows, err := tx.QueryContext(ctx, followed, originator)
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
		if err := endPush(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// ActiveSubscription returns the subscription of originator. One that
// expired is ended here, in its own transaction, and is ErrNotFound.
func (s *Store) ActiveSubscription(ctx context.Context, originator string) (Subscription, error) {
	var out Subscription
	expired := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanSubscription(tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM channel_subscriptions WHERE originator=? AND terminated_at IS NULL`, originator))
		if err != nil || out.ExpiresAt > now() {
			return err
		}
		// The end commits with the transaction; only then is it not found.
		expired = true
		return endSubscriptions(ctx, tx, originator)
	})
	if err == nil && expired {
		err = ErrNotFound
	}
	if err != nil {
		return Subscription{}, err
	}
	return out, nil
}

// Pushed records that a push reached subscription id at at.
func (s *Store) Pushed(ctx context.Context, id string, at time.Time) error {
	_, err := s.exec(ctx, `UPDATE channel_subscriptions SET last_push_at=? WHERE id=? AND last_push_at<?`, Stamp(at), id, Stamp(at))
	return err
}

// HandleOf is the joined handle of an originator binding.
func HandleOf(originator string) string { return strings.TrimPrefix(originator, JoinedPrefix) }
