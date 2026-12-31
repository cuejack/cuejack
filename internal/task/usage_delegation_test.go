package task

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
)

// seedDelegation writes synthetic delegated work straight into the
// ledger: n executor tasks of profile "p" created 30 minutes apart from
// 2026-10-01 (2,000 tasks reach 12 Nov), each with one attempt of 20
// minutes in its own executor session, the first extra of them with a
// second attempt. No session runs.
func seedDelegation(t testing.TB, db *sql.DB, n, extra int) {
	t.Helper()
	if _, err := db.Exec(`
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<?1)
INSERT INTO contexts(id,originator,profile,cwd,created_at) SELECT 'ctx_seed_'||x,'orig','p','/w','2026-11-01T00:00:00.000000000Z' FROM n;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<?1)
INSERT INTO sessions(id,context_id,profile,cwd,state,created_at) SELECT 'ses_seed_'||x,'ctx_seed_'||x,'p','/w','open','x' FROM n;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<?1)
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at)
SELECT 'task_seed_'||x,'ctx_seed_'||x,'orig','k'||x,'d','p','/w','b','completed',strftime('%Y-%m-%dT%H:%M:%S','2026-10-01','+'||(x*30)||' minutes')||'.000000000Z','u' FROM n;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<?1+?2)
INSERT INTO attempts(id,task_id,generation,session_id,nonce,text,phase,created_at,ended_at)
SELECT 'att_seed_'||x,'task_seed_'||(CASE WHEN x>?1 THEN x-?1 ELSE x END),CASE WHEN x>?1 THEN 1 ELSE 0 END,'ses_seed_'||(CASE WHEN x>?1 THEN x-?1 ELSE x END),'n_seed_'||x,'b','ended',
strftime('%Y-%m-%dT%H:%M:%S','2026-10-01','+'||((CASE WHEN x>?1 THEN x-?1 ELSE x END)*30+CASE WHEN x>?1 THEN 25 ELSE 0 END)||' minutes')||'.000000000Z',
strftime('%Y-%m-%dT%H:%M:%S','2026-10-01','+'||((CASE WHEN x>?1 THEN x-?1 ELSE x END)*30+CASE WHEN x>?1 THEN 45 ELSE 20 END)||' minutes')||'.000000000Z' FROM n;
ANALYZE;`, n, extra); err != nil {
		t.Fatal(err)
	}
}

// Tasks out of the selection's own range, with approvals and questions.
func TestDelegationRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const day = "2026-11-10T"
	if _, err := f.s.write(`
INSERT INTO contexts(id,originator,profile,cwd,created_at) VALUES('ctx_e','o','claude-impl','/w','x');
INSERT INTO contexts(id,originator,profile,cwd,created_at,kind,assignee) VALUES('ctx_p','o','','', 'x','peer','agent-a');
INSERT INTO sessions(id,context_id,profile,cwd,state,created_at) VALUES('ses_e','ctx_e','claude-impl','/w','open','x');
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,reason,created_at,updated_at) VALUES
 ('t0','ctx_e','o','k0','d','claude-impl','/w','b','completed',NULL,'2026-10-01T00:00:00.000000000Z','u'),
 ('t1','ctx_e','o','k1','d','claude-impl','/w','b','completed',NULL,'` + day + `01:00:00.000000000Z','u'),
 ('t2','ctx_e','o','k2','d','claude-impl','/w','b','input-required','approval','` + day + `02:00:00.000000000Z','u'),
 ('t3','ctx_p','o','k3','d','','','b','working',NULL,'` + day + `03:00:00.000000000Z','u'),
 ('t4','ctx_e','o','k4','d','claude-impl','/w','b','failed',NULL,'` + day + `04:00:00.000000000Z','u'),
 ('t5','ctx_e','o','k5','d','claude-impl','/w','b','completed',NULL,'2026-11-12T00:00:00.000000000Z','u');
INSERT INTO attempts(id,task_id,generation,session_id,nonce,text,phase,created_at,ended_at) VALUES
 ('a1','t1',0,'ses_e','n1','b','ended','` + day + `01:00:00.000000000Z','` + day + `01:30:00.000000000Z'),
 ('a2','t2',0,'ses_e','n2','b','running','` + day + `02:00:00.000000000Z',NULL),
 ('a5','t5',0,'ses_e','n5','b','ended','2026-11-12T00:00:00.000000000Z','2026-11-12T00:10:00.000000000Z');
INSERT INTO attempts(id,task_id,generation,nonce,text,phase,delivery,created_at,ended_at) VALUES
 ('a3','t3',0,'n3','b','pending','delivered','` + day + `03:00:00.000000000Z',NULL);
UPDATE tasks SET current_attempt='a1' WHERE id='t1';
UPDATE tasks SET current_attempt='a5' WHERE id='t5';
INSERT INTO results(attempt_id,task_id,source,outcome,summary,created_at) VALUES('a1','t1','executor','failed','s','x'),('a5','t5','executor','succeeded','s','x');
INSERT INTO approvals(id,session_id,host_id,task_id,attempt_id,tool_call,options,request,state,escalated,decision,decided_by,created_at) VALUES
 ('ap1','ses_e','h1','t1','a1','{}','[]','{}','resolved',0,'allow','agent','x'),
 ('ap2','ses_e','h2','t2','a2','{}','[]','{}','pending',1,NULL,NULL,'x'),
 ('ap5','ses_e','h5','t5','a5','{}','[]','{}','resolved',0,'allow','owner','x');
INSERT INTO questions(id,session_id,host_id,task_id,attempt_id,mode,message,request,state,action,answered_by,created_at) VALUES
 ('q1','ses_e','hq1','t1','a1','form','m','{}','answered','accept','owner','x'),
 ('q4','ses_e','hq4','t4','a1','form','m','{}','answered','accept','agent','x');`); err != nil {
		t.Fatal(err)
	}
	var got []DelegatedTask
	var spans []AttemptSpan
	sel := UsageSelection{Since: day + "00:00:00.000000000Z", Until: "2026-11-11T00:00:00.000000000Z",
		Wider: &UsageSpan{Since: "2026-11-01T00:00:00.000000000Z", Until: "2026-11-13T00:00:00.000000000Z"}}
	sel.Delegation = &DelegationSelection{Hours: UsageSpan{Since: sel.Since, Until: sel.Until},
		Task: func(d DelegatedTask) error { got = append(got, d); return nil }, Span: func(a AttemptSpan) error { spans = append(spans, a); return nil }}
	read, err := f.s.ReadUsage(f.ctx, sel, func(UsageRecord) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(got, func(a, b DelegatedTask) int { return strings.Compare(a.CreatedAt, b.CreatedAt) })
	want := []DelegatedTask{
		{day + "01:00:00.000000000Z", "claude-impl", false, Completed, "failed"},
		{day + "02:00:00.000000000Z", "claude-impl", false, InputRequired, ""},
		{day + "03:00:00.000000000Z", "", true, Working, ""},
		{day + "04:00:00.000000000Z", "claude-impl", false, Failed, ""},
		// Out of the selection's own range (the record range).
		{"2026-11-12T00:00:00.000000000Z", "claude-impl", false, Completed, "succeeded"},
	}
	if !slices.Equal(got, want) || read.TasksSince != "2026-10-01T00:00:00.000000000Z" {
		t.Fatalf("tasks %+v\nfirst %q", got, read.TasksSince)
	}
	// The hosted attempts that meet the hours: a1 ended in them, a2 has no
	// end; a5 is after them; a3 went to a connected session and has no
	// hours.
	if len(spans) != 2 || spans[1] != (AttemptSpan{CreatedAt: day + "02:00:00.000000000Z", Phase: PhaseRunning, SessionID: "ses_e"}) {
		t.Fatalf("spans %+v", spans)
	}
	// Not with a holder or a task, and the hours need both bounds.
	for _, bad := range []UsageSelection{{Holder: "o", Delegation: sel.Delegation}, {TaskID: "t1", Delegation: sel.Delegation},
		{Delegation: &DelegationSelection{Hours: UsageSpan{Since: sel.Since}}}} {
		if _, err := f.s.ReadUsage(f.ctx, bad, func(UsageRecord) error { return nil }); err != ErrInvalid {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
}

// The ledger has 2,000 tasks and 2,100 attempts over 42 days; the range is
// its last whole day, as a view's period ends with today. The plans are of
// the production queries with their real arguments, and no table is
// scanned. (For a range far in the past most attempts end after it, and the
// planner may scan: the read is still one pass over the attempts.)
func TestDelegationReadPlans(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	seedDelegation(t, f.s.unlocked(), 2000, 100)
	since, until := "2026-11-10T00:00:00.000000000Z", "2026-11-11T00:00:00.000000000Z"
	q := &capturedQuery{DB: f.s.writes}
	n := 0
	if err := delegatedTasks(f.ctx, q, since, until, func(DelegatedTask) error { n++; return nil }); err != nil || n != 48 {
		t.Fatalf("%d tasks, %v", n, err)
	}
	plan := q.plan(t)
	t.Logf("tasks:\n%s", plan)
	for _, want := range []string{"SEARCH t USING COVERING INDEX tasks_created (created_at>? AND created_at<?)"} {
		if !strings.Contains(plan, want) {
			t.Fatalf("the tasks' plan lacks %q:\n%s", want, plan)
		}
	}
	q = &capturedQuery{DB: f.s.writes}
	n = 0
	if err := attemptSpans(f.ctx, q, UsageSpan{Since: since, Until: until}, func(AttemptSpan) error { n++; return nil }); err != nil || n != 48 {
		t.Fatalf("%d attempts, %v", n, err)
	}
	plan = q.plan(t)
	t.Logf("attempts:\n%s", plan)
	if !strings.HasPrefix(plan, "SEARCH a USING COVERING INDEX attempts_span (<expr>>?)") {
		t.Fatalf("the attempts' plan:\n%s", plan)
	}
	q = &capturedQuery{DB: f.s.writes, query: `SELECT id FROM approvals WHERE task_id='t'`}
	if plan = q.plan(t); !strings.Contains(plan, "INDEX approvals_task (task_id=?)") {
		t.Fatalf("a task's approvals:\n%s", plan)
	}
	var first string
	plan = ""
	rows, err := f.s.db.Query(`EXPLAIN QUERY PLAN SELECT COALESCE(min(created_at),'') FROM tasks`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a, b, c int
		var d string
		rows.Scan(&a, &b, &c, &d)
		plan += d
	}
	rows.Close()
	if err := f.s.db.QueryRowContext(context.Background(), `SELECT COALESCE(min(created_at),'') FROM tasks`).Scan(&first); err != nil || !strings.Contains(plan, "tasks_created") || first != "2026-10-01T00:30:00.000000000Z" {
		t.Fatalf("the first task %q %v:\n%s", first, err, plan)
	}
	t.Logf("first task:\n%s", plan)
	// The same queries without the indexes: the tasks and the attempts are
	// scanned.
	if _, err := f.s.write(`DROP INDEX tasks_recent; DROP INDEX tasks_created; DROP INDEX attempts_span; ANALYZE;`); err != nil {
		t.Fatal(err)
	}
	q = &capturedQuery{DB: f.s.writes}
	if err := delegatedTasks(f.ctx, q, since, until, func(DelegatedTask) error { return nil }); err != nil {
		t.Fatal(err)
	}
	before := q.plan(t)
	q = &capturedQuery{DB: f.s.writes}
	if err := attemptSpans(f.ctx, q, UsageSpan{Since: since, Until: until}, func(AttemptSpan) error { return nil }); err != nil {
		t.Fatal(err)
	}
	before += "\n" + q.plan(t)
	t.Logf("without the indexes:\n%s", before)
	if !strings.Contains(before, "SCAN t") || !strings.Contains(before, "SCAN a") {
		t.Fatalf("without the indexes the plans do not scan:\n%s", before)
	}
}

// One native session with two surface handles (the CLI and the desktop
// app) takes two tasks, one through each handle, in one turn; an executor
// attempt beside them.
func TestDelegationConnectedSessionHasNoHours(t *testing.T) {
	p := newPeerFixture(t)
	desktop, err := p.s.RegisterAgent(p.ctx, AgentRegistration{Harness: "claude", Surface: "desktop", NativeKey: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	cli, err := p.s.AgentByHandle(p.ctx, p.p1)
	if err != nil {
		t.Fatal(err)
	}
	if cli.Originator != desktop.Originator || cli.NativeKey != desktop.NativeKey || cli.Handle == desktop.Handle {
		t.Fatalf("not two handles of one session: cli=%+v desktop=%+v", cli, desktop)
	}
	a := p.delegate("ud-a", "a")
	b, _, err := p.s.Delegate(p.ctx, Delegate{Originator: "claude:lead", Key: "ud-b", Brief: "b", To: desktop.Handle, Assignee: desktop.Handle})
	if err != nil {
		t.Fatal(err)
	}
	ns := p.assigned()
	if len(ns) != 2 {
		t.Fatal(ns)
	}
	p.show("one-turn", ns...)
	p.report(a, a.AttemptID, "succeeded")
	if _, _, _, err = p.s.PeerReport(p.ctx, []string{desktop.Handle}, b.ID, b.AttemptID, ObservedReport{Outcome: "succeeded", Summary: "b done"}); err != nil {
		t.Fatal(err)
	}
	from, to := "2026-11-10T10:00:00.000000000Z", "2026-11-10T11:00:00.000000000Z"
	if _, err = p.s.write(`UPDATE tasks SET created_at=?,updated_at=?; UPDATE contexts SET created_at=?; UPDATE attempts SET created_at=?,ended_at=?; UPDATE results SET created_at=?`, from, to, from, from, to, to); err != nil {
		t.Fatal(err)
	}
	var spans []AttemptSpan
	if err = attemptSpans(p.ctx, p.s.db, UsageSpan{Since: from, Until: to}, func(a AttemptSpan) error { spans = append(spans, a); return nil }); err != nil {
		t.Fatal(err)
	}
	var tasks []DelegatedTask
	if err = delegatedTasks(p.ctx, p.s.db, from, to, func(d DelegatedTask) error { tasks = append(tasks, d); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(spans) != 0 || len(tasks) != 2 || !tasks[0].Session || !tasks[1].Session {
		t.Fatalf("one connected session, two handles: spans %+v, tasks %+v", spans, tasks)
	}
	f := newFixture(t)
	ses := f.session(f.delegate("k1", "work"))
	f.start(ses)
	spans = nil
	if err := attemptSpans(f.ctx, f.s.db, UsageSpan{Since: "2000-01-01T00:00:00.000000000Z", Until: "9000-01-01T00:00:00.000000000Z"}, func(a AttemptSpan) error { spans = append(spans, a); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(spans) != 1 || spans[0].SessionID != ses {
		t.Fatalf("an executor attempt: %+v (session %s)", spans, ses)
	}
}
