package menubar

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
)

// motionModel is a good read of rows (taskID:kind[:NOGO]) dealt by a
// claude session to codex executors.
func motionModel(rows ...string) Model {
	m := Model{StatusRead: true, Online: true, Status: service.Status{Complete: true}}
	w := ownerview.WorkspacePresentation{Agents: []ownerview.AgentPresentation{
		{StatusAgent: service.StatusAgent{Handle: "orch", Harness: "claude"}},
		{StatusAgent: service.StatusAgent{Handle: "exec", Harness: "codex", Originator: "orch"}},
	}, Card: &ownerview.BranchCard{}}
	for _, r := range rows {
		f := strings.Split(r, ":")
		row := ownerview.TaskRow{TaskID: f[0], Handle: "exec", Harness: "codex", Kind: f[1]}
		if len(f) > 2 {
			row.Verdict = f[2]
		}
		w.Card.Rows = append(w.Card.Rows, row)
	}
	m.Presentation.Repositories = []ownerview.RepositoryPresentation{{Workspaces: []ownerview.WorkspacePresentation{w}}}
	return m
}

// verdictIf is NOGO for a failed card, else none.
func verdictIf(failed bool) string {
	if failed {
		return ownerview.VerdictNogo
	}
	return ownerview.VerdictNone
}

func cards(spec ...string) []MotionCard {
	var out []MotionCard
	for _, c := range spec {
		h, failed := strings.CutSuffix(c, "!")
		out = append(out, MotionCard{Harness: h, Verdict: verdictIf(failed)})
	}
	return out
}

func TestMotionWatchDealsAndReports(t *testing.T) {
	var w MotionWatch
	if got := w.Next(motionModel("a:working")); got != nil {
		t.Fatalf("the first read is the baseline: %+v", got)
	}
	got := w.Next(motionModel("a:reported", "b:working", "c:working"))
	want := []MotionEvent{
		{Kind: MotionDeal, Cards: cards("codex", "codex"), Count: 2, Caller: "claude"},
		{Kind: MotionReport, Cards: cards("codex"), Count: 1},
	}
	if !slices.EqualFunc(got, want, motionEqual) {
		t.Fatalf("got %+v", got)
	}
	// A failed read and a stale one give nothing and keep the baseline.
	if got := w.Next(Model{}); got != nil {
		t.Fatalf("failed read: %+v", got)
	}
	stale := motionModel("a:reported", "b:reported:NOGO", "c:working", "d:working")
	stale.Stale = true
	if got := w.Next(stale); got != nil {
		t.Fatalf("stale read: %+v", got)
	}
	got = w.Next(motionModel("a:reported", "b:reported:NOGO", "c:reported", "d:working"))
	want = []MotionEvent{
		{Kind: MotionDeal, Cards: cards("codex"), Count: 1, Caller: "claude"},
		{Kind: MotionReport, Cards: cards("codex!", "codex"), Count: 2, Rejected: 1},
	}
	if !slices.EqualFunc(got, want, motionEqual) {
		t.Fatalf("got %+v", got)
	}
	if got := w.Next(motionModel("a:reported", "b:reported:NOGO", "c:reported", "d:working")); got != nil {
		t.Fatalf("an unchanged read: %+v", got)
	}
}

// A read that is not complete (Status.Complete: the owner's task window,
// the roster's cap or a reader's byte bound left something out) gives no
// event of either kind; the read after it gives no deal. The bit alone
// decides.
func TestMotionWatchNothingFromACutRead(t *testing.T) {
	for name, cut := range map[string]func(*Model){
		"window":     func(m *Model) { m.Status.TasksLeftOut, m.Status.Complete = 1, false },
		"byteBound":  func(m *Model) { m.Status.NotShown, m.Status.Complete = &service.StatusNotShown{Agents: 1}, false },
		"incomplete": func(m *Model) { m.Status.Complete = false },
	} {
		var w MotionWatch
		w.Next(motionModel("a:working"))
		m := motionModel("a:reported", "b:working")
		cut(&m)
		if got := w.Next(m); got != nil {
			t.Fatalf("%s: cut read: %+v", name, got)
		}
		got := w.Next(motionModel("a:reported", "b:reported", "c:working"))
		if len(got) != 1 || got[0].Kind != MotionReport || got[0].Count != 1 {
			t.Fatalf("%s: the read after a cut: %+v", name, got)
		}
	}
}

// At most six cards; Count keeps the rest.
func TestMotionWatchSixCards(t *testing.T) {
	var w MotionWatch
	w.Next(motionModel())
	var rows []string
	for _, id := range "abcdefghi" {
		rows = append(rows, string(id)+":working")
	}
	got := w.Next(motionModel(rows...))
	if len(got) != 1 || len(got[0].Cards) != MotionCards || got[0].Count != 9 {
		t.Fatalf("got %+v", got)
	}
}

// Each card carries its own verdict, in row order, whichever card failed;
// a failure past the six shown cards counts in Failed only.
func TestMotionWatchFailurePerCard(t *testing.T) {
	for _, c := range []struct {
		rows []string
		want []MotionCard
	}{
		{[]string{"a:reported:NOGO", "b:reported"}, cards("codex!", "codex")},
		{[]string{"a:reported", "b:reported:NOGO"}, cards("codex", "codex!")},
	} {
		var w MotionWatch
		w.Next(motionModel("a:working", "b:working"))
		got := w.Next(motionModel(c.rows...))
		if len(got) != 1 || !motionEqual(got[0], MotionEvent{Kind: MotionReport, Cards: c.want, Count: 2, Rejected: 1}) {
			t.Fatalf("%v: %+v", c.rows, got)
		}
	}
	var w MotionWatch
	var before, after []string
	for i, id := range "abcdefg" {
		before = append(before, string(id)+":working")
		r := string(id) + ":reported"
		if i == 6 {
			r += ":NOGO"
		}
		after = append(after, r)
	}
	w.Next(motionModel(before...))
	got := w.Next(motionModel(after...))
	if len(got) != 1 || got[0].Count != 7 || got[0].Rejected != 1 || slices.ContainsFunc(got[0].Cards, func(c MotionCard) bool { return c.Failed() }) {
		t.Fatalf("a hidden seventh failure marked a shown card: %+v", got)
	}
}

// A reported card carries its row's typed verdict: GO, NOGO or none (a
// report without a review verdict is not a GO); the event counts the GO
// and the NOGO cards of the whole batch, shown or not.
func TestMotionWatchVerdicts(t *testing.T) {
	var w MotionWatch
	w.Next(motionModel("a:working", "b:working", "c:working"))
	got := w.Next(motionModel("a:reported:GO", "b:reported:NOGO", "c:reported"))
	if len(got) != 1 || got[0].Count != 3 || got[0].Passed != 1 || got[0].Rejected != 1 {
		t.Fatalf("counts: %+v", got)
	}
	var verdicts []string
	for _, c := range got[0].Cards {
		verdicts = append(verdicts, c.Verdict)
	}
	if !slices.Equal(verdicts, []string{ownerview.VerdictGo, ownerview.VerdictNogo, ownerview.VerdictNone}) {
		t.Fatalf("verdicts %q", verdicts)
	}
	if verdictOf("go") != ownerview.VerdictNone || verdictOf("") != ownerview.VerdictNone {
		t.Fatal("only the exact words are verdicts")
	}
}

var peerNow = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

// peerStatus is a status of a claude session's codex executor with tasks:
// "id" working, "!id" completed (a reported row).
func peerStatus(complete bool, rows ...string) service.Status {
	exec := service.StatusAgent{Handle: "exec", Kind: "executor", Harness: "codex", Status: "working", Originator: "orch"}
	for _, r := range rows {
		state := "working"
		if id, done := strings.CutPrefix(r, "!"); done {
			r, state = id, "completed"
		}
		exec.Tasks = append(exec.Tasks, service.StatusTask{TaskID: r, State: state})
	}
	ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "wsp_1", Name: "feature", Path: "/r/feature", Agents: []service.StatusAgent{
		{Handle: "orch", Harness: "claude", Kind: "session", Status: "idle"}, exec,
	}}
	return service.Status{Complete: complete, Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{ws}}}}
}

// peer is a paired Mac's view of rows. gap > 0: the actual read has not
// reached it for gap (its last view kept), within or past the display
// grace.
func peer(id string, gap time.Duration, complete bool, rows ...string) service.MachineView {
	view := peerStatus(complete, rows...)
	v := service.MachineView{Name: id, MachineID: id, PairingID: id, Reachable: gap == 0, View: &view, ObservedAt: peerNow.Add(-gap - time.Second).Format(time.RFC3339Nano)}
	if gap > 0 {
		v.Reconnecting, v.UnreachableSince = true, peerNow.Add(-gap).Format(time.RFC3339Nano)
	}
	return v
}

// Two pairings with one machine (an existing ledger) are two sources: each
// read is compared with its own pairing's last one, so views that differ and
// do not change play nothing, and a change plays once for each view of it.
func TestMotionTwoPairingsOfOneMachine(t *testing.T) {
	var w MotionWatch
	read := func(second string) Model {
		a, b := freshPeer("mini", "!x"), freshPeer("mini", second)
		a.PairingID, b.PairingID = "pai_a", "pai_b"
		return shaped(nil, a, b)
	}
	w.Next(read("x"))
	for range 3 {
		if ev := w.Next(read("x")); len(ev) != 0 {
			t.Fatalf("unchanged views played %+v", ev)
		}
	}
	if e := only(t, "the second view's report", w.Next(read("!x")), MotionReport); e.Count != 1 {
		t.Fatalf("count %d", e.Count)
	}
	if ev := w.Next(read("!x")); len(ev) != 0 {
		t.Fatalf("after the report: %+v", ev)
	}
}

func freshPeer(id string, rows ...string) service.MachineView { return peer(id, 0, true, rows...) }

// shaped is a good read of this Mac's rows with paired Macs, through the
// shaping path (shapeAt, shapeMachines); nil local rows: no agent here.
func shaped(local []string, peers ...service.MachineView) Model {
	s := service.Status{Complete: true}
	if local != nil {
		s = peerStatus(true, local...)
	}
	s.Machines = peers
	m := shapeAt(plugins, s, peerNow)
	shapeMachines(plugins, &m, "", peerNow)
	return m
}

func eventsAre(t *testing.T, label string, got []MotionEvent, want ...string) {
	t.Helper()
	var have []string
	for _, e := range got {
		have = append(have, fmt.Sprintf("%s%d", e.Kind, e.Count))
	}
	if !slices.Equal(have, want) {
		t.Fatalf("%s: got %v, want %v", label, have, want)
	}
}

// A paired Mac's new row deals and its report turns, with the same rules
// as this Mac's rows; both sources merge into one deal and one report.
// A cut read of this Mac stops only its own events.
func TestMotionWatchPairedMacDealsAndReports(t *testing.T) {
	var w MotionWatch
	eventsAre(t, "baseline", w.Next(shaped([]string{"a"}, freshPeer("mini", "p"))))
	got := w.Next(shaped([]string{"a", "b"}, freshPeer("mini", "!p", "q")))
	eventsAre(t, "merged", got, "deal2", "report1")
	if got[0].Caller != "claude" {
		t.Fatalf("caller: %+v", got[0])
	}
	m := shaped([]string{"a", "b", "c"}, freshPeer("mini", "!p", "!q"))
	m.Status.Complete = false
	eventsAre(t, "a cut here, a report there", w.Next(m), "report1")
}

// A paired Mac whose view is stale, away or missing gives no event and
// keeps its baseline. A cut view gives no event and keeps the last
// complete rows, so a report first seen in the cut view, or one the cut
// left out, turns once on the next complete read; a deal right after the
// cut stays suppressed.
func TestMotionWatchPairedMacStaleOrCut(t *testing.T) {
	missing := freshPeer("mini", "!a", "b")
	missing.View = nil
	for name, bad := range map[string]service.MachineView{
		"stale":   peer("mini", time.Hour, true, "!a", "b"),
		"noView":  missing,
		"cut":     peer("mini", 0, false, "!a", "b"),
		"cutAway": peer("mini", 0, false),
	} {
		var w MotionWatch
		eventsAre(t, name+" baseline", w.Next(shaped(nil, freshPeer("mini", "a"))))
		eventsAre(t, name, w.Next(shaped(nil, bad)))
		eventsAre(t, name+" the read after", w.Next(shaped(nil, freshPeer("mini", "!a", "b", "c"))), "report1")
		eventsAre(t, name+" again", w.Next(shaped(nil, freshPeer("mini", "!a", "b", "c", "d"))), "deal1")
	}
	// A cut view the service fitted to its bound.
	var w MotionWatch
	w.Next(shaped(nil, freshPeer("mini", "a")))
	fit := freshPeer("mini", "!a")
	full := *fit.View
	size := func(s service.Status) int {
		var b bytes.Buffer
		if err := service.EncodeJSON(&b, s); err != nil {
			t.Fatal(err)
		}
		return b.Len()
	}
	if !service.FitStatus(fit.View, size, size(full)-100) || fit.View.Complete {
		t.Fatal("the view was not cut")
	}
	eventsAre(t, "fitted", w.Next(shaped(nil, fit)))
	fit.View = &full
	eventsAre(t, "whole again", w.Next(shaped(nil, fit)), "report1")
}

// Only a complete read makes a paired Mac's baseline: a first view that
// is cut (once or twice, fitted by the service) leaves the Mac unseen, so
// its first complete view is the baseline and plays nothing.
func TestMotionWatchPairedMacFirstViewCut(t *testing.T) {
	for _, twice := range []bool{false, true} {
		var w MotionWatch
		w.Next(shaped(nil))
		v := freshPeer("mini", "x")
		ws := &v.View.Repositories[0].Workspaces[0]
		ws.Agents = append(ws.Agents, service.StatusAgent{Kind: "executor", Handle: "another", Status: "idle", Tasks: []service.StatusTask{{TaskID: "other", State: "completed", Accepted: true, Title: strings.Repeat("t", 400)}}})
		size := func(s service.Status) int {
			var b bytes.Buffer
			if err := service.EncodeJSON(&b, s); err != nil {
				t.Fatal(err)
			}
			return b.Len()
		}
		if !service.FitStatus(v.View, size, size(*v.View)-100) || v.View.Complete {
			t.Fatal("the view was not cut")
		}
		label := fmt.Sprint("second cut ", twice)
		eventsAre(t, label+": cut", w.Next(shaped(nil, v)))
		if twice {
			eventsAre(t, label+": cut again", w.Next(shaped(nil, peer("mini", 0, false))))
		}
		full := shaped(nil, freshPeer("mini", "!x", "y"))
		eventsAre(t, label+": first complete view", w.Next(full))
		eventsAre(t, label+": repeat", w.Next(full))
		eventsAre(t, label+": next complete view", w.Next(shaped(nil, freshPeer("mini", "!x", "!y", "z"))), "deal1", "report1")
	}
}

// A gap of any length in the actual read is a return: the display grace
// (machineMute) does not hide it. The good read after it deals nothing for
// the rows it has and turns its reports once.
func TestMotionWatchPairedMacReturnAfterAnyGap(t *testing.T) {
	for _, gap := range []time.Duration{time.Second, 5 * time.Second, 45 * time.Second, time.Hour} {
		var w MotionWatch
		w.Next(shaped(nil, freshPeer("mini", "a")))
		eventsAre(t, fmt.Sprint(gap, " gap"), w.Next(shaped(nil, peer("mini", gap, true, "!a", "b"))))
		eventsAre(t, fmt.Sprint(gap, " back"), w.Next(shaped(nil, freshPeer("mini", "!a", "b", "c"))), "report1")
		eventsAre(t, fmt.Sprint(gap, " back again"), w.Next(shaped(nil, freshPeer("mini", "!a", "b", "c"))))
		eventsAre(t, fmt.Sprint(gap, " then"), w.Next(shaped(nil, freshPeer("mini", "!a", "b", "c", "d"))), "deal1")
	}
}

// A paired Mac that appears for the first time, or is paired again,
// deals nothing for the rows it has: no flood on pairing.
func TestMotionWatchPairedMacAppearsWithoutFlood(t *testing.T) {
	var w MotionWatch
	w.Next(shaped([]string{"a"}))
	eventsAre(t, "pairing", w.Next(shaped([]string{"a"}, freshPeer("mini", "p", "q"))))
	eventsAre(t, "unpaired", w.Next(shaped([]string{"a"})))
	eventsAre(t, "paired again", w.Next(shaped([]string{"a"}, freshPeer("mini", "p", "t"))))
	eventsAre(t, "a deal after the baseline", w.Next(shaped([]string{"a"}, freshPeer("mini", "p", "t", "u"))), "deal1")
}

// A task id equal on two Macs is two rows: each deals and reports in its
// own source.
func TestMotionWatchSameTaskIDOnTwoMacs(t *testing.T) {
	var w MotionWatch
	w.Next(shaped(nil, freshPeer("air"), freshPeer("mini")))
	eventsAre(t, "two deals", w.Next(shaped([]string{"x"}, freshPeer("air", "x"), freshPeer("mini", "x"))), "deal3")
	eventsAre(t, "the mini's report only", w.Next(shaped([]string{"x"}, freshPeer("air", "x"), freshPeer("mini", "!x"))), "report1")
	eventsAre(t, "the air's and this Mac's", w.Next(shaped([]string{"!x"}, freshPeer("air", "!x"), freshPeer("mini", "!x"))), "report2")
}

// motionEqual compares what the tests name: kind, each card's harness
// and NOGO bit, the counts and, for a deal, the caller.
func motionEqual(a, b MotionEvent) bool {
	face := func(cs []MotionCard) []MotionCard {
		out := make([]MotionCard, len(cs))
		for i, c := range cs {
			out[i] = MotionCard{Harness: c.Harness, Verdict: c.Verdict, Broken: c.Broken}
		}
		return out
	}
	return a.Kind == b.Kind && slices.Equal(face(a.Cards), face(b.Cards)) && a.Count == b.Count && a.Rejected == b.Rejected && a.Broken == b.Broken && a.Passed == b.Passed && (a.Kind != MotionDeal || a.Caller == b.Caller)
}

// The watch tells why a read gives no deal, for the play log: a source's
// first read, a cut read and the complete read after it, a paired Mac's
// gap and its return, each with the rows no baseline had; a hold that
// lasts is told once, and a read that deals tells nothing.
func TestMotionWatchHolds(t *testing.T) {
	var w MotionWatch
	step := func(label string, m Model, want ...MotionHold) {
		t.Helper()
		w.Next(m)
		if !slices.Equal(w.Holds, want) {
			t.Fatalf("%s: holds %+v, want %+v", label, w.Holds, want)
		}
	}
	step("first", shaped([]string{"a"}, freshPeer("p", "x", "y")), MotionHold{Reason: "first", Rows: 1}, MotionHold{Peer: true, Reason: "first", Rows: 2})
	step("same", shaped([]string{"a"}, freshPeer("p", "x", "y")))
	step("deal", shaped([]string{"a", "b"}, freshPeer("p", "x", "y")))
	step("gap", shaped([]string{"a", "b"}, peer("p", time.Minute, true, "x", "y")), MotionHold{Peer: true, Reason: "gap"})
	step("still away", shaped([]string{"a", "b"}, peer("p", 2*time.Minute, true, "x", "y")))
	step("return", shaped([]string{"a", "b"}, freshPeer("p", "x", "y", "z")), MotionHold{Peer: true, Reason: "return", Rows: 1})
	step("peer cut", shaped([]string{"a", "b"}, peer("p", 0, false, "x", "y", "z", "q")), MotionHold{Peer: true, Reason: "cut", Rows: 1})
	step("peer cut lasts", shaped([]string{"a", "b"}, peer("p", 0, false, "x", "y", "z", "q")))
	step("peer after cut", shaped([]string{"a", "b"}, freshPeer("p", "x", "y", "z", "q")), MotionHold{Peer: true, Reason: "after-cut", Rows: 1})
	local := func(complete bool, rows ...string) Model {
		m := shapeAt(plugins, peerStatus(complete, rows...), peerNow)
		shapeMachines(plugins, &m, "", peerNow)
		return m
	}
	step("local cut", local(false, "a", "b", "c"), MotionHold{Reason: "cut", Rows: 1})
	step("local after cut", local(true, "a", "b", "c", "d"), MotionHold{Reason: "after-cut", Rows: 1})
	step("local deals again", local(true, "a", "b", "c", "d", "e"))
}

// The holds of the review's three cases: an update that is not a good
// read (unread, stale, offline) tells no hold, not the last one again; a
// cut read of this Mac that lasts is told once although the count moves
// as the cut read becomes the baseline; a paired Mac seen only through a
// cut read and then unpaired is forgotten, so its cut is told again when
// it is paired again.
func TestMotionWatchHoldsReviewCases(t *testing.T) {
	var w MotionWatch
	local := func(complete bool, rows ...string) Model {
		m := shapeAt(plugins, peerStatus(complete, rows...), peerNow)
		shapeMachines(plugins, &m, "", peerNow)
		return m
	}
	w.Next(local(true, "a"))
	if len(w.Holds) != 1 || w.Holds[0].Reason != "first" {
		t.Fatalf("first: %+v", w.Holds)
	}
	for _, bad := range []func(m *Model){
		func(m *Model) { m.StatusRead = false },
		func(m *Model) { m.Stale = true },
		func(m *Model) { m.Online = false },
	} {
		m := local(true, "a")
		bad(&m)
		w.Next(m)
		if len(w.Holds) != 0 {
			t.Fatalf("a bad update tells %+v", w.Holds)
		}
	}
	w.Next(local(false, "a", "b", "c"))
	if len(w.Holds) != 1 || w.Holds[0] != (MotionHold{Reason: "cut", Rows: 2}) {
		t.Fatalf("cut: %+v", w.Holds)
	}
	w.Next(local(false, "a", "b", "c"))
	if len(w.Holds) != 0 {
		t.Fatalf("the same cut told again: %+v", w.Holds)
	}
	w = MotionWatch{}
	cutPeer := shaped([]string{"a"}, peer("p", 0, false, "x"))
	w.Next(cutPeer)
	if len(w.Holds) != 2 || w.Holds[1] != (MotionHold{Peer: true, Reason: "cut", Rows: 1}) {
		t.Fatalf("a peer first seen cut: %+v", w.Holds)
	}
	w.Next(shaped([]string{"a"}))
	w.Next(cutPeer)
	if len(w.Holds) != 1 || w.Holds[0] != (MotionHold{Peer: true, Reason: "cut", Rows: 1}) {
		t.Fatalf("re-paired cut peer: %+v", w.Holds)
	}
}

// The plays' cards ask the same function: a NOGO of a task that failed too
// is the NOGO.
func TestPlayCardsShareTheResult(t *testing.T) {
	for _, c := range []struct {
		card   MotionCard
		face   string
		failed bool
	}{
		{MotionCard{}, ownerview.FaceOK, false}, {MotionCard{Verdict: ownerview.VerdictGo}, ownerview.FaceGo, false}, {MotionCard{Verdict: ownerview.VerdictNogo}, ownerview.FaceNogo, true},
		{MotionCard{Broken: true}, ownerview.FaceFail, true}, {MotionCard{Verdict: ownerview.VerdictGo, Broken: true}, ownerview.FaceFail, true}, {MotionCard{Verdict: ownerview.VerdictNogo, Broken: true}, ownerview.FaceNogo, true},
	} {
		if got := c.card.ResultFace(); got != c.face || c.card.Failed() != c.failed {
			t.Errorf("%+v: %s, failed %t", c.card, got, c.card.Failed())
		}
	}
}
