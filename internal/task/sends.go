package task

import (
	"context"
	"strings"
)

// The events that keep, on the sending task and attempt, a message its
// executor sent with the bridge's send tool once the import bound it. Their
// detail starts with the message id, then " to " and the target handle.
const (
	EventOriginatorSent = "originator.sent"
	EventSiblingSent    = "sibling.sent"
)

// SendsShown bounds the sends a task view lists: the newest are kept.
const SendsShown = 20

// sendText bounds, in characters, the text a send read carries.
const sendText = 1024

// Send is a message a task's executor sent, as the task lists it: the
// attempt it bound to at import, its target, its text (cut to sendText)
// and the delivery state of the message it became now. To the originator
// it is a peer message (state queued, delivered, acked or undeliverable);
// to a sibling (Sibling) a message to the sibling's task (queued, sent or
// dropped).
type Send struct {
	MessageID string
	AttemptID string
	To        string
	Sibling   bool
	Text      string
	State     string
	At        string // when the import bound it
}

// Sends reads, for each of the given tasks, its newest SendsShown sends,
// oldest first, and how many it has, in one query. A task with none is absent
// from both maps.
func (s *Store) Sends(ctx context.Context, taskIDs []string) (map[string][]Send, map[string]int, error) {
	return readSends(ctx, s.db, taskIDs)
}

func readSends(ctx context.Context, q querier, taskIDs []string) (map[string][]Send, map[string]int, error) {
	out, counts := map[string][]Send{}, map[string]int{}
	if len(taskIDs) == 0 {
		return out, counts, nil
	}
	rows, err := q.QueryContext(ctx, `WITH e AS (
  SELECT sequence,task_id,COALESCE(attempt_id,'') AS attempt_id,kind,detail,created_at,
    substr(detail,1,instr(detail,' ')-1) AS message_id,
    row_number() OVER (PARTITION BY task_id ORDER BY sequence DESC) AS n,
    count(*) OVER (PARTITION BY task_id) AS total
  FROM events WHERE task_id IN (SELECT value FROM json_each(?1)) AND kind IN (?2,?3))
SELECT e.task_id,e.attempt_id,e.kind,e.detail,e.created_at,e.message_id,e.total,
  substr(COALESCE(p.body,m.text,''),1,?4),COALESCE(p.state,m.state,'')
FROM e LEFT JOIN peer_messages p ON e.kind=?2 AND p.id=e.message_id
LEFT JOIN messages m ON e.kind=?3 AND m.id=e.message_id
WHERE e.n<=?5 ORDER BY e.sequence`, jsonList(taskIDs), EventOriginatorSent, EventSiblingSent, sendText, SendsShown)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var taskID, kind, detail string
		var total int
		var v Send
		if err := rows.Scan(&taskID, &v.AttemptID, &kind, &detail, &v.At, &v.MessageID, &total, &v.Text, &v.State); err != nil {
			return nil, nil, err
		}
		v.Sibling = kind == EventSiblingSent
		if f := strings.Fields(detail); len(f) >= 3 && f[1] == "to" {
			v.To = f[2]
		}
		out[taskID] = append(out[taskID], v)
		counts[taskID] = total
	}
	return out, counts, rows.Err()
}
