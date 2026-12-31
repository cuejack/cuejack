package task

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// reportOn starts the link task's attempt and records its report: a result
// notice to the link handle.
func (f *fixture) reportOn(t Task) {
	f.t.Helper()
	s := f.session(t)
	f.report(s, f.start(s), "succeeded", false)
}

func TestLinkExports(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := f.ctx
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/work"}})
	d := strings.Repeat("1", 64)
	t1 := f.delegate("fwd_1", "one", linkDelegate(grant, "fwd_1", epoch, d))
	t2 := f.delegate("fwd_2", "two", linkDelegate(grant, "fwd_2", epoch, d))
	f.delegate("local", "three") // a local originator's notice is not exported
	f.reportOn(t1)
	f.reportOn(t2)
	page, err := f.s.LinkExports(ctx, grant, epoch, 0, 10)
	if err != nil || len(page.Exports) != 2 || page.Last != 2 || page.Acked != 0 {
		t.Fatalf("page: %+v %v", page, err)
	}
	for i, e := range page.Exports {
		if e.Sequence != int64(i+1) || e.Kind != NoticeResult || e.TaskID != []string{t1.ID, t2.ID}[i] || e.AttemptID == "" {
			t.Fatalf("export %d: %+v", i, e)
		}
	}
	if page, _ := f.s.LinkExports(ctx, grant, epoch, 1, 10); len(page.Exports) != 1 || page.Exports[0].TaskID != t2.ID {
		t.Fatalf("after 1: %+v", page)
	}
	if _, err := f.s.AckExports(ctx, grant, epoch, 3); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ack past the last: %v", err)
	}
	if n, err := f.s.AckExports(ctx, grant, epoch, 1); err != nil || n != 1 {
		t.Fatalf("ack: %d %v", n, err)
	}
	if n, err := f.s.AckExports(ctx, grant, epoch, 0); err != nil || n != 1 {
		t.Fatalf("an older ack moved the prefix back: %d %v", n, err)
	}
	if pending, _ := f.s.Notices(ctx, LinkOriginator(grant), nil); len(pending) != 1 || pending[0].TaskID != t2.ID {
		t.Fatalf("acked notices on B: %+v", pending)
	}
	if acked, last, err := f.s.LinkStream(ctx, grant); err != nil || acked != 1 || last != 2 {
		t.Fatalf("stream: %d %d %v", acked, last, err)
	}
	// A declared restore: quarantine refuses the stream, and after the
	// release the old epoch is refused and the new one starts at 1.
	if _, err := f.s.DeclareRestored(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.LinkExports(ctx, grant, epoch, 0, 10); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("pull in quarantine: %v", err)
	}
	if _, err := f.s.AckExports(ctx, grant, epoch, 2); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("ack in quarantine: %v", err)
	}
	id, err := f.s.ReleaseRestored(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.LinkExports(ctx, grant, epoch, 0, 10); !errors.Is(err, ErrEpoch) {
		t.Fatalf("pull of the old epoch: %v", err)
	}
	t3 := f.delegate("fwd_3", "four", linkDelegate(grant, "fwd_3", id.Epoch, d))
	f.reportOn(t3)
	if page, err := f.s.LinkExports(ctx, grant, id.Epoch, 0, 10); err != nil || len(page.Exports) != 1 || page.Exports[0].Sequence != 1 ||
		page.Exports[0].TaskID != t3.ID {
		t.Fatalf("new epoch: %+v %v", page, err)
	}
}

// importFixture is A's side: machine b paired under epoch, with a
// committed forward of originator o for task_b1.
type importFixture struct {
	*fixture
	bID, epoch string
	fw         Forward
}

func newImportFixture(t *testing.T) *importFixture {
	f := newFixture(t)
	i := &importFixture{fixture: f, bID: "mch_" + strings.Repeat("b", 32), epoch: "hep_" + strings.Repeat("c", 32)}
	if _, _, err := f.s.AddMachine(f.ctx, Machine{PairingID: "pai_one1", Name: "b", MachineID: i.bID, Address: "127.0.0.1:1", Pin: strings.Repeat("1", 64),
		Fingerprint: strings.Repeat("2", 64)}, strings.Repeat("3", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.MachinePaired(f.ctx, "pai_one1", "grant_1", i.epoch, Scopes{}); err != nil {
		t.Fatal(err)
	}
	i.fw = i.forward("k1")
	if _, err := f.s.CommitControl(f.ctx, i.fw.ID, i.task("task_b1", 2, "working", nil), nil); err != nil {
		t.Fatal(err)
	}
	return i
}

func (i *importFixture) forward(key string) Forward {
	i.t.Helper()
	fw, _, err := i.s.CreateForward(i.ctx, "pai_one1", "o", key, "delegate", strings.Repeat("d", 64), time.Minute)
	if err != nil {
		i.t.Fatal(err)
	}
	return fw
}

// task is B's task as a page carries it, with reports by attempt id.
func (i *importFixture) task(id string, version int64, state string, reports map[string]string) Confirmed {
	c := Confirmed{TaskID: id, ContextID: "ctx_" + id, Epoch: i.epoch, Version: version, Detail: json.RawMessage(`{"state":"` + state + `"}`),
		Reports: map[string]json.RawMessage{}}
	for a, summary := range reports {
		c.Reports[a] = json.RawMessage(`{"attemptId":"` + a + `","outcome":"succeeded","summary":"` + summary + `","verdict":"GO"}`)
	}
	return c
}

func (i *importFixture) notice(seq int64, id, kind string, c Confirmed, attempt string) Imported {
	return Imported{Sequence: seq, NoticeID: id, Kind: kind, TaskID: c.TaskID, AttemptID: attempt, Key: i.fw.ID, CreatedAt: now(), Task: c}
}

func (i *importFixture) importing(items ...Imported) (int64, error) {
	return i.s.ImportNotices(i.ctx, "pai_one1", i.bID, i.epoch, items)
}

func (i *importFixture) local() []Notice {
	i.t.Helper()
	n, err := i.s.Notices(i.ctx, "o", nil)
	if err != nil {
		i.t.Fatal(err)
	}
	return n
}

func TestImportNotices(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	n1 := i.notice(1, "ntc_1", NoticeResult, i.task("task_b1", 5, "completed", map[string]string{"att_1": "done"}), "att_1")
	if got, err := i.importing(n1); err != nil || got != 1 {
		t.Fatalf("import: %d %v", got, err)
	}
	local := i.local()
	if len(local) != 1 || local[0].Kind != NoticeResult || local[0].TaskID != "task_b1" || local[0].Machine != "b" || local[0].Summary != "done" ||
		local[0].Outcome != "succeeded" || local[0].Verdict != "GO" || local[0].State != "completed" || local[0].AttemptID != "att_1" || local[0].ContextID != "ctx_task_b1" {
		t.Fatalf("local notice: %+v", local)
	}
	if got, err := i.importing(n1); err != nil || got != 1 || len(i.local()) != 1 {
		t.Fatalf("duplicate: %d %v", got, err)
	}
	changed := n1
	changed.Kind = NoticeIdle
	if _, err := i.importing(changed); !errors.Is(err, ErrChangedDuplicate) {
		t.Fatalf("changed duplicate: %v", err)
	}
	moved := n1
	moved.Sequence = 2
	if _, err := i.importing(moved); !errors.Is(err, ErrChangedDuplicate) {
		t.Fatalf("a notice id at another sequence: %v", err)
	}
	// A gap stops the cursor; the page that fills it imports both, in
	// sequence order. The newer version stays.
	n2 := i.notice(2, "ntc_2", NoticeUpdate, i.task("task_b1", 7, "completed", map[string]string{"att_2": "second"}), "att_2")
	n3 := i.notice(3, "ntc_3", NoticeUpdate, i.task("task_b1", 6, "working", nil), "att_1")
	if got, err := i.importing(n3); err != nil || got != 1 || len(i.local()) != 1 {
		t.Fatalf("gap: %d %v", got, err)
	}
	if got, err := i.importing(n3, n2); err != nil || got != 3 {
		t.Fatalf("after the gap: %d %v", got, err)
	}
	local = i.local()
	if len(local) != 3 || local[1].Summary != "second" || local[2].Summary != "done" {
		t.Fatalf("reports per attempt: %+v", local)
	}
	refs, _ := i.s.RemoteTasks(i.ctx, "o", "task_b1")
	if len(refs) != 1 || refs[0].Version != 7 {
		t.Fatalf("reference after an older notice: %+v", refs)
	}
	// A read at an older version changes nothing either.
	if r, err := i.s.ApplyRemote(i.ctx, i.bID, i.task("task_b1", 3, "submitted", nil)); err != nil || r.Version != 7 {
		t.Fatalf("older read: %+v %v", r, err)
	}
	// A notice before the delegate's reply commits the forward and its
	// reference; one that no forward names is kept for the owner.
	fw2 := i.forward("k2")
	before := i.notice(4, "ntc_4", NoticeResult, i.task("task_b2", 3, "completed", map[string]string{"att_3": "early"}), "att_3")
	before.Key = fw2.ID
	stray := i.notice(5, "ntc_5", NoticeResult, i.task("task_b9", 1, "completed", nil), "")
	stray.Key = "fwd_unknown"
	// A refused forward's key, and a kind this machine does not deliver,
	// are kept too.
	fw3 := i.forward("k3")
	if _, err := i.s.ForwardRefused(i.ctx, fw3.ID, "settled", ""); err != nil {
		t.Fatal(err)
	}
	refused := i.notice(6, "ntc_6", NoticeResult, i.task("task_b3", 1, "completed", nil), "")
	refused.Key = fw3.ID
	odd := i.notice(7, "ntc_7", NoticeAssigned, i.task("task_b1", 7, "completed", nil), "")
	if got, err := i.importing(before, stray, refused, odd); err != nil || got != 7 {
		t.Fatalf("import: %d %v", got, err)
	}
	if fw, _ := i.s.ForwardByID(i.ctx, fw3.ID); fw.State != ForwardRefused {
		t.Fatalf("a refused forward changed: %+v", fw)
	}
	if fw, _ := i.s.ForwardByID(i.ctx, fw2.ID); fw.State != ForwardCommitted || fw.TaskID != "task_b2" {
		t.Fatalf("forward before its reply: %+v", fw)
	}
	if local = i.local(); len(local) != 4 || local[3].TaskID != "task_b2" || local[3].Summary != "early" {
		t.Fatalf("local notices: %+v", local)
	}
	in, err := i.s.Imports(i.ctx, "pai_one1", i.epoch)
	if err != nil || in.Cursor != 7 || in.Outcomes[ImportDelivered] != 4 || in.Outcomes[ImportUnmatched] != 3 {
		t.Fatalf("imports: %+v %v", in, err)
	}
	// The push path reads an imported notice like a local one.
	dg, err := i.s.BeginDigest(i.ctx, "o", "claude", DigestOptions{})
	if err != nil || dg == nil || len(dg.Notices) != 4 || dg.Notices[0].Machine != "b" {
		t.Fatalf("digest: %+v %v", dg, err)
	}
}

func TestImportedApprovalSummary(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	c := i.task("task_b1", 3, "input-required", nil)
	n1 := i.notice(1, "ntc_1", NoticeApproval, c, "att_1")
	n1.ApprovalID, n1.Detail = "appr_1", "command: go test ./acme/..."
	legacy := i.notice(2, "ntc_2", NoticeApproval, c, "att_1")
	legacy.ApprovalID = "appr_2"
	if got, err := i.importing(n1, legacy); err != nil || got != 2 {
		t.Fatalf("import: %d %v", got, err)
	}
	local := i.local()
	if len(local) != 2 || local[0].Summary != "command: go test ./acme/..." || local[0].Detail != "" || local[0].ApprovalID != "appr_1" ||
		local[1].Summary != "" || local[1].Detail != "" || local[1].Machine != "b" {
		t.Fatalf("local notices: %+v", local)
	}
	if got, err := i.importing(n1, legacy); err != nil || got != 2 || len(i.local()) != 2 {
		t.Fatalf("replay: %d %v", got, err)
	}
}

func TestImportRechecksPairingAndEpoch(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	if _, err := i.importing(i.notice(1, "ntc_1", NoticeIdle, i.task("task_b1", 3, "input-required", nil), "")); err != nil {
		t.Fatal(err)
	}
	old := i.epoch
	i.epoch = "hep_" + strings.Repeat("e", 32)
	if _, err := i.importing(i.notice(1, "ntc_2", NoticeIdle, i.task("task_b1", 4, "input-required", nil), "")); !errors.Is(err, ErrEpoch) {
		t.Fatalf("a page of an epoch not accepted: %v", err)
	}
	if err := i.s.AdoptEpoch(i.ctx, "pai_one1", i.epoch); err != nil {
		t.Fatal(err)
	}
	if got, err := i.importing(i.notice(1, "ntc_2", NoticeResolved, i.task("task_b1", 4, "input-required", nil), "")); err != nil || got != 1 {
		t.Fatalf("new history: %d %v", got, err)
	}
	if n := i.local(); len(n) != 1 {
		t.Fatalf("a frozen reference's notice reached the originator: %+v", n)
	}
	if in, _ := i.s.Imports(i.ctx, "pai_one1", i.epoch); in.Outcomes[ImportFrozen] != 1 {
		t.Fatalf("imports: %+v", in)
	}
	if refs, _ := i.s.RemoteTasks(i.ctx, "o", "task_b1"); refs[0].Version != 3 || refs[0].Epoch != old {
		t.Fatalf("frozen reference changed: %+v", refs)
	}
	if _, err := i.s.ImportNotices(i.ctx, "pai_one1", i.bID, old, []Imported{{Sequence: 2, NoticeID: "ntc_x", Kind: NoticeIdle, TaskID: "task_b1",
		Task: Confirmed{TaskID: "task_b1", ContextID: "c", Epoch: old, Version: 9, Detail: json.RawMessage(`{}`)}}}); !errors.Is(err, ErrEpoch) {
		t.Fatalf("old history after adoption: %v", err)
	}
	if c, _ := i.s.ImportCursor(i.ctx, "pai_one1", old); c != 1 {
		t.Fatalf("old cursor moved: %d", c)
	}
	n3 := i.notice(2, "ntc_3", NoticeIdle, i.task("task_b1", 5, "input-required", nil), "")
	if _, err := i.s.ImportNotices(i.ctx, "pai_one1", "mch_"+strings.Repeat("9", 32), i.epoch, []Imported{n3}); !errors.Is(err, ErrEpoch) {
		t.Fatalf("another machine id: %v", err)
	}
	if _, err := i.s.DeclareRestored(i.ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := i.importing(n3); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("import in quarantine: %v", err)
	}
	if _, err := i.s.ReleaseRestored(i.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := i.s.RemoveMachine(i.ctx, "pai_one1"); err != nil {
		t.Fatal(err)
	}
	if _, err := i.importing(n3); !errors.Is(err, ErrNotActive) {
		t.Fatalf("import after removal: %v", err)
	}
	if c, _ := i.s.ImportCursor(i.ctx, "pai_one1", i.epoch); c != 1 {
		t.Fatalf("cursor: %d", c)
	}
	// A new pairing with the same machine inherits nothing: a notice about
	// the old pairing's task is kept, not delivered.
	if _, _, err := i.s.AddMachine(i.ctx, Machine{PairingID: "pai_two2", Name: "b", MachineID: i.bID, Address: "127.0.0.1:1", Pin: strings.Repeat("1", 64),
		Fingerprint: strings.Repeat("4", 64)}, strings.Repeat("5", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := i.s.MachinePaired(i.ctx, "pai_two2", "grant_2", i.epoch, Scopes{}); err != nil {
		t.Fatal(err)
	}
	n3.Sequence = 1
	if got, err := i.s.ImportNotices(i.ctx, "pai_two2", i.bID, i.epoch, []Imported{n3}); err != nil || got != 1 {
		t.Fatalf("new pairing: %d %v", got, err)
	}
	if in, _ := i.s.Imports(i.ctx, "pai_two2", i.epoch); in.Outcomes[ImportUnmatched] != 1 || len(i.local()) != 1 {
		t.Fatalf("new pairing imports: %+v", in)
	}
}

func TestImportChangedDuplicateFields(t *testing.T) {
	t.Parallel()
	edits := map[string]func(*Imported){
		"kind":     func(n *Imported) { n.Kind = NoticeIdle },
		"detail":   func(n *Imported) { n.Detail = "changed" },
		"approval": func(n *Imported) { n.ApprovalID = "apr_changed" },
		"question": func(n *Imported) { n.QuestionID = "qst_changed" },
		"created":  func(n *Imported) { n.CreatedAt = "2099-01-01T00:00:00Z" },
		"key":      func(n *Imported) { n.Key = "fwd_changed" },
		"task":     func(n *Imported) { n.TaskID, n.Task.TaskID = "task_b2", "task_b2" },
		"attempt":  func(n *Imported) { n.AttemptID = "att_changed" },
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			i := newImportFixture(t)
			n := i.notice(1, "ntc_one", NoticeQuestion, i.task("task_b1", 3, "working", nil), "")
			n.QuestionID, n.Detail = "qst_original", "original"
			if _, err := i.importing(n); err != nil {
				t.Fatal(err)
			}
			same := n
			same.Task = i.task("task_b1", 5, "input-required", nil)
			next := i.notice(2, "ntc_two", NoticeIdle, i.task("task_b1", 6, "input-required", nil), "")
			changed := n
			edit(&changed)
			got, err := i.importing(changed, next)
			if !errors.Is(err, ErrChangedDuplicate) {
				t.Fatalf("changed %s accepted: cursor %d, %v", name, got, err)
			}
			if c, _ := i.s.ImportCursor(i.ctx, "pai_one1", i.epoch); c != 1 || len(i.local()) != 1 {
				t.Fatalf("the page committed in part: cursor %d, %d local notices", c, len(i.local()))
			}
			// The same notice with a newer snapshot is a duplicate.
			if got, err := i.importing(same, next); err != nil || got != 2 {
				t.Fatalf("a newer snapshot: %d %v", got, err)
			}
		})
	}
}

func TestImportedNoticeCarriesTheSnapshotsReport(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	snap := func(version int64, report string) Confirmed {
		c := i.task("task_b1", version, "completed", nil)
		c.Detail = json.RawMessage(`{"state":"completed","report":{"attemptId":"` + report + `"}}`)
		return c
	}
	n1 := i.notice(1, "ntc_1", NoticeResult, snap(5, "att_2"), "att_2")
	n2 := i.notice(2, "ntc_2", NoticeUpdate, snap(6, "att_2"), "att_1")
	if _, err := i.importing(n1, n2); err != nil {
		t.Fatal(err)
	}
	local := i.local()
	if len(local) != 2 || local[0].AttemptID != "att_2" || !local[0].CarriesReport || local[1].AttemptID != "att_1" || local[1].CarriesReport {
		t.Fatalf("local notices: %+v", local)
	}
}
