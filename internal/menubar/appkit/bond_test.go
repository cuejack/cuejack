package appkit

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
)

// bonds is an approval play: the tasks' cards from one bond to another. An
// answer is the caller's, or the owner's when the card waited for them.
func bonds(was, to menubar.Bond, tasks ...string) menubar.MotionEvent {
	var cards []menubar.MotionCard
	for i, id := range tasks {
		c := menubar.MotionCard{Harness: []string{"claude", "codex"}[i%2], Task: id, Approval: id, Name: []string{"Botein", "checker-2", "release-notes-reviewer"}[i%3], Title: "Fix the release notes",
			Was: was, Bond: to, Tool: "execute", Caller: menubar.MotionCaller{Key: "/o", Harness: "codex", HarnessName: "Codex", Name: "cuejack-orchestrator"}}
		if name := boundNames[id]; name != "" {
			c.Name = name
		}
		if !to.Waits() && to != menubar.BondEnded {
			c.By, c.Decider = "agent", c.Caller
			if was == menubar.BondOwner {
				c.By, c.Decider = "owner", menubar.MotionCaller{}
			}
		}
		cards = append(cards, c)
	}
	return menubar.ApprovalEvent(cards)
}

// heard are facts with e's cards as the newest read has them.
func heard(facts []menubar.Approval, e menubar.MotionEvent) []menubar.Approval {
	facts = slices.Clone(facts)
	for _, c := range e.Cards {
		c.Was = "" // a read does not say it
		a := menubar.Approval{ID: c.Approval, Card: c}
		if i := slices.IndexFunc(facts, func(f menubar.Approval) bool { return f.ID == a.ID }); i >= 0 {
			facts[i] = a
		} else {
			facts = append(facts, a)
		}
	}
	return facts
}

// tellQueue gives the queue events as they come: an approval play's as the
// newest read, its cards' bonds before it as seen on the island.
func tellQueue(q *motionQueue, now time.Time, events ...menubar.MotionEvent) {
	for _, e := range events {
		if e.Kind == menubar.MotionNeed {
			var facts []menubar.NeedFact
			for _, c := range e.Cards {
				facts = append(facts, menubar.NeedFact{ID: now.String() + c.Task, Card: c, Waits: true})
			}
			q.hearNeeds(now, facts)
			continue
		}
		if e.Kind != menubar.MotionApproval {
			q.add(now, e)
			continue
		}
		if q.told == nil {
			q.told = map[string]menubar.Told{}
		}
		for _, c := range e.Cards {
			if _, had := q.told[c.Approval]; !had {
				q.told[c.Approval] = menubar.Told{Seen: c.Was, Past: c.Was}
			}
		}
		q.hear(now, heard(q.approvals, e))
	}
}

// joinedBy is a, an approval play that shows, with b joined to it.
func joinedBy(a, b menubar.MotionEvent) menubar.MotionEvent {
	told := map[string]menubar.Told{}
	for _, c := range a.Cards {
		told[c.Approval] = menubar.Told{Seen: c.Bond, Past: c.Bond}
	}
	cards, _ := menubar.ApprovalCards(heard(heard(nil, a), b), told, a.Cards)
	return menubar.ApprovalEvent(cards)
}

// boundTasks are three tasks whose cards take the three windings.
var boundTasks = func() (out [3]string) {
	for w := range out {
		for i := 0; ; i++ {
			if id := fmt.Sprintf("/task_%04x", i); windingOf(id) == w {
				out[w] = id
				break
			}
		}
	}
	return out
}()

// boundNames are the names of the frames' tasks, the same in every play.
var boundNames = map[string]string{boundTasks[0]: "Botein", boundTasks[1]: "checker-2", boundTasks[2]: "release-notes-reviewer", "/task_new": "Halden"}

// eachForm runs f on the six windings.
func eachForm(f func(name string, b *bondForm)) {
	for size, name := range []string{"large", "small"} {
		for w := range 3 {
			f(name+" W"+string(rune('1'+w)), newBondForm(size == 0, w))
		}
	}
}

// No strand has a kink: nowhere does it bend tighter than its own width. It
// still goes round the card as it was placed: its bends stand outside the
// card, no farther than the canvas lets them (a neighbour in a row is 5 pt
// away), and it changes between the front and the back only out there.
func TestBondStrandsAreRound(t *testing.T) {
	eachForm(func(name string, f *bondForm) {
		side, foot := 4.1, 4.1
		if f.card.W < 30 {
			side, foot = 2.0, 2.8
		}
		for i, s := range f.strands {
			outside := 0
			for k, p := range s.p {
				if r := s.radius(k); r < .95*p.w {
					t.Errorf("%s strand %d bends with radius %.2f at %.1f, %.1f, where it is %.2f wide", name, i, r, p.x, p.y, p.w)
				}
				if p.x < -side || p.x > f.card.W+side || p.y < -foot || p.y > f.card.H+foot {
					t.Errorf("%s strand %d is at %.1f, %.1f", name, i, p.x, p.y)
				}
				out := p.x < 0 || p.x > f.card.W || p.y < 0 || p.y > f.card.H
				if out {
					outside++
				}
				if k > 0 && (p.z < 0) != (s.p[k-1].z < 0) && !out {
					t.Errorf("%s strand %d goes behind the card at %.1f, %.1f, on it", name, i, p.x, p.y)
				}
			}
			if !s.shoot && outside < 10 {
				t.Errorf("%s strand %d does not go round the card", name, i)
			}
		}
	})
}

// Every place where a higher pass crosses a lower one is a gap in the lower
// one's image, and the parts show the whole bond: each pass, and each stretch
// outside the card.
func TestBondPartsCoverTheBond(t *testing.T) {
	eachForm(func(name string, f *bondForm) {
		gaps := 0
		for on, s := range f.strands {
			over, under := make([]bool, len(s.p)), make([]bool, len(s.p))
			for _, p := range f.parts {
				if p.on != on || p.shadow {
					continue
				}
				gaps += len(p.cuts)
				for k := p.from; k <= p.to; k++ {
					if p.over {
						over[k] = true
					} else {
						under[k] = true
					}
				}
				for _, c := range p.cuts {
					if s.p[p.from].z >= f.strands[c.on].p[c.from].z {
						t.Errorf("%s: a pass at level %d has a gap for one at level %d", name, s.p[p.from].z, f.strands[c.on].p[c.from].z)
					}
				}
			}
			for k, p := range s.p {
				if p.z >= 0 && !over[k] && k > 0 && k < len(s.p)-1 && s.p[k-1].z == p.z && s.p[k+1].z == p.z {
					t.Fatalf("%s strand %d: the pass at %.1f, %.1f has no part", name, on, p.x, p.y)
				}
				if f.shows(p) && !under[k] {
					t.Fatalf("%s strand %d: the bend at %.1f, %.1f has no part", name, on, p.x, p.y)
				}
			}
		}
		if gaps == 0 {
			t.Errorf("%s has no gap", name)
		}
	})
}

// The bond lets go from its tip to its root. The end that is left is a point,
// never a flat cut: with the piece before it gone, a piece's tip narrows to
// less than a third of the strand. It has all gone by bondAllow.
func TestBondLetsGoFromTheTip(t *testing.T) {
	eachForm(func(name string, f *bondForm) {
		last := time.Duration(-1)
		pieces := 0
		for _, p := range f.pieces {
			at, before, _, _ := f.released(p)
			if at < bondLetsGo || at+bondFalls > bondAllow || before > at {
				t.Errorf("%s: a piece lets go at %v, the one before it at %v", name, at, before)
			}
			if p.on != 0 || p.over {
				continue
			}
			pieces++
			if at < last {
				t.Errorf("%s: a piece nearer the root lets go at %v, before %v", name, at, last)
			}
			last = at
		}
		for _, p := range f.pieces {
			if p.tail < 4 {
				continue
			}
			s := f.strands[p.on]
			end := func(tip bool) float64 {
				body := f.ink(p, bondState{0, tip}, bondIron)
				w := math.Inf(1)
				for _, k := range body {
					if k.fill != bondIron.lit || k.stroke != "" {
						continue // a thorn, a contour
					}
					n := len(k.path)
					a, b := k.path[n/2-1], k.path[n/2]
					w = min(w, math.Hypot(a[0]-b[0], a[1]-b[1]))
				}
				return w / s.p[p.to].w
			}
			if tip := end(true); tip > .34 {
				t.Errorf("%s: the end left at %d of strand %d is %.2f of its width", name, p.to, p.on, tip)
			}
		}
		if pieces == 0 {
			t.Errorf("%s: no piece falls", name)
		}
	})
}

// A task's winding comes from its id alone, so it is the same on every Mac,
// and the three share the tasks evenly.
func TestBondWindings(t *testing.T) {
	if windingOf("/task_7f3a") != windingOf("a-paired-mac/task_7f3a") {
		t.Error("the winding depends on the source")
	}
	n := [3]int{}
	for i := range 3000 {
		n[windingOf("/task_"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)))]++
	}
	for w, c := range n {
		if c < 800 {
			t.Errorf("winding %d has %d of 3000 tasks", w, c)
		}
	}
}

// approvalCards are a play's cards as "TASK was>bond".
func approvalCards(e menubar.MotionEvent) []string {
	var out []string
	for _, c := range e.Cards {
		out = append(out, strings.TrimPrefix(c.Task, "/")+" "+string(c.Was)+">"+string(c.Bond))
	}
	return out
}

// What waits for its play is what the newest facts tell beyond what the owner
// has seen: an approval that began to wait and ended with nobody's answer before
// its bond showed tells nothing; an answer always does, and never comes with a
// wait that was not seen.
func TestApprovalsWaitAsTheyStand(t *testing.T) {
	for name, c := range map[string]struct {
		reads []menubar.MotionEvent
		want  []string // nil: nothing waits
	}{
		"bound and allowed":               {[]menubar.MotionEvent{bonds("", "caller", "/a"), bonds("caller", "allowed", "/a")}, []string{"a >allowed"}},
		"bound and ended":                 {[]menubar.MotionEvent{bonds("", "caller", "/a"), bonds("caller", "ended", "/a")}, nil},
		"bound and rejected":              {[]menubar.MotionEvent{bonds("", "caller", "/a"), bonds("caller", "rejected", "/a")}, []string{"a >rejected"}},
		"bound, then the owner's":         {[]menubar.MotionEvent{bonds("", "caller", "/a"), bonds("caller", "owner", "/a")}, []string{"a >owner"}},
		"the owner's, its caller's again": {[]menubar.MotionEvent{bonds("", "owner", "/a"), bonds("owner", "caller", "/a")}, []string{"a >caller"}},
		"seen, the owner's, allowed":      {[]menubar.MotionEvent{bonds("caller", "owner", "/a"), bonds("owner", "allowed", "/a")}, []string{"a caller>allowed"}},
		"seen, the owner's, back":         {[]menubar.MotionEvent{bonds("caller", "owner", "/a"), bonds("owner", "caller", "/a")}, nil},
		"one of two allowed":              {[]menubar.MotionEvent{bonds("", "caller", "/a", "/b"), bonds("caller", "allowed", "/a")}, []string{"a >allowed", "b >caller"}},
		"one goes as another comes":       {[]menubar.MotionEvent{bonds("", "caller", "/a"), bonds("caller", "ended", "/a"), bonds("", "caller", "/b")}, []string{"b >caller"}},
		"allowed; another begins to wait": {[]menubar.MotionEvent{bonds("caller", "allowed", "/a"), bonds("", "caller", "/b")}, []string{"a caller>allowed", "b >caller"}},
	} {
		var q motionQueue
		for i, e := range c.reads {
			tellQueue(&q, time.Unix(int64(i), 0), e)
		}
		switch {
		case c.want == nil && len(q.pending) != 0:
			t.Errorf("%s: %q waits", name, approvalCards(q.pending[0]))
		case c.want != nil && (len(q.pending) != 1 || !slices.Equal(approvalCards(q.pending[0]), c.want) || q.pending[0].Count != len(c.want) || len(q.pending[0].Tasks) != len(c.want)):
			t.Errorf("%s: %+v, want %q", name, q.pending, c.want)
		}
	}
	row := joinedBy(joinedBy(bonds("", "caller", "/a", "/b"), bonds("caller", "allowed", "/a")), bonds("", "caller", "/c"))
	if got := approvalCards(row); !slices.Equal(got, []string{"a allowed>allowed", "b caller>caller", "c >caller"}) || row.Count != 3 {
		t.Errorf("the row that shows: %q", got)
	}

	// The one card that shows takes its own answer; the others wait.
	now := time.Unix(0, 0)
	var q motionQueue
	tellQueue(&q, now, bonds("caller", "rejected", "/a", "/b"))
	shows := bonds("", "caller", "/b")
	joined, ok := q.joined(shows)
	if !ok || !slices.Equal(approvalCards(joined), []string{"b caller>rejected"}) {
		t.Fatalf("%q joins", approvalCards(joined))
	}
	q.join(now, joined)
	if len(q.pending) != 1 || !slices.Equal(approvalCards(q.pending[0]), []string{"a caller>rejected"}) {
		t.Errorf("%+v waits", q.pending)
	}
	if _, ok := q.joined(joined); ok {
		t.Error("the answer comes twice")
	}
	// A row that would shrink to one card is not joined: that is another play.
	var r motionQueue
	tellQueue(&r, now, bonds("", "caller", "/a", "/b"))
	two := r.pop(now)
	left := menubar.Approval{ID: "/b", Card: bonds("", "rejected", "/b").Cards[0]}
	if r.hear(now, []menubar.Approval{left}); len(r.pending) != 1 {
		t.Fatalf("%+v waits", r.pending)
	}
	if row, ok := r.joined(two); ok {
		t.Errorf("%q joins a row of two", approvalCards(row))
	}
	// Two of one task: the second turns to the owner behind the first one's
	// need, and is told when it is the one that needs them.
	both := func(first, second menubar.Bond) []menubar.Approval {
		a, b := bonds("", first, "/t").Cards[0], bonds("", second, "/t").Cards[0]
		a.Approval, b.Approval = "/1", "/2"
		return []menubar.Approval{{ID: "/1", Card: a, Behind: first == ""}, {ID: "/2", Card: b, Behind: first != ""}}
	}
	var n motionQueue
	n.hear(now, both("", "caller")[1:])
	n.pop(now)
	n.hear(now, both("owner", "caller"))
	n.pop(now)
	if n.hear(now, both("owner", "owner")); len(n.pending) != 0 {
		t.Errorf("%+v waits beside the need that shows", n.pending)
	}
	if n.hear(now, both("", "owner")[1:]); len(n.pending) != 1 || n.pending[0].Cards[0].Approval != "/2" || n.pending[0].Cards[0].Bond != menubar.BondOwner {
		t.Errorf("%+v waits, want the second one's need", n.pending)
	}
	// A play that is dropped does not come again, its next change does.
	q.drop(nil)
	q.hear(now, q.approvals)
	if len(q.pending) != 0 {
		t.Errorf("%+v comes again", q.pending)
	}
	// What waited and has nothing to tell any more is named for the log.
	tellQueue(&q, now, bonds("", "owner", "/c"))
	if e := q.hear(now, nil); e.Count != 1 || e.Tasks[0] != "/c" || len(q.pending) != 0 || len(q.told) != 0 {
		t.Errorf("dropped %+v, %d waits, %d told", e, len(q.pending), len(q.told))
	}
}

// An approval's words, of one card and of a row.
func TestApprovalWords(t *testing.T) {
	mono := func(pt float64) func(string) float64 {
		return func(s string) float64 { return float64(len([]rune(s))) * pt * .6 }
	}
	lines := func(e menubar.MotionEvent) islandText {
		l := islandWide
		if oneCard(e) {
			l = islandOne
		}
		return islandLines(e, l, mono(12), mono(10))
	}
	for name, c := range map[string]struct {
		e               menubar.MotionEvent
		l1, l2, n, tone string
	}{
		"waits":        {bonds("", "caller", "/a"), "Botein · Command", "Waits for cuejack-orchestrator", "", ""},
		"needs you":    {bonds("caller", "owner", "/a"), "Botein · Command", "Needs you · approval", "", toneNeed},
		"allowed":      {bonds("caller", "allowed", "/a"), "Botein · Command", "Allowed by cuejack-orchestrator", "", ""},
		"by the owner": {bonds("owner", "rejected", "/a"), "Botein · Command", "Rejected by you", "", ""},
		"nobody":       {bonds("caller", "ended", "/a"), "Botein · Command", "No longer waits", "", ""},
		"a row":        {bonds("", "caller", "/a", "/b"), "cuejack-orchestrator", "Botein, checker-2", "2 waiting", ""},
		"a row, gold":  {bonds("", "owner", "/a", "/b"), "cuejack-orchestrator", "Botein, checker-2", "2 need you", ""},
	} {
		got := lines(c.e)
		if got.line() != c.l1 || got.l2 != c.l2 || got.count != c.n || got.tone2 != c.tone {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// More than two things to count: they take the second line.
	mixed := joinedBy(joinedBy(bonds("caller", "allowed", "/a", "/b"), bonds("caller", "rejected", "/c")), bonds("", "caller", "/d"))
	if got := lines(mixed); got.line() != "Botein, checker-2" || got.l2 != "2 allowed · 1 rejected · 1 waiting" || got.count != "" {
		t.Errorf("mixed: %+v", got)
	}
	// The names follow what matters, as many as fit whole; what needs the
	// owner is told apart in the count.
	named := func(name string, b menubar.Bond) menubar.MotionEvent {
		was := menubar.BondCaller
		if b == was {
			was = menubar.BondNone
		}
		e := bonds(was, b, "/"+name)
		e.Cards[0].Name = name
		return e
	}
	for _, c := range []struct {
		in              []menubar.MotionEvent
		l1, l2, n, need string
	}{
		{[]menubar.MotionEvent{named("Botein", "allowed"), named("checker-2", "allowed"), named("release-notes-reviewer", "rejected")},
			"cuejack-orchest…", "release-notes-reviewer, Botein, checker-2", "2 allowed · 1 rejected", ""},
		{[]menubar.MotionEvent{named("Botein", "allowed"), named("checker-of-the-release", "allowed"), named("release-notes-reviewer", "rejected")},
			"cuejack-orchest…", "release-notes-reviewer, Botein +1", "2 allowed · 1 rejected", ""},
		{[]menubar.MotionEvent{named("Botein", "caller"), named("checker-2", "owner")},
			"cuejack-orches…", "checker-2, Botein", "1 needs you · 1 waiting", "1 needs you"},
		// Counts that do not fit whole: the ones that matter first, and the rest.
		{[]menubar.MotionEvent{named("w", "caller"), named("a", "allowed"), named("e", "ended"), named("r", "rejected"), named("o", "owner")},
			"o, r, e, a, w", "1 needs you · 1 rejected · 1 ended · +2", "", "1 needs you"},
		{[]menubar.MotionEvent{named(strings.Repeat("long", 20), "rejected"), named("Botein", "allowed")},
			"cuejack-orchest…", strings.Repeat("long", 9) + "lon… +1", "1 allowed · 1 rejected", ""},
	} {
		var cards []menubar.MotionCard
		for _, x := range c.in {
			cards = append(cards, x.Cards...)
		}
		e := menubar.ApprovalEvent(cards)
		if got := lines(e); got.line() != c.l1 || got.l2 != c.l2 || got.count != c.n || got.need != c.need {
			t.Errorf("%+v, want %q %q %q %q", got, c.l1, c.l2, c.n, c.need)
		}
	}
	// No caller known, and a tool without a word.
	e := bonds("", "caller", "/a")
	e.Cards[0].Caller, e.Cards[0].Tool = menubar.MotionCaller{}, "other"
	e = menubar.ApprovalEvent(e.Cards)
	if got := lines(e); got.line() != "Botein" || got.l2 != "Waits for its caller" {
		t.Errorf("no caller: %+v", got)
	}
	// An answer whose decider is not known names nobody, and has no badge.
	e = bonds("caller", "rejected", "/a")
	if got := lines(e); got.l2 != "Rejected by cuejack-orchestrator" || badgeOf(e) != "codex" {
		t.Errorf("by its caller: %+v, badge %q", got, badgeOf(e))
	}
	e.Cards[0].By, e.Cards[0].Decider = "", menubar.MotionCaller{}
	if got := lines(e); got.l2 != "Rejected" || badgeOf(e) != "" {
		t.Errorf("by nobody known: %+v, badge %q", got, badgeOf(e))
	}
	if got := lines(bonds("", "owner", "/a", "/b")).spoken(); got != "cuejack-orchestrator, 2 need you, Botein, checker-2" {
		t.Errorf("spoken: %q", got)
	}
}

// An approval plays in the island only: beside a drawn item in Strip it has no
// route.
func TestApprovalRoute(t *testing.T) {
	for _, c := range []struct {
		mode    string
		visible bool
		want    string
	}{{"island", true, routeIsland}, {"island", false, routeIsland}, {"strip", false, routeIsland}, {"strip", true, routeNone}, {"off", true, routeNone}} {
		if got := (motionGate{mode: c.mode, visible: c.visible}).route(menubar.MotionApproval); got != c.want {
			t.Errorf("%s, visible %t: %q", c.mode, c.visible, got)
		}
	}
}
