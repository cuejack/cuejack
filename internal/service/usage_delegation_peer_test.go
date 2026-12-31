package service

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// Real answers of LinkUsage in five zones (UTC, +14:00, America/New_York,
// Australia/Lord_Howe, Pacific/Chatham) on a machine whose own zone is
// Etc/GMT+12, for 90 days, the days the clock goes forward and back, a
// selection that starts and ends inside a day with a wider day series, and a
// first task inside the first day. A false refusal would drop a machine's
// figures.
func TestDelegationPeerValidMatrix(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.CopyLedger(t, path)
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO contexts(id,originator,profile,cwd,created_at) VALUES('ctx_ud','o','fake','/w','2026-03-01T00:00:00.000000000Z');
 INSERT INTO sessions(id,context_id,profile,cwd,state,created_at) VALUES('ses_ud','ctx_ud','fake','/w','open','2026-03-01T00:00:00.000000000Z');`)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 260; i++ {
		at := start.AddDate(0, 0, i).Add(time.Duration(i%24)*time.Hour + 17*time.Minute)
		_, err = db.Exec(`INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at) VALUES(?1,'ctx_ud','o',?2,'d','fake','/w','b','completed',?3,?4);
 INSERT INTO attempts(id,task_id,generation,session_id,nonce,text,phase,created_at,ended_at) VALUES(?5,?6,0,'ses_ud',?7,'b','ended',?8,?9);`, fmt.Sprint("task_", i), fmt.Sprint("k", i), task.Stamp(at), task.Stamp(at), fmt.Sprint("att_", i), fmt.Sprint("task_", i), fmt.Sprint("n", i), task.Stamp(at), task.Stamp(at.Add(43*time.Minute)))
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	plugins, _ := newRegistry(stubPlugin{})
	svc := New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins)
	if err = svc.SetLocalZone("Etc/GMT+12"); err != nil {
		t.Fatal(err)
	}
	for _, zone := range []string{"UTC", "+14:00", "America/New_York", "Australia/Lord_Howe", "Pacific/Chatham"} {
		z, _ := parseZone(zone)
		for _, c := range []struct {
			name    string
			from    time.Time
			days    int
			partial bool
		}{
			{"90 days", time.Date(2026, 8, 14, 0, 0, 0, 0, z.loc), 90, false},
			{"spring", time.Date(2026, 3, 7, 0, 0, 0, 0, z.loc), 3, false},
			{"fall", time.Date(2026, 10, 31, 0, 0, 0, 0, z.loc), 3, false},
			{"partial", time.Date(2026, 10, 31, 23, 47, 0, 0, z.loc), 3, true},
			{"first task inside day", time.Date(2026, 3, 1, 0, 0, 0, 0, z.loc), 1, false},
		} {
			t.Run(zone+"/"+c.name, func(t *testing.T) {
				since, until := task.Stamp(c.from), task.Stamp(c.from.AddDate(0, 0, c.days))
				ds, du := task.Stamp(c.from.AddDate(0, 0, -6)), task.Stamp(c.from.AddDate(0, 0, c.days+2))
				q := UsageQuery{Since: since, Until: until, Zone: zone, Days: &UsageSpan{Since: ds, Until: du}, Delegation: true}
				raw, err := svc.LinkUsage(context.Background(), viewGrant, "1", q)
				if err != nil {
					t.Fatal(err)
				}
				wire := federation.UsageQuery{Since: since, Until: until, Zone: zone, Days: &federation.UsageSpan{Since: ds, Until: du}, Delegation: true}
				a, err := readPeerUsage(raw, machineID(t, s), wire)
				if err != nil {
					t.Fatalf("valid actual answer refused: %v", err)
				}
				t.Logf("tasks=%d hour-days=%d sessions=%d", a.Delegation.Tasks, len(a.Delegation.Hours.Days), a.Delegation.Hours.Sessions)
			})
		}
	}
}

// On the day the clock goes back, one session has 900 and 2700 seconds in the
// two repeated hours.
func TestDelegationRepeatedHourLarger(t *testing.T) {
	t.Parallel()
	z, _ := parseZone("America/New_York")
	from, _ := time.Parse(time.RFC3339, "2026-11-01T04:00:00Z")
	to := from.Add(25 * time.Hour)
	f := newDelegationFold(z, task.Stamp(from), task.Stamp(to), to)
	for _, r := range [][2]string{{"2026-11-01T05:00:00Z", "2026-11-01T05:15:00Z"}, {"2026-11-01T06:00:00Z", "2026-11-01T06:45:00Z"}} {
		a, _ := time.Parse(time.RFC3339, r[0])
		b, _ := time.Parse(time.RFC3339, r[1])
		f.span(task.AttemptSpan{CreatedAt: task.Stamp(a), EndedAt: task.Stamp(b), Phase: task.PhaseEnded, SessionID: "ses_one"})
	}
	d := f.done()
	if got := seconds(d, "2026-11-01")[1]; got != 2700 || d.Hours.Sessions != 1 {
		t.Fatalf("repeated hour got=%d sessions=%d want max(900,2700)", got, d.Hours.Sessions)
	}
}
