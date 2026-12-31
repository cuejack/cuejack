package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// Token usage that sessions report themselves. A series is one native session's observations; an item is one
// observation with its key; the rows are deltas and are never rewritten.
// usage_loads is the history of the loads (waiters) that registered for a
// session: it fences the reports of a waiter harness against accidents and
// gives no authority to any other call.

// Bounds of the usage history.
const (
	// usageLoadsKept is how many loads a session's history keeps, newest
	// first. An older load's items are stale_load.
	usageLoadsKept = 8
	// usageSpoolSeenKept is how many settled spool file names the ledger
	// keeps, newest first, so that a file applied before is a repeat.
	// The spool holds at most 512 entries.
	usageSpoolSeenKept = 4096
)

// States of a reported item (usage_items.state).
const (
	ItemRecorded     = "recorded"     // usable: its token rows are stored
	ItemUnreadable   = "unreadable"   // its record failed harness.TurnUsage.Check; reason says why
	ItemUnattributed = "unattributed" // tokens with neither a model nor a use: kept, never attributed
	ItemRefused      = "refused"      // the series did not take it; reason says why
)

// Results of one reported item.
const (
	ResultRecorded = "recorded"
	ResultRepeat   = "repeat"
	ResultRefused  = "refused"
)

// Why a report or an item was refused.
const (
	RefusedNotRegistered = "not_registered" // the session is not registered as a joined session
	RefusedRetired       = "retired"        // a session without loads that continued in another one
	RefusedStaleLoad     = "stale_load"     // the load is not in the session's history
)

// Origins of a reported item.
const (
	OriginCall  = "call"  // posted on the agent socket
	OriginSpool = "spool" // a file the daemon drained
)

// UsageReport is one report of a session's items, as the service decoded
// it.
type UsageReport struct {
	// Session is the native session key the items were captured in;
	// Harness is its plugin's name.
	Session string
	Harness string
	// Waiter is the load that captured the items, for a harness whose
	// sessions register waiters; "" for one without (the registration is
	// checked then). The service chooses by the plugin's kind.
	Waiter string
	// Origin is OriginCall or OriginSpool; Spool is the file's name for a
	// spool file.
	Origin string
	Spool  string
	// The envelope: integration, harness version, projection id.
	Integration    string
	HarnessVersion string
	Projection     string
	// Cut counts the observations the sender dropped or that passed a
	// bound; Unkeyed the items without an identity. Neither has an
	// identity: a retried report counts them again.
	Cut     int
	Unkeyed int
	// Hold asks that a report refused only because its session or its
	// load is not registered yet (not_registered, stale_load) change
	// nothing and answer Held: the spool keeps a young file for a later
	// pass.
	Hold  bool
	Items []harness.UsageItem
	// Declared is the declaration of the session's plugin in effect now,
	// in its stored form; each new item names it.
	Declared *harness.DeclaredUsage
	// Home is the home directory the integration states for the session,
	// "" when it states none; Provider is the session's provider.
	// Responses are the model responses the items prove: an
	// item recorded now raises its key's joined response marks on
	// Provider and Home. Without Home or Provider they are not used.
	Provider  string
	Home      string
	Responses []JoinedResponse
}

// ItemResult is the result of one item: Result is recorded, repeat or
// refused; State and Reason are the stored item's or the refusal's.
type ItemResult struct {
	Result string `json:"result"`
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// UsageRecorded is the result of a report: one result per item, and the
// refusal of the report as a whole ("" when the session's series took it).
type UsageRecorded struct {
	Items   []ItemResult
	Refused string
	// Held says that a report with Hold changed nothing, because its
	// session or load is not registered yet; Items is then empty.
	Held bool
}

// RecordUsageItems records a report's items in one transaction.
func (s *Store) RecordUsageItems(ctx context.Context, r UsageReport) (UsageRecorded, error) {
	if !short(r.Session) || !short(r.Harness) || len(r.Harness) > 64 || len(r.Waiter) > 128 ||
		(r.Origin != OriginCall && r.Origin != OriginSpool) || (r.Origin == OriginSpool) != (r.Spool != "") || len(r.Spool) > 128 ||
		r.Cut < 0 || r.Unkeyed < 0 || len(r.Items) > harness.MaxReportItems {
		return UsageRecorded{}, ErrInvalid
	}
	for _, it := range r.Items {
		if !it.Valid() {
			return UsageRecorded{}, ErrInvalid
		}
	}
	var out UsageRecorded
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = UsageRecorded{Items: make([]ItemResult, len(r.Items))}
		if r.Spool != "" {
			seen, err := spoolSeen(ctx, tx, r.Spool)
			if err != nil || seen {
				for i := range out.Items {
					out.Items[i].Result = ResultRepeat
				}
				return err
			}
		}
		pending := 0
		for i, it := range r.Items {
			var state, reason string
			err := tx.QueryRowContext(ctx, `SELECT state,reason FROM usage_items WHERE session=? AND key=?`, r.Session, it.Key).Scan(&state, &reason)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				pending++
			case err != nil:
				return err
			default:
				out.Items[i] = ItemResult{Result: ResultRepeat, State: state, Reason: reason}
			}
		}
		if pending == 0 && r.Cut == 0 && r.Unkeyed == 0 {
			return settleSpool(ctx, tx, r.Spool)
		}
		role, refused, err := usageAuthority(ctx, tx, r)
		if err != nil {
			return err
		}
		if r.Hold && (refused == RefusedNotRegistered || refused == RefusedStaleLoad) {
			// Nothing is written: a later call decides.
			out = UsageRecorded{Held: true}
			return nil
		}
		if refused != "" && refused != RefusedStaleLoad {
			out.Refused = refused
			for i := range out.Items {
				if out.Items[i].Result == "" {
					out.Items[i] = ItemResult{Result: ResultRefused, Reason: refused}
				}
			}
			if r.Spool != "" {
				if err := countSpool(ctx, tx, refused, r.Harness, 1); err != nil {
					return err
				}
			}
			return settleSpool(ctx, tx, r.Spool)
		}
		if err := ensureSeries(ctx, tx, r.Session, r.Harness, role); err != nil {
			return err
		}
		if refused == "" {
			if _, err := tx.ExecContext(ctx, `UPDATE usage_series SET integration=?,harness_version=?,projection=?,cut=cut+?,unkeyed=unkeyed+?,
  home=COALESCE(?,home) WHERE session=?`,
				usageText(r.Integration, 128), usageText(r.HarnessVersion, 64), usageText(r.Projection, 64), r.Cut, r.Unkeyed, homeArg(r.Home),
				r.Session); err != nil {
				return err
			}
		}
		out.Refused = refused
		received := now()
		declared, err := declarationID(ctx, tx, r.Declared)
		if err != nil {
			return err
		}
		for i, it := range r.Items {
			if out.Items[i].Result != "" {
				continue
			}
			// An earlier item of this report may have had the same key.
			var state, reason string
			err := tx.QueryRowContext(ctx, `SELECT state,reason FROM usage_items WHERE session=? AND key=?`, r.Session, it.Key).Scan(&state, &reason)
			if err == nil {
				out.Items[i] = ItemResult{Result: ResultRepeat, State: state, Reason: reason}
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			res, err := insertItem(ctx, tx, r, it, refused, received, declared)
			if err != nil {
				return err
			}
			out.Items[i] = res
			if res.State == ItemRecorded && r.Provider != "" && r.Home != "" && !it.At.IsZero() {
				for _, resp := range r.Responses {
					if resp.Key != it.Key || resp.Model == "" {
						continue
					}
					if err := recordJoinedResponse(ctx, tx, r.Provider, r.Home, resp.Model, Stamp(it.At), r.Session); err != nil {
						return err
					}
				}
			}
		}
		return settleSpool(ctx, tx, r.Spool)
	})
	return out, err
}

// usageAuthority resolves the role a report's items go under and checks the
// session's evidence: the joined registration, the role, then the load. It
// returns the refusal's reason, "" when the series takes the report.
func usageAuthority(ctx context.Context, tx *sql.Tx, r UsageReport) (role, refused string, err error) {
	if refused, err = usageSession(ctx, tx, r.Session); err != nil || refused != "" {
		return "", refused, err
	}
	b, err := sessionRole(ctx, tx, r.Session)
	if err != nil {
		return "", "", err
	}
	if r.Waiter == "" {
		if b.State == SessionRetired {
			return "", RefusedRetired, nil
		}
		return b.Role, "", nil
	}
	var pair bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_loads WHERE session=? AND waiter=?)`, r.Session, r.Waiter).Scan(&pair); err != nil {
		return "", "", err
	}
	if !pair {
		return b.Role, RefusedStaleLoad, nil
	}
	return b.Role, "", nil
}

// usageSession says whether token usage is taken for a session, by the
// ledger's own records: "" when it has a joined registration (a waiter, a
// roster entry of a session or a binding to a role), else
// RefusedNotRegistered. A delivery address alone (an originators row
// without a waiter) is not one.
func usageSession(ctx context.Context, q querier, session string) (refused string, err error) {
	var joined bool
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM originators WHERE id=?1 AND waiter IS NOT NULL)
OR EXISTS(SELECT 1 FROM agents WHERE originator=?1 AND kind='session') OR EXISTS(SELECT 1 FROM session_roles WHERE session=?1)`, session).Scan(&joined)
	if err != nil || joined {
		return "", err
	}
	return RefusedNotRegistered, nil
}

// ensureSeries makes the session's series row when it has none, with the
// repository of the session's current roster entry.
func ensureSeries(ctx context.Context, tx *sql.Tx, session, harnessName, role string) error {
	var repository string
	err := tx.QueryRowContext(ctx, currentAgentSQL("ca.repository", "?", false), session).Scan(&repository)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO usage_series(session,harness,role,repository,created_at) VALUES(?,?,?,?,?) ON CONFLICT(session) DO NOTHING`,
		session, harnessName, role, usageText(repository, 4096), now())
	return err
}

// insertItem stores one new item and its token rows, and moves the
// series' first and last observation for a recorded one.
func insertItem(ctx context.Context, tx *sql.Tx, r UsageReport, it harness.UsageItem, refused, received string, declared sql.NullInt64) (ItemResult, error) {
	u := it.Usage
	state, reason := ItemRecorded, u.Check()
	switch {
	case refused != "":
		state, reason = ItemRefused, refused
	case reason == harness.ReasonUnattributed:
		state = ItemUnattributed
	case reason != "":
		state = ItemUnreadable
	}
	if state != ItemRecorded && state != ItemUnattributed {
		u = harness.TurnUsage{}
	}
	var observed sql.NullString
	if !it.At.IsZero() {
		observed = sql.NullString{String: Stamp(it.At.UTC()), Valid: true}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO usage_items(session,key,state,reason,agent,turn,observed_at,received_at,load,origin,decoder,source,partial,caveat,declaration)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, r.Session, it.Key, state, usageText(reason, 64), it.Agent, it.Turn, observed, received, r.Waiter, r.Origin,
		usageText(u.Decoder, 64), u.Source, u.Partial, u.Caveat, declared)
	if err != nil {
		return ItemResult{}, fmt.Errorf("usage item: %w", err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return ItemResult{}, err
	}
	for _, m := range u.Models {
		args := []any{seq, m.Model, m.Use, m.ModelFrom}
		for _, k := range m.Kinds() {
			var n sql.NullInt64
			if k.State == harness.TokensReported {
				n = sql.NullInt64{Int64: k.Value, Valid: true}
			}
			args = append(args, n, k.State)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_item_tokens(item,model,use,model_from,input,input_state,output,output_state,
cache_read,cache_read_state,cache_write,cache_write_state,reasoning,reasoning_state) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, args...); err != nil {
			return ItemResult{}, fmt.Errorf("usage item: %w", err)
		}
	}
	if state == ItemRecorded && observed.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE usage_series SET first_at=CASE WHEN first_at IS NULL OR ?1<first_at THEN ?1 ELSE first_at END,
last_at=CASE WHEN last_at IS NULL OR ?1>last_at THEN ?1 ELSE last_at END WHERE session=?2`, observed.String, r.Session); err != nil {
			return ItemResult{}, err
		}
	}
	result := ResultRecorded
	if state == ItemRefused {
		result = ResultRefused
	}
	return ItemResult{Result: result, State: state, Reason: reason}, nil
}

func spoolSeen(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var seen bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_spool_seen WHERE name=?)`, name).Scan(&seen)
	return seen, err
}

// settleSpool records a spool file's name as applied, keeping the newest
// usageSpoolSeenKept names. It does nothing for a call.
func settleSpool(ctx context.Context, tx *sql.Tx, name string) error {
	if name == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_spool_seen(name,at) VALUES(?,?) ON CONFLICT(name) DO NOTHING`, name, now()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM usage_spool_seen WHERE seq IN
(SELECT seq FROM usage_spool_seen ORDER BY seq DESC LIMIT -1 OFFSET ?)`, usageSpoolSeenKept)
	return err
}

func countSpool(ctx context.Context, tx *sql.Tx, reason, harnessName string, n int) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO usage_spool_counts(reason,harness,count) VALUES(?,?,?) ON CONFLICT(reason,harness) DO UPDATE SET count=count+excluded.count`, reason, harnessName, n)
	return err
}

// CountUsageSpool counts a spool entry the drain refused or removed for
// reason, under the plugin it names (harnessName, "" when no
// plugin is known). With a name, it counts once per name: a
// file seen again after its count (a removal that failed) is not counted
// again.
func (s *Store) CountUsageSpool(ctx context.Context, reason, harnessName, name string) error {
	if !short(reason) || len(reason) > 64 || len(harnessName) > 64 || len(name) > 128 {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if name != "" {
			if seen, err := spoolSeen(ctx, tx, name); err != nil || seen {
				return err
			}
		}
		if err := countSpool(ctx, tx, reason, harnessName, 1); err != nil {
			return err
		}
		return settleSpool(ctx, tx, name)
	})
}

// RecordUsageLoss sets the loss state that a spool flag claims: for
// session, the series' loss state; for "" (the flag lost-any), the
// ledger's. The state is sticky and set once; its time is the first set. A
// session the ledger has no record of is refused (RefusedNotRegistered),
// counted once per flag name, and makes no series. harnessName is the
// session's plugin.
func (s *Store) RecordUsageLoss(ctx context.Context, session, harnessName, name string) (refused string, err error) {
	if len(session) > 256 || (session != "" && (!short(harnessName) || len(harnessName) > 64)) || !short(name) || len(name) > 128 {
		return "", ErrInvalid
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		refused = ""
		at := now()
		if session == "" {
			_, err := tx.ExecContext(ctx, `INSERT INTO usage_lost(id,since) VALUES(1,?) ON CONFLICT(id) DO NOTHING`, at)
			return err
		}
		if refused, err = usageSession(ctx, tx, session); err != nil {
			return err
		}
		if refused != "" {
			if seen, err := spoolSeen(ctx, tx, name); err != nil || seen {
				return err
			}
			if err := countSpool(ctx, tx, refused, harnessName, 1); err != nil {
				return err
			}
			return settleSpool(ctx, tx, name)
		}
		b, err := sessionRole(ctx, tx, session)
		if err != nil {
			return err
		}
		if err := ensureSeries(ctx, tx, session, harnessName, b.Role); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE usage_series SET lost_at=? WHERE session=? AND lost_at IS NULL`, at, session)
		return err
	})
	return refused, err
}

// recordLoad adds a load to the session's usage history in a
// registration's transaction and keeps the newest usageLoadsKept.
// A load that registers again moves to the front: its row is written
// again and gets the next sequence.
func recordLoad(ctx context.Context, tx *sql.Tx, session, waiter string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_loads WHERE session=? AND waiter=?`, session, waiter); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_loads(session,waiter,at) VALUES(?,?,?)`, session, waiter, now()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM usage_loads WHERE seq IN
(SELECT seq FROM usage_loads WHERE session=? ORDER BY seq DESC LIMIT -1 OFFSET ?)`, session, usageLoadsKept)
	return err
}

// UsageSeries is one session's series as stored.
type UsageSeries struct {
	Session        string
	Harness        string
	Role           string
	Repository     string
	Integration    string
	HarnessVersion string
	Projection     string
	FirstAt        string // "" before the first recorded observation
	LastAt         string
	Cut            int
	Unkeyed        int
	LostAt         string // "" while no loss was claimed
	CreatedAt      string
}

// UsageItemRow is one stored item with its token rows.
type UsageItemRow struct {
	Seq        int64
	Key        string
	State      string
	Reason     string
	Agent      string
	Turn       string
	ObservedAt string
	ReceivedAt string
	Load       string
	Origin     string
	Models     []ModelUsage
}

// UsageSeriesOf returns a session's series and its items in receive
// order, in one snapshot; ErrNotFound when it has none.
func (s *Store) UsageSeriesOf(ctx context.Context, session string) (UsageSeries, []UsageItemRow, error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return UsageSeries{}, nil, err
	}
	defer tx.Rollback()
	var x UsageSeries
	err = tx.QueryRowContext(ctx, `SELECT session,harness,role,repository,integration,harness_version,projection,COALESCE(first_at,''),COALESCE(last_at,''),
cut,unkeyed,COALESCE(lost_at,''),created_at FROM usage_series WHERE session=?`, session).Scan(&x.Session, &x.Harness, &x.Role, &x.Repository,
		&x.Integration, &x.HarnessVersion, &x.Projection, &x.FirstAt, &x.LastAt, &x.Cut, &x.Unkeyed, &x.LostAt, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UsageSeries{}, nil, ErrNotFound
	}
	if err != nil {
		return UsageSeries{}, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,key,state,reason,agent,turn,COALESCE(observed_at,''),received_at,load,origin FROM usage_items WHERE session=? ORDER BY seq`, session)
	if err != nil {
		return UsageSeries{}, nil, err
	}
	var items []UsageItemRow
	for rows.Next() {
		var it UsageItemRow
		if err := rows.Scan(&it.Seq, &it.Key, &it.State, &it.Reason, &it.Agent, &it.Turn, &it.ObservedAt, &it.ReceivedAt, &it.Load, &it.Origin); err != nil {
			rows.Close()
			return UsageSeries{}, nil, err
		}
		items = append(items, it)
	}
	if err := rows.Close(); err != nil {
		return UsageSeries{}, nil, err
	}
	for i := range items {
		rows, err := tx.QueryContext(ctx, `SELECT model,use,model_from,input,input_state,output,output_state,cache_read,cache_read_state,
cache_write,cache_write_state,reasoning,reasoning_state FROM usage_item_tokens WHERE item=? ORDER BY model,use`, items[i].Seq)
		if err != nil {
			return UsageSeries{}, nil, err
		}
		for rows.Next() {
			var m ModelUsage
			dest := []any{&m.Model, &m.Use, &m.ModelFrom}
			for _, k := range []*TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite, &m.Reasoning} {
				dest = append(dest, &k.Tokens, &k.State)
			}
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return UsageSeries{}, nil, err
			}
			items[i].Models = append(items[i].Models, m)
		}
		if err := rows.Close(); err != nil {
			return UsageSeries{}, nil, err
		}
	}
	return x, items, tx.Commit()
}

// UsageSpool is the drain's ledger-wide record: counts by reason (summed
// over the plugins) and the time the lost-any state was first set ("" while
// unset).
type UsageSpool struct {
	Counts  map[string]int
	LostAny string
}

// UsageSpoolState reads the drain's ledger-wide record.
func (s *Store) UsageSpoolState(ctx context.Context) (UsageSpool, error) {
	out := UsageSpool{Counts: map[string]int{}}
	rows, err := s.db.QueryContext(ctx, `SELECT reason,sum(count) FROM usage_spool_counts GROUP BY reason`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var reason string
		var n int
		if err := rows.Scan(&reason, &n); err != nil {
			rows.Close()
			return out, err
		}
		out.Counts[reason] = n
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT since FROM usage_lost WHERE id=1`).Scan(&out.LostAny)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return out, err
}

// UsageLoads lists a session's loads in its usage history, newest first.
func (s *Store) UsageLoads(ctx context.Context, session string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT waiter FROM usage_loads WHERE session=? ORDER BY seq DESC`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// usageText is s as valid UTF-8 cut to n bytes.
func usageText(s string, n int) string { return clipBytes(strings.ToValidUTF8(s, ""), n) }
