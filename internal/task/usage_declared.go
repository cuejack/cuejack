package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/cuejack/cuejack/internal/harness"
)

// What was not counted, stored by value. usage_declarations holds each distinct declaration
// once; an executor turn row and a reported item name the one in effect
// when the ledger recorded them. A row is never changed, so a later change
// of a plugin makes a new declaration for later rows and leaves the old
// rows as they were.

// declarationID returns the id of d's stored row, made when the ledger
// has none. nil, or a form that is not valid, gives NULL: the
// row reads "declaration not recorded", and its record is stored all the
// same. Each list is one JSON array of the form's sorted names.
func declarationID(ctx context.Context, tx *sql.Tx, d *harness.DeclaredUsage) (sql.NullInt64, error) {
	if d == nil || !d.Valid() {
		return sql.NullInt64{}, nil
	}
	var lists [3]string
	for i, names := range [][]string{d.NotCounted, d.Includes, d.ModelUnknown} {
		b, err := json.Marshal(names)
		if err != nil {
			return sql.NullInt64{}, err
		}
		lists[i] = string(b)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_declarations(not_counted,includes,model_unknown,as_observed,created_at) VALUES(?,?,?,?,?)
ON CONFLICT(not_counted,includes,model_unknown,as_observed) DO NOTHING`, lists[0], lists[1], lists[2], d.AsObserved, now()); err != nil {
		return sql.NullInt64{}, err
	}
	var id sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT id FROM usage_declarations WHERE not_counted=? AND includes=? AND model_unknown=? AND as_observed=?`,
		lists[0], lists[1], lists[2], d.AsObserved).Scan(&id)
	return id, err
}

// usageDeclarations reads every stored declaration by id. The table has
// one row per distinct declaration: a few per harness and release.
func usageDeclarations(ctx context.Context, q querier) (map[int64]harness.DeclaredUsage, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,not_counted,includes,model_unknown,as_observed FROM usage_declarations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]harness.DeclaredUsage{}
	for rows.Next() {
		var id int64
		var lists [3]string
		var d harness.DeclaredUsage
		if err := rows.Scan(&id, &lists[0], &lists[1], &lists[2], &d.AsObserved); err != nil {
			return nil, err
		}
		for i, to := range []*[]string{&d.NotCounted, &d.Includes, &d.ModelUnknown} {
			if err := json.Unmarshal([]byte(lists[i]), to); err != nil {
				return nil, err
			}
		}
		if !d.Valid() {
			return nil, errors.New("usage declaration: a stored row is not valid")
		}
		out[id] = d
	}
	return out, rows.Err()
}
