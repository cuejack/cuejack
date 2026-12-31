package task

import (
	"context"
	"encoding/json"

	"github.com/cuejack/cuejack/internal/outputs"
)

// FeedbackReport is the tool feedback of one result, with the task and
// what ran it: the context's profile and provider, and the settings in
// effect for the attempt's turn with the adapter and harness versions then
// (nil and "" when the attempt recorded none).
type FeedbackReport struct {
	TaskID    string
	Profile   string
	Provider  string
	Effective map[string]string
	Adapter   string
	Harness   string
	CreatedAt string
	Feedback  []outputs.ToolFeedback
}

// ToolFeedback reads the results with tool feedback recorded at or after
// since ("" for all; compared as text with created_at), newest first: up
// to limit, and more when there are others.
func (s *Store) ToolFeedback(ctx context.Context, since string, limit int) (_ []FeedbackReport, more bool, _ error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.task_id,c.profile,c.provider,COALESCE(a.settings,''),r.created_at,
json_extract(r.outputs,'$.toolFeedback')
FROM results r JOIN attempts a ON a.id=r.attempt_id JOIN tasks t ON t.id=r.task_id JOIN contexts c ON c.id=t.context_id
WHERE json_type(r.outputs,'$.toolFeedback')='array' AND r.created_at>=? ORDER BY r.rowid DESC LIMIT ?`, since, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []FeedbackReport
	for rows.Next() {
		var f FeedbackReport
		var settings, list string
		if err := rows.Scan(&f.TaskID, &f.Profile, &f.Provider, &settings, &f.CreatedAt, &list); err != nil {
			return nil, false, err
		}
		if settings != "" {
			var ts TurnSettings
			if err := json.Unmarshal([]byte(settings), &ts); err != nil {
				return nil, false, err
			}
			f.Effective, f.Adapter, f.Harness = ts.Effective, ts.Adapter, ts.Harness
		}
		if err := json.Unmarshal([]byte(list), &f.Feedback); err != nil {
			return nil, false, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > limit {
		out, more = out[:limit], true
	}
	return out, more, nil
}
