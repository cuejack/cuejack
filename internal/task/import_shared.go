package task

import (
	"context"
	"database/sql"
	"slices"
)

// SessionPage is one session's host journal records [From, Next), as
// Import takes them.
type SessionPage struct {
	SessionID  string
	From, Next int64
	Obs        []Observation
}

// ImportShared applies the pages of several sessions in one transaction: one
// commit, so one sync, for all of them. Each page is applied as Import
// applies it, inside its own savepoint: a page that fails (a stale cursor, a
// record the ledger refuses) is rolled back whole, cursor and lines, and its
// error is at its index of the result; the other pages commit. A page is
// applied once: its cursor fence is the one of Import. The second result is
// an error of the transaction itself; then no page was imported.
func (s *Store) ImportShared(ctx context.Context, pages []SessionPage) ([]error, error) {
	errs := make([]error, len(pages))
	if !slices.ContainsFunc(pages, func(p SessionPage) bool {
		return slices.ContainsFunc(p.Obs, func(o Observation) bool { return o.Kind != ObsActivity })
	}) {
		ctx = stream(ctx)
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for i, p := range pages {
			if _, err := tx.ExecContext(ctx, `SAVEPOINT session_page`); err != nil {
				return err
			}
			if errs[i] = importPage(ctx, tx, p); errs[i] != nil {
				if _, err := tx.ExecContext(ctx, `ROLLBACK TO session_page`); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `RELEASE session_page`); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return errs, nil
}
