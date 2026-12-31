package task

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Rows of the shapes the live notes found: a turn with a row per model, a subagent's item
// with its own turn id, a compaction with no model, a turn after a nested
// call (partial nested_calls, counts from turn.complete, model unknown),
// an unreadable item, Codex requests with every kind and an empty harness
// version, items stored in key order and not in time order, and an
// executor turn.
const realShapedRows = `
INSERT INTO usage_series(session,harness,role,repository,integration,harness_version,projection,first_at,last_at,created_at) VALUES
 ('claude:6f1c','claude','claude-cli-a1','/work/repo','cuejack-mod 0.1.0','2.1.322','claude.report.2','2026-11-12T10:00:01.000000000Z','2026-11-12T10:09:00.000000000Z','2026-11-12T10:00:16.000000000Z'),
 ('codex:019a','codex','codex-cli-b2','/work/repo','cuejack-hook 0.1.0','','codex.report.1','2026-11-12T11:00:02.000000000Z','2026-11-12T11:00:09.000000000Z','2026-11-12T11:00:15.000000000Z');
INSERT INTO usage_items(seq,session,key,state,reason,agent,turn,observed_at,received_at,load,origin,decoder,source,partial) VALUES
 (1,'claude:6f1c','t:turn-9','recorded','','','turn-9','2026-11-12T10:09:00.000000000Z','2026-11-12T10:09:15.000000000Z','w1','spool','claude.report.2','model_usage',''),
 (2,'claude:6f1c','t:turn-1','recorded','','','turn-1','2026-11-12T10:00:01.000000000Z','2026-11-12T10:09:15.000000000Z','w1','spool','claude.report.2','model_usage',''),
 (3,'claude:6f1c','t:sub-4','recorded','','agent-a1','sub-4','2026-11-12T10:03:00.000000000Z','2026-11-12T10:09:15.000000000Z','w1','spool','claude.report.2','model_usage',''),
 (4,'claude:6f1c','c:w1:1','recorded','','','','2026-11-12T10:05:00.000000000Z','2026-11-12T10:09:15.000000000Z','w1','spool','claude.report.2','usage',''),
 (5,'claude:6f1c','t:turn-5','recorded','','','turn-5','2026-11-12T10:06:00.000000000Z','2026-11-12T10:09:15.000000000Z','w1','spool','claude.report.2','usage','nested_calls'),
 (6,'claude:6f1c','t:turn-7','unreadable','no_number','','turn-7','2026-11-12T10:07:00.000000000Z','2026-11-12T10:09:15.000000000Z','w1','spool','','',''),
 (7,'codex:019a','9f02aa','recorded','','','turn-b','2026-11-12T11:00:09.000000000Z','2026-11-12T11:00:15.000000000Z','','spool','codex.report.1','usage',''),
 (8,'codex:019a','1c77e0','recorded','','','turn-b','2026-11-12T11:00:02.000000000Z','2026-11-12T11:00:15.000000000Z','','spool','codex.report.1','usage','');
INSERT INTO usage_item_tokens(item,model,use,model_from,input,input_state,output,output_state,cache_read,cache_read_state,cache_write,cache_write_state,reasoning,reasoning_state) VALUES
 (1,'claude-haiku-5-5','turn','adapter',2,'reported',82,'reported',34601,'reported',270,'reported',NULL,'not_given'),
 (1,'claude-sonnet-5-5','turn','adapter',4,'reported',139,'reported',28184,'reported',7457,'reported',NULL,'not_given'),
 (2,'claude-haiku-5-5','turn','adapter',2,'reported',4,'reported',28144,'reported',5569,'reported',NULL,'not_given'),
 (3,'claude-sonnet-5-5','subagent','adapter',10,'reported',300,'reported',1200,'reported',0,'reported',NULL,'not_given'),
 (4,'','compaction','unknown',5808,'reported',1808,'reported',0,'reported',0,'reported',NULL,'not_given'),
 (5,'','turn','unknown',2,'reported',139,'reported',28184,'reported',7457,'reported',NULL,'not_given'),
 (7,'gpt-5.5','turn','adapter',100,'reported',60,'reported',40,'reported',10,'reported',20,'reported'),
 (8,'gpt-5.5','turn','adapter',900,'reported',40,'reported',0,'reported',0,'reported',5,'reported');
INSERT INTO usage_turns(session_id,seq,host_turn,ended_at,repository,provider,adapter,adapter_version,projection,decoder,state,source,partial) VALUES
 ('ses_1',2,1,'2026-11-12T09:00:00.000000000Z','/work/repo','claude','claude-agent-acp','0.105.0','claude.1','claude.1','reported','model_usage','subagents');
INSERT INTO usage_tokens(session_id,seq,model,use,model_from,input,input_state,output,output_state,cache_read,cache_read_state,cache_write,cache_write_state,reasoning,reasoning_state) VALUES
 ('ses_1',2,'claude-fable-5-2','turn','adapter',7,'reported',70,'reported',700,'reported',7000,'reported',NULL,'not_given');
`

// Rows recorded without a declaration beside one that names one.
func TestUsageRowsWithoutADeclaration(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.write(realShapedRows); err != nil {
		t.Fatal(err)
	}
	// The read gives the rows as they are, none with a declaration:
	// 8 items and the turn; by time, not by key or receive order.
	all, read := f.readUsage(UsageSelection{})
	if len(all) != 9 || len(read.Declarations) != 0 || read.Items == nil || read.Items.Since != "2026-11-12T10:00:01.000000000Z" {
		t.Fatalf("read = %d records, %+v", len(all), read)
	}
	var input int64
	for _, r := range all {
		if r.Declaration != 0 {
			t.Fatalf("a row without one names a declaration: %+v", r)
		}
		for _, m := range r.Models {
			input += *m.Input.Tokens
		}
	}
	if input != 2+4+2+10+5808+2+100+900+7 {
		t.Fatalf("input = %d", input)
	}
	early, _ := f.readUsage(UsageSelection{Since: "2026-11-12T10:00:00.000000000Z", Until: "2026-11-12T10:05:00.000000000Z"})
	if len(early) != 2 || early[0].Seq != 2 || early[1].Seq != 3 || early[1].Models[0].Use != harness.UseSubagent {
		t.Fatalf("the range by observed time = %+v", early)
	}
	// A row written now names a declaration.
	if _, err := f.s.write(`INSERT INTO usage_declarations(not_counted,includes,model_unknown,as_observed,created_at) VALUES('["side_calls"]','[]','[]',1,'T');
INSERT INTO usage_items(session,key,state,received_at,origin,declaration) VALUES('codex:019a','aa','recorded','T','spool',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.write(`INSERT INTO usage_items(session,key,state,received_at,origin,declaration) VALUES('codex:019a','ab','recorded','T','spool',99)`); err == nil {
		t.Fatal("an item named a declaration that does not exist")
	}
}

func declared(asObserved bool, notCounted ...string) *harness.DeclaredUsage {
	d := harness.UsageDeclaration{NotCounted: notCounted, AsObserved: asObserved}.Recorded()
	return &d
}

func TestUsageDeclarationStored(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	registerLoad(t, f, "claude:s1", "w1")
	at := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	first := declared(true, harness.NotCountedSideCalls, harness.NotCountedNestedCalls)
	report := func(key string, d *harness.DeclaredUsage) {
		t.Helper()
		record(t, f, UsageReport{Session: "claude:s1", Waiter: "w1", Items: []harness.UsageItem{item(key, "model-a", 5, at)}, Declared: d})
	}
	report("a", first)
	report("b", declared(true, harness.NotCountedNestedCalls, harness.NotCountedSideCalls)) // the same value
	report("c", declared(true, harness.NotCountedSideCalls))                                // the plugin changed
	report("a", declared(false))                                                            // a repeat keeps its first
	report("d", nil)
	report("e", &harness.DeclaredUsage{NotCounted: []string{"B", "a"}}) // not a stored form
	// An executor turn of a plugin that declares the first value's names.
	tk := f.delegate("k1", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	u := reportedUsage(tokens(10, 20))
	u.Declared = declared(false, harness.NotCountedAfterTurn)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", Usage: u})

	all, read := f.readUsage(UsageSelection{})
	if len(all) != 6 || len(read.Declarations) != 3 {
		t.Fatalf("records %d, declarations %+v", len(all), read.Declarations)
	}
	got := map[string]string{}
	for _, r := range all {
		key := r.Source
		if r.Source == UsageFromItem {
			if err := f.s.db.QueryRow(`SELECT key FROM usage_items WHERE seq=?`, r.Seq).Scan(&key); err != nil {
				t.Fatal(err)
			}
		}
		got[key] = "none"
		if d, ok := read.Declarations[r.Declaration]; ok {
			got[key] = fmt.Sprint(d.NotCounted, d.AsObserved)
		}
	}
	want := map[string]string{"a": "[nested_calls side_calls] true", "b": "[nested_calls side_calls] true", "c": "[side_calls] true",
		"d": "none", "e": "none", UsageFromTurn: "[after_turn] false"}
	for key, w := range want {
		if got[key] != w {
			t.Fatalf("%s names %s, want %s (all %v)", key, got[key], w, got)
		}
	}
}

func TestUsageReadBothSources(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", Usage: reportedUsage(tokens(10, 20))})
	registerLoad(t, f, "claude:s1", "w1")
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	loose := item("loose", "", 9, old)
	loose.Usage.Models[0].ModelFrom, loose.Usage.Models[0].Use = harness.ModelFromUnknown, "" // tokens alone
	bad := item("bad", "model-a", 1, old)
	bad.Usage.Models = nil
	record(t, f, UsageReport{Session: "claude:s1", Waiter: "w1", Items: []harness.UsageItem{item("old", "model-a", 5, old), loose, bad,
		item("untimed", "model-b", 7, time.Time{})}})
	record(t, f, UsageReport{Session: "claude:s1", Waiter: "gone", Items: []harness.UsageItem{item("stale", "model-a", 3, old)}})

	all, read := f.readUsage(UsageSelection{})
	var states []string
	for _, r := range all {
		states = append(states, r.Source+"/"+r.State)
		if r.Source == UsageFromItem && (r.SessionID != "claude:s1" || r.Harness != "claude" || r.Repository != "/work" || r.TaskID != "" || r.AttemptID != "") {
			t.Fatalf("item record = %+v", r)
		}
	}
	if want := []string{"turn/reported", "item/reported", "item/unattributed", "item/unreadable", "item/refused", "item/reported"}; !slices.Equal(states, want) {
		t.Fatalf("records = %v, want %v", states, want)
	}
	if read.Items == nil || read.Items.Since != Stamp(old) {
		t.Fatalf("items = %+v", read.Items)
	}
	// The untimed item is selected by its receipt (now), the others by
	// their observation.
	if recent, _ := f.readUsage(UsageSelection{Since: Stamp(time.Now().Add(-time.Hour))}); len(recent) != 2 || recent[1].Source != UsageFromItem ||
		*recent[1].Models[0].Input.Tokens != 7 {
		t.Fatalf("the last hour = %+v", recent)
	}
	if past, _ := f.readUsage(UsageSelection{Until: Stamp(old.Add(time.Second))}); len(past) != 4 {
		t.Fatalf("until the old items = %+v", past)
	}
	for _, sel := range []UsageSelection{{Holder: "orig"}, {TaskID: tk.ID}} {
		got, read := f.readUsage(sel)
		if len(got) != 1 || got[0].Source != UsageFromTurn || read.Items != nil {
			t.Fatalf("%+v reads %+v, items %+v", sel, got, read.Items)
		}
	}
}

func TestUsageItemsSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, read := f.readUsage(UsageSelection{}); read.Items == nil || read.Items.Since != "" || read.Items.Cut != 0 || read.Items.LostSeries != 0 ||
		read.Items.LostAny != "" || len(read.Items.Refused) != 0 {
		t.Fatalf("an empty ledger = %+v", read.Items)
	}
	registerLoad(t, f, "claude:s1", "w1")
	registerLoad(t, f, "claude:s2", "w2")
	at := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	record(t, f, UsageReport{Session: "claude:s1", Waiter: "w1", Cut: 2, Unkeyed: 1, Items: []harness.UsageItem{item("a", "model-a", 5, at)}})
	record(t, f, UsageReport{Session: "claude:s2", Waiter: "w2", Cut: 1, Items: []harness.UsageItem{item("a", "model-a", 5, at.Add(-time.Minute))}})
	if _, err := f.s.RecordUsageLoss(f.ctx, "claude:s2", "claude", "lost-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RecordUsageLoss(f.ctx, "", "", "lost-any"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"f1", "f2"} {
		if err := f.s.CountUsageSpool(f.ctx, "invalid", "", name); err != nil {
			t.Fatal(err)
		}
	}
	// A range does not scope any of it.
	_, read := f.readUsage(UsageSelection{Since: "2999-01-01T00:00:00.000000000Z"})
	it := read.Items
	if it.Since != Stamp(at.Add(-time.Minute)) || it.Cut != 3 || it.CutSeries != 2 || it.Unkeyed != 1 || it.UnkeyedSeries != 1 ||
		it.LostSeries != 1 || it.LostSince == "" || it.LostAny == "" || len(it.Refused) != 1 || it.Refused[SpoolRefusal{Reason: "invalid"}] != 2 {
		t.Fatalf("items = %+v", it)
	}
}

// A delivery address alone, a young and an old report, a loss flag, then
// a roster entry of the session.
func TestUsageJoinedRegistration(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	report := func(session, spool string, hold bool) UsageRecorded {
		t.Helper()
		return record(t, f, UsageReport{Session: session, Harness: "codex", Origin: OriginSpool, Spool: spool, Hold: hold,
			Items: []harness.UsageItem{item("k-"+spool, "model-a", 10, at)}})
	}
	if _, err := f.s.RegisterOriginator(f.ctx, "codex:addressed", []byte(`{"codexHome":"/tmp/home"}`)); err != nil {
		t.Fatal(err)
	}
	if out := report("codex:addressed", "f1", true); !out.Held {
		t.Fatalf("a young report of a session with an address alone = %+v", out)
	}
	if out := report("codex:addressed", "f1", false); out.Refused != RefusedNotRegistered {
		t.Fatalf("an address alone = %+v", out)
	}
	if refused, err := f.s.RecordUsageLoss(f.ctx, "codex:addressed", "codex", "lost-1"); err != nil || refused != RefusedNotRegistered {
		t.Fatalf("a loss flag of a session with an address alone = %q, %v", refused, err)
	}
	var n int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM usage_series`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused session has a series: %d, %v", n, err)
	}
	state, err := f.s.UsageSpoolState(f.ctx)
	if err != nil || len(state.Counts) != 1 || state.Counts[RefusedNotRegistered] != 2 {
		t.Fatalf("spool counts = %+v, %v", state.Counts, err)
	}
	// A roster entry of a session is a joined registration.
	if _, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "addressed"}); err != nil {
		t.Fatal(err)
	}
	if out := report("codex:addressed", "f2", false); out.Refused != "" || results(out)[0] != "recorded/recorded/" {
		t.Fatalf("a joined session = %+v", out)
	}
}
