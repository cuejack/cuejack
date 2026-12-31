package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Synthetic histories in which the clock went back: a row that arrived
// later carries an earlier time. Order comes from arrival (sequence,
// rowid), never from the stamp.

// backdate sets the created_at of table's row with id to now plus shift.
func (f *fixture) backdate(table, column, id string, shift time.Duration) {
	f.t.Helper()
	if _, err := f.s.write(`UPDATE `+table+` SET created_at=? WHERE `+column+`=?`, Stamp(time.Now().Add(shift)), id); err != nil {
		f.t.Fatal(err)
	}
}

// A later unrelated request stamped 20 minutes back (outside the
// 10-minute window) does not hide an identical earlier request within it,
// in each of the five window searches.
func TestKeylessRepeatAfterTheClockWentBack(t *testing.T) {
	t.Parallel()
	const window = 10 * time.Minute
	f := newFixture(t)
	recentIn := func(in *Delegate) { in.Recent = window }

	a := f.delegate("a1", "task A", recentIn)
	b := f.delegate("b1", "task B", recentIn)
	f.backdate("tasks", "id", b.ID, -20*time.Minute)
	if again, outcome, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "a2", Recent: window, Profile: "fake", Brief: "task A", Cwd: "/work"}); err != nil ||
		outcome != DelegateFoundRecent || again.ID != a.ID {
		t.Errorf("task repeat = %s %v %v, want %s", again.ID, outcome, err, a.ID)
	}

	m := MessageIn{Originator: "orig", TaskID: a.ID, Key: "m1", Recent: window, Text: "more"}
	sent, _, err := f.s.Message(f.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: a.ID, Key: "m2", Recent: window, Text: "other"})
	if err != nil {
		t.Fatal(err)
	}
	f.backdate("messages", "id", other.ID, -20*time.Minute)
	m.Key = "m3"
	if again, dedup, err := f.s.Message(f.ctx, m); err != nil || !dedup || again.ID != sent.ID {
		t.Errorf("message repeat = %s %v %v, want %s", again.ID, dedup, err, sent.ID)
	}

	from, to := f.peer("sa"), f.peer("sb")
	hello, _ := f.send(SendIn{Sender: from, Recipient: to, Key: "p1", Recent: window, Body: "hello"})
	bye, _ := f.send(SendIn{Sender: from, Recipient: to, Key: "p2", Recent: window, Body: "bye"})
	f.backdate("peer_messages", "id", bye.ID, -20*time.Minute)
	if again, dedup := f.send(SendIn{Sender: from, Recipient: to, Key: "p3", Recent: window, Body: "hello"}); !dedup || again.ID != hello.ID {
		t.Errorf("send repeat = %s %v, want %s", again.ID, dedup, hello.ID)
	}

	keyless := func(in *CreateWorkspace) { in.Recent = window }
	w, _, err := f.create("orig", "w1", "keyless", emptyWorktree("keyless", "keyless"), keyless)
	if err != nil {
		t.Fatal(err)
	}
	ow, _, err := f.create("orig", "w2", "later", emptyWorktree("later", "later"), keyless)
	if err != nil {
		t.Fatal(err)
	}
	f.backdate("workspaces", "id", ow.ID, -20*time.Minute)
	if again, dedup, err := f.create("orig", "w3", "keyless", emptyWorktree("keyless-2", "keyless"), keyless); err != nil || !dedup || again.ID != w.ID {
		t.Errorf("workspace repeat = %s %v %v, want %s", again.ID, dedup, err, w.ID)
	}
}

// The cutoff is strict: a request created exactly at it is outside the
// window, one a nanosecond after it inside. Among matches with the same
// time, the one that arrived last is the answer.
func TestKeylessWindowCutoffAndTies(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := f.delegate("t1", "same")
	second := f.delegate("t2", "same")
	var digest string
	if err := f.s.db.QueryRow(`SELECT request_digest FROM tasks WHERE id=?`, first.ID).Scan(&digest); err != nil {
		t.Fatal(err)
	}
	cut := time.Date(2026, 12, 12, 11, 52, 0, 0, time.UTC)
	for _, c := range []struct {
		first, second time.Time
		want          string
	}{
		{cut, cut, ""},
		{cut.Add(time.Nanosecond), cut, first.ID},
		{cut.Add(time.Minute), cut.Add(time.Minute), second.ID},
		{cut.Add(time.Minute), cut.Add(-20 * time.Minute), first.ID},
	} {
		if _, err := f.s.write(`UPDATE tasks SET created_at=CASE id WHEN ?1 THEN ?2 ELSE ?3 END WHERE id IN (?1,?4)`,
			first.ID, Stamp(c.first), Stamp(c.second), second.ID); err != nil {
			t.Fatal(err)
		}
		if got, err := recent(f.ctx, f.s.db, recentTask, "orig", digest, Stamp(cut)); err != nil || got != c.want {
			t.Fatalf("first %s, second %s: got %q %v, want %q", Stamp(c.first), Stamp(c.second), got, err, c.want)
		}
	}
}

// Each window search reads its own index on a populated ledger, before
// and after ANALYZE: equality on its filter and a range on created_at, so
// it reads the window's rows, never the whole table or every row of an
// originator or creator.
func TestKeylessWindowSearchesUseTheirIndexes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("base", "task")
	from, to := f.peer("pa"), f.peer("pb")
	for i := range 40 {
		key := fmt.Sprint(i)
		f.delegate("t"+key, "task "+key)
		if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m" + key, Text: "text " + key}); err != nil {
			t.Fatal(err)
		}
		f.send(SendIn{Sender: from, Recipient: to, Key: "p" + key, Body: "body " + key})
		if _, _, err := f.create("orig", "w"+key, "ws-"+key, emptyWorktree("ws-"+key, "ws "+key)); err != nil {
			t.Fatal(err)
		}
	}
	// The history is older than the window, as a long one mostly is.
	for _, table := range []string{"tasks", "messages", "peer_messages", "workspaces"} {
		if _, err := f.s.write(`UPDATE `+table+` SET created_at=?`, Stamp(time.Now().Add(-48*time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	cut := Stamp(time.Now().Add(-time.Minute))
	searches := []struct {
		query, index string
		args         []any
	}{
		{recentTask, "tasks_recent", []any{"orig", "digest", cut}},
		{recentMessage, "messages_recent", []any{"orig", tk.ID, cut, "text", Steer, ""}},
		{recentSend, "peer_messages_recent", []any{from, cut, to, "body", "", "queue", ""}},
		{recentWorkspace, "workspaces_recent", []any{"orig", "digest", cut}},
	}
	for _, analyzed := range []bool{false, true} {
		if analyzed {
			if _, err := f.s.write(`ANALYZE`); err != nil {
				t.Fatal(err)
			}
		}
		for _, c := range searches {
			rows, err := f.s.db.Query(`EXPLAIN QUERY PLAN `+c.query, c.args...)
			if err != nil {
				t.Fatal(err)
			}
			var plan []string
			for rows.Next() {
				var a, b, d int
				var line string
				if err := rows.Scan(&a, &b, &d, &line); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, line)
			}
			rows.Close()
			if len(plan) == 0 || !strings.HasPrefix(plan[0], "SEARCH") || !strings.Contains(plan[0], "INDEX "+c.index+" (") || !strings.Contains(plan[0], "created_at>?") {
				t.Errorf("plan of %s (analyzed %v):\n%s", c.index, analyzed, strings.Join(plan, "\n"))
			}
		}
	}
}

// A load registered at capacity while the eight before it carry a later
// time (the clock went back) is kept, and the oldest by registration goes.
// A load that registers again moves to the front.
func TestUsageLoadsKeepTheNewestByRegistration(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	register := func(waiter string) {
		t.Helper()
		if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error { return recordLoad(f.ctx, tx, "s1", waiter) }); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= usageLoadsKept; i++ {
		register(fmt.Sprintf("w%d", i))
	}
	if _, err := f.s.write(`UPDATE usage_loads SET at=?`, Stamp(time.Now().Add(20*time.Minute))); err != nil {
		t.Fatal(err)
	}
	register("w9")
	register("w2") // registers again: the front
	register("w10")
	got, err := f.s.UsageLoads(f.ctx, "s1")
	if want := "w10 w2 w9 w8 w7 w6 w5 w4"; err != nil || strings.Join(got, " ") != want {
		t.Fatalf("loads = %v %v, want %s", got, err, want)
	}
}

// A spool name settled while the kept names carry a later time is kept;
// the oldest settled name goes.
func TestSpoolSeenKeepsTheNewestBySettlement(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.s.write(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
INSERT INTO usage_spool_seen(name,at) SELECT 'old-'||i, ? FROM n`, usageSpoolSeenKept, Stamp(time.Now().Add(20*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error { return settleSpool(f.ctx, tx, "fresh") }); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"fresh": true, "old-1": false, "old-2": true} {
		var seen bool
		err := f.s.inTx(f.ctx, func(tx *sql.Tx) (err error) { seen, err = spoolSeen(f.ctx, tx, name); return err })
		if err != nil || seen != want {
			t.Fatalf("%s seen = %v %v, want %v", name, seen, err, want)
		}
	}
}

// Within the same priority, owner inputs and stops go out in the order
// they were recorded, whatever their times and random ids; a timed
// control still passes a queued input.
func TestOwnerControlsGoInRecordedOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	handle := inputSession(t, s, "order")
	first := inputIn(t, s, handle, "i1", InputRecorded)
	second := inputIn(t, s, handle, "i2", InputRecorded)
	next := func() string {
		t.Helper()
		in, err := s.NextInput(ctx, "claude:order", true)
		if err != nil || in == nil {
			t.Fatal(in, err)
		}
		return in.Key
	}
	// The first carries the later time, then the same time with the
	// first's id sorting last.
	for _, set := range []string{
		`UPDATE owner_inputs SET created_at=CASE key WHEN 'i1' THEN '2026-12-12T12:00:00.000000000Z' ELSE '2026-12-12T11:40:00.000000000Z' END`,
		`UPDATE owner_inputs SET created_at='2026-12-12T12:00:00.000000000Z', id=CASE key WHEN 'i1' THEN 'inp_z' ELSE 'inp_a' END`,
	} {
		if _, err := s.write(set); err != nil {
			t.Fatal(err)
		}
		if got := next(); got != first.Key {
			t.Errorf("next input = %s, want %s (%s)", got, first.Key, set)
		}
	}
	steer, _, err := s.RecordInput(ctx, OwnerInput{Key: "i3", To: handle, Text: "now", Timing: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	if got := next(); got != steer.Key {
		t.Fatalf("next input = %s, want the steer before %s", got, second.Key)
	}

	stops := map[string]OwnerStop{}
	for _, key := range []string{"x1", "x2"} {
		st, _, err := s.RecordStop(ctx, OwnerStop{Key: key, To: handle, TurnID: "turn-" + key})
		if err != nil {
			t.Fatal(err)
		}
		stops[key] = st
	}
	for _, set := range []string{
		`UPDATE owner_stops SET created_at=CASE key WHEN 'x1' THEN '2026-12-12T12:00:00.000000000Z' ELSE '2026-12-12T11:40:00.000000000Z' END`,
		`UPDATE owner_stops SET created_at='2026-12-12T12:00:00.000000000Z', id=CASE key WHEN 'x1' THEN 'stp_z' ELSE 'stp_a' END`,
	} {
		if _, err := s.write(set); err != nil {
			t.Fatal(err)
		}
		st, err := s.NextStop(ctx, "claude:order")
		if err != nil || st == nil || st.Key != "x1" {
			t.Errorf("next stop = %+v %v, want x1 (%s)", st, err, set)
		}
	}
}

// Model advice takes the configuration written last, by update order: a
// session that changes its configuration later wins over a session
// created later, and a time stamped back does not change the choice.
func TestAdviceTakesTheLastConfigurationWritten(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.delegate("c1", "one")
	f.delegate("c2", "two")
	var sessions []string
	rows, err := f.s.db.Query(`SELECT id FROM sessions ORDER BY sequence`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		sessions = append(sessions, id)
	}
	rows.Close()
	if len(sessions) != 2 {
		t.Fatalf("sessions = %v", sessions)
	}
	if _, err := f.s.write(`UPDATE contexts SET config=json_object('provider','p')`); err != nil {
		t.Fatal(err)
	}
	write := func(session, model string) {
		t.Helper()
		offer := map[string]json.RawMessage{"model": json.RawMessage(`"` + model + `"`)}
		if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error { return config(f.ctx, tx, session, offer) }); err != nil {
			t.Fatal(err)
		}
	}
	write(sessions[1], "later-session")
	write(sessions[0], "written-last")
	// The last write carries the earlier time (the clock went back).
	if _, err := f.s.write(`UPDATE sessions SET config_at=CASE id WHEN ? THEN '2026-12-12T11:40:00.000000000Z' ELSE '2026-12-12T12:00:00.000000000Z' END`, sessions[0]); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() ([]byte, string, error){
		"profile":  func() ([]byte, string, error) { return f.s.ProfileConfig(f.ctx, "fake") },
		"provider": func() ([]byte, string, error) { return f.s.ProviderConfig(f.ctx, "p") },
	} {
		c, at, err := read()
		if err != nil || !strings.Contains(string(c), "written-last") || at != "2026-12-12T11:40:00.000000000Z" {
			t.Fatalf("%s advice = %s %s %v", name, c, at, err)
		}
	}
}

// The originator's keyless window finds only messages that originator wrote:
// a refusal from Cuejack to the task with the same text is not its request,
// so its first message is new and only its retry finds that message.
func TestKeylessMessageFindsOnlyTheOriginatorsOwn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	a := f.delegate("a", "work a", func(d *Delegate) { d.Originator = "claude:lead" })
	f.executor(a.ContextID)
	ses := f.session(a)
	att := f.start(ses)
	f.observe(ses, Observation{Kind: ObsSend, AttemptID: att.ID, At: Stamp(time.Now()), Send: &ObservedSend{SendID: "s", To: "nobody-000000", Text: "x"}})
	got := must2(f.s.Messages(f.ctx, a.ID))
	if len(got) != 1 || !got[0].FromCuejack {
		t.Fatal(got)
	}
	in := MessageIn{Originator: "claude:lead", TaskID: a.ID, Key: "m1", Recent: 10 * time.Minute, Text: got[0].Text, WhenBusy: got[0].WhenBusy}
	first, dedup, err := f.s.Message(f.ctx, in)
	if err != nil || dedup || first.ID == got[0].ID || first.FromCuejack {
		t.Fatalf("first = %+v %v %v", first, dedup, err)
	}
	in.Key = "m2"
	if again, dedup, err := f.s.Message(f.ctx, in); err != nil || !dedup || again.ID != first.ID {
		t.Fatalf("retry = %+v %v %v, want %s", again, dedup, err, first.ID)
	}
}

// A session with an entry per surface registered on one of them last, while
// the other entry carries a later time (the clock went back). Each question
// that picks one entry takes the last registration: both when it made a new
// entry and when it updated an old one, which no row id shows.
func TestCurrentAgentAfterTheClockWentBack(t *testing.T) {
	t.Parallel()
	for name, order := range map[string][]string{
		"a new entry":         {"cli", "desktop"},
		"an entry comes back": {"cli", "desktop", "cli"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			// register runs each session's registrations on the surfaces in
			// order and returns the handle of the last.
			register := func(session string) (handle string) {
				t.Helper()
				for _, surface := range order {
					if _, err := f.s.write(`UPDATE agents SET updated_at=? WHERE originator=?`, Stamp(time.Now().Add(time.Hour)), "claude:"+session); err != nil {
						t.Fatal(err)
					}
					if _, err := f.s.RegisterWaiter(f.ctx, "claude:"+session, "w-"+session, &AgentRegistration{Harness: "claude", Surface: surface,
						NativeKey: session, Cwd: "/" + surface, Repository: "/" + surface}); err != nil {
						t.Fatal(err)
					}
				}
				if err := f.s.db.QueryRow(`SELECT handle FROM agents WHERE originator=? AND surface=?`, "claude:"+session, order[len(order)-1]).Scan(&handle); err != nil {
					t.Fatal(err)
				}
				return handle
			}
			lead, last := register("lead"), order[len(order)-1]
			if err := f.s.SetAgentName(f.ctx, lead, "current", NameUser); err != nil {
				t.Fatal(err)
			}
			check := func(question, got, want string) {
				t.Helper()
				if got != want {
					t.Errorf("%s = %q, want %q", question, got, want)
				}
			}

			current, err := f.s.CurrentAgent(f.ctx, "claude:lead")
			if err != nil || current == nil {
				t.Fatal(current, err)
			}
			check("the current agent", current.Handle, lead)

			// A peer's task: who assigned it, and who steers it.
			p := &peerFixture{fixture: f, lead: lead, p1: f.peer("p1")}
			tk := p.delegate("k", "work")
			ns := p.assigned()
			if len(ns) != 1 {
				t.Fatal(ns)
			}
			check("an assigned notice's sender", ns[0].From+" "+ns[0].FromName.Name+" "+ns[0].FromName.Source, lead+" current user")
			p.show("turn-1", ns...)
			if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "claude:lead", TaskID: tk.ID, Key: "s", Text: "more",
				Peer: &PeerDelivery{Mode: DeliverySteer, TurnID: "turn-1", AttemptID: p.state(tk.ID, Working).AttemptID}}); err != nil {
				t.Fatal(err)
			}
			var steerer string
			if err := f.s.db.QueryRow(`SELECT sender FROM peer_messages`).Scan(&steerer); err != nil {
				t.Fatal(err)
			}
			check("a steer's sender", steerer, lead)

			// An executor's originator, in its prompt and for its ask.
			x := &askFixture{fixture: f, lead: lead, a: f.delegate("a", "work", func(d *Delegate) { d.Originator = "claude:lead" })}
			x.ses = f.session(x.a)
			x.att = f.start(x.ses)
			if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error {
				_, _, originator, err := siblings(f.ctx, tx, x.a.ContextID)
				check("the prompt's originator", originator, lead)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			x.send("ask", "", "which one?", true)
			if n := x.last(); n.Message == nil {
				t.Fatalf("ask = %+v", n)
			} else {
				check("an ask's recipient", n.Message.To, lead)
			}

			// A schedule's reply route.
			o := f.fire(f.heartbeat(p.p1, "claude:lead"), t0.Add(time.Hour)).Decided[0]
			m, err := f.s.PeerMessageByID(f.ctx, o.PeerMessageID)
			if err != nil {
				t.Fatal(err)
			}
			check("a schedule's reply handle", m.ReplyHandle, lead)

			// The session by its harness id, and its usage's repository.
			match, err := f.s.SessionsByNative(f.ctx, "lead")
			if err != nil || len(match) != 1 || match[0].Agent == nil {
				t.Fatal(match, err)
			}
			check("the entry of a harness session id", match[0].Agent.Handle, lead)
			if _, err := f.s.RecordUsageLoss(f.ctx, "claude:lead", "claude", "lost-lead"); err != nil {
				t.Fatal(err)
			}
			var repository string
			if err := f.s.db.QueryRow(`SELECT repository FROM usage_series WHERE session='claude:lead'`).Scan(&repository); err != nil {
				t.Fatal(err)
			}
			check("the usage series' repository", repository, "/"+last)

			// A registration that does not know its surface.
			a, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "claude", NativeKey: "lead"})
			if err != nil {
				t.Fatal(err)
			}
			check("the entry of a registration without a surface", a.Handle, lead)

			// A handoff: To's own entry gives its place, and the role's entry
			// of To's surface, else its current one, takes it.
			register("next")
			if _, err := f.handoff("claude:p1", "claude:next", "h"); err == nil {
				t.Fatal("a session with work in hand was handed off")
			}
			role := f.peer("role")
			if _, err := f.handoff("claude:role", "claude:next", "h"); err != nil {
				t.Fatal(err)
			}
			if a, err = f.s.AgentByHandle(f.ctx, role); err != nil {
				t.Fatal(err)
			}
			check("the place a handoff gives the role", a.Cwd, "/"+last)
			if a, err = f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "claude", Surface: "web", NativeKey: "bound", Originator: "claude:lead"}); err != nil {
				t.Fatal(err)
			}
			check("the entry of a role's new surface", a.Handle, lead)
			other := order[len(order)-2]
			if a, err = f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "claude", Surface: other, NativeKey: "bound", Originator: "claude:lead"}); err != nil {
				t.Fatal(err)
			}
			check("the surface of the entry a role registers on", a.Surface, other)
		})
	}
}

// The current entry comes from the index's own order: a search and no sort,
// alone and inside a notice's read.
func TestCurrentAgentPlan(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.peer("lead")
	const search = "SEARCH ca USING INDEX agents_originator (originator=?)"
	for name, q := range map[string]*capturedQuery{
		"current":  {query: currentAgentSQL("ca.handle", "?", false), args: []any{"claude:lead"}},
		"siblings": {query: currentAgentSQL("ca.handle", "?", true), args: []any{"claude:lead"}},
		"notices":  {query: noticeSelect(`n.route_version`) + ` WHERE n.id=?`, args: []any{"n"}},
	} {
		q.DB = f.s.writes
		plan := q.plan(t)
		t.Logf("%s:\n%s", name, plan)
		want := 1
		if name == "notices" {
			want = 2 // the sender of an assigned notice, a schedule's reply handle
		}
		if strings.Count(plan, search) != want || strings.Contains(plan, "SCAN ca") || strings.Contains(plan, search+"\nUSE TEMP B-TREE") {
			t.Errorf("%s:\n%s", name, plan)
		}
	}
}
