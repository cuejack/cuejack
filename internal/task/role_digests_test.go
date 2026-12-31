package task

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A digest row without first_sequence is ordered by its own sequence.
func TestRoleDigestsWithoutAFirstSequence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b, _ := f.takeover()
	if _, err := f.s.write(`UPDATE digests SET first_sequence=NULL`); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.RoleNoticesOf(f.ctx, "orig", 20)
	if err != nil || len(got.Items) != 3 || got.Items[0].Digest.ID != a.ID || got.Items[0].Digest.Order != got.Items[0].Digest.Sequence || got.Items[1].Digest.ID != b.ID {
		t.Fatalf("%+v %v", got, err)
	}
}

// manyDigests adds n digests of role that a pull read was handed, each
// carrying the notice, as the sequence allocates them (synthetic rows:
// only their count matters).
func (f *fixture) manyDigests(role, notice string, n int) {
	f.t.Helper()
	if _, err := f.s.exec(f.ctx, fmt.Sprintf(`WITH RECURSIVE x(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM x WHERE i<%d)
INSERT INTO digests(id,originator,phase,created_at,updated_at,handed_at) SELECT 'dgt_many_'||?1||'_'||i,?1,'handed','T','T','T' FROM x;
INSERT INTO digest_notices(digest_id,notice_id,route_version,position) SELECT id,?2,1,0 FROM digests WHERE id LIKE 'dgt_many_'||?1||'_%%';`, n), role, notice); err != nil {
		f.t.Fatal(err)
	}
}

// clone copies the row of table where key=value n times, each copy with
// the members over set to their SQL expressions of i (1..n).
func (f *fixture) clone(table, key, value string, n int, over map[string]string) {
	f.t.Helper()
	rows, err := f.s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		f.t.Fatal(err)
	}
	var cols, exprs []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			f.t.Fatal(err)
		}
		if c == "sequence" {
			continue
		}
		cols = append(cols, c)
		if e, ok := over[c]; ok {
			exprs = append(exprs, e)
		} else {
			exprs = append(exprs, "r."+c)
		}
	}
	rows.Close()
	q := fmt.Sprintf(`WITH RECURSIVE x(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM x WHERE i<%d)
INSERT INTO %s(%s) SELECT %s FROM x, %s r WHERE r.%s=?`, n, table, strings.Join(cols, ","), strings.Join(exprs, ","), table, key)
	if _, err := f.s.write(q, value); err != nil {
		f.t.Fatal(err)
	}
}

// history gives the ledger unrelated history: ended tasks of other roles,
// handed digests of other roles, session entries and binding rows.
func (f *fixture) history(n int) {
	f.t.Helper()
	tk := f.finished("hist")
	f.clone("tasks", "id", tk.ID, n, map[string]string{"id": "'task_h'||i", "originator": "'other'||(i%50)", "request_key": "'h'||i", "route": "NULL", "current_attempt": "NULL", "state": "'completed'"})
	notice := f.notices()[0].ID
	f.manyDigests("other", notice, n)
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:hist", "whist", claudeAgent("hist", "/work")); err != nil {
		f.t.Fatal(err)
	}
	var handle string
	if err := f.s.db.QueryRow(`SELECT handle FROM agents WHERE native_key='hist'`).Scan(&handle); err != nil {
		f.t.Fatal(err)
	}
	f.clone("agents", "handle", handle, n, map[string]string{"handle": "'claude-cli-h'||i", "native_key": "'nk'||i", "originator": "'claude:nk'||i"})
	if _, err := f.s.write(fmt.Sprintf(`WITH RECURSIVE x(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM x WHERE i<%d)
INSERT INTO session_roles(session,role,state,bound_at) SELECT 'claude:b'||i,'claude:nk'||i,'bound','T' FROM x; ANALYZE;`, n)); err != nil {
		f.t.Fatal(err)
	}
}

// A ledger with unrelated history. Dropping any of the step's indexes fails
// here.
func TestSessionViewReadsUseIndexes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.history(3000)
	want := map[string][]string{
		"digests":  {"digests_handoff"},
		"tasks":    {"tasks_open_holder"},
		"shown":    {"tasks_open_holder", "digests_handoff"},
		"bindings": {"session_roles_native"},
		"settings": {"sqlite_autoindex_attempts_1"},
		"entries":  {"agents_session_native"},
	}
	for name, q := range SessionViewQueries {
		plan := (&capturedQuery{DB: f.s.writes, query: q, args: []any{"claude:nk7", 21}[:strings.Count(q, "?2")+1]}).plan(t)
		for _, line := range strings.Split(plan, "\n") {
			// A constant row and the window count's pass over the rows its
			// index found are no table scan.
			if l := strings.TrimSpace(line); strings.HasPrefix(l, "SCAN") && l != "SCAN CONSTANT ROW" && !strings.HasPrefix(l, "SCAN (subquery-") {
				t.Errorf("%s scans: %s\n%s", name, line, plan)
			}
		}
		// The newest digests come from the index's own order: a sort would
		// visit every handed digest of the role. (The open tasks are sorted
		// after their window count, which visits every open task of the
		// holder anyway: no more than the holder's open tasks.)
		if name == "digests" && strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("%s sorts:\n%s", name, plan)
		}
		for _, index := range want[name] {
			if !strings.Contains(plan, "INDEX "+index+" ") {
				t.Errorf("%s does not use %s:\n%s", name, index, plan)
			}
		}
	}
	if len(want) != len(SessionViewQueries) {
		t.Fatal("a statement has no expected plan")
	}
}

func TestRoleNoticesNeedHandoffEvidence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	intent, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || intent == nil {
		t.Fatal(intent, err)
	}
	if got, err := f.s.RoleNoticesOf(f.ctx, "orig", 20); err != nil || len(got.Items) != 0 {
		t.Fatalf("an unsent intent: %+v %v", got, err)
	}
	if err := f.s.WithdrawDigest(f.ctx, intent.ID, intent.Sequence, "refused"); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.RoleNoticesOf(f.ctx, "orig", 20); err != nil || len(got.Items) != 0 {
		t.Fatalf("a withdrawn intent: %+v %v", got, err)
	}
	f.finished("k2")
	sent, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || sent == nil {
		t.Fatal(sent, err)
	}
	if err := f.s.DigestSent(f.ctx, sent.ID, sent.Sequence); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.RoleNoticesOf(f.ctx, "orig", 20)
	if err != nil || len(got.Items) != len(sent.Notices) || got.Items[0].Digest.ID != sent.ID || !got.Items[0].Digest.Sent || got.Items[0].Digest.Phase != DigestSending {
		t.Fatalf("a sent push: %+v %v", got, err)
	}
	if _, _, err := f.s.DeliverDigest(f.ctx, "orig", sent.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.RoleNoticesOf(f.ctx, "orig", 20); err != nil || got.Items[0].Digest.Phase != DigestDelivered {
		t.Fatalf("a delivered push: %+v %v", got, err)
	}
}

func TestRoleNoticesBound(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	n := f.notices()[0]
	f.manyDigests("few", n.ID, 25)
	f.manyDigests("many", n.ID, 20+RoleOmitScan+10)
	if _, err := f.s.write(`UPDATE digests SET removed=2 WHERE id='dgt_many_few_1'`); err != nil {
		t.Fatal(err)
	}
	few, err := f.s.RoleNoticesOf(f.ctx, "few", 20)
	if err != nil || len(few.Items) != 20 || few.Omitted != 5 || few.OmittedAtLeast || few.Items[0].Digest.ID != "dgt_many_few_25" || few.Items[19].Digest.ID != "dgt_many_few_6" ||
		few.Items[0].Entry.Notice == nil || few.Items[0].Entry.Notice.ID != n.ID || few.Deleted != 2 {
		t.Fatalf("%+v %v", few, err)
	}
	many, err := f.s.RoleNoticesOf(f.ctx, "many", 20)
	if err != nil || len(many.Items) != 20 || many.Omitted != RoleOmitScan || !many.OmittedAtLeast {
		t.Fatalf("%d %d %v %v", len(many.Items), many.Omitted, many.OmittedAtLeast, err)
	}
	if none, err := f.s.RoleNoticesOf(f.ctx, "none", 20); err != nil || len(none.Items) != 0 || none.Omitted != 0 {
		t.Fatalf("%+v %v", none, err)
	}
	// Within one digest the newest member comes first, and a digest the
	// bound cuts in the middle counts the rest.
	d, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if err := f.s.DigestSent(f.ctx, d.ID, d.Sequence); err != nil {
		t.Fatal(err)
	}
	f.finished("k2")
	k2 := f.notices()
	last := k2[len(k2)-1].ID
	if _, err := f.s.write(`INSERT INTO digest_notices(digest_id,notice_id,route_version,position) VALUES(?,?,1,9)`, d.ID, last); err != nil {
		t.Fatal(err)
	}
	if o, err := f.s.RoleNoticesOf(f.ctx, "orig", 1); err != nil || len(o.Items) != 1 || o.Items[0].Entry.NoticeID != last || o.Omitted != 1 {
		t.Fatalf("%+v %v", o, err)
	}
}

func TestDigestEntriesKeepIDsWhenThePayloadReadFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	d, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	conn, err := f.s.unlocked().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(f.ctx, `PRAGMA foreign_keys=OFF; ALTER TABLE peer_messages RENAME COLUMN hop TO hop_gone`); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	_, entries, err := f.s.DigestEntries(f.ctx, d.ID)
	if err != nil || len(entries) != 1 || entries[0].NoticeID != d.Notices[0].ID || entries[0].Err == nil || entries[0].Notice != nil {
		t.Fatalf("%+v %v", entries, err)
	}
	r := &entryReader{}
	r.read(f.ctx, d.ID, nil)
	if r.stmt != nil || r.err != nil {
		t.Fatal("a digest without members prepared the payload read")
	}
}

func TestSessionsByNative(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:aaa", "wa", claudeAgent("aaa", "/work")); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.SessionsByNative(f.ctx, "aaa")
	if err != nil || len(got) != 1 || got[0].Role != "claude:aaa" || got[0].Harness != "claude" || got[0].Binding != "" || got[0].Agent == nil || got[0].Agent.NativeKey != "aaa" {
		t.Fatalf("%+v %v", got, err)
	}
	// A continuation: bbb takes aaa's role, served by the role's entry,
	// whose native key stays aaa; aaa retires.
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:aaa", "claude:bbb", "wb", *claudeAgent("bbb", "/work")); err != nil {
		t.Fatal(err)
	}
	bound, err := f.s.SessionsByNative(f.ctx, "bbb")
	if err != nil || len(bound) != 1 || bound[0].Role != "claude:aaa" || bound[0].Binding != SessionBound || bound[0].Agent == nil || bound[0].Agent.NativeKey != "aaa" {
		t.Fatalf("%+v %v", bound, err)
	}
	retired, err := f.s.SessionsByNative(f.ctx, "aaa")
	if err != nil || len(retired) != 1 || retired[0].Role != "claude:aaa" || retired[0].Binding != SessionRetired || retired[0].Successor != "bbb" || retired[0].ServedBy != "bbb" {
		t.Fatalf("%+v %v", retired, err)
	}
	// A chain: ccc continues bbb. aaa's successor stays bbb; the role, and
	// so its entry's handle and name, is served by ccc.
	if _, _, err := f.s.LinkWaiter(f.ctx, "claude:bbb", "claude:ccc", "wc", *claudeAgent("ccc", "/work")); err != nil {
		t.Fatal(err)
	}
	for native, successor := range map[string]string{"aaa": "bbb", "bbb": "ccc"} {
		m, err := f.s.SessionsByNative(f.ctx, native)
		if err != nil || len(m) != 1 || m[0].Binding != SessionRetired || m[0].Successor != successor || m[0].ServedBy != "ccc" {
			t.Fatalf("%s: %+v %v", native, m, err)
		}
	}
	if m, err := f.s.SessionsByNative(f.ctx, "ccc"); err != nil || len(m) != 1 || m[0].Binding != SessionBound || m[0].ServedBy != "" {
		t.Fatalf("%+v %v", m, err)
	}
	if none, err := f.s.SessionsByNative(f.ctx, "zzz"); err != nil || len(none) != 0 {
		t.Fatal(none, err)
	}
	if _, err := f.s.SessionsByNative(f.ctx, strings.Repeat("x", 300)); err == nil {
		t.Fatal("a long id was read")
	}
}

func TestSessionRosterCut(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:first", "wfirst", claudeAgent("first", "/work")); err != nil {
		t.Fatal(err)
	}
	var handle string
	if err := f.s.db.QueryRow(`SELECT handle FROM agents WHERE native_key='first'`).Scan(&handle); err != nil {
		t.Fatal(err)
	}
	f.clone("agents", "handle", handle, MaxRoster, map[string]string{"handle": "'claude-cli-u'||printf('%04d',i)", "native_key": "'u'||i", "originator": "'claude:u'||i", "turned": "i%2"})
	list, more, err := f.s.SessionRoster(f.ctx)
	if err != nil || !more || len(list) != MaxRoster || list[0].Handle != "claude-cli-u0001" || list[len(list)-1].Handle != fmt.Sprintf("claude-cli-u%04d", MaxRoster) {
		t.Fatalf("%v %d %v", more, len(list), err)
	}
	for i := 1; i < len(list); i++ {
		if list[i].Handle < list[i-1].Handle {
			t.Fatal("not in registration order at", i)
		}
	}
}

func TestHandoffOrderSurvivesPushTakeover(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b, takeover := f.takeover()
	if takeover.ID != a.ID || takeover.Sequence <= b.Sequence || takeover.Order != a.Order || takeover.HandedAt == "" {
		t.Fatalf("takeover %+v of %+v", takeover, a)
	}
	got, err := f.s.RoleNoticesOf(f.ctx, "orig", 20)
	if err != nil || len(got.Items) != 3 || got.Items[0].Digest.ID != b.ID || got.Items[2].Digest.ID != a.ID || got.Items[2].Digest.Sequence != takeover.Sequence {
		t.Fatalf("%+v %v", got, err)
	}
}

// takeover hands digest a (one notice) and then b (two notices) to a pull
// read, then begins a push of a's notice alone, which takes a's row over.
func (f *fixture) takeover() (a, b, takeover *Digest) {
	f.t.Helper()
	f.finished("k1")
	a, err := f.s.HandNotices(f.ctx, "orig", ReadOptions{})
	if err != nil || a == nil {
		f.t.Fatal(a, err)
	}
	f.finished("k2")
	if b, err = f.s.HandNotices(f.ctx, "orig", ReadOptions{}); err != nil || b == nil || b.ID == a.ID {
		f.t.Fatal(b, err)
	}
	for _, d := range []*Digest{a, b} {
		r, err := f.s.DigestByID(f.ctx, d.ID)
		if err != nil {
			f.t.Fatal(err)
		}
		d.Sequence, d.Order = r.Sequence, r.Order
	}
	takeover, err = f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{Fit: func([]Notice) int { return 1 }})
	if err != nil || takeover == nil {
		f.t.Fatal(takeover, err)
	}
	return a, b, takeover
}

// A replacement withdrawn before any send.
func TestLateSendOutcomeKeepsToItsIncarnation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished("k1")
	old, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || old == nil {
		t.Fatal(old, err)
	}
	if err := f.s.ReleaseDigest(f.ctx, old.ID, old.Sequence); err != nil {
		t.Fatal(err)
	}
	again, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || again == nil || again.ID != old.ID || again.Sequence == old.Sequence {
		t.Fatal(again, err)
	}
	if err := f.s.DigestSent(f.ctx, old.ID, old.Sequence); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DigestDetail(f.ctx, old.ID, old.Sequence, "late"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ReleaseDigest(f.ctx, old.ID, old.Sequence); err != nil {
		t.Fatal(err)
	}
	if d, err := f.s.DigestByID(f.ctx, again.ID); err != nil || d.Sequence != again.Sequence || d.Phase != DigestSending || d.Sent || d.Detail != "" {
		t.Fatalf("the late outcomes changed the new incarnation: %+v %v", d, err)
	}
	if err := f.s.WithdrawDigest(f.ctx, again.ID, again.Sequence, "refused"); err != nil {
		t.Fatal(err)
	}
	d, err := f.s.DigestByID(f.ctx, again.ID)
	if err != nil || d.Sequence != again.Sequence || d.Sent || d.Detail != "refused" || d.Phase != DigestClosed {
		t.Fatalf("%+v %v", d, err)
	}
	if got, err := f.s.RoleNoticesOf(f.ctx, "orig", 20); err != nil || len(got.Items) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

// A task ends after the page was read.
func TestOpenTasksPageAndCountAreOneState(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	tk := f.delegate("k1", "b")
	f.clone("tasks", "id", tk.ID, 100, map[string]string{"id": "'task_o'||i", "request_key": "'o'||i", "state": "'submitted'", "current_attempt": "NULL"})
	other, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	f.s.afterOpenTasksPage = func() {
		if _, err := other.Exec(`PRAGMA query_only=OFF; UPDATE tasks SET state='completed' WHERE id='task_o1'`); err != nil {
			t.Error(err)
		}
	}
	got, err := f.s.OpenTasksOf(f.ctx, "orig", 100)
	if err != nil || len(got.Tasks) != 100 || got.Count != 101 {
		t.Fatalf("%d %d %v", len(got.Tasks), got.Count, err)
	}
	f.s.afterOpenTasksPage = nil
	if got, err := f.s.OpenTasksOf(f.ctx, "orig", 100); err != nil || len(got.Tasks) != 100 || got.Count != 100 {
		t.Fatalf("after: %d %d %v", len(got.Tasks), got.Count, err)
	}
}

// A ledger whose roster keeps many executors. Dropping the index fails here.
func TestNoticeTaskReadsUseIndexes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.finished("k1")
	f.history(300)
	var executor string
	if err := f.s.db.QueryRow(`SELECT handle FROM agents WHERE kind='executor' LIMIT 1`).Scan(&executor); err != nil {
		t.Fatal(err)
	}
	f.clone("agents", "handle", executor, 3000, map[string]string{"handle": "'executor-h'||i", "native_key": "'ctx_h'||i"})
	if _, err := f.s.write(`ANALYZE`); err != nil {
		t.Fatal(err)
	}
	d, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	for name, q := range map[string]*capturedQuery{
		"context facts": {DB: f.s.writes, query: contextFactsSelect, args: []any{tk.ID, tk.ContextID}},
		"notice":        {DB: f.s.writes, query: noticeSelect(`dn.route_version`) + " " + entryRead, args: []any{d.ID, d.Notices[0].ID}},
	} {
		plan := q.plan(t)
		if strings.Contains(plan, "SCAN agents") {
			t.Errorf("%s scans the roster:\n%s", name, plan)
		}
		if !strings.Contains(plan, "INDEX agents_executor_native ") {
			t.Errorf("%s does not use agents_executor_native:\n%s", name, plan)
		}
	}
	got, err := f.s.NoticeTask(f.ctx, tk.ID)
	if err != nil || got.ID != tk.ID || got.Executor == "" || got.OptionFacts.LaunchTaskID != tk.ID {
		t.Fatalf("%+v %v", got, err)
	}
}

// The waits of a session's open tasks are read in three statements for any
// number of tasks, and the requests of its notices in one for each kind; each
// goes to the requests by index.
func TestMemberRequestsReadUsesIndexes(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	ids := []string{f.delegate("k1", "work").ID, f.delegate("k2", "work").ID}
	f.s.Close()
	rec := &recorder{seen: map[string]bool{}}
	s := recordedStore(t, path, rec)
	run := 0
	rec.on = func(q string) {
		if strings.HasPrefix(q, "SELECT") {
			run++
		}
	}
	if _, err := s.MemberRequestsOf(f.ctx, ids); err != nil {
		t.Fatal(err)
	}
	if run != 3 {
		t.Fatalf("%d statements, want 3", run)
	}
	if s.RequestRowsOf(f.ctx, nil, nil); run != 3 {
		t.Fatal("no request, but a statement")
	}
	if s.RequestRowsOf(f.ctx, []string{"a", "b"}, []string{"c", "d"}); run != 5 {
		t.Fatalf("%d statements for the notices' requests, want 2", run-3)
	}
	for _, q := range rec.take() {
		plan, err := explain(s.writes, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, step := range plan {
			// json_each over the ids or an approval's options is no table.
			if _, ok := scanned(step); ok && !strings.Contains(step, "VIRTUAL TABLE") {
				t.Errorf("%s\n%s", step, q)
			}
		}
	}
}

// executorNativeExempt are the source texts that name kind='executor'
// but cannot let the planner choose agents_executor_native for an agents
// row: a CASE, the ON of a later outer join (it does not restrict the
// agents row), a negated term, a contexts row, the index's own
// definition.
var executorNativeExempt = []string{"CASE WHEN sa.kind='executor'", "LEFT JOIN contexts c ON s.kind='executor'", "LEFT JOIN contexts c ON a.kind='executor'",
	"NOT (a.kind='executor'", "c.kind='executor'", "FROM contexts WHERE kind='executor'", "CREATE INDEX agents_executor_native ON agents(native_key) WHERE kind='executor'"}

// The list is complete: each SQL text of the package that restricts by
// kind='executor' is part of a statement planned here, or exempt above. A new
// statement, or a plan change that walks executors through the index, fails
// here.
func TestExecutorNativeIsOnlySearched(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.finished("k1")
	c, err := f.s.Context(f.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	var executor string
	if err := f.s.db.QueryRow(`SELECT handle FROM agents WHERE kind='executor' AND native_key=?`, tk.ContextID).Scan(&executor); err != nil {
		t.Fatal(err)
	}
	d, err := f.s.BeginDigest(f.ctx, "orig", "", DigestOptions{})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	recovered := &capturedQuery{DB: f.s.writes}
	if err := recoveredTurns(f.ctx, recovered, UsageSelection{}, "", func(UsageRecord) error { return nil }); err != nil {
		t.Fatal(err)
	}
	statements := map[string]*capturedQuery{
		"context facts":       {query: contextFactsSelect, args: []any{tk.ID, tk.ContextID}},
		"notice":              {query: noticeSelect(`dn.route_version`) + " " + entryRead, args: []any{d.ID, d.Notices[0].ID}},
		"sending context":     {query: sendingContextSelect, args: []any{c.SessionID}},
		"sender task":         {query: senderTaskSelect, args: []any{executor}},
		"executor of session": {query: executorOfSessionSelect, args: []any{c.SessionID}},
		"executor repository": {query: executorRepositorySelect, args: []any{c.SessionID}},
		"executor task name":  {query: executorTaskNameUpdate, args: []any{"n", false, "T", tk.ContextID}},
		"executor auto name":  {query: executorAutoNameUpdate, args: []any{"n", "T", c.SessionID}},
		"executor gone":       {query: executorGoneUpdate, args: []any{"T", tk.ContextID}},
		"recovered turns":     recovered,
		"sibling count":       {query: siblingsCount, args: []any{tk.ContextID, "orig"}},
		"sibling list":        {query: siblingsList, args: []any{tk.ContextID, tk.ContextID, "orig", MaxSiblings}},
		"swarm members":       {query: swarmMembersSelect, args: []any{tk.ID}},
		"swarm targets":       {query: swarmTargetsSelect, args: []any{tk.ID, tk.ContextID, false, "a"}},
		"sender member":       {query: `SELECT ` + senderMember + ` FROM messages WHERE task_id=?`, args: []any{tk.ID}},
	}
	for name, q := range statements {
		q.DB = f.s.writes
		plan := q.plan(t)
		for _, line := range strings.Split(plan, "\n") {
			l := strings.TrimSpace(line)
			if strings.Contains(l, "agents_executor_native") && (strings.HasPrefix(name, "sibling ") || !strings.HasPrefix(l, "SEARCH")) {
				t.Errorf("%s walks executors through agents_executor_native: %s\n%s", name, l, plan)
			}
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	literal := regexp.MustCompile("`[^`]*`")
	for _, file := range files {
		// baseline.go is the schema's definition: its CHECKs are no reads.
		if strings.HasSuffix(file, "_test.go") || file == "baseline.go" {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, lit := range literal.FindAllString(string(src), -1) {
			rest := lit
			for _, e := range executorNativeExempt {
				rest = strings.ReplaceAll(rest, e, "")
			}
			if !strings.Contains(rest, "kind='executor'") {
				continue
			}
			text, planned := strings.Trim(lit, "`"), false
			for _, q := range statements {
				planned = planned || strings.Contains(q.query, text)
			}
			if !planned {
				t.Errorf("%s: a statement restricts agents by kind='executor' and is not planned here: %.120s", file, text)
			}
		}
	}
}
