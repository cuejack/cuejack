package task

import (
	"context"
	"time"
)

// SwarmView is what the owner's views show of a swarm: its roster and
// publication, and Ending: its work ended (the finalizer's newest task
// ended, or a cancel was asked) while its outcome waits for its members
// to stop.
type SwarmView struct {
	SwarmFacts
	Ending bool
	// Originator is the parent's originator: the caller's binding.
	Originator string
}

// SwarmViews reads, in one snapshot, the swarms of the given tasks: a task
// that is not a swarm's parent has no entry. Two reads for any number of
// parents, and one more for the parents' own state.
func (s *Store) SwarmViews(ctx context.Context, parents []string) (map[string]*SwarmView, error) {
	out := map[string]*SwarmView{}
	if len(parents) == 0 {
		return out, nil
	}
	tx, err := s.db.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	facts, err := swarmsOf(ctx, tx, parents)
	if err != nil || len(facts) == 0 {
		return out, err
	}
	ids := make([]string, 0, len(facts))
	for id := range facts {
		ids = append(ids, id)
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,state,cancel_requested,originator FROM tasks WHERE id IN (SELECT value FROM json_each(?1))`, jsonList(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, state, originator string
		var cancel bool
		if err := rows.Scan(&id, &state, &cancel, &originator); err != nil {
			return nil, err
		}
		f := facts[id]
		ended := cancel || Terminal(finalizerOf(f).State)
		out[id] = &SwarmView{SwarmFacts: *f, Ending: ended && !Terminal(state), Originator: originator}
	}
	return out, rows.Err()
}

// DoneSince counts the work done since a time: each task
// whose current report was accepted since then, and each swarm once, by
// its parent, when its publication succeeded or was accepted since then.
// A member's own task never counts: its swarm does. It starts from
// the index results_accepted: a report's task is its task_id.
func (s *Store) DoneSince(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, doneSinceQuery, Stamp(since)).Scan(&n)
	return n, err
}

const doneSinceQuery = `SELECT
  (SELECT count(*) FROM results r JOIN tasks t ON t.id=r.task_id AND ` + currentReport + `
    WHERE r.accepted_at>=?1 AND NOT EXISTS(SELECT 1 FROM swarm_members m WHERE m.context_id=t.context_id))
+ (SELECT count(*) FROM swarm_publications p WHERE p.accepted_at>=?1 OR (p.outcome='succeeded' AND p.created_at>=?1))`
