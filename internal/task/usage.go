package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// Token usage of executor turns.
// Every imported turn end has one usage_turns row with a state, and one
// usage_tokens row per model and use when the state is reported. Rows are
// increments of their turn and are never rewritten; they name their session
// and attempt by id without a reference, so they outlive both.

// States of a turn's usage (usage_turns.state).
const (
	UsageReported    = "reported"
	UsageAbsent      = "absent"       // the adapter's answer held no usage
	UsageUnreadable  = "unreadable"   // values were kept; no decoder could read a number
	UsageCut         = "cut"          // the kept values passed the host's bound
	UsageNotCaptured = "not_captured" // the host kept none: an older host, or no projection
)

// ObservedUsage is the token usage a turn end's record carried, decoded at
// import: the host's envelope and the neutral record. Only a reported
// state has Models; an unreadable one has its Reason.
type ObservedUsage struct {
	State          string
	Provider       string
	Account        string
	Adapter        string
	AdapterVersion string
	Projection     string
	// Declared is the declaration of the provider's plugin in effect at
	// the import, in its stored form; nil when the provider
	// has no plugin that declares one.
	Declared *harness.DeclaredUsage
	harness.TurnUsage
}

// TurnUsage is one turn's stored usage.
type TurnUsage struct {
	SessionID      string       `json:"sessionId"`
	Seq            int64        `json:"seq"`
	HostTurn       int          `json:"hostTurn"`
	AttemptID      string       `json:"attemptId,omitempty"`
	EndedAt        string       `json:"endedAt"`
	Repository     string       `json:"repository,omitempty"`
	Provider       string       `json:"provider,omitempty"`
	Account        string       `json:"account,omitempty"`
	Adapter        string       `json:"adapter,omitempty"`
	AdapterVersion string       `json:"adapterVersion,omitempty"`
	Projection     string       `json:"projection,omitempty"`
	Decoder        string       `json:"decoder,omitempty"`
	State          string       `json:"state"`
	Reason         string       `json:"reason,omitempty"`
	Source         string       `json:"source,omitempty"`
	Partial        string       `json:"partial,omitempty"`
	Caveat         string       `json:"caveat,omitempty"`
	Models         []ModelUsage `json:"models,omitempty"`
}

// ModelUsage is one token row of a turn: the tokens with their model, their
// use (harness.Use* names), or both. A kind without a number is absent
// from the JSON form and its state says why.
type ModelUsage struct {
	Model      string     `json:"model,omitempty"`
	ModelFrom  string     `json:"modelFrom,omitempty"`
	Use        string     `json:"use,omitempty"`
	Input      TokenCount `json:"input"`
	Output     TokenCount `json:"output"`
	CacheRead  TokenCount `json:"cacheRead"`
	CacheWrite TokenCount `json:"cacheWrite"`
	Reasoning  TokenCount `json:"reasoning"`
}

// TokenCount is one kind: Tokens is set only when State is reported.
type TokenCount struct {
	State  string `json:"state"`
	Tokens *int64 `json:"tokens,omitempty"`
}

// recordUsage writes the usage rows of the turn end at (sessionID, o.Seq),
// in the import's transaction. It runs before the record's attempt is
// looked up for its state effects, so the rows do not depend on it: the
// attempt is the one this session ran as host turn o.Turn, NULL when this
// ledger holds none (a restored ledger). The query names the session, so a
// row never takes an attempt of another session. Any other lookup error
// aborts the import. A second write of the same key changes nothing.
func recordUsage(ctx context.Context, tx *sql.Tx, sessionID string, o Observation) error {
	var u ObservedUsage
	if o.Usage == nil {
		u.State = UsageNotCaptured
	} else {
		u = *o.Usage
	}
	// The record's own validation (harness.TurnUsage.Check), which the
	// import's decoder uses too. A record that fails it is stored as an
	// unreadable turn with the reason and without token rows: its rows
	// are refused, and the import goes on.
	if u.State == UsageReported {
		if reason := u.TurnUsage.Check(); reason != "" {
			u.State, u.Reason = UsageUnreadable, reason
		}
	}
	if u.State != UsageReported {
		u.Source, u.Partial, u.Caveat, u.Models = "", "", "", nil
	}
	var attempt sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT id FROM attempts WHERE session_id=? AND host_turn=?`, sessionID, o.Turn).Scan(&attempt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var repository string
	err = tx.QueryRowContext(ctx, executorRepositorySelect, sessionID).Scan(&repository)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	at := o.At
	if at == "" {
		at = now()
	}
	text := func(s string, n int) string { return clipBytes(strings.ToValidUTF8(s, ""), n) }
	declared, err := declarationID(ctx, tx, u.Declared)
	if err != nil {
		return fmt.Errorf("usage: %w", err)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO usage_turns(session_id,seq,host_turn,attempt_id,ended_at,repository,provider,account,adapter,adapter_version,
projection,decoder,state,reason,source,partial,caveat,declaration) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(session_id,seq) DO NOTHING`,
		sessionID, o.Seq, o.Turn, attempt, at, text(repository, 4096), text(u.Provider, 64), text(u.Account, 1024), text(u.Adapter, 128),
		text(u.AdapterVersion, 64), text(u.Projection, 64), text(u.Decoder, 64), u.State, text(u.Reason, 64), u.Source, u.Partial, u.Caveat, declared)
	if err != nil {
		return fmt.Errorf("usage: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 || u.State != UsageReported {
		return nil // the turn's rows exist already, or it has no numbers
	}
	for _, m := range u.Models {
		args := []any{sessionID, o.Seq, m.Model, m.Use, m.ModelFrom}
		for _, k := range m.Kinds() {
			var n sql.NullInt64
			if k.State == harness.TokensReported {
				n = sql.NullInt64{Int64: k.Value, Valid: true}
			}
			args = append(args, n, k.State)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_tokens(session_id,seq,model,use,model_from,input,input_state,output,output_state,
cache_read,cache_read_state,cache_write,cache_write_state,reasoning,reasoning_state) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, args...); err != nil {
			return fmt.Errorf("usage: %w", err)
		}
	}
	return nil
}

// clipBytes cuts s to at most n bytes at a rune boundary.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

const usageTurnColumns = `session_id,seq,host_turn,COALESCE(attempt_id,''),ended_at,repository,provider,account,adapter,adapter_version,projection,decoder,state,reason,source,partial,caveat`

// usageTurns reads the turns a query selects, oldest first, with their
// model rows.
func usageTurns(ctx context.Context, q querier, where string, args ...any) ([]TurnUsage, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+usageTurnColumns+` FROM usage_turns WHERE `+where+` ORDER BY ended_at,session_id,seq`, args...)
	if err != nil {
		return nil, err
	}
	var out []TurnUsage
	for rows.Next() {
		var t TurnUsage
		if err := rows.Scan(&t.SessionID, &t.Seq, &t.HostTurn, &t.AttemptID, &t.EndedAt, &t.Repository, &t.Provider, &t.Account, &t.Adapter,
			&t.AdapterVersion, &t.Projection, &t.Decoder, &t.State, &t.Reason, &t.Source, &t.Partial, &t.Caveat); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].State != UsageReported {
			continue
		}
		rows, err := q.QueryContext(ctx, `SELECT model,use,model_from,input,input_state,output,output_state,cache_read,cache_read_state,
cache_write,cache_write_state,reasoning,reasoning_state FROM usage_tokens WHERE session_id=? AND seq=? ORDER BY model,use`, out[i].SessionID, out[i].Seq)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var m ModelUsage
			kinds := []*TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite, &m.Reasoning}
			dest := []any{&m.Model, &m.Use, &m.ModelFrom}
			for _, k := range kinds {
				dest = append(dest, &k.Tokens, &k.State)
			}
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return nil, err
			}
			out[i].Models = append(out[i].Models, m)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AttemptUsage returns the usage of the turns that a task's attempts ran,
// by attempt id, oldest first: one entry per turn end imported since the
// ledger records usage.
func (s *Store) AttemptUsage(ctx context.Context, taskID string) (map[string][]TurnUsage, error) {
	return readAttemptUsage(ctx, s.db, taskID)
}

func readAttemptUsage(ctx context.Context, q querier, taskID string) (map[string][]TurnUsage, error) {
	turns, err := usageTurns(ctx, q, `attempt_id IN (SELECT id FROM attempts WHERE task_id=?)`, taskID)
	if err != nil {
		return nil, err
	}
	out := map[string][]TurnUsage{}
	for _, t := range turns {
		out[t.AttemptID] = append(out[t.AttemptID], t)
	}
	return out, nil
}

// executorRepositorySelect is the repository of a session's executor.
const executorRepositorySelect = `SELECT repository FROM agents WHERE kind='executor' AND native_key=(SELECT context_id FROM sessions WHERE id=?)`
