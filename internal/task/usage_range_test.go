package task

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// capturedQuery records the query a read ran, so a test explains the
// production text and not a copy of it.
type capturedQuery struct {
	*sql.DB
	query string
	args  []any
}

func (q *capturedQuery) QueryContext(ctx context.Context, s string, args ...any) (*sql.Rows, error) {
	q.query, q.args = s, args
	return q.DB.QueryContext(ctx, s, args...)
}

func (q *capturedQuery) plan(t *testing.T) string {
	t.Helper()
	rows, err := q.DB.Query("EXPLAIN QUERY PLAN "+q.query, q.args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		all = append(all, detail)
	}
	return strings.Join(all, "\n")
}

// The ledger holds 2 000 items and 500 turns at one-minute steps, analyzed;
// each range selects one minute. The plan is the production query's, with
// its real arguments: both bounds, until only, since only. The plan, not
// the number of rows, is the evidence: a probe held 200 000 items and 50
// 000 turns, and the plans pass these checks from 40 items up, so the rows
// are only enough that a seek is worth it.
func TestUsageRangeSeeksBothBounds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.write(`INSERT INTO usage_series(session,harness,role,created_at) VALUES('codex:large','codex','codex:large','T');
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<2000)
INSERT INTO usage_items(session,key,state,observed_at,received_at,origin,source)
SELECT 'codex:large',CAST(x AS TEXT),'recorded',strftime('%Y-%m-%dT%H:%M:%S','2025-01-01','+'||x||' minutes')||'.000000000Z','2026-11-13T00:00:00.000000000Z','spool','usage' FROM n;
INSERT INTO usage_item_tokens(item,model,use,model_from,input,input_state,output,output_state,cache_read,cache_read_state,cache_write,cache_write_state,reasoning,reasoning_state)
SELECT seq,'gpt-test','turn','adapter',10,'reported',2,'reported',0,'reported',0,'reported',0,'reported' FROM usage_items;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<500)
INSERT INTO usage_turns(session_id,seq,host_turn,ended_at,state)
SELECT 'ses_large',x,x,strftime('%Y-%m-%dT%H:%M:%S','2025-01-01','+'||x||' minutes')||'.000000000Z','absent' FROM n;
ANALYZE;`); err != nil {
		t.Fatal(err)
	}
	const first, second, last = "2025-01-01T00:01:00.000000000Z", "2025-01-01T00:02:00.000000000Z", "2025-01-02T09:20:00.000000000Z"
	for _, c := range []struct {
		name      string
		sel       UsageSelection
		want, not string
		items     int
		turns     int
	}{
		{"both bounds", UsageSelection{Since: first, Until: second}, ">? AND ", "", 1, 1},
		{"until only", UsageSelection{Until: second}, "<?)", ">?", 1, 1},
		{"since only", UsageSelection{Since: last}, ">?)", "<?", 1, 0},
	} {
		for _, read := range []struct {
			source, index string
			rows          func(querier, func(UsageRecord) error) error
			count         int
		}{
			{"items", "usage_items_at", func(q querier, each func(UsageRecord) error) error { return usageItemRows(f.ctx, q, c.sel, each) }, c.items},
			{"turns", "usage_turns_ended", func(q querier, each func(UsageRecord) error) error { return usageRows(f.ctx, q, c.sel, each) }, c.turns},
		} {
			q := &capturedQuery{DB: f.s.writes}
			n := 0
			if err := read.rows(q, func(UsageRecord) error { n++; return nil }); err != nil || n != read.count {
				t.Fatalf("%s, %s: %d records, %v", c.name, read.source, n, err)
			}
			plan := q.plan(t)
			if strings.Contains(q.query, "OR ") || !strings.Contains(plan, "USING INDEX "+read.index) || !strings.Contains(plan, c.want) ||
				(c.not != "" && strings.Contains(plan, c.not)) || strings.Contains(plan, "SCAN") {
				t.Fatalf("%s, %s: the plan does not seek the range's bounds:\n%s\n%s", c.name, read.source, plan, q.query)
			}
		}
	}
	// The recovered turns: 500 ended prompted
	// attempts without a usage row, half timed by their end and half by
	// their start. The partial index attempts_usage_recovered holds that time under the
	// query's own predicates.
	tk := f.delegate("recovered", "b")
	session := f.session(tk)
	if _, err := f.s.write(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<500)
INSERT INTO attempts(id,task_id,generation,session_id,nonce,text,phase,host_turn,created_at,ended_at)
SELECT 'att_range_'||x,?,0,?,'n_range_'||x,'b','ended',x,
strftime('%Y-%m-%dT%H:%M:%S','2030-01-01','+'||x||' minutes')||'.000000000Z',
CASE WHEN x%2=0 THEN strftime('%Y-%m-%dT%H:%M:%S','2030-01-01','+'||x||' minutes')||'.000000000Z' END FROM n;
ANALYZE;`, tk.ID, session); err != nil {
		t.Fatal(err)
	}
	const one, two, end = "2030-01-01T00:01:00.000000000Z", "2030-01-01T00:02:00.000000000Z", "2030-01-01T08:20:00.000000000Z"
	for _, c := range []struct {
		name, since, until string
		want, not          string
	}{
		{"both bounds", one, two, ">? AND ", ""}, // x=1: timed by its start
		{"until only", "", two, "<?)", ">?"},     // the same attempt
		{"since only", end, "", ">?)", "<?"},     // x=500: timed by its end
	} {
		for _, sel := range []UsageSelection{{Until: c.until}, {Until: c.until, TaskID: tk.ID}, {Until: c.until, Holder: "orig"}} {
			q := &capturedQuery{DB: f.s.writes}
			var got []UsageRecord
			if err := recoveredTurns(f.ctx, q, sel, c.since, func(r UsageRecord) error { got = append(got, r); return nil }); err != nil || len(got) != 1 ||
				got[0].State != UsageRecovered || got[0].TaskID != tk.ID {
				t.Fatalf("recovered, %s, %+v: %+v, %v", c.name, sel, got, err)
			}
			plan := q.plan(t)
			if strings.Contains(q.query, "OR ") || strings.Contains(plan, "SCAN a") {
				t.Fatalf("recovered, %s, %+v: the plan scans the attempts:\n%s", c.name, sel, plan)
			}
			// Without a task or a holder the range is the access path.
			if sel.TaskID == "" && sel.Holder == "" {
				t.Logf("recovered, %s:\n%s", c.name, plan)
				if !strings.HasPrefix(plan, "SEARCH a USING INDEX attempts_usage_recovered") || !strings.Contains(plan, c.want) || (c.not != "" && strings.Contains(plan, c.not)) {
					t.Fatalf("recovered, %s: the plan does not seek the range's bounds:\n%s", c.name, plan)
				}
			}
		}
	}
	// An open range has no bound and no argument.
	if where, args := usageRange("x", "", ""); where != "1=1" || args != nil {
		t.Fatalf("an open range = %q %v", where, args)
	}
}
