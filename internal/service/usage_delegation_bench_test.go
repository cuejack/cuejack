package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/task"
	_ "modernc.org/sqlite"
)

// delegationLedger is a ledger of 2,000 executor tasks with briefs of
// 4,000 bytes over the 42 days before now (one every 30 minutes) and
// 2,100 attempts of 20 minutes (100
// tasks have two), each attempt with one usage turn of one model. Rows
// are written straight into a fresh ledger; no session runs.
func delegationLedger(b testing.TB) *task.Store {
	b.Helper()
	path := filepath.Join(b.TempDir(), "tasks.db")
	fresh.Copy(b, path)
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		b.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		b.Fatal(err)
	}
	start := time.Now().UTC().Add(-2000 * 30 * time.Minute).Format("2006-01-02 15:04:05")
	if _, err := db.Exec(`
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<2000)
INSERT INTO contexts(id,originator,profile,cwd,created_at) SELECT 'ctx_b'||x,'orig','p'||(x%4),'/w','x' FROM n;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<2000)
INSERT INTO sessions(id,context_id,profile,cwd,state,created_at) SELECT 'ses_b'||x,'ctx_b'||x,'p'||(x%4),'/w','open','x' FROM n;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<2000)
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at)
SELECT 'task_b'||x,'ctx_b'||x,'orig','k'||x,'d','p'||(x%4),'/w',printf('%.4000c','b'),CASE WHEN x%10=0 THEN 'failed' ELSE 'completed' END,
strftime('%Y-%m-%dT%H:%M:%S',?1,'+'||(x*30)||' minutes')||'.000000000Z','u' FROM n;
WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<2100)
INSERT INTO attempts(id,task_id,generation,session_id,nonce,text,phase,created_at,ended_at)
SELECT 'att_b'||x,'task_b'||(CASE WHEN x>2000 THEN x-2000 ELSE x END),CASE WHEN x>2000 THEN 1 ELSE 0 END,'ses_b'||(CASE WHEN x>2000 THEN x-2000 ELSE x END),'n_b'||x,'b','ended',
strftime('%Y-%m-%dT%H:%M:%S',?1,'+'||((CASE WHEN x>2000 THEN x-2000 ELSE x END)*30+CASE WHEN x>2000 THEN 22 ELSE 0 END)||' minutes')||'.000000000Z',
strftime('%Y-%m-%dT%H:%M:%S',?1,'+'||((CASE WHEN x>2000 THEN x-2000 ELSE x END)*30+CASE WHEN x>2000 THEN 29 ELSE 20 END)||' minutes')||'.000000000Z' FROM n;
INSERT INTO usage_turns(session_id,seq,host_turn,attempt_id,ended_at,provider,state)
SELECT 'ses_b',sequence,1,id,ended_at,'fake','reported' FROM attempts WHERE id LIKE 'att_b%';
INSERT INTO usage_tokens(session_id,seq,model,use,model_from,input,output,cache_read,cache_write,reasoning,input_state,output_state,cache_read_state,cache_write_state,reasoning_state)
SELECT session_id,seq,'model-'||(seq%3),'turn','adapter',1000,200,50000,3000,NULL,'reported','reported','reported','reported','not_given' FROM usage_turns WHERE session_id='ses_b';
ANALYZE;`, start); err != nil {
		b.Fatal(err)
	}
	db.Close()
	s, err := task.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	return s
}

// BenchmarkUsageViewRead measures the view's one read on delegationLedger, for
// 30 days and for Today: the tokens alone (the read before the delegated work
// existed) and with the delegated work.
func BenchmarkUsageViewRead(b *testing.B) {
	s := delegationLedger(b)
	plugins, err := newRegistry(stubPlugin{})
	if err != nil {
		b.Fatal(err)
	}
	svc := New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins)
	day := func(d int) string { return time.Now().UTC().AddDate(0, 0, d).Format(time.DateOnly) }
	for _, p := range []struct {
		name  string
		since int
	}{{"30d", -29}, {"today", 0}} {
		q := UsageQuery{Prices: true, Machines: true, Zone: "UTC", By: UsageByModel, Since: day(p.since), Until: day(1),
			Days: &UsageSpan{Since: day(min(p.since-6, -12)), Until: day(1)}}
		for _, delegation := range []bool{false, true} {
			name := p.name + "/tokens"
			if delegation {
				name = p.name + "/tokens+delegation"
			}
			q.Delegation = delegation
			b.Run(name, func(b *testing.B) {
				for b.Loop() {
					a, err := svc.Usage(context.Background(), Owner, q)
					if err != nil || (a.Delegation != nil) != delegation {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
