package task

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// Claimed is one task whose originator role a Claim took over.
type Claimed struct {
	TaskID       string
	RouteVersion int64
	// Moved counts the pending notices that now follow the new route.
	Moved int
}

// Claim takes over the originator role of the given tasks for originator: it
// becomes their notice route under a bumped routing version, so an
// acknowledgement or digest receipt carrying the old version is rejected,
// and it becomes the role holder every ownership check reads (task reads,
// accept, cancel, message, approvals). Each task's context moves with it, so
// follow-up delegation in the context belongs to the claimer too. The task id
// is the capability. The task's request key stays in the namespace of the
// originator that delegated it. Claiming a task already held by originator
// changes nothing. An unknown task fails the whole call.
func (s *Store) Claim(ctx context.Context, originator string, taskIDs []string) ([]Claimed, error) {
	return s.ClaimFrom(ctx, originator, "", taskIDs)
}

// ErrOtherOrigin: a claimer in a connected agent's chain named a task of
// another chain (service-grants.md). It reads as not found, so a leaked id
// says nothing.
var ErrOtherOrigin = fmt.Errorf("the task belongs to another chain of work: %w", ErrNotFound)

// ClaimFrom is Claim for a claimer whose work has the origin of key
// (Origin.Key; "" for none): a claimer in a chain claims only the tasks of
// its own chain, compared in the claim's transaction, whoever holds them
// in it; one without keeps Claim's rule (one grant, local callers are "").
func (s *Store) ClaimFrom(ctx context.Context, originator, key string, taskIDs []string) ([]Claimed, error) {
	if !short(originator) || len(taskIDs) == 0 || len(taskIDs) > pageSize {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	for _, id := range taskIDs {
		if seen[id] {
			return nil, ErrInvalid
		}
		seen[id] = true
	}
	var out []Claimed
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = nil
		// A task moves only within one grant (local callers are grant ""):
		// a task id leaked from another grant claims nothing.
		mine, err := grantOf(ctx, tx, originator)
		if err != nil {
			return err
		}
		for _, id := range taskIDs {
			var holder, contextID string
			var version int64
			err := tx.QueryRowContext(ctx, `SELECT COALESCE(route,originator),route_version,context_id FROM tasks WHERE id=?`, id).
				Scan(&holder, &version, &contextID)
			if err != nil {
				return notFound(err)
			}
			// A swarm member is its parent's: never claimed alone, so it
			// reads as not found, as for any other holder. A swarm is not
			// claimed either (no swarm claim yet): its parent reads so too.
			var member bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM swarm_members WHERE context_id=?)
OR EXISTS(SELECT 1 FROM contexts WHERE id=? AND kind='`+ContextSwarm+`')`, contextID, contextID).Scan(&member); err != nil {
				return err
			}
			if member {
				return ErrNotFound
			}
			// A claimer in a chain: one comparison of chains, whoever
			// holds the task in it now. Else the grant rule.
			if key != "" {
				if k, err := originKey(ctx, tx, contextID); err != nil {
					return err
				} else if k != key {
					return ErrOtherOrigin
				}
			} else if theirs, err := grantOf(ctx, tx, holder); err != nil {
				return err
			} else if theirs != mine {
				return ErrOtherGrant
			}
			c := Claimed{TaskID: id, RouteVersion: version}
			if holder != originator {
				c.RouteVersion = version + 1
				if _, err := tx.ExecContext(ctx, `UPDATE tasks SET route=?,route_version=? WHERE id=?`, originator, c.RouteVersion, id); err != nil {
					return err
				}
				res, err := tx.ExecContext(ctx, `UPDATE notices SET originator=?,route_version=? WHERE task_id=? AND acked_at IS NULL AND superseded_at IS NULL
AND kind NOT IN `+peerKinds,
					originator, c.RouteVersion, id)
				if err != nil {
					return err
				}
				moved, err := res.RowsAffected()
				if err != nil {
					return err
				}
				c.Moved = int(moved)
				if err := event(ctx, tx, id, "", "task.claimed", fmt.Sprintf("originator role %s -> %s, route version %d", holder, originator, c.RouteVersion)); err != nil {
					return err
				}
				// A schedule that targets the task follows its claim.
				if err := followTaskClaim(ctx, tx, id, originator); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE contexts SET route=? WHERE id=? AND COALESCE(route,originator)!=?`, originator, contextID, originator); err != nil {
				return err
			}
			out = append(out, c)
		}
		return nil
	})
	return out, err
}

// Originator is what the daemon knows about delivering to one originator: the
// address its session registered (plugin-specific JSON) and the latest
// delivery status, which explains why notices wait.
type Originator struct {
	ID      string
	Address json.RawMessage
	Status  string
	// Waiter is the pull waiter that last registered for the session, SeenAt
	// when it last polled, and ReleasedAt when the session released it.
	Waiter     string
	SeenAt     string
	ReleasedAt string
	// HookAt is when the session's own turn hook last called Cuejack
	// (HandDigest); empty when it never did.
	HookAt    string
	CreatedAt string
	UpdatedAt string
	// Incarnation counts the waiter's registrations and releases: one
	// registration's identity with Waiter.
	Incarnation int64
}

// RegisterOriginator records the address an originator's session reports for
// delivery, replacing an earlier one. The address is a JSON object of at most
// 4 KiB; the plugin that owns the originator's prefix interprets it.
func (s *Store) RegisterOriginator(ctx context.Context, id string, address json.RawMessage) (Originator, error) {
	return s.registerOriginator(ctx, id, address, false)
}

// DiscoverOriginator fills an empty delivery address from a harness's discovery
// evidence. The condition is checked in the write transaction: a session's
// registration always wins, including one concurrent with discovery.
func (s *Store) DiscoverOriginator(ctx context.Context, id string, address json.RawMessage) (Originator, error) {
	return s.registerOriginator(ctx, id, address, true)
}

// RegisterOriginatorAt is RegisterOriginator fenced by one registration: else
// ErrSuperseded (a newer registration) or ErrNotFound (released, or none). A
// load's push address uses it, so a delayed write of a replaced or ended load
// never overwrites a newer one's.
func (s *Store) RegisterOriginatorAt(ctx context.Context, id string, address json.RawMessage, at Observed) (Originator, error) {
	return s.registerOriginatorFenced(ctx, id, address, false, &at)
}

func (s *Store) registerOriginator(ctx context.Context, id string, address json.RawMessage, onlyEmpty bool) (Originator, error) {
	return s.registerOriginatorFenced(ctx, id, address, onlyEmpty, nil)
}

func (s *Store) registerOriginatorFenced(ctx context.Context, id string, address json.RawMessage, onlyEmpty bool, fence *Observed) (Originator, error) {
	var probe map[string]any
	if !short(id) || len(address) > 4096 || json.Unmarshal(address, &probe) != nil || probe == nil {
		return Originator{}, ErrInvalid
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, address); err != nil {
		return Originator{}, ErrInvalid
	}
	var out Originator
	condition := "address!=excluded.address"
	if onlyEmpty {
		condition += " AND address='{}'"
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if fence != nil {
			o, err := originatorByID(ctx, tx, id)
			switch {
			case err != nil:
				return err
			case o.Waiter == "" || o.ReleasedAt != "":
				return ErrNotFound
			case o.Waiter != fence.Waiter || o.Incarnation != fence.Incarnation:
				return ErrSuperseded
			}
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO originators(id,address,created_at,updated_at) VALUES(?,?,?,?)
ON CONFLICT(id) DO UPDATE SET address=excluded.address,updated_at=excluded.updated_at WHERE `+condition,
			id, compact.String(), at, at); err != nil {
			return err
		}
		var err error
		out, err = originatorByID(ctx, tx, id)
		return err
	})
	return out, err
}

// OriginatorByID returns an originator's record; one that never registered or
// had a status recorded is ErrNotFound.
func (s *Store) OriginatorByID(ctx context.Context, id string) (Originator, error) {
	return originatorByID(ctx, s.db, id)
}

func originatorByID(ctx context.Context, q querier, id string) (Originator, error) {
	var o Originator
	var address string
	err := q.QueryRowContext(ctx, `SELECT id,address,status,COALESCE(waiter,''),COALESCE(seen_at,''),COALESCE(released_at,''),COALESCE(hook_at,''),created_at,updated_at,incarnation FROM originators WHERE id=?`, id).
		Scan(&o.ID, &address, &o.Status, &o.Waiter, &o.SeenAt, &o.ReleasedAt, &o.HookAt, &o.CreatedAt, &o.UpdatedAt, &o.Incarnation)
	o.Address = json.RawMessage(address)
	return o, notFound(err)
}

// Originators lists originators whose id starts with prefix (every one for an
// empty prefix), in id order, at most 100 after the given id.
func (s *Store) Originators(ctx context.Context, prefix, after string) ([]Originator, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,address,status,COALESCE(waiter,''),COALESCE(seen_at,''),COALESCE(released_at,''),COALESCE(hook_at,''),created_at,updated_at,incarnation FROM originators
WHERE substr(id,1,length(?))=? AND id>? ORDER BY id LIMIT ?`, prefix, prefix, after, pageSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Originator{}
	for rows.Next() {
		var o Originator
		var address string
		if err := rows.Scan(&o.ID, &address, &o.Status, &o.Waiter, &o.SeenAt, &o.ReleasedAt, &o.HookAt, &o.CreatedAt, &o.UpdatedAt, &o.Incarnation); err != nil {
			return nil, err
		}
		o.Address = json.RawMessage(address)
		out = append(out, o)
	}
	return out, rows.Err()
}

// SetOriginatorStatus records the latest delivery status of an originator, the
// visible reason its notices wait (empty when delivery works). An originator
// that never registered gets a record with an empty address.
func (s *Store) SetOriginatorStatus(ctx context.Context, id, status string) error {
	if !short(id) || len(status) > 1024 {
		return ErrInvalid
	}
	at := now()
	_, err := s.exec(ctx, `INSERT INTO originators(id,address,status,created_at,updated_at) VALUES(?,'{}',?,?,?)
ON CONFLICT(id) DO UPDATE SET status=excluded.status,updated_at=excluded.updated_at WHERE status!=excluded.status`, id, status, at, at)
	return err
}
