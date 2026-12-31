package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Merge overlays the non-empty values of b. A speed b names is no longer
// one the session cleared.
func (a Adjustment) Merge(b Adjustment) Adjustment {
	for _, f := range []struct {
		dst *string
		v   string
	}{{&a.Mode, b.Mode}, {&a.Model, b.Model}, {&a.Effort, b.Effort}, {&a.Speed, b.Speed}} {
		if f.v != "" {
			*f.dst = f.v
		}
	}
	if b.Speed != "" {
		a.SpeedCleared = b.SpeedCleared
	}
	for _, f := range []struct {
		dst *string
		v   string
		by  string
	}{{&a.By.Mode, b.Mode, b.By.Mode}, {&a.By.Model, b.Model, b.By.Model}, {&a.By.Effort, b.Effort, b.By.Effort}, {&a.By.Speed, b.Speed, b.By.Speed}} {
		if f.v != "" {
			*f.dst = f.by
		}
	}
	return a
}

// madeBy is a with by as the request of each value it names.
func (a Adjustment) madeBy(by string) Adjustment {
	for _, f := range []struct {
		dst *string
		v   string
	}{{&a.By.Mode, a.Mode}, {&a.By.Model, a.Model}, {&a.By.Effort, a.Effort}, {&a.By.Speed, a.Speed}} {
		if f.v != "" {
			*f.dst = by
		}
	}
	return a
}

// Of is the request that named category's value (an ACP config option
// category, as Settings names them); "" when none was kept.
func (b AdjustBy) Of(category string) string {
	switch category {
	case "mode":
		return b.Mode
	case "model":
		return b.Model
	case "thought_level":
		return b.Effort
	case "speed":
		return b.Speed
	}
	return ""
}

// Settings returns the adjustment by ACP config option category (speed is
// Cuejack's own).
func (a Adjustment) Settings() map[string]string {
	out := map[string]string{}
	for k, v := range map[string]string{"mode": a.Mode, "model": a.Model, "thought_level": a.Effort, "speed": a.Speed} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// Applied is the adjustment revision a turn's settings answered as applied,
// with the values it requested by category and the speed the session
// cleared for its model.
type Applied struct {
	Revision  int64
	Requested map[string]string
	Cleared   map[string]string
}

// SettingsInEffect records the settings a session reported in effect when
// it accepted a turn, and which of them its adapter could not confirm. With
// applied, the same transaction answers that revision as applied
// (AdjustAnswered). The revision's side effects are not the reply's: they
// come from its durable record on import (revisionSideEffects), which the
// reply's current settings may already differ from.
func (s *Store) SettingsInEffect(ctx context.Context, contextID string, effective map[string]string, unverified []string, applied *Applied) error {
	if effective == nil {
		effective = map[string]string{}
	}
	e, err := json.Marshal(effective)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE contexts SET adjust_effective=?,adjust_unverified=? WHERE id=?`, string(e), jsonList(unverified), contextID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if applied != nil {
			answered, err := adjustAnswered(ctx, tx, contextID, applied.Revision, "")
			if err != nil {
				return err
			}
			if answered {
				if v := applied.Cleared["speed"]; v != "" {
					if err := clearSpeed(ctx, tx, contextID, applied.Revision, v); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// revisionSideEffects records, for an applied revision, each setting that
// changed from before (the settings in effect when the host started to
// apply it) to effective (what the application left in effect) without
// being requested, all from the revision's one durable settings_adjusted
// record, on its import. The import runs in journal order, so it lands
// before the prompt intent of the turn the revision was applied for. A
// repeated import writes the same; a revision older than the one last
// answered writes nothing. Without a baseline (a record from before) none
// is invented and nothing is written.
func revisionSideEffects(ctx context.Context, tx *sql.Tx, contextID string, revision int64, before, effective, requested map[string]string) error {
	if before == nil {
		return nil
	}
	b, err := json.Marshal(sideEffects(before, effective, requested))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE contexts SET adjust_side_effects=? WHERE id=? AND adjust_answered<=?`, string(b), contextID, revision)
	return err
}

// sideEffects maps each setting that changed from before to after without
// being requested to the requested categories, sorted and joined by "+".
// The speed is never a cause: it is set last, and nothing else depends on
// it.
func sideEffects(before, after, requested map[string]string) map[string]string {
	out := map[string]string{}
	causes := make([]string, 0, len(requested))
	for k := range requested {
		if k != "speed" {
			causes = append(causes, k)
		}
	}
	sort.Strings(causes)
	for k, v := range after {
		if _, asked := requested[k]; asked {
			continue
		}
		if old, ok := before[k]; ok && old != v {
			out[k] = strings.Join(causes, "+")
			if len(causes) == 0 {
				out[k] = "adjust"
			}
		}
	}
	return out
}

// AdjustAnswered records the session's answer to an adjustment revision.
// Applied, it becomes the last applied revision and its values the good
// override. Failed, the error is recorded and nothing counts as applied: new
// turns wait (Context.AdjustBlocked) until a new adjustment replaces it,
// which starts again from the good override. An older revision than the one
// answered changes nothing.
func (s *Store) AdjustAnswered(ctx context.Context, contextID string, revision int64, failure string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := adjustAnswered(ctx, tx, contextID, revision, failure)
		return err
	})
}

// adjustAnswered records an answer inside tx and reports whether it was new.
func adjustAnswered(ctx context.Context, tx *sql.Tx, contextID string, revision int64, failure string) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE contexts SET adjust_answered=?1,adjust_error=?2,
adjust_applied=CASE WHEN ?2='' THEN ?1 ELSE adjust_applied END,
adjust_good=CASE WHEN ?2='' AND adjust_revision=?1 THEN adjust ELSE adjust_good END,
adjust_pending=CASE WHEN ?2='' AND adjust_revision=?1 THEN '{}' ELSE adjust_pending END
WHERE id=?3 AND adjust_answered<?1 AND adjust_revision>=?1`, revision, failure, contextID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	kind, detail := "adjust.applied", fmt.Sprintf("revision %d", revision)
	if failure != "" {
		kind, detail = "adjust.failed", fmt.Sprintf("revision %d: %s; new turns wait for a new adjust", revision, failure)
	}
	return true, contextEvent(ctx, tx, contextID, kind, detail)
}

// clearSpeed records in the override of an applied revision that the session
// cleared the speed to v for the revision's model: in the revision's own row
// and, when it is the latest revision, in the good override. The current
// override gets it too unless a newer revision names a speed (pending holds
// the values requested since the last applied revision). A continuation or
// adjust then builds on the speed in effect, and a turn's source says why.
func clearSpeed(ctx context.Context, tx *sql.Tx, contextID string, revision int64, v string) error {
	update := func(raw *string) error {
		var a Adjustment
		if err := json.Unmarshal([]byte(*raw), &a); err != nil {
			return err
		}
		a.Speed, a.SpeedCleared = v, true
		b, err := json.Marshal(a)
		*raw = string(b)
		return err
	}
	var row, good, current, pending string
	var latest int64
	// A revision without its row (an older Cuejack recorded none) keeps none.
	hasRow := true
	if err := tx.QueryRowContext(ctx, `SELECT adjust FROM adjust_revisions WHERE context_id=? AND revision=?`, contextID, revision).Scan(&row); errors.Is(err, sql.ErrNoRows) {
		hasRow = false
	} else if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT adjust_good,adjust,adjust_pending,adjust_revision FROM contexts WHERE id=?`, contextID).Scan(&good, &current, &pending, &latest); err != nil {
		return err
	}
	var p Adjustment
	if err := json.Unmarshal([]byte(pending), &p); err != nil {
		return err
	}
	if hasRow {
		if err := update(&row); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE adjust_revisions SET adjust=? WHERE context_id=? AND revision=?`, row, contextID, revision); err != nil {
			return err
		}
	}
	if latest == revision {
		if err := update(&good); err != nil {
			return err
		}
	}
	if latest == revision || p.Speed == "" {
		if err := update(&current); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE contexts SET adjust_good=?,adjust=? WHERE id=?`, good, current, contextID)
	return err
}
