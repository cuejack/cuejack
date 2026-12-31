package task

import (
	"context"
	"encoding/json"
)

// SessionLeftOut is what an open session's last adapter start did with
// the owner's leave-out list, as the host journaled it (a
// harness.LeftOut, kept opaque here), with the context's provider.
type SessionLeftOut struct {
	Provider string
	LeftOut  json.RawMessage
}

// maxLeftOutRows bounds the open sessions the owner's summary reads.
const maxLeftOutRows = 512

// OpenLeftOut lists, for at most maxLeftOutRows open sessions, the newest
// first, what their last adapter start did with the leave-out list. A session
// that never started an adapter of a capable provider has none.
func (s *Store) OpenLeftOut(ctx context.Context) ([]SessionLeftOut, error) {
	rows, err := s.query(ctx, `SELECT c.provider,json_extract(x.config,'$.leftOut') FROM sessions x JOIN contexts c ON c.id=x.context_id
WHERE x.state<>'closed' AND json_valid(x.config) AND json_extract(x.config,'$.leftOut') IS NOT NULL ORDER BY x.sequence DESC LIMIT ?`, maxLeftOutRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionLeftOut
	for rows.Next() {
		var r SessionLeftOut
		var raw string
		if err := rows.Scan(&r.Provider, &raw); err != nil {
			return nil, err
		}
		r.LeftOut = json.RawMessage(raw)
		out = append(out, r)
	}
	return out, rows.Err()
}
