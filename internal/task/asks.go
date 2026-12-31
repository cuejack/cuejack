package task

import "context"

// openAskSQL selects, for the tasks in json list ?1 that have not ended, the
// time of each one's oldest open ask: an ask is open while no later message
// from the originator reached its task. A message from the originator is one
// it wrote (byOriginator): not a sibling's, not Cuejack's; it counts from the moment the ledger stored it,
// whatever became of its delivery. A swarm parent's ask is open until the
// caller's message to the parent reached the finalizer's task. Computed on
// read: no answered state is kept.
const openAskSQL = `SELECT q.ask_task,MIN(q.created_at) FROM peer_messages q JOIN tasks t ON t.id=q.ask_task
WHERE q.ask_task IN (SELECT value FROM json_each(?1)) AND t.state IN ('submitted','working','input-required')
AND NOT EXISTS (SELECT 1 FROM messages x WHERE (x.task_id=q.ask_task
    OR x.task_id IN (SELECT mt.id FROM swarm_members sm JOIN tasks mt ON mt.context_id=sm.context_id WHERE sm.parent_task=q.ask_task AND sm.finalizer=1))
  AND ` + byOriginatorX + ` AND x.created_at>=q.created_at)
GROUP BY q.ask_task`

// byOriginator selects the messages to a task its originator wrote: neither
// a sibling executor (sender) nor Cuejack itself (from_cuejack) wrote them.
// byOriginatorX is the same for a messages table named x.
const (
	byOriginator  = `sender IS NULL AND from_cuejack=0`
	byOriginatorX = `x.sender IS NULL AND x.from_cuejack=0`
)

// openAsks reads the oldest open ask of each of taskIDs: task id to the
// ask's time; a task without one is absent.
func openAsks(ctx context.Context, q querier, taskIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, openAskSQL, jsonList(taskIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}
