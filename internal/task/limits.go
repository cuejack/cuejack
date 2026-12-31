package task

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Limit kinds and scopes as the host reports them.
const (
	LimitUsage    = "usage"
	LimitRate     = "rate"
	LimitCapacity = "capacity"
	ScopeAccount  = "account"
	ScopeModel    = "model"
)

// ObservedLimit is what a turn end proved about its provider, harness
// account and model: a limit the harness ended it with (Kind set), or when
// it last got a model response (RespondedAt, RFC 3339).
type ObservedLimit struct {
	Provider, Account, Model string
	// Home is the home directory the adapter used, "" when unknown: the
	// account's identity for joined responses.
	Home                     string
	Kind, Scope, Name        string
	ResetsAt, Source, Detail string
	// ObservedAt is when the host saw the limit (the adapter's answer);
	// RespondedAt when the turn last got a model response. Both RFC 3339,
	// for display only: evidence is ordered by attempt and journal
	// sequence.
	ObservedAt, RespondedAt string
}

// ProviderLimit is one provider_limits row with a limit. ClearedAt and
// ClearedBy (an attempt) are its key's executor model response that cleared
// it; else ClearedAt and ClearedBySession (a usage series) are its key's
// joined model response that cleared it.
type ProviderLimit struct {
	Provider, Account, Model string
	Kind, Scope, Name        string
	ResetsAt                 string
	Source, Detail           string
	AttemptID, SeenAt        string
	ClearedAt, ClearedBy     string
	ClearedBySession         string
}

// JoinedResponse is a model response a joined session's item proves: the
// item's key and the model's limit key.
type JoinedResponse struct {
	Key, Model string
}

// homeArg is a home for SQL: NULL when unknown or over its bound (a cut
// path would name another directory).
func homeArg(home string) any {
	if home == "" || len(home) > 1024 {
		return nil
	}
	return home
}

// recordJoinedResponse raises the joined response mark of provider, home and
// model to at, the item's observation time (TimeLayout), from the usage series
// session. A mark that ends a limit the status shows active touches that row,
// which moves the status mark in this transaction.
func recordJoinedResponse(ctx context.Context, tx *sql.Tx, provider, home, model, at, session string) error {
	if homeArg(home) == nil || len(model) > 256 {
		return nil
	}
	var before sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT at FROM joined_responses WHERE provider=? AND home=? AND model=?`, provider, home, model).Scan(&before)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if before.Valid && before.String >= at {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO joined_responses(provider,home,model,at,session) VALUES(?,?,?,?,?)
ON CONFLICT(provider,home,model) DO UPDATE SET at=excluded.at,session=excluded.session`,
		provider, home, model, at, clipText(session, 256)); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE provider_limits SET updated_at=?
WHERE provider=? AND home=? AND model=? AND kind IS NOT NULL AND seen_at<?
  AND COALESCE((responded_attempt,responded_seq)>(seen_attempt,seen_seq),0)=0 AND (? IS NULL OR ?<=seen_at)`,
		now(), provider, home, model, at, before, before)
	return err
}

// stamp is t (RFC 3339) in TimeLayout, or "" when it does not parse. The
// rows compare times as text: a fixed width keeps that order.
func stamp(t string) string {
	at, err := time.Parse(time.RFC3339Nano, t)
	if err != nil {
		return ""
	}
	return Stamp(at)
}

// recordLimit applies a turn end's ObservedLimit: the evidence of attempt (its
// ID) at the host journal's sequence seq, at the turn end's time at. The times
// (the limit's observation, the response's) are kept for display.
func recordLimit(ctx context.Context, tx *sql.Tx, attemptID string, seq int64, at string, o ObservedLimit) error {
	if o.Provider == "" {
		return nil
	}
	var order int64
	if err := tx.QueryRowContext(ctx, `SELECT sequence FROM attempts WHERE id=?`, attemptID).Scan(&order); err != nil {
		return err
	}
	now := now()
	account, model := clipText(o.Account, 1024), clipText(o.Model, 256)
	if o.Kind == "" {
		responded := stamp(o.RespondedAt)
		if responded == "" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO provider_limits(provider,account,model,responded_by,responded_at,responded_attempt,responded_seq,updated_at)
VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(provider,account,model) DO UPDATE SET responded_by=excluded.responded_by,responded_at=excluded.responded_at,
  responded_attempt=excluded.responded_attempt,responded_seq=excluded.responded_seq,updated_at=excluded.updated_at
WHERE provider_limits.responded_attempt IS NULL
  OR (excluded.responded_attempt,excluded.responded_seq)>(provider_limits.responded_attempt,provider_limits.responded_seq)`,
			o.Provider, account, model, attemptID, responded, order, seq, now)
		return err
	}
	seen := stamp(o.ObservedAt)
	if seen == "" {
		if seen = stamp(at); seen == "" {
			seen = now
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO provider_limits(provider,account,model,kind,scope,name,resets_at,source,detail,attempt_id,seen_at,
  seen_attempt,seen_seq,updated_at,home)
VALUES(?,?,?,?,?,?,NULLIF(?,''),?,?,?,?,?,?,?,?)
ON CONFLICT(provider,account,model) DO UPDATE SET kind=excluded.kind,scope=excluded.scope,name=excluded.name,resets_at=excluded.resets_at,
  source=excluded.source,detail=excluded.detail,attempt_id=excluded.attempt_id,seen_at=excluded.seen_at,seen_attempt=excluded.seen_attempt,
  seen_seq=excluded.seen_seq,updated_at=excluded.updated_at,home=excluded.home
WHERE (provider_limits.seen_attempt IS NULL
    OR (excluded.seen_attempt,excluded.seen_seq)>(provider_limits.seen_attempt,provider_limits.seen_seq))
  AND (provider_limits.responded_attempt IS NULL
    OR (excluded.seen_attempt,excluded.seen_seq)>(provider_limits.responded_attempt,provider_limits.responded_seq))`,
		o.Provider, account, model, o.Kind, o.Scope, clipText(o.Name, 120), o.ResetsAt, o.Source,
		clipText(strings.ToValidUTF8(o.Detail, ""), 500), attemptID, seen, order, seq, now, homeArg(o.Home))
	return err
}

// Limits lists the recorded limits of provider ("" for every provider),
// cleared ones too, newest first.
func (s *Store) Limits(ctx context.Context, provider string) ([]ProviderLimit, error) {
	// A limit without a home (its attempt gave none) matches no joined response:
	// its default account names whichever home the daemon had. The executor's
	// response is named when both clear.
	rows, err := s.db.QueryContext(ctx, `SELECT l.provider,l.account,l.model,l.kind,l.scope,l.name,COALESCE(l.resets_at,''),l.source,l.detail,l.attempt_id,l.seen_at,
CASE WHEN (l.responded_attempt,l.responded_seq)>(l.seen_attempt,l.seen_seq) THEN l.responded_at WHEN j.at>l.seen_at THEN j.at ELSE '' END,
CASE WHEN (l.responded_attempt,l.responded_seq)>(l.seen_attempt,l.seen_seq) THEN l.responded_by ELSE '' END,
CASE WHEN (l.responded_attempt,l.responded_seq)>(l.seen_attempt,l.seen_seq) THEN '' WHEN j.at>l.seen_at THEN j.session ELSE '' END
FROM provider_limits l LEFT JOIN joined_responses j ON j.provider=l.provider AND j.home=l.home AND j.model=l.model
WHERE l.kind IS NOT NULL AND (?='' OR l.provider=?) ORDER BY l.seen_attempt DESC,l.seen_seq DESC,l.provider,l.account,l.model`, provider, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProviderLimit
	for rows.Next() {
		var l ProviderLimit
		if err := rows.Scan(&l.Provider, &l.Account, &l.Model, &l.Kind, &l.Scope, &l.Name, &l.ResetsAt, &l.Source, &l.Detail, &l.AttemptID,
			&l.SeenAt, &l.ClearedAt, &l.ClearedBy, &l.ClearedBySession); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// limitRow is one provider_limits row as stored, for RekeyLimits.
type limitRow struct {
	account, model                       string
	kind, scope, resetsAt, source        sql.NullString
	name, detail, updatedAt              string
	attemptID, seenAt, respondedBy, home sql.NullString
	respondedAt                          sql.NullString
	seenAttempt, seenSeq                 sql.NullInt64
	respondedAttempt, respondedSeq       sql.NullInt64
}

// later reports whether (a, b) is later than (c, d) in the evidence
// order; a missing pair is never later, and every pair is later than one.
func later(a, b, c, d sql.NullInt64) bool {
	switch {
	case !a.Valid:
		return false
	case !c.Valid:
		return true
	}
	return a.Int64 > c.Int64 || a.Int64 == c.Int64 && b.Int64 > d.Int64
}

// RekeyLimits keeps provider's rows under the limit key of their model, for
// rows a build before the key wrote under another name of the model (a
// resolved id such as "claude-fable-5-2" for "fable"). It changes nothing when
// every row is under its key.
func (s *Store) RekeyLimits(ctx context.Context, provider string, key func(model string) string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT account,model,kind,scope,name,resets_at,source,detail,attempt_id,seen_at,seen_attempt,seen_seq,
responded_by,responded_at,responded_attempt,responded_seq,updated_at,home FROM provider_limits WHERE provider=? ORDER BY account,model`, provider)
		if err != nil {
			return err
		}
		type group struct {
			account, model string
			rows           []limitRow
			moved          bool
		}
		groups := map[[2]string]*group{}
		var order [][2]string
		for rows.Next() {
			var r limitRow
			if err := rows.Scan(&r.account, &r.model, &r.kind, &r.scope, &r.name, &r.resetsAt, &r.source, &r.detail, &r.attemptID, &r.seenAt,
				&r.seenAttempt, &r.seenSeq, &r.respondedBy, &r.respondedAt, &r.respondedAttempt, &r.respondedSeq, &r.updatedAt, &r.home); err != nil {
				rows.Close()
				return err
			}
			k := [2]string{r.account, clipText(key(r.model), 256)}
			g := groups[k]
			if g == nil {
				g = &group{account: k[0], model: k[1]}
				groups[k] = g
				order = append(order, k)
			}
			g.rows = append(g.rows, r)
			g.moved = g.moved || r.model != k[1]
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, k := range order {
			g := groups[k]
			if !g.moved {
				continue
			}
			var lim, resp *limitRow
			out := limitRow{account: g.account, model: g.model}
			for i := range g.rows {
				r := &g.rows[i]
				if r.kind.Valid && (lim == nil || later(r.seenAttempt, r.seenSeq, lim.seenAttempt, lim.seenSeq)) {
					lim = r
				}
				if r.respondedBy.Valid && (resp == nil || later(r.respondedAttempt, r.respondedSeq, resp.respondedAttempt, resp.respondedSeq)) {
					resp = r
				}
				if r.updatedAt > out.updatedAt {
					out.updatedAt = r.updatedAt
				}
			}
			if lim != nil {
				out.kind, out.scope, out.name, out.resetsAt, out.source, out.detail = lim.kind, lim.scope, lim.name, lim.resetsAt, lim.source, lim.detail
				out.attemptID, out.seenAt, out.seenAttempt, out.seenSeq, out.home = lim.attemptID, lim.seenAt, lim.seenAttempt, lim.seenSeq, lim.home
			}
			if resp != nil {
				out.respondedBy, out.respondedAt, out.respondedAttempt, out.respondedSeq = resp.respondedBy, resp.respondedAt, resp.respondedAttempt, resp.respondedSeq
			}
			for _, r := range g.rows {
				if _, err := tx.ExecContext(ctx, `DELETE FROM provider_limits WHERE provider=? AND account=? AND model=?`, provider, r.account, r.model); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO provider_limits(provider,account,model,kind,scope,name,resets_at,source,detail,attempt_id,seen_at,
seen_attempt,seen_seq,responded_by,responded_at,responded_attempt,responded_seq,updated_at,home) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				provider, out.account, out.model, out.kind, out.scope, out.name, out.resetsAt, out.source, out.detail, out.attemptID, out.seenAt,
				out.seenAttempt, out.seenSeq, out.respondedBy, out.respondedAt, out.respondedAttempt, out.respondedSeq, out.updatedAt, out.home); err != nil {
				return err
			}
		}
		return nil
	})
}
