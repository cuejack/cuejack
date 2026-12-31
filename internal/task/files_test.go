package task

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/testenv"
)

// withFiles gives the fixture's ledger a files folder and returns it.
func (f *fixture) withFiles() *files.Store {
	f.t.Helper()
	fs, err := files.Open(testenv.StateDir(f.t))
	if err != nil {
		f.t.Fatal(err)
	}
	f.s.SetFiles(fs)
	return fs
}

// file stores content as an object, as an upload does, and returns the
// file a request carries.
func (f *fixture) file(fs *files.Store, name, content string) File {
	f.t.Helper()
	o, hold, err := fs.Ingest(context.Background(), name, strings.NewReader(content))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(hold.Release)
	return File{Name: name, SHA256: o.SHA256, Size: o.Size, Media: o.Media, Path: o.Path}
}

func (f *fixture) uses(kind, owner string) []FileUse {
	f.t.Helper()
	u, err := f.s.Uses(f.ctx, kind, owner)
	if err != nil {
		f.t.Fatal(err)
	}
	return u[owner]
}

// Request identity holds the files' names, hashes and sizes in order
// : the same key with a changed file conflicts, an identical
// repeat returns the original, and the keyless window tells two requests
// apart by their files.
func TestFileRequestIdentity(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	a, b := f.file(fs, "a.txt", "alpha"), f.file(fs, "b.txt", "beta")
	tk := f.delegate("k1", "brief", func(in *Delegate) { in.Files = []File{a} })
	again, outcome, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k1", Profile: "fake", Brief: "brief", Cwd: "/work", Files: []File{a}})
	if err != nil || again.ID != tk.ID || outcome != DelegateFoundByKey {
		t.Fatalf("identical repeat: %v %v %v", again.ID, outcome, err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k1", Profile: "fake", Brief: "brief", Cwd: "/work", Files: []File{b}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed file under the key: %v", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k1", Profile: "fake", Brief: "brief", Cwd: "/work", Files: []File{a, b}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("added file under the key: %v", err)
	}
	// One brief copy: the repeat made none.
	if u := f.uses(OwnerBrief, tk.ID); len(u) != 1 || u[0].Name != "a.txt" || !u[0].Live() {
		t.Fatalf("uses = %+v", u)
	}
	// Messages: by key and in the window.
	in := MessageIn{Originator: "orig", TaskID: tk.ID, Key: "m1", Text: "look", Files: []File{a}}
	m, _, err := f.s.Message(f.ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Files = []File{b}
	if _, _, err := f.s.Message(f.ctx, in); !errors.Is(err, ErrKeyReused) {
		t.Fatalf("message key with another file: %v", err)
	}
	win := MessageIn{Originator: "orig", TaskID: tk.ID, Key: NewKey(), Recent: time.Minute, Text: "look", Files: []File{a}}
	if got, dedup, err := f.s.Message(f.ctx, win); err != nil || !dedup || got.ID != m.ID {
		t.Fatalf("keyless identical: %v %v %v", got.ID, dedup, err)
	}
	win.Key, win.Files = NewKey(), []File{b}
	if got, dedup, err := f.s.Message(f.ctx, win); err != nil || dedup || got.ID == m.ID {
		t.Fatalf("keyless with another file is new: %v %v %v", got.ID, dedup, err)
	}
	// Peer messages.
	from, to := f.peer("ses-from"), f.peer("ses-to")
	send := SendIn{Sender: from, To: to, Recipient: to, Key: "p1", Body: "see", Delivery: DeliveryQueue, Files: []File{a}}
	pm, _, err := f.s.Send(f.ctx, send)
	if err != nil {
		t.Fatal(err)
	}
	send.Files = []File{b}
	if _, _, err := f.s.Send(f.ctx, send); !errors.Is(err, ErrConflict) {
		t.Fatalf("send key with another file: %v", err)
	}
	send.Key, send.Recent, send.Files = NewKey(), time.Minute, []File{a}
	if got, dedup, err := f.s.Send(f.ctx, send); err != nil || !dedup || got.ID != pm.ID {
		t.Fatalf("keyless identical send: %v %v %v", got.ID, dedup, err)
	}
	if u := f.uses(OwnerPeer, pm.ID); len(u) != 1 || u[0].ContextID != "" || u[0].EndsAt.IsZero() {
		t.Fatalf("a peer message's use ends by date: %+v", u)
	}
}

// A use ends with its context, 7 days after this Mac stored it (a session
// message), or 7 days after its own delivery became unknown: an uncertain
// turn's files, an unknown steer's message. Other uses of the same context
// keep their rule, and no task or message state changes.
func TestFileUsesEnd(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	a := f.file(fs, "a.txt", "alpha")
	closed := f.delegate("closed", "brief", func(in *Delegate) { in.Files = []File{a} })
	done := f.delegate("done", "brief", func(in *Delegate) { in.Files = []File{a} })
	ds := f.session(done)
	da := f.start(ds)
	f.report(ds, da, "succeeded", false)
	f.idle(ds, da)
	// A later task in the same context whose turn goes uncertain.
	waiting := f.delegate("waiting", "brief", func(in *Delegate) { in.Files = []File{a}; in.ContextID = done.ContextID })
	ses := f.session(waiting)
	f.observe(ses, Observation{Kind: ObsRecovery, Turn: f.turnOf(f.start(ses)), Verdict: PhaseUncertain})
	// A healthy task whose one steer is unknown.
	steered := f.delegate("steered", "brief", func(in *Delegate) { in.Files = []File{a} })
	ss := f.session(steered)
	f.steering(ss)
	sa := f.start(ss)
	m, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: steered.ID, Key: "m1", Text: "see", WhenBusy: Steer, Files: []File{a}})
	if err != nil {
		t.Fatal(err)
	}
	f.observe(ss, Observation{Kind: ObsSteer, AttemptID: sa.ID, Steer: &ObservedSteer{MessageID: m.ID, Outcome: SteerUnknown, Reason: "no answer"}})
	from, to := f.peer("ses-from"), f.peer("ses-to")
	pm, _, err := f.s.Send(f.ctx, SendIn{Sender: from, To: to, Recipient: to, Key: "p1", Body: "see", Delivery: DeliveryQueue, Files: []File{a}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.write(`UPDATE contexts SET closed=1,closed_at=? WHERE id=?`, now(), closed.ContextID); err != nil {
		t.Fatal(err)
	}
	before := map[string]string{}
	for _, tk := range []Task{closed, done, waiting, steered} {
		before[tk.ID] = f.get(tk.ID).State
	}
	n, err := f.s.EndFileUses(f.ctx, time.Now())
	if err != nil || n != 1 {
		t.Fatalf("ended %d %v", n, err)
	}
	if u := f.uses(OwnerBrief, closed.ID); u[0].EndedWhy != EndedClosed || u[0].Path != "" {
		t.Fatalf("closed: %+v", u)
	}
	// Six days on, nothing more; eight days on, the unknown items and the
	// session message, and nothing else.
	if n, err := f.s.EndFileUses(f.ctx, time.Now().Add(6*24*time.Hour)); err != nil || n != 0 {
		t.Fatalf("six days: ended %d %v", n, err)
	}
	n, err = f.s.EndFileUses(f.ctx, time.Now().Add(FileTTL+time.Minute))
	if err != nil || n != 3 {
		t.Fatalf("ended %d %v", n, err)
	}
	if u := f.uses(OwnerBrief, waiting.ID); u[0].EndedWhy != EndedUnknown {
		t.Fatalf("uncertain turn: %+v", u)
	}
	if u := f.uses(OwnerMessage, m.ID); u[0].EndedWhy != EndedUnknown {
		t.Fatalf("unknown steer: %+v", u)
	}
	for _, tk := range []Task{done, steered} {
		if u := f.uses(OwnerBrief, tk.ID); !u[0].Live() {
			t.Fatalf("task %s lost its brief files: %+v", tk.ID, u)
		}
	}
	u := f.uses(OwnerPeer, pm.ID)
	if u[0].EndedWhy != EndedExpired {
		t.Fatalf("expired: %+v", u)
	}
	if got := FileLines(u, true); !strings.Contains(got, "- a.txt: removed (7 days passed)\n") {
		t.Fatalf("lines = %q", got)
	}
	for id, state := range before {
		if f.get(id).State != state {
			t.Fatalf("task %s changed", id)
		}
	}
	if got := f.messageByID(m.ID); got.Steer != SteerUnknown {
		t.Fatalf("message changed: %+v", got)
	}
	if m, err := peerMessageWhere(f.ctx, f.s.db, `m.id=?`, pm.ID); err != nil || m.State != MessageQueued {
		t.Fatalf("peer message changed: %+v %v", m, err)
	}
	// The sweep keeps only the objects of live uses (I2); a hash grants
	// nothing (I7).
	live, err := f.s.LiveFiles(f.ctx)
	if err != nil || len(live) != 1 {
		t.Fatalf("live = %+v %v", live, err)
	}
}

// A restore ends every use, "restored without files", even beside intact
// objects; nothing reattaches by hash.
func TestRestoreEndsFileUses(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	a, hold, err := fs.Ingest(f.ctx, "a.txt", strings.NewReader("alpha"))
	if err != nil {
		t.Fatal(err)
	}
	tk := f.delegate("k", "brief", func(in *Delegate) {
		in.Files = []File{{Name: "a.txt", SHA256: a.SHA256, Size: a.Size, Media: a.Media, Path: a.Path}}
	})
	hold.Release()
	path := f.uses(OwnerBrief, tk.ID)[0].Path
	if _, err := f.s.DeclareRestored(f.ctx, 1); err != nil {
		t.Fatal(err)
	}
	u := f.uses(OwnerBrief, tk.ID)
	if u[0].EndedWhy != EndedRestored || u[0].Path != "" {
		t.Fatalf("after restore: %+v", u)
	}
	if !stored(fs, a.SHA256) {
		t.Fatal("the object is gone before the sweep")
	}
	if !strings.Contains(FileLines(u, true), "removed (Cuejack was restored from a backup, which carries no files)") {
		t.Fatal("the restore reason is not shown")
	}
	if _, err := fs.Collect(func() (map[string]bool, error) { return f.s.LiveFiles(f.ctx) }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the file stayed: %v", err)
	}
}

// A file the host spooled and lost before the import is a use ended
// "missing"; the page imports.
func TestMissingFileImportsEnded(t *testing.T) {
	f := newFixture(t)
	f.withFiles()
	tk := f.delegate("k", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsReport, AttemptID: a.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done",
		Files: []File{{Name: "lost.png", SHA256: strings.Repeat("0", 64), Size: 3, Media: "image/png", Ended: EndedMissing}}}})
	f.state(tk.ID, Completed)
	u := f.uses(OwnerReport, a.ID)
	if len(u) != 1 || u[0].EndedWhy != EndedMissing {
		t.Fatalf("uses = %+v", u)
	}
	n := f.notices()
	if len(n) != 1 || len(n[0].Files) != 1 || !strings.Contains(FileLines(n[0].Files, true), "removed (the file was lost or changed)") {
		t.Fatalf("notice = %+v", n)
	}
}

// A task delegated with referenceTaskIds gets its own uses of the
// referenced report's files (the same shared path), bound to its own context; swarm members get
// their own of the brief and the parent's references.
func TestReferenceAndMemberUses(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	worker := f.delegate("w", "work")
	ses := f.session(worker)
	a := f.start(ses)
	shot := f.file(fs, "shot.png", "\x89PNG\r\n\x1a\nfake")
	f.observe(ses, Observation{Kind: ObsReport, AttemptID: a.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{shot}}})
	reviewer := f.delegate("r", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	if refs := f.uses(OwnerReference, reviewer.ID); len(refs) != 0 {
		t.Fatalf("bound before the brief turn: %+v", refs)
	}
	// The reviewer's brief turn binds and lists them under the worker's report.
	rs := f.session(reviewer)
	var frame Framing
	if _, err := f.s.NextAttempt(f.ctx, rs, func(fr Framing) string { frame = fr; return "brief" }); err != nil {
		t.Fatal(err)
	}
	refs := f.uses(OwnerReference, reviewer.ID)
	if len(refs) != 1 || refs[0].ContextID != reviewer.ContextID || refs[0].Source == "" || refs[0].ID == refs[0].Source || refs[0].Path != f.uses(OwnerReport, a.ID)[0].Path {
		t.Fatalf("reference uses = %+v", refs)
	}
	if got := frame.Files.References[worker.ID]; len(got) != 1 || got[0].ID != refs[0].ID {
		t.Fatalf("frame references = %+v", frame.Files.References)
	}
	// The worker's context closes; the reviewer's use stays.
	if _, err := f.s.write(`UPDATE contexts SET closed=1,closed_at=? WHERE id=?`, now(), worker.ContextID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EndFileUses(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !f.uses(OwnerReference, reviewer.ID)[0].Live() || f.uses(OwnerReport, a.ID)[0].Live() {
		t.Fatal("the reference copy does not outlive its source")
	}
	// A swarm: each member and the parent get their own uses.
	brief := f.file(fs, "plan.txt", "the plan")
	in := SwarmIn{Delegate: Delegate{Originator: "orig", Key: "s", Brief: "together", Cwd: "/work", Files: []File{brief}, ReferenceTaskIDs: []string{worker.ID}},
		Members: []MemberIn{{Name: "a", Profile: "fake"}, {Name: "b", Profile: "fake"}}}
	parent, _, err := f.s.DelegateSwarm(f.ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if u := f.uses(OwnerBrief, parent.ID); len(u) != 1 {
		t.Fatalf("parent uses = %+v", u)
	}
	rows, err := f.s.db.Query(`SELECT t.id FROM tasks t JOIN swarm_members m ON m.context_id=t.context_id WHERE m.parent_task=?`, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var members []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		members = append(members, id)
	}
	rows.Close()
	seen := map[string]bool{}
	for _, m := range members {
		b, r := f.uses(OwnerBrief, m), f.uses(OwnerReference, m)
		if len(b) != 1 || len(r) != 0 || seen[b[0].ID] {
			// The worker's report use ended above: no live reference now.
			t.Fatalf("member %s: brief %+v refs %+v", m, b, r)
		}
		seen[b[0].ID] = true
	}
	if len(members) != 2 {
		t.Fatalf("members = %v", members)
	}
}

// A swarm member's send to all gives each other member its own use;
// a late report keeps its files.
func TestSwarmAllAndLateReportFiles(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	_, sessions, attempts := f.runningSwarm(swarmIn("fan"))
	shot := f.file(fs, "shot.png", "\x89PNG\r\n\x1a\nfan")
	f.observe(sessions[0], Observation{Kind: ObsSend, AttemptID: attempts[0].ID, Send: &ObservedSend{SendID: "snd_all", To: MemberAll, Text: "see this",
		At: Stamp(time.Now()), Files: []File{shot}}})
	rows, err := f.s.db.Query(`SELECT id FROM messages WHERE request_key LIKE 'sibling:snd_all%'`)
	if err != nil {
		t.Fatal(err)
	}
	var msgs []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		msgs = append(msgs, id)
	}
	rows.Close()
	if len(msgs) != len(sessions)-1 || len(msgs) == 0 {
		t.Fatalf("messages = %v", msgs)
	}
	ids := map[string]bool{}
	for _, m := range msgs {
		u := f.uses(OwnerMessage, m)
		if len(u) != 1 || !u[0].Live() || ids[u[0].ID] {
			t.Fatalf("message %s uses = %+v", m, u)
		}
		ids[u[0].ID] = true
	}
	// A late report: after its turn ended idle, still with its files.
	tk := f.delegate("late", "work")
	ses := f.session(tk)
	a := f.start(ses)
	f.idle(ses, a)
	f.observe(ses, Observation{Kind: ObsReport, AttemptID: a.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "late", Late: true, Files: []File{shot}}})
	if u := f.uses(OwnerReport, a.ID); len(u) != 1 || !u[0].Live() {
		t.Fatalf("late report uses = %+v", u)
	}
}

// A reviewer delegated before the referenced report commits gets its files
// at its first turn; one whose turn already started gets nothing new; a
// reference whose holder changed before the first turn gets none.
func TestReferencesBindAtTheFirstTurn(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	shot := f.file(fs, "shot.png", "\x89PNG\r\n\x1a\nlate")
	// worker reports after its reviewers were delegated.
	worker := f.delegate("w", "work")
	ws := f.session(worker)
	wa := f.start(ws)
	waiting := f.delegate("waiting", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	started := f.delegate("started", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	moved := f.delegate("moved", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	if f.start(f.session(started)) == nil {
		t.Fatal("started did not start")
	}
	f.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{shot}}})
	f.state(worker.ID, Completed)
	var frame Framing
	if _, err := f.s.NextAttempt(f.ctx, f.session(waiting), func(fr Framing) string { frame = fr; return "brief" }); err != nil {
		t.Fatal(err)
	}
	if u := f.uses(OwnerReference, waiting.ID); len(u) != 1 || !u[0].Live() || len(frame.Files.References[worker.ID]) != 1 {
		t.Fatalf("the waiting reviewer: %+v %+v", u, frame.Files.References)
	}
	if u := f.uses(OwnerReference, started.ID); len(u) != 0 {
		t.Fatalf("a started turn got new uses: %+v", u)
	}
	// The worker's holder changes before the third reviewer's first turn.
	if _, err := f.s.write(`UPDATE tasks SET route='someone-else' WHERE id=?`, worker.ID); err != nil {
		t.Fatal(err)
	}
	frame = Framing{}
	if _, err := f.s.NextAttempt(f.ctx, f.session(moved), func(fr Framing) string { frame = fr; return "brief" }); err != nil {
		t.Fatal(err)
	}
	if u := f.uses(OwnerReference, moved.ID); len(u) != 0 || len(frame.References) != 1 || !frame.References[0].Unavailable {
		t.Fatalf("a reference held elsewhere: %+v %+v", u, frame.References)
	}
}

// A message with files steered into a working peer task goes as a peer
// message that carries the task message: the peer's notice shows the task
// message's files, no use of their own.
func TestPeerSteerCarriesTheMessageFiles(t *testing.T) {
	p := newPeerFixture(t)
	fs := p.withFiles()
	a := p.file(fs, "a.txt", "alpha")
	tk := p.delegate("k", "work")
	p.show("turn-1", p.assigned()...)
	cur := p.state(tk.ID, Working)
	m, _, err := p.s.Message(p.ctx, MessageIn{Originator: "claude:lead", TaskID: tk.ID, Key: "m", Text: "see", Files: []File{a},
		Peer: &PeerDelivery{Mode: DeliverySteer, TurnID: "turn-1", AttemptID: cur.AttemptID}})
	if err != nil || m.State != "sent" {
		t.Fatalf("steer: %+v %v", m, err)
	}
	list, err := p.s.ReadNotices(p.ctx, "claude:p1", nil, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []FileUse
	for _, n := range list {
		if n.Message != nil && strings.Contains(n.Message.Body, "see") {
			got = n.Files
		}
	}
	want := p.uses(OwnerMessage, m.ID)
	if len(got) != 1 || len(want) != 1 || got[0].ID != want[0].ID || got[0].Path == "" {
		t.Fatalf("the peer's notice files = %+v, want the message's %+v", got, want)
	}
}

// A use takes no room and is never refused for it: at a full budget a swarm
// fans out to every member, a reference binds and an import records its
// report's file, all live and on one shared path; the usage does not grow,
// and new bytes are refused. A file the files folder gave no path is no use,
// and the call records nothing.
func TestUsesTakeNoRoom(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	a := f.file(fs, "a.txt", "alpha")
	shot := f.file(fs, "shot.png", "\x89PNG\r\n\x1a\nroom")
	used, err := fs.Usage()
	if err != nil {
		t.Fatal(err)
	}
	fs.SetQuota(used) // full
	in := swarmIn("sw")
	in.Files = []File{a}
	if _, _, err := f.s.DelegateSwarm(f.ctx, in); err != nil {
		t.Fatalf("a swarm at a full budget: %v", err)
	}
	worker := f.delegate("w", "work")
	ws := f.session(worker)
	wa := f.start(ws)
	waiting := f.delegate("waiting", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	f.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{shot}}})
	f.state(worker.ID, Completed)
	if _, err := f.s.NextAttempt(f.ctx, f.session(waiting), func(Framing) string { return "brief" }); err != nil {
		t.Fatal(err)
	}
	for _, u := range [][]FileUse{f.uses(OwnerReport, wa.ID), f.uses(OwnerReference, waiting.ID)} {
		if len(u) != 1 || !u[0].Live() || u[0].Path != shot.Path {
			t.Fatalf("at a full budget: %+v", u)
		}
	}
	if after, err := fs.Usage(); err != nil || after != used {
		t.Fatalf("usage %d %v, want %d", after, err, used)
	}
	if _, _, err := fs.Ingest(f.ctx, "new", strings.NewReader("new bytes")); !errors.Is(err, files.ErrQuota) {
		t.Fatalf("new bytes over the soft cap: %v", err)
	}
	gone := File{Name: "gone.txt", SHA256: strings.Repeat("0", 64), Size: 1, Media: "text/plain"}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "orig", Key: "k", Profile: "fake", Brief: "b", Cwd: "/w", Files: []File{a, gone}}); !errors.Is(err, errNotStored) {
		t.Fatalf("a file with no stored path: %v", err)
	}
	var n int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM tasks WHERE request_key='k'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the refused delegate left %d tasks %v", n, err)
	}
}

// Large briefs do not fill the limit with bytes the disk does not hold: two 8 MiB files for a
// swarm brief of 33 uses, twice, take 32 MiB, and a small file is taken
// after them.
func TestLargeBriefsLeaveRoom(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	small := func(name string) {
		t.Helper()
		if _, h, err := fs.Ingest(f.ctx, name, strings.NewReader(name)); err != nil {
			t.Fatalf("a small file: %v", err)
		} else {
			h.Release()
		}
	}
	for n := range 2 {
		in := SwarmIn{Delegate: Delegate{Originator: "orig", Key: fmt.Sprint("s", n), Brief: "together", Cwd: "/work"}}
		for i := range 32 {
			in.Members = append(in.Members, MemberIn{Name: fmt.Sprint("m", i), Profile: "fake"})
		}
		for i := range 2 {
			in.Files = append(in.Files, f.file(fs, fmt.Sprint("big", i), strings.Repeat(string(rune('a'+2*n+i)), files.MaxFileBytes)))
		}
		if _, _, err := f.s.DelegateSwarm(f.ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	var uses int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM file_uses WHERE ended_at IS NULL`).Scan(&uses); err != nil || uses != 2*2*33 {
		t.Fatalf("%d live uses %v, want 132", uses, err)
	}
	if used, err := fs.Usage(); err != nil || used != 4*files.MaxFileBytes {
		t.Fatalf("usage %d %v, want 32 MiB", used, err)
	}
	small("note")
}

// The bytes stay until the last use of them ends, whatever ends first: a
// worker's context closes while a reviewer that references it runs. A use
// of an older build keeps its own path until it ends, and a reference
// to it grants that path.
func TestBytesStayUntilTheLastUseEnds(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	o, hold, err := fs.Ingest(f.ctx, "shot.txt", strings.NewReader("shot"))
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(fs.Root(), "in", "fu_000000000000000000000001", "shot.txt")
	for _, path := range []string{o.Path, old} {
		if path == old {
			os.Mkdir(filepath.Dir(old), 0o700)
			if err := os.WriteFile(old, []byte("shot"), 0o400); err != nil {
				t.Fatal(err)
			}
		}
		worker := f.delegate("w"+path, "work")
		ws := f.session(worker)
		wa := f.start(ws)
		file := File{Name: "shot.txt", SHA256: o.SHA256, Size: o.Size, Media: o.Media, Path: path}
		f.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{file}}})
		hold.Release()
		reviewer := f.delegate("r"+path, "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
		if _, err := f.s.NextAttempt(f.ctx, f.session(reviewer), compose); err != nil {
			t.Fatal(err)
		}
		if u := f.uses(OwnerReference, reviewer.ID); len(u) != 1 || u[0].Path != path {
			t.Fatalf("the reference = %+v, want %s", u, path)
		}
		sweep := func(closed Task) {
			t.Helper()
			if _, err := f.s.write(`UPDATE contexts SET closed=1,closed_at=? WHERE id=?`, now(), closed.ContextID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.EndFileUses(f.ctx, time.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := fs.Collect(func() (map[string]bool, error) { return f.s.LiveFiles(f.ctx) }); err != nil {
				t.Fatal(err)
			}
		}
		sweep(worker)
		if b, err := os.ReadFile(path); err != nil || string(b) != "shot" {
			t.Fatalf("a running reviewer's file: %q %v", b, err)
		}
		sweep(reviewer)
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s stayed after its last use: %v", path, err)
		}
	}
}

// changeFile writes other bytes into a stored file, as an agent that forces it
// can.
func changeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A grant is only a row; the hand-over finds a file an agent changed,
// whenever it did: the use ends once, missing, and the note next to the
// turn's fixed text names it, at each resend too, also when the bytes came
// again meanwhile. The next reviewer then gets them on the same path.
func TestHandOverOfAChangedFile(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	shot, good := f.file(fs, "shot.txt", "shot"), f.file(fs, "good.txt", "good")
	worker := f.delegate("w", "work")
	ws := f.session(worker)
	wa := f.start(ws)
	f.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{shot, good}}})
	handOver := func(key string) (Task, []FileUse) {
		t.Helper()
		tk := f.delegate(key, "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
		a, err := f.s.NextAttempt(f.ctx, f.session(tk), func(fr Framing) string {
			return FileLines(fr.Files.Show(fr.Files.References[worker.ID]), true)
		})
		if err != nil || a == nil || !strings.Contains(a.Text, shot.Path) {
			t.Fatal(a, err)
		}
		uses, err := f.s.TurnFiles(f.ctx, a.ID)
		if err == nil {
			uses, err = f.s.HandOver(f.ctx, uses)
		}
		if err != nil || len(uses) != 2 {
			t.Fatal(uses, err)
		}
		return tk, uses
	}
	changeFile(t, shot.Path)
	r1, uses := handOver("r1")
	note := GoneNote(uses)
	if !strings.Contains(note, "- shot.txt at "+shot.Path+": removed (the file was lost or changed)") || strings.Contains(note, "good.txt") {
		t.Fatalf("note = %q", note)
	}
	u := f.uses(OwnerReference, r1.ID)
	if u[0].EndedWhy != EndedMissing || !u[1].Live() || !f.uses(OwnerReport, wa.ID)[0].Live() {
		t.Fatalf("recorded = %+v", u)
	}
	f.file(fs, "shot.txt", "shot")
	again, err := f.s.HandOver(f.ctx, u)
	if err != nil || GoneNote(again) != note || !f.uses(OwnerReference, r1.ID)[0].EndedAt.Equal(u[0].EndedAt) {
		t.Fatalf("a resend says %q %v", GoneNote(again), err)
	}
	if _, uses := handOver("r2"); GoneNote(uses) != "" || uses[0].Path != shot.Path {
		t.Fatalf("after the bytes came again: %+v", uses)
	}
}

// Two different files of one name, type and size: the note says which one is
// gone by the path the prompt lists, in the ledger's words after a restart
// too.
func TestNoteTellsTwoFilesOfOneNameApart(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	a, b := f.file(fs, "shot.txt", "first"), f.file(fs, "shot.txt", "other")
	tk := f.delegate("a", "b", func(in *Delegate) { in.Files = []File{a, b} })
	at, err := f.s.NextAttempt(f.ctx, f.session(tk), func(fr Framing) string { return FileLines(fr.Files.Show(fr.Files.Brief), true) })
	if err != nil || at == nil {
		t.Fatal(at, err)
	}
	changeFile(t, b.Path)
	uses, err := f.s.TurnFiles(f.ctx, at.ID)
	if err == nil {
		uses, err = f.s.HandOver(f.ctx, uses)
	}
	if err != nil {
		t.Fatal(err)
	}
	read, err := f.s.TurnFiles(f.ctx, at.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range []string{GoneNote(uses), GoneNote(read)} {
		if !strings.Contains(at.Text, b.Path) || !strings.Contains(note, b.Path) || strings.Contains(note, a.Path) {
			t.Fatalf("text:\n%s\nnote:\n%s", at.Text, note)
		}
	}
}

// Making or resending an attempt reads no stored file: one whose later task
// refers to a file nobody can read goes out as it was.
func TestAttemptsReadNoFiles(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	shot := f.file(fs, "shot.txt", "right")
	worker := f.delegate("worker", "work")
	ws := f.session(worker)
	wa := f.start(ws)
	f.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{shot}}})
	first := f.delegate("first", "first")
	sid := f.session(first)
	pending, err := f.s.NextAttempt(f.ctx, sid, compose)
	if err != nil || pending == nil {
		t.Fatal(pending, err)
	}
	f.delegate("second", "next", func(in *Delegate) { in.ContextID, in.ReferenceTaskIDs = first.ContextID, []string{worker.ID} })
	if err := errors.Join(os.Chmod(filepath.Dir(shot.Path), 0o700), os.Remove(shot.Path), os.Mkdir(shot.Path, 0o700)); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.NextAttempt(f.ctx, sid, compose); err != nil || got == nil || got.ID != pending.ID || got.Text != pending.Text {
		t.Fatalf("the pending attempt: %+v %v", got, err)
	}
}

// A reference shows every file of the referenced report, in order: a live
// one with its path, an ended one with why it was removed and no
// bytes, also when every source use ended before the brief turn (I9).
func TestReferenceKeepsEndedSources(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	good := f.file(fs, "good.txt", "good")
	lost := File{Name: "lost.txt", SHA256: strings.Repeat("1", 64), Size: 4, Media: "text/plain", Ended: EndedMissing}
	worker := f.delegate("w", "work")
	ws := f.session(worker)
	wa := f.start(ws)
	f.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{good, lost}}})
	f.state(worker.ID, Completed)
	first := f.delegate("first", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	var frame Framing
	if _, err := f.s.NextAttempt(f.ctx, f.session(first), func(fr Framing) string { frame = fr; return "brief" }); err != nil {
		t.Fatal(err)
	}
	u := f.uses(OwnerReference, first.ID)
	if len(u) != 2 || !u[0].Live() || u[0].Name != "good.txt" || u[1].EndedWhy != EndedMissing || u[1].Path != "" {
		t.Fatalf("references = %+v", u)
	}
	if lines := FileLines(frame.Files.References[worker.ID], true); !strings.Contains(lines, "good.txt") || !strings.Contains(lines, "lost.txt") ||
		!strings.Contains(lines, "lost or changed") {
		t.Fatalf("the brief's reference lines = %q", lines)
	}
	// The worker's context closes: a later reviewer still sees both files,
	// each with why it was removed.
	if _, err := f.s.write(`UPDATE contexts SET closed=1,closed_at=? WHERE id=?`, now(), worker.ContextID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EndFileUses(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	later := f.delegate("later", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	if _, err := f.s.NextAttempt(f.ctx, f.session(later), compose); err != nil {
		t.Fatal(err)
	}
	if u := f.uses(OwnerReference, later.ID); len(u) != 2 || u[0].EndedWhy != EndedClosed || u[1].EndedWhy != EndedMissing {
		t.Fatalf("later references = %+v", u)
	}
}

// A first turn with a queued message's file and a reference's file keeps
// the order the text names them in: attempts.files is what compose
// showed, from that one traversal.
func TestTurnFilesFollowTheText(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	ref := f.file(fs, "ref.png", "\x89PNG\r\n\x1a\nref")
	msg := f.file(fs, "msg.png", "\x89PNG\r\n\x1a\nmsg")
	worker := f.delegate("w", "work")
	ws := f.session(worker)
	wa := f.start(ws)
	f.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done", Files: []File{ref}}})
	f.state(worker.ID, Completed)
	reviewer := f.delegate("r", "review", func(in *Delegate) { in.ReferenceTaskIDs = []string{worker.ID} })
	if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: reviewer.ID, Key: "m", Text: "also", Files: []File{msg}}); err != nil {
		t.Fatal(err)
	}
	// A compose that names the messages' files before the references'.
	var text []string
	a, err := f.s.NextAttempt(f.ctx, f.session(reviewer), func(fr Framing) string {
		for _, m := range fr.Messages {
			for _, u := range fr.Files.Show(fr.Files.Messages[m.ID]) {
				text = append(text, u.Name)
			}
		}
		for _, r := range fr.References {
			for _, u := range fr.Files.Show(fr.Files.References[r.TaskID]) {
				text = append(text, u.Name)
			}
		}
		return "turn"
	})
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	uses, err := f.s.TurnFiles(f.ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	var native []string
	for _, u := range uses {
		native = append(native, u.Name)
	}
	if strings.Join(native, ",") != "msg.png,ref.png" || strings.Join(text, ",") != "msg.png,ref.png" {
		t.Fatalf("text %v, native %v", text, native)
	}
}

// A turn's message batch counts the lines that name each message's files:
// a message whose text fits but whose files do not waits for the next
// turn.
func TestTurnBudgetCountsFileLines(t *testing.T) {
	f := newFixture(t)
	fs := f.withFiles()
	name := strings.Repeat("n", 120)
	a := f.file(fs, name+"1", "alpha")
	b := f.file(fs, name+"2", "beta")
	tk := f.delegate("k", "work")
	ses := f.session(tk)
	first := f.start(ses)
	// Two texts that fill the budget but 300 bytes.
	var bigs []string
	for i, n := range []int{256 << 10, MaxTurnText - 256<<10 - 300} {
		m, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: fmt.Sprint("big", i), Text: strings.Repeat("x", n), WhenBusy: FollowUp})
		if err != nil {
			t.Fatal(err)
		}
		bigs = append(bigs, m.ID)
	}
	small, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "small", Text: "see", WhenBusy: FollowUp, Files: []File{a, b}})
	if err != nil {
		t.Fatal(err)
	}
	f.idle(ses, first)
	var frame Framing
	if _, err := f.s.NextAttempt(f.ctx, ses, func(fr Framing) string { frame = fr; return "turn" }); err != nil {
		t.Fatal(err)
	}
	if len(frame.Messages) != 2 || frame.Messages[0].ID != bigs[0] || frame.Messages[1].ID != bigs[1] {
		t.Fatalf("the turn took %d messages, want the two big ones only", len(frame.Messages))
	}
	if got := f.messageByID(small.ID); got.State != "queued" {
		t.Fatalf("the small message with files = %+v, want queued", got.State)
	}
}

// A file's unknown timer follows its own delivery: a peer
// brief whose push is confirmed keeps its files past 7 days; one whose
// push stays unknown loses them; a message sent as its own attempt whose
// pull is unknown loses its files while the brief, delivered, keeps its;
// an uncertain executor turn's files stop their timer at a late report.
func TestUnknownExpiryFollowsItsDelivery(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	fs := p.withFiles()
	a := p.file(fs, "a.txt", "alpha")
	delegate := func(key string) Task {
		tk, _, err := p.s.Delegate(p.ctx, Delegate{Originator: "claude:lead", Key: key, Brief: "work", To: "p1-name", Assignee: p.p1, Files: []File{a}})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	confirmed := delegate("c")
	dg, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{})
	if err != nil || dg == nil {
		t.Fatal(dg, err)
	}
	if _, _, err := p.s.DeliverDigest(p.ctx, "claude:p1", dg.ID, "turn-1"); err != nil {
		t.Fatal(err)
	}
	lost := delegate("l")
	dg2, err := p.s.BeginDigest(p.ctx, "claude:p1", "claude", DigestOptions{})
	if err != nil || dg2 == nil {
		t.Fatal(dg2, err)
	}
	if err := p.s.DigestUnconfirmed(p.ctx, dg2.ID, dg2.Sequence); err != nil {
		t.Fatal(err)
	}
	// A follow-up with a file to the confirmed (working) task: its own
	// attempt, whose pull is unknown.
	m, _, err := p.s.Message(p.ctx, MessageIn{Originator: "claude:lead", TaskID: confirmed.ID, Key: "m", Text: "see", Files: []File{a}})
	if err != nil {
		t.Fatal(err)
	}
	var notice string
	for _, n := range p.assigned() {
		if n.TaskID == confirmed.ID {
			notice = n.ID
		}
	}
	if notice == "" {
		t.Fatal("no assigned notice of the message")
	}
	if err := p.s.PeerUnknown(p.ctx, "claude:p1", []string{notice}); err != nil {
		t.Fatal(err)
	}
	// An executor turn that goes uncertain, then reports late.
	worker := p.fixture.delegate("w", "brief", func(in *Delegate) { in.Files = []File{a} })
	ws := p.session(worker)
	wa := p.start(ws)
	p.observe(ws, Observation{Kind: ObsRecovery, Turn: p.turnOf(wa), Verdict: PhaseUncertain})
	if u := p.uses(OwnerBrief, worker.ID); !p.unknown(u[0].ID) {
		t.Fatal("the uncertain turn's brief has no timer")
	}
	p.observe(ws, Observation{Kind: ObsReport, AttemptID: wa.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "late", Late: true}})
	// The other order: a report, then a recovery that cannot confirm the
	// processes stopped. The report is delivery evidence; it stays.
	reported := p.fixture.delegate("r", "brief", func(in *Delegate) { in.Files = []File{a} })
	rs := p.session(reported)
	ra := p.start(rs)
	p.observe(rs, Observation{Kind: ObsReport, AttemptID: ra.ID, Report: &ObservedReport{Outcome: "succeeded", Summary: "done"}})
	p.observe(rs, Observation{Kind: ObsRecovery, Turn: p.turnOf(ra), Verdict: PhaseUncertain})
	if u := p.uses(OwnerBrief, reported.ID); p.unknown(u[0].ID) {
		t.Fatal("an uncertain stop after a report started the brief's timer")
	}

	if _, err := p.s.EndFileUses(p.ctx, time.Now().Add(FileTTL+time.Minute)); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		kind, owner, want string
	}{
		"confirmed brief":          {OwnerBrief, confirmed.ID, ""},
		"unknown brief":            {OwnerBrief, lost.ID, EndedUnknown},
		"unknown message":          {OwnerMessage, m.ID, EndedUnknown},
		"late-reported brief":      {OwnerBrief, worker.ID, ""},
		"reported, then uncertain": {OwnerBrief, reported.ID, ""},
	} {
		u := p.uses(c.kind, c.owner)
		if len(u) != 1 || u[0].EndedWhy != c.want {
			t.Errorf("%s: %+v, want ended %q", name, u, c.want)
		}
	}
}

// unknown reports whether a use's unknown timer runs.
func (f *fixture) unknown(id string) bool {
	f.t.Helper()
	var on bool
	if err := f.s.db.QueryRow(`SELECT unknown_at IS NOT NULL FROM file_uses WHERE id=?`, id).Scan(&on); err != nil {
		f.t.Fatal(err)
	}
	return on
}

// stored reports whether an object's bytes are on disk.
func stored(fs *files.Store, sha string) bool {
	_, err := os.Stat(fs.ObjectPath(sha))
	return err == nil
}

// What a view shows of an item's files, whole: a recipient's, with a removed
// one, and the sender's own.
func TestFileLines(t *testing.T) {
	t.Parallel()
	live := FileUse{Name: "a.png", Media: "image/png", Size: 825_000, Path: "/f/in/ab/a.png", ContextID: "ctx_1"}
	gone := FileUse{Name: "b.txt", Media: "text/plain", Size: 5, ContextID: "ctx_1", EndedWhy: EndedMissing}
	if got, want := FileLines([]FileUse{live, gone}, true), "Files (read-only, kept until this task's context closes):\n- /f/in/ab/a.png (825 KB)\n- b.txt: removed (the file was lost or changed)\n"; got != want {
		t.Errorf("recipient:\n%s", got)
	}
	if got, want := FileLines([]FileUse{live, gone}, false), "Files:\n- a.png, image/png, 825 KB\n- b.txt, text/plain, 5 bytes\n"; got != want {
		t.Errorf("sender:\n%s", got)
	}
	// The date is the local one: away from UTC, one of these two instants
	// has another date there.
	for _, at := range []string{"2027-01-07T00:15:00Z", "2027-01-07T23:45:00Z"} {
		ends, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		live.ContextID, live.EndsAt = "", ends
		if got, want := FilesNote([]FileUse{live}), "read-only, kept until "+ends.In(time.Local).Format("2006-01-02"); got != want {
			t.Errorf("%s: %q, want %q", at, got, want)
		}
	}
}
