package task

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Reads of the token usage record. The service folds the records into the
// answer; this file only selects them, in one read snapshot.

// States a usage read gives beside the stored ones.
const (
	// UsageRecovered is a prompted turn that ended without a turn end the
	// host wrote: no usage_turns row exists for it, so its usage is
	// unknown.
	UsageRecovered = "recovered"
	// UsageUnattributed is a reported item whose tokens have neither a
	// model nor a use (ItemUnattributed): its rows are a remainder that
	// no total holds.
	UsageUnattributed = "unattributed"
	// UsageRefused is a reported item that its series did not take
	// (ItemRefused): it has no numbers.
	UsageRefused = "refused"
)

// Sources of a usage record (UsageRecord.Source).
const (
	UsageFromTurn = "turn" // an executor turn: a usage_turns row, or a recovered turn
	UsageFromItem = "item" // an item that a session reported: a usage_items row
)

// UsageSelection picks the records of a usage read. Times are ledger stamps
// (TimeLayout); "" leaves that side open. Holder keeps only the turns of
// the tasks that originator holds now; TaskID only that task's turns; with
// both, that task's turns while that originator holds it. With either, a
// record without a task is out: a turn without an attempt, and every
// reported item.
//
// Wider, when set, is a range that holds the selection's range: the read
// then gives the records of Wider, in the same snapshot, so that a caller
// can fold the selection and its surroundings from one read.
// Every count of the read that has a range (the remote delegations) stays
// of Since and Until.
type UsageSelection struct {
	Since, Until string
	Holder       string
	TaskID       string
	Wider        *UsageSpan
	// Delegation, when set, asks for the delegated work in the same
	// snapshot; not with a holder or a task.
	Delegation *DelegationSelection
	// AsOf is the read's time, taken before its snapshot began: a turn
	// that runs in the snapshot ended, if at all, after it. Running turns
	// are counted only when Until is open or after it.
	AsOf string
}

// UsageSpan is a time range of ledger stamps: Since inclusive, Until
// exclusive, "" open.
type UsageSpan struct{ Since, Until string }

// UsageRecord is one selected record: an executor turn or a reported item
// in one form. It has its keys for grouping, its state and,
// when it has numbers, its token rows. State is a usage_turns state,
// UsageRecovered, UsageUnattributed or UsageRefused; a recorded item
// reads UsageReported. A recovered turn has no rows, no harness from an
// envelope (the context's provider stands in) and no seq. An item has no
// attempt and no task; its session is its series' native session key, its
// time the observation's (its receipt when the item states none).
type UsageRecord struct {
	Source     string
	SessionID  string
	Seq        int64
	AttemptID  string
	TaskID     string
	At         string
	Repository string
	// Harness is the plugin name: an executor turn's provider, an item's
	// series' harness.
	Harness string
	State   string
	Reason  string
	Partial string
	Caveat  string
	// Declaration is the id of the stored declaration the row names
	// (UsageRead.Declarations); 0 when none was recorded.
	Declaration int64
	Models      []ModelUsage
}

// UsageRead is what a usage read knows beside its records.
type UsageRead struct {
	// CapturedSince is the time from which every ended prompted turn has a
	// usage row or is read as recovered. Before it, a turn without a row is
	// not known.
	CapturedSince string
	// RemoteDelegations counts the delegations to paired machines that the
	// selection's originator (every originator without a holder) made in
	// the range; their usage is on the other machine.
	RemoteDelegations int
	// Remote is the same count by the machine that took the delegations
	// and the history of that machine that took them (the forward's
	// machine id and history epoch), in that order.
	Remote []RemoteDelegations
	// Declarations are the ledger's stored declarations by id.
	Declarations map[int64]harness.DeclaredUsage
	// Items is the record of the reported items as a source;
	// nil for a holder's or a task's read, which selects none.
	Items *UsageItemsRead
	// TasksSince is the creation time of the ledger's first task, read
	// with the delegated work; "" when the ledger has none.
	TasksSince string
	// Running counts, by the context's provider, the turns of the scope
	// that a session runs now (an attempt in a live phase): their usage
	// comes with their turn end, so no record holds it yet. Only a read
	// whose range is open at its end or ends after now has them.
	Running map[string]int
}

// RemoteDelegations counts the committed delegations that one history
// of one machine took.
//
// Newest is the newest creation time that the other machine gave a task
// of them, by its own clock (a ledger stamp; "" when none has one), and
// Untimed counts those without such a time.
type RemoteDelegations struct {
	MachineID string
	Epoch     string
	Count     int
	Newest    string
	Untimed   int
}

// UsageItemsRead says what the ledger knows about the reported items as a
// whole. No part of it is scoped to the read's range: a loss has no time,
// and a cut or an unkeyed count has none either.
type UsageItemsRead struct {
	// Since is the first recorded observation of any series; "" when the
	// ledger holds none. Before it, the usage of sessions is not known.
	Since string
	// Cut counts the observations that passed a bound or that a sender
	// dropped, Unkeyed the items without an identity; each with the
	// number of series that have one. They hold no token number.
	Cut, CutSeries         int
	Unkeyed, UnkeyedSeries int
	// LostSeries counts the series with the loss state; LostSince is the
	// first time one was set ("" when none).
	LostSeries int
	LostSince  string
	// LostAny is the time the ledger's loss state with no series was set
	// ("" while unset).
	LostAny string
	// Refused counts the spool entries the drain refused, by reason and
	// plugin.
	Refused map[SpoolRefusal]int
}

// SpoolRefusal is the key of a refused spool entry's count:
// its reason and the plugin that the entry named ("" when none is
// known).
type SpoolRefusal struct {
	Reason, Harness string
}

// ReadUsage calls each for every selected record, in one read snapshot: the
// turns with a row in the range, the recovered turns in the range from
// CapturedSince on, then, without a holder and a task, the reported items
// in the range, by time. With UsageSelection.Wider the records are those of
// that range. The remote count uses the selection's range.
func (s *Store) ReadUsage(ctx context.Context, sel UsageSelection, each func(UsageRecord) error) (UsageRead, error) {
	if sel.AsOf == "" {
		// Taken before the snapshot begins.
		sel.AsOf = now()
	}
	tx, err := s.db.begin(ctx)
	if err != nil {
		return UsageRead{}, err
	}
	defer tx.Rollback()
	out, err := readUsage(ctx, tx, sel, each)
	if err != nil {
		return UsageRead{}, err
	}
	return out, tx.Commit()
}

// ReadUsage is the same read in the task snapshot, with the attempts and
// their rows of the same view. sel.AsOf must be a time taken
// before the snapshot began.
func (r taskSnapshot) ReadUsage(ctx context.Context, sel UsageSelection, each func(UsageRecord) error) (UsageRead, error) {
	if sel.AsOf == "" {
		return UsageRead{}, ErrInvalid
	}
	return readUsage(ctx, r.q, sel, each)
}

// readUsage is ReadUsage on a read transaction that its caller holds.
func readUsage(ctx context.Context, tx querier, sel UsageSelection, each func(UsageRecord) error) (UsageRead, error) {
	if d := sel.Delegation; d != nil && (sel.Holder != "" || sel.TaskID != "" || d.Hours.Since == "" || d.Hours.Until == "") {
		return UsageRead{}, ErrInvalid
	}
	var err error
	var out UsageRead
	if err := tx.QueryRowContext(ctx, `SELECT since FROM usage_capture WHERE id=1`).Scan(&out.CapturedSince); err != nil {
		return UsageRead{}, err
	}
	if out.Declarations, err = usageDeclarations(ctx, tx); err != nil {
		return UsageRead{}, err
	}
	// The records are those of the wider range when one is set; the
	// remote count below keeps the selection's own.
	records := sel
	if sel.Wider != nil {
		records.Since, records.Until = sel.Wider.Since, sel.Wider.Until
	}
	if err := usageRows(ctx, tx, records, each); err != nil {
		return UsageRead{}, err
	}
	if err := recoveredTurns(ctx, tx, records, max(records.Since, out.CapturedSince), each); err != nil {
		return UsageRead{}, err
	}
	if sel.Until == "" || sel.Until > sel.AsOf {
		if out.Running, err = runningTurns(ctx, tx, sel); err != nil {
			return UsageRead{}, err
		}
	}
	if sel.Holder == "" && sel.TaskID == "" {
		if err := usageItemRows(ctx, tx, records, each); err != nil {
			return UsageRead{}, err
		}
		if out.Items, err = usageItemsRead(ctx, tx); err != nil {
			return UsageRead{}, err
		}
	}
	if sel.Delegation != nil {
		if out.TasksSince, err = readDelegation(ctx, tx, sel, records); err != nil {
			return UsageRead{}, err
		}
	}
	if sel.TaskID == "" {
		// One row for each delegation, with the creation time that the
		// other machine gave its task (the reference's detail, which
		// commits with the forward).
		rows, err := tx.QueryContext(ctx, `SELECT f.machine_id, f.epoch, COALESCE(json_extract(r.detail,'$.createdAt'),'')
FROM forwards f LEFT JOIN remote_tasks r ON r.forward_id=f.id WHERE f.kind='delegate' AND f.state='committed'
AND (?1='' OR f.originator=?1) AND (?2='' OR f.created_at>=?2) AND (?3='' OR f.created_at<?3) ORDER BY f.machine_id, f.epoch`, sel.Holder, sel.Since, sel.Until)
		if err != nil {
			return UsageRead{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var machine, epoch, created string
			if err := rows.Scan(&machine, &epoch, &created); err != nil {
				return UsageRead{}, err
			}
			if n := len(out.Remote); n == 0 || out.Remote[n-1].MachineID != machine || out.Remote[n-1].Epoch != epoch {
				out.Remote = append(out.Remote, RemoteDelegations{MachineID: machine, Epoch: epoch})
			}
			r := &out.Remote[len(out.Remote)-1]
			r.Count++
			if at, err := time.Parse(time.RFC3339Nano, created); err != nil {
				r.Untimed++
			} else if stamp := Stamp(at); stamp > r.Newest {
				r.Newest = stamp
			}
			out.RemoteDelegations++
		}
		if err := rows.Err(); err != nil {
			return UsageRead{}, err
		}
		rows.Close()
	}
	return out, nil
}

// usageScope is the holder and task filter of a turn joined to its task
// t, as text, so that a task's or a holder's read uses the attempt and
// holder indexes instead of every turn in the range. Both apply when both
// are set.
func usageScope(sel UsageSelection) (string, []any) {
	var where string
	var args []any
	// A swarm member's turns count under its parent: the parent's task
	// and its holder (each turn once); a member task's holder is its
	// parent.
	if sel.TaskID != "" {
		where, args = where+` AND t.id IN (SELECT ? UNION ALL SELECT mt.id FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id
  WHERE m.parent_task=?)`, append(args, sel.TaskID, sel.TaskID)
	}
	if sel.Holder != "" {
		where, args = where+` AND COALESCE(t.route,t.originator) IN (SELECT ? UNION ALL SELECT p.id FROM tasks p
  WHERE COALESCE(p.route,p.originator)=? AND p.id IN (SELECT parent_task FROM swarm_members))`, append(args, sel.Holder, sel.Holder)
	}
	return where, args
}

// usageIDs are the attempt and task columns of a turn of attempt column
// attempt joined to its task t: a holder's read names a swarm member's
// turn by its parent and no attempt (the caller sees only the parent); the
// owner's read keeps the member's.
func usageIDs(sel UsageSelection, attempt string) (string, string) {
	if sel.Holder == "" {
		return `COALESCE(` + attempt + `,'')`, `COALESCE(t.id,'')`
	}
	return `CASE WHEN EXISTS(SELECT 1 FROM swarm_members m WHERE m.context_id=t.context_id) THEN '' ELSE COALESCE(` + attempt + `,'') END`,
		`COALESCE(` + publicTask + `,'')`
}

// usageRange is a half-open time range on the expression at, as text
// and its arguments. Each bound is a direct comparison, added
// only when it is set: an optional form such as (?=” OR at<?) hides the
// bound from the planner, and a range then visits every later row.
func usageRange(at, since, until string) (string, []any) {
	var where []string
	var args []any
	if since != "" {
		where, args = append(where, at+`>=?`), append(args, since)
	}
	if until != "" {
		where, args = append(where, at+`<?`), append(args, until)
	}
	if where == nil {
		return `1=1`, nil
	}
	return strings.Join(where, ` AND `), args
}

// The token columns of a row k of usage_tokens or usage_item_tokens, as
// streamRecords scans them after a record's own columns.
const usageTokenColumns = `k.model,k.use,k.model_from,k.input,k.input_state,k.output,k.output_state,k.cache_read,k.cache_read_state,
k.cache_write,k.cache_write_state,k.reasoning,k.reasoning_state`

// streamRecords hands each record of rows to each, with its token rows.
// A row holds a record's columns (head gives their destinations) and then
// usageTokenColumns of one token row, NULL when the record has none; the
// rows of one record are adjacent.
func streamRecords(rows *sql.Rows, source string, head func(*UsageRecord) []any, each func(UsageRecord) error) error {
	defer rows.Close()
	var cur *UsageRecord
	for rows.Next() {
		r := UsageRecord{Source: source}
		var model, use, from sql.NullString
		var m ModelUsage
		dest := append(head(&r), &model, &use, &from)
		states := make([]sql.NullString, 5)
		for i, k := range []*TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite, &m.Reasoning} {
			dest = append(dest, &k.Tokens, &states[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if cur != nil && (cur.SessionID != r.SessionID || cur.Seq != r.Seq) {
			if err := each(*cur); err != nil {
				return err
			}
			cur = nil
		}
		if cur == nil {
			cur = &r
		}
		if from.Valid {
			m.Model, m.Use, m.ModelFrom = model.String, use.String, from.String
			m.Input.State, m.Output.State, m.CacheRead.State = states[0].String, states[1].String, states[2].String
			m.CacheWrite.State, m.Reasoning.State = states[3].String, states[4].String
			cur.Models = append(cur.Models, m)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if cur != nil {
		return each(*cur)
	}
	return nil
}

// usageRows streams the turns with a row and their token rows, one turn
// at a time.
func usageRows(ctx context.Context, q querier, sel UsageSelection, each func(UsageRecord) error) error {
	scope, args := usageScope(sel)
	during, bounds := usageRange(`u.ended_at`, sel.Since, sel.Until)
	from := `usage_turns u LEFT JOIN attempts a ON a.id=u.attempt_id LEFT JOIN tasks t ON t.id=a.task_id`
	if scope != "" {
		from = `tasks t JOIN attempts a ON a.task_id=t.id JOIN usage_turns u ON u.attempt_id=a.id`
	}
	attempt, taskID := usageIDs(sel, `u.attempt_id`)
	rows, err := q.QueryContext(ctx, `SELECT u.session_id,u.seq,`+attempt+`,`+taskID+`,u.ended_at,u.repository,u.provider,
u.state,u.reason,u.partial,u.caveat,COALESCE(u.declaration,0),`+usageTokenColumns+`
FROM `+from+` LEFT JOIN usage_tokens k ON k.session_id=u.session_id AND k.seq=u.seq
WHERE `+during+scope+`
ORDER BY u.session_id,u.seq,k.model,k.use`, append(bounds, args...)...)
	if err != nil {
		return err
	}
	return streamRecords(rows, UsageFromTurn, func(r *UsageRecord) []any {
		return []any{&r.SessionID, &r.Seq, &r.AttemptID, &r.TaskID, &r.At, &r.Repository, &r.Harness, &r.State, &r.Reason, &r.Partial, &r.Caveat, &r.Declaration}
	}, each)
}

// usageItemRows streams the reported items of the range with their token
// rows, in the order of their times. An item's time is its observation,
// else its receipt; the index usage_items_at holds that expression, so a range
// reads only its own items. A recorded item reads UsageReported; the other
// item states keep their names. An unattributed item keeps its rows, for a
// caller that shows the remainder.
func usageItemRows(ctx context.Context, q querier, sel UsageSelection, each func(UsageRecord) error) error {
	during, bounds := usageRange(`COALESCE(i.observed_at,i.received_at)`, sel.Since, sel.Until)
	rows, err := q.QueryContext(ctx, `SELECT i.session,i.seq,COALESCE(i.observed_at,i.received_at),x.repository,x.harness,
CASE i.state WHEN 'recorded' THEN 'reported' ELSE i.state END,i.reason,i.partial,i.caveat,COALESCE(i.declaration,0),`+usageTokenColumns+`
FROM usage_items i JOIN usage_series x ON x.session=i.session LEFT JOIN usage_item_tokens k ON k.item=i.seq
WHERE `+during+`
ORDER BY COALESCE(i.observed_at,i.received_at),i.seq,k.model,k.use`, bounds...)
	if err != nil {
		return err
	}
	return streamRecords(rows, UsageFromItem, func(r *UsageRecord) []any {
		return []any{&r.SessionID, &r.Seq, &r.At, &r.Repository, &r.Harness, &r.State, &r.Reason, &r.Partial, &r.Caveat, &r.Declaration}
	}, each)
}

// usageItemsRead reads the ledger's record of the reported items as a
// source.
func usageItemsRead(ctx context.Context, q querier) (*UsageItemsRead, error) {
	out := &UsageItemsRead{Refused: map[SpoolRefusal]int{}}
	err := q.QueryRowContext(ctx, `SELECT COALESCE(min(first_at),''),COALESCE(sum(cut),0),count(CASE WHEN cut>0 THEN 1 END),
COALESCE(sum(unkeyed),0),count(CASE WHEN unkeyed>0 THEN 1 END),count(lost_at),COALESCE(min(lost_at),'') FROM usage_series`).Scan(
		&out.Since, &out.Cut, &out.CutSeries, &out.Unkeyed, &out.UnkeyedSeries, &out.LostSeries, &out.LostSince)
	if err != nil {
		return nil, err
	}
	if err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT since FROM usage_lost WHERE id=1),'')`).Scan(&out.LostAny); err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT reason,harness,count FROM usage_spool_counts WHERE count>0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k SpoolRefusal
		var n int
		if err := rows.Scan(&k.Reason, &k.Harness, &n); err != nil {
			return nil, err
		}
		out.Refused[k] = n
	}
	return out, rows.Err()
}

// runningTurns counts the turns of the selection's scope that a session
// runs now, by the context's provider: an attempt with a session in phase
// pending, running or cancelling. Such a turn has no usage row until its
// turn end is imported, and it is not a recovered turn either
// (recoveredTurns takes ended phases only), so a read lists it as not
// counted instead of leaving it out silently. A draining attempt is not
// one: the import of its turn end wrote its row and made it draining in
// one transaction; it waits only for stop evidence.
func runningTurns(ctx context.Context, q querier, sel UsageSelection) (map[string]int, error) {
	scope, args := usageScope(sel)
	rows, err := q.QueryContext(ctx, `SELECT c.provider, count(*) FROM attempts a JOIN tasks t ON t.id=a.task_id JOIN contexts c ON c.id=t.context_id
WHERE a.session_id IS NOT NULL AND a.phase IN ('pending','running','cancelling')`+scope+`
GROUP BY c.provider`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out map[string]int
	for rows.Next() {
		var provider string
		var n int
		if err := rows.Scan(&provider, &n); err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string]int{}
		}
		out[provider] = n
	}
	return out, rows.Err()
}

// recoveredTurns streams the prompted turns that ended with no row:
// an attempt that a host ran as a turn (it has a session and
// a host turn), in an ended phase, with no usage_turns row. Its time is
// its end, else its start. The range seeks that time in the partial index
// attempts_usage_recovered, which repeats the predicates below. Without a
// task or a holder the attempts lead the join (CROSS JOIN fixes the
// order, whatever the tables' statistics say), so a range reads only its
// own attempts; with one, the task leads and its attempts are filtered.
func recoveredTurns(ctx context.Context, q querier, sel UsageSelection, since string, each func(UsageRecord) error) error {
	scope, args := usageScope(sel)
	during, bounds := usageRange(`COALESCE(a.ended_at,a.created_at)`, since, sel.Until)
	from := `attempts a CROSS JOIN tasks t ON t.id=a.task_id CROSS JOIN contexts c ON c.id=t.context_id`
	if scope != "" {
		from = `tasks t JOIN attempts a ON a.task_id=t.id JOIN contexts c ON c.id=t.context_id`
	}
	attempt, taskID := usageIDs(sel, `a.id`)
	rows, err := q.QueryContext(ctx, `SELECT a.session_id,`+attempt+`,`+taskID+`,COALESCE(a.ended_at,a.created_at),
COALESCE((SELECT g.repository FROM agents g WHERE g.kind='executor' AND g.native_key=t.context_id),''),c.provider
FROM `+from+`
WHERE a.session_id IS NOT NULL AND a.host_turn IS NOT NULL AND a.phase IN ('ended','cancelled','interrupted','uncertain','resolved')
AND `+during+scope+`
AND NOT EXISTS(SELECT 1 FROM usage_turns u WHERE u.attempt_id=a.id)
ORDER BY a.sequence`, append(bounds, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		r := UsageRecord{Source: UsageFromTurn, State: UsageRecovered}
		if err := rows.Scan(&r.SessionID, &r.AttemptID, &r.TaskID, &r.At, &r.Repository, &r.Harness); err != nil {
			return err
		}
		if err := each(r); err != nil {
			return err
		}
	}
	return rows.Err()
}
