package menubar

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// approvalRead is a good read at second at: rows as motionModel's, then
// approvals "ID TASK" ("ID TASK owner": it waits for the owner; "tool=T",
// "caller=H": what it asks for and who answers it) and ended ones
// "|ID TASK bond [by]".
func approvalRead(at float64, rows string, approvals ...string) Model {
	m := motionModel(strings.Fields(rows)...)
	m.readAt = time.Unix(1000, 0).Add(time.Duration(at * float64(time.Second)))
	for _, a := range approvals {
		f, _ := strings.CutPrefix(a, "|")
		p := strings.Fields(f)
		x := approvalNow{id: p[0], task: p[1], tool: "execute", bond: BondCaller, caller: "orch"}
		bond := false
		for _, w := range p[2:] {
			k, v, set := strings.Cut(w, "=")
			switch {
			case k == "tool" && set:
				x.tool = v
			case k == "caller" && set:
				x.caller = v
			case !bond:
				x.bond, bond = Bond(w), true
			default:
				x.by = w
			}
		}
		if x.by == "agent" {
			x.decider = x.caller
		}
		if x.bond.Waits() {
			// As service.TaskWaits: the owner's before the caller's, then the oldest.
			for i := range m.approvals {
				o := &m.approvals[i]
				if o.task != x.task || !o.bond.Waits() || o.behind {
					continue
				}
				x.behind = o.bond == BondOwner || x.bond == BondCaller
				o.behind = !x.behind
			}
		}
		m.approvals = append(m.approvals, x)
	}
	return m
}

// island is what the owner has seen of the approvals, as the queue keeps it: a
// play shows as soon as there is something to tell.
type island struct {
	w    MotionWatch
	told map[string]Told
}

// read are the cards that the island tells after read m: "TASK was>bond by".
func (s *island) read(m Model) (out []string, cards []MotionCard) {
	s.w.Next(m)
	told := map[string]Told{}
	for _, a := range s.w.Approvals {
		t := s.told[a.ID]
		if a.Quiet {
			t.Past = a.Card.Bond
		}
		told[a.ID] = t
	}
	s.told = told
	cards, passed := ApprovalCards(s.w.Approvals, told, nil)
	for _, a := range s.w.Approvals {
		if slices.Contains(passed, a.ID) {
			told[a.ID] = Told{told[a.ID].Seen, a.Card.Bond}
		}
	}
	for _, c := range cards {
		told[c.Approval] = Told{c.Bond, c.Bond}
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s>%s %s", strings.TrimPrefix(c.Task, "/"), c.Was, c.Bond, c.By)))
	}
	return out, cards
}

// What a source's reads have an island tell, read by read.
func TestMotionWatchApprovals(t *testing.T) {
	const a, ab = "a:needs-you", "a:needs-you b:needs-you"
	type step struct {
		m    Model
		want []string
	}
	cut := func(m Model) Model { m.Status.Complete = false; return m }
	for name, steps := range map[string][]step{
		"it waits in two reads, then its caller allows it": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}}, {approvalRead(15, a, "1 a"), nil},
			{approvalRead(20, "a:working", "|1 a allowed agent"), []string{"a caller>allowed agent"}}, {approvalRead(25, "a:working", "|1 a allowed agent"), nil}},
		"allowed before its wait was told, it plays once": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "|1 a allowed agent"), []string{"a >allowed agent"}}, {approvalRead(15, a, "|1 a allowed agent"), nil}},
		"no read saw it wait": {
			{approvalRead(0, ab), nil}, {approvalRead(5, ab, "|2 b rejected owner", "|1 a allowed agent"), []string{"b >rejected owner", "a >allowed agent"}}, {approvalRead(10, ab, "|2 b rejected owner", "|1 a allowed agent"), nil}},
		"nobody judged one whose wait was not told": {
			{approvalRead(0, ab), nil}, {approvalRead(5, ab, "1 a"), nil}, {approvalRead(10, ab, "|1 a ended", "|2 b ended"), nil}},
		"an end of the first read is no news, also when its task has a card later": {
			{approvalRead(0, a, "|1 a allowed agent", "|2 b rejected owner"), nil}, {approvalRead(5, ab, "|1 a allowed agent", "|2 b rejected owner"), nil}},
		"the same read again is no second one": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(9.8, a, "1 a"), []string{"a >caller"}}},
		"two reads close together are not long enough": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(6, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}}},
		"it turns to the owner, who rejects it": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}}, {approvalRead(185, a, "1 a owner"), []string{"a caller>owner"}},
			{approvalRead(190, a, "1 a owner"), nil}, {approvalRead(195, a, "|1 a rejected owner"), []string{"a owner>rejected owner"}}},
		"only the owner can answer it": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a owner"), nil}, {approvalRead(10, a, "1 a owner"), []string{"a >owner"}}},
		"nobody judged it": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}}, {approvalRead(15, a, "|1 a ended"), []string{"a caller>ended"}}},
		"its task was canceled": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}}, {approvalRead(15, "", "|1 a ended"), nil}},
		"an answer whose task has gone": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}}, {approvalRead(15, "", "|1 a allowed agent"), []string{"a caller>allowed agent"}}},
		"no end known: forgotten, and the next one plays": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a owner"), nil}, {approvalRead(10, a, "1 a owner"), []string{"a >owner"}}, {approvalRead(15, a), nil},
			{approvalRead(20, a, "|1 a allowed agent"), []string{"a >allowed agent"}}, {approvalRead(25, a, "2 a owner"), nil}, {approvalRead(30, a, "2 a owner"), []string{"a >owner"}}},
		"a rejection speaks before one that waits": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a", "2 a"), nil}, {approvalRead(10, a, "1 a", "2 a"), []string{"a >caller"}},
			{approvalRead(15, a, "2 a", "|1 a rejected agent"), []string{"a caller>rejected agent"}}},
		"the owner's need speaks before an answer, which is told no more": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a", "2 a owner"), nil}, {approvalRead(10, a, "1 a", "2 a owner"), []string{"a >owner"}},
			{approvalRead(15, a, "2 a owner", "|1 a rejected agent"), nil}, {approvalRead(20, a, "|2 a allowed owner", "|1 a rejected agent"), []string{"a owner>allowed owner"}}},
		"both answered in one read: a rejection tells": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a", "2 a"), nil}, {approvalRead(10, a, "1 a", "2 a"), []string{"a >caller"}},
			{approvalRead(15, a, "|1 a rejected agent", "|2 a allowed agent"), []string{"a caller>rejected agent"}}, {approvalRead(20, a, "|1 a rejected agent", "|2 a allowed agent"), nil}},
		"one answered as the next is asked": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}},
			{approvalRead(15, a, "2 a", "|1 a allowed agent"), []string{"a caller>allowed agent"}}, {approvalRead(20, a, "2 a"), []string{"a >caller"}}},
		"what waited at the first read is no news, its answer is": {
			{approvalRead(0, ab, "1 a", "2 b"), nil}, {approvalRead(5, ab, "1 a", "2 b"), nil}, {approvalRead(10, ab, "|1 a allowed agent", "|2 b rejected owner"), []string{"a >allowed agent", "b >rejected owner"}}},
		"a cut read says nothing, and what stands after it is no news": {
			{approvalRead(0, ab), nil}, {approvalRead(5, ab, "1 a"), nil}, {approvalRead(10, ab, "1 a"), []string{"a >caller"}}, {cut(approvalRead(15, ab)), nil},
			{approvalRead(20, ab, "2 b", "|1 a allowed agent"), nil}, {approvalRead(25, ab, "2 b"), nil}, {approvalRead(30, ab, "|2 b rejected agent"), []string{"b >rejected agent"}}},
		"a turn to the owner in a cut read is told after it": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 a"), nil}, {approvalRead(10, a, "1 a"), []string{"a >caller"}}, {cut(approvalRead(15, a, "1 a owner")), nil},
			{approvalRead(20, a, "1 a owner"), []string{"a caller>owner"}}},
		"a task without a card": {
			{approvalRead(0, a), nil}, {approvalRead(5, a, "1 x"), nil}, {approvalRead(10, a, "1 x"), nil}, {approvalRead(15, a, "|1 x allowed agent", "|2 x rejected agent"), nil},
			{approvalRead(20, a+" x:working", "|1 x allowed agent", "|2 x rejected agent"), nil}},
	} {
		var s island
		for i, x := range steps {
			if got, _ := s.read(x.m); !slices.Equal(got, x.want) {
				t.Errorf("%s, read %d: %q, want %q", name, i, got, x.want)
			}
		}
	}
}

// One approval's facts stay together: a card has the tool, the caller and the
// decider of the approval it shows, and none that the read does not know. With
// several that ask for different things the card names no tool.
func TestApprovalCardsAreWhole(t *testing.T) {
	const a = "a:needs-you"
	var s island
	s.read(approvalRead(0, a))
	s.read(approvalRead(5, a, "1 a tool=execute", "2 a tool=delete"))
	if _, c := s.read(approvalRead(10, a, "1 a tool=execute", "2 a tool=delete")); len(c) != 1 || c[0].Tool != "" {
		t.Fatalf("two tools: %+v", c)
	}
	// The caller allows the command and the owner rejects the deletion.
	_, c := s.read(approvalRead(15, a, "|1 a allowed agent", "|2 a rejected owner tool=delete"))
	if len(c) != 1 || c[0].Approval != "/2" || c[0].Tool != "" || c[0].Bond != BondRejected || c[0].By != "owner" || c[0].Decider.Key != "" {
		t.Errorf("%+v", c)
	}

	// Its task is another agent's now, and no row is the one that decided.
	s = island{}
	s.read(approvalRead(0, a))
	s.read(approvalRead(5, a, "1 a"))
	if _, c = s.read(approvalRead(10, a, "1 a caller=exec")); len(c) != 1 || c[0].Caller.Key != "/exec" || c[0].Caller.Harness != "codex" || c[0].Tool != "execute" {
		t.Errorf("another caller: %+v", c)
	}
	if _, c = s.read(approvalRead(15, a, "|1 a allowed agent caller=gone")); len(c) != 1 || c[0].Caller != (MotionCaller{}) || c[0].Decider != (MotionCaller{}) || c[0].Tool != "execute" {
		t.Errorf("a decider that is not known: %+v", c)
	}
}

// A paired Mac's answer is one read however often this Mac shows it: an
// approval waits once a second answer still has it.
func TestPeerApprovalNeedsTwoAnswers(t *testing.T) {
	read := func(at float64, reads int64, approvals ...string) Model {
		m := approvalRead(at, "")
		p := approvalRead(at, "a:needs-you", approvals...)
		m.Machines = []MachinePresentation{{MachineID: "mini", pairing: "mini", Tree: &p.Presentation, approvals: p.approvals, Complete: true, live: true, reads: reads}}
		return m
	}
	var s island
	for i, x := range []struct {
		m    Model
		want []string
	}{
		{read(0, 1), nil}, {read(5, 2, "1 a owner"), nil}, {read(10, 2, "1 a owner"), nil}, {read(20, 2, "1 a owner"), nil},
		{read(25, 3, "1 a owner"), []string{"mini/a >owner"}}, {read(30, 3, "1 a owner"), nil}, {read(35, 4), nil},
		{read(40, 5, "2 a owner"), nil}, {read(45, 5, "2 a owner"), nil}, {read(50, 6), nil},
	} {
		if got, _ := s.read(x.m); !slices.Equal(got, x.want) {
			t.Errorf("read %d: %q, want %q", i, got, x.want)
		}
	}
	if len(s.w.Approvals) != 0 {
		t.Errorf("kept %+v", s.w.Approvals)
	}
	// The newest answer's facts hold whatever its count: a worker that started
	// again can come to the same one. A count that went back is as after a gap:
	// only a need of the owner's that nobody has seen is still told.
	for name, c := range map[string]struct {
		again Model
		want  []string
	}{
		"the same count, answered": {read(10, 2, "|1 a rejected owner"), []string{"mini/a caller>rejected owner"}},
		"the same count, turned":   {read(10, 2, "1 a owner"), []string{"mini/a caller>owner"}},
		"the same count, gone":     {read(10, 2), nil},
		"went back, answered":      {read(10, 1, "|1 a rejected owner"), nil},
		"went back, turned":        {read(10, 1, "1 a owner"), []string{"mini/a caller>owner"}},
	} {
		s = island{}
		s.read(read(0, 0))
		s.read(read(1, 1, "1 a"))
		if got, _ := s.read(read(6, 2, "1 a")); !slices.Equal(got, []string{"mini/a >caller"}) {
			t.Fatalf("%s: %q before it", name, got)
		}
		if got, _ := s.read(c.again); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The wait that a card on the screen shows is its own approval's: another one
// of its task comes with the wait that was seen of it, or none.
func TestApprovalCardsKeepTheirOwnWait(t *testing.T) {
	card := func(id string, b Bond) MotionCard { return MotionCard{Task: "/a", Approval: id, Bond: b} }
	shown := []MotionCard{card("1", BondOwner)}
	for seen, want := range map[Bond]Bond{BondNone: BondNone, BondCaller: BondCaller} {
		cards, _ := ApprovalCards([]Approval{{ID: "2", Card: card("2", BondRejected)}}, map[string]Told{"2": {Seen: seen}}, shown)
		if len(cards) != 1 || cards[0].Approval != "2" || cards[0].Was != want {
			t.Errorf("seen %q: %+v", seen, cards)
		}
	}
	if cards, _ := ApprovalCards([]Approval{{ID: "1", Card: card("1", BondRejected)}}, nil, shown); len(cards) != 1 || cards[0].Was != BondOwner {
		t.Errorf("its own: %+v", cards)
	}
}

// A row's cards have no hands, and all of them come, past six too.
func TestMotionWatchApprovalCards(t *testing.T) {
	var rows, waits []string
	for i := range 8 {
		rows = append(rows, fmt.Sprintf("t%d:needs-you", i))
		waits = append(waits, fmt.Sprintf("%d t%d", i, i))
	}
	read := func(at float64, waits ...string) Model {
		m := approvalRead(at, strings.Join(rows, " "), waits...)
		for i := range m.Presentation.Repositories[0].Workspaces[0].Card.Rows {
			m.Presentation.Repositories[0].Workspaces[0].Card.Rows[i].Swarm = "p"
		}
		return m
	}
	var s island
	s.read(read(0))
	s.read(read(5, waits...))
	_, cards := s.read(read(10, waits...))
	e := ApprovalEvent(cards)
	if e.Count != 8 || len(e.Tasks) != 8 || !e.Local || e.Peer || e.CallerKey != "/orch" || len(e.Callers) != 1 {
		t.Fatalf("%+v", e)
	}
	if c := e.Cards[0]; c.Tool != "execute" || c.Caller.Key != "/orch" || c.Harness != "codex" || c.Swarm != "" {
		t.Errorf("%+v", c)
	}
}

// The status's own facts reach the watch: whom an approval waits for is the
// needs selection, an ended one keeps its choice and who made it.
func TestPresentationKeepsTheApprovals(t *testing.T) {
	st := service.Status{Approvals: []service.StatusApproval{{ID: "1", TaskID: "a", Tool: "edit", AgentAnswers: true, Caller: "lead"}, {ID: "2", TaskID: "b", AgentAnswers: true, OwnerOnly: true}, {ID: "3", TaskID: "c"}},
		EndedApprovals: []service.StatusEndedApproval{
			{ID: "4", TaskID: "d", Tool: "edit", DigestRequest: service.DigestRequest{Choice: service.RequestAllowedAlways, By: "owner"}},
			{ID: "5", TaskID: "d", DigestRequest: service.DigestRequest{Choice: service.RequestRejected, By: "agent"}, Decider: "lead"},
			{ID: "6", TaskID: "d", DigestRequest: service.DigestRequest{End: service.EndCanceled}},
			{ID: "7", TaskID: "d", DigestRequest: service.DigestRequest{Choice: service.RequestChosen, End: service.EndAnswered}}}}
	// Task e waits by the owner's question, f by its own approval beside its
	// caller's older one.
	st.Approvals = append(st.Approvals, service.StatusApproval{ID: "8", TaskID: "e", AgentAnswers: true}, service.StatusApproval{ID: "9", TaskID: "f", AgentAnswers: true}, service.StatusApproval{ID: "10", TaskID: "f"})
	st.Questions = []service.StatusQuestion{{ID: "q", TaskID: "e", Escalated: true}}
	m := Shape(plugins, st)
	want := []approvalNow{{id: "1", task: "a", tool: "edit", bond: BondCaller, caller: "lead"}, {id: "2", task: "b", bond: BondOwner}, {id: "3", task: "c", bond: BondOwner},
		{id: "8", task: "e", bond: BondCaller, behind: true}, {id: "9", task: "f", bond: BondCaller, behind: true}, {id: "10", task: "f", bond: BondOwner},
		{id: "4", task: "d", tool: "edit", bond: BondAllowed, by: "owner"}, {id: "5", task: "d", bond: BondRejected, by: "agent", decider: "lead"}, {id: "6", task: "d", bond: BondEnded}, {id: "7", task: "d", bond: BondEnded}}
	if !slices.Equal(m.approvals, want) || m.readAt.IsZero() {
		t.Errorf("%+v", m.approvals)
	}
}

// An approval behind another request of its task: its wait is not told, also
// not on a card that shows it; its answer is. When its task waits by it again
// it is told as it stands.
func TestApprovalBehindAnotherRequest(t *testing.T) {
	card := func(b Bond) Approval { return Approval{ID: "1", Card: MotionCard{Task: "/a", Approval: "1", Bond: b}} }
	behind := func(b Bond) Approval { a := card(b); a.Behind = true; return a }
	seen := map[string]Told{"1": {BondCaller, BondCaller}}
	for name, c := range map[string]struct {
		a     Approval
		told  map[string]Told
		shown []MotionCard
		want  int
	}{
		"the caller's":              {behind(BondCaller), nil, nil, 0},
		"the owner's":               {behind(BondOwner), seen, nil, 0},
		"it shows":                  {behind(BondCaller), seen, []MotionCard{card(BondCaller).Card}, 0},
		"in front again":            {card(BondOwner), seen, nil, 1},
		"rejected beside the other": {card(BondRejected), seen, nil, 1},
	} {
		if cards, _ := ApprovalCards([]Approval{c.a}, c.told, c.shown); len(cards) != c.want {
			t.Errorf("%s: %+v", name, cards)
		}
	}
}
