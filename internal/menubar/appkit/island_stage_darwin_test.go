//go:build darwin

package appkit

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/ebitengine/purego/objc"
)

// cardsOf is an event of kind with one card per task.
func cardsOf(kind string, tasks ...string) menubar.MotionEvent {
	e := menubar.MotionEvent{Kind: kind, Count: len(tasks), Tasks: tasks, CallerKey: "/o", Callers: []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "orch"}}}
	for _, t := range tasks {
		e.Cards = append(e.Cards, menubar.MotionCard{Harness: "codex", Task: t})
	}
	return e
}

// bufferRun drives motionStep every 50 ms with events that arrive at their
// times; every play's own motion lasts motion. It returns what came on the
// island: "how kind+count@ms".
func bufferRun(t *testing.T, mode string, motion time.Duration, arrivals map[time.Duration][]menubar.MotionEvent) []string {
	t.Helper()
	n := islandNative(&displays{focus: 1})
	n.model.Settings.MenuBarMotion = mode
	n.played = n.gate()
	n.drawBonds = blankBonds
	t0 := time.Unix(500, 0)
	var got []string
	var began time.Time // the motion that must not be cut
	for at := time.Duration(0); at < 60*time.Second; at += 50 * time.Millisecond {
		now := t0.Add(at)
		tellQueue(&n.queue, now, arrivals[at]...)
		s := n.motionStep(now)
		if s.end {
			if len(s.notes) != 0 {
				t.Fatalf("at %v a play ended early: %+v", at, s.notes)
			}
			n.play = motionPlay{}
			n.queue.ended(now)
		}
		if s.leave {
			n.play.until = now.Add(500 * time.Millisecond)
		}
		if !s.ok {
			continue
		}
		if !began.IsZero() && now.Sub(began) < motion {
			t.Fatalf("at %v %s cuts a play %v after its start", at, s.how, now.Sub(began))
		}
		began = now
		got = append(got, fmt.Sprintf("%s %s+%d@%d", s.how, s.e.Kind, s.e.Count, at.Milliseconds()))
		n.play.last = now.Add(motion)
	}
	if len(n.queue.pending) != 0 {
		t.Fatalf("never played: %+v", n.queue.pending)
	}
	if n.play.kind != "" {
		t.Fatalf("the island never closes: %+v", n.play)
	}
	return got
}

// The island's buffer: plays wait and follow each other in the open island
// in arrival order, each after the last one's own motion and 1 s; an event
// of the kind that shows joins its row; one card alone is not joined, and
// what waits merges into a row before it starts; an event during the close
// opens the island again, without the strip's gap. Nothing is dropped,
// however many come.
func TestIslandBuffer(t *testing.T) {
	const ms = time.Millisecond
	deal, report, cancel := menubar.MotionDeal, menubar.MotionReport, menubar.MotionCancel
	type at = map[time.Duration][]menubar.MotionEvent
	for _, c := range []struct {
		name string
		in   at
		want []string
	}{
		{"one play", at{0: {cardsOf(deal, "a", "b")}}, []string{"open deal+2@400"}},
		// Another kind waits for the motion (1 s) and the short hold (1 s).
		{"another kind follows", at{0: {cardsOf(deal, "a", "b")}, 600 * ms: {cardsOf(report, "c")}}, []string{"open deal+2@400", "next report+1@2400"}},
		// It comes in the long hold: at once after its own 400 ms.
		{"late in the hold", at{0: {cardsOf(deal, "a", "b")}, 3000 * ms: {cardsOf(report, "c")}}, []string{"open deal+2@400", "next report+1@3400"}},
		{"joins the row", at{0: {cardsOf(deal, "a", "b")}, 600 * ms: {cardsOf(deal, "c")}, 2000 * ms: {cardsOf(deal, "d")}}, []string{"open deal+2@400", "join deal+1@1400", "join deal+1@2400"}},
		// Once another kind waits nothing joins: what comes plays together after it.
		{"another kind waits", at{0: {cardsOf(deal, "a", "b")}, 600 * ms: {cardsOf(report, "r")}, 1600 * ms: {cardsOf(deal, "c")}, 2000 * ms: {cardsOf(deal, "d")}}, []string{"open deal+2@400", "next report+1@2400", "next deal+2@4400"}},
		{"another kind waits behind one that could join", at{0: {cardsOf(deal, "a", "b")}, 600 * ms: {cardsOf(deal, "c")}, 900 * ms: {cardsOf(report, "r")}}, []string{"open deal+2@400", "next deal+1@2400", "next report+1@4400"}},
		// One card is never joined during its play; what waits becomes a row.
		{"one card stays one", at{0: {cardsOf(report, "a")}, 600 * ms: {cardsOf(report, "b")}, 1200 * ms: {cardsOf(report, "c")}}, []string{"open report+1@400", "next report+2@2400"}},
		{"in order", at{0: {cardsOf(cancel, "a"), cardsOf(deal, "b", "c")}, 700 * ms: {cardsOf(report, "d")}}, []string{"open cancel+1@400", "next deal+2@2400", "next report+1@4400"}},
		// The content leaves at 3.9 s and the shape is closed at 4.4 s.
		{"during the close", at{0: {cardsOf(deal, "a", "b")}, 3950 * ms: {cardsOf(deal, "c")}}, []string{"open deal+2@400", "open deal+1@4450"}},
	} {
		if got := bufferRun(t, "island", time.Second, c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// No cap: 20 single reports and deals in turn, 300 ms apart, all play.
	in, total := at{}, 0
	for i := range 20 {
		in[time.Duration(i)*300*ms] = []menubar.MotionEvent{cardsOf([]string{deal, report}[i%2], fmt.Sprint(i))}
	}
	for _, g := range bufferRun(t, "strip", time.Second, in) { // parked: in the island too
		var n int
		if _, err := fmt.Sscanf(g[strings.Index(g, "+"):], "+%d@", &n); err != nil {
			t.Fatal(err)
		}
		total += n
	}
	if total != 20 {
		t.Fatalf("%d of 20 cards played", total)
	}
}

// The strip keeps its gap, and nothing follows or joins a play there.
func TestStripKeepsItsGap(t *testing.T) {
	n := islandNative(&displays{focus: 1})
	n.model.Settings.MenuBarMotion = "strip"
	n.look = look{inBar: true}
	t0 := time.Unix(500, 0)
	n.queue.add(t0, cardsOf(menubar.MotionDeal, "a", "b"))
	if s := n.motionStep(t0.Add(time.Second)); !s.ok || s.route != routeStrip {
		t.Fatalf("no strip: %+v", s)
	}
	n.play.until = t0.Add(3 * time.Second)
	n.queue.add(t0, cardsOf(menubar.MotionDeal, "c"))
	if s := n.motionStep(t0.Add(2500 * time.Millisecond)); s.ok || s.leave {
		t.Fatalf("a strip play is followed: %+v", s)
	}
	n.play = motionPlay{}
	n.queue.ended(t0.Add(3 * time.Second))
	if n.motionStep(t0.Add(5900*time.Millisecond)).ok || !n.motionStep(t0.Add(6*time.Second)).ok {
		t.Fatal("the strip's gap")
	}
}

// One open island, real layers off screen: a play that follows waits until
// the old content has blurred out, the shape goes from the last size to its
// own without closing, and the old layers leave the stage; a join keeps the
// row (the cards that played stand at their places without motion, only the
// new one plays, the tile and the words follow the whole row); nothing of a
// play's leave is there before it leaves.
func TestIslandPlaysFollowOnOneStage(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	get := func(a objc.ID, key string) float64 { return objc.Send[float64](a, sel(key)) }
	count := func(l objc.ID) uint64 { return objc.Send[uint64](l.Send(sel("sublayers")), sel("count")) }
	n := &native{plugins: plugins}
	root := newLayer("CALayer", square(400))
	first := cardsOf(menubar.MotionDeal, "a", "b")
	n.islandLayers(root, first, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
	st, sc := n.stage, n.stage.sc
	for _, x := range []struct {
		l objc.ID
		k string
	}{{sc.sharp, "out-o"}, {sc.sharp, "out-x"}, {sc.sharp, "out-y"}, {sc.blurOut, "out-o"}, {st.shape, "close"}, {st.mask, "close"}} {
		if x.l.Send(sel("animationForKey:"), str(x.k)) != 0 {
			t.Fatalf("%s is there before the play leaves", x.k)
		}
	}
	// A third card joins.
	row := first
	mergeInto(&row, cardsOf(menubar.MotionDeal, "c"))
	plan := n.followIsland(row, stageJoin, false)
	sc = n.stage.sc
	if len(sc.layers) != 3 || count(st.content) != 2 { // the content and its blurred end
		t.Fatalf("join: %d cards, %d layers", len(sc.layers), count(st.content))
	}
	for i, l := range sc.layers {
		if plays := l.Send(sel("animationForKey:"), str("deal-p")) != 0; plays != (i == 2) {
			t.Errorf("join: card %d plays %t", i, plays)
		}
		if glides := l.Send(sel("animationForKey:"), str("glide-p")) != 0; glides != (i < 2) {
			t.Errorf("join: card %d glides to its place in the wider fan %t", i, glides)
		}
	}
	if sc.sharp.Send(sel("animationForKey:"), str("in-o")) != 0 || plan.last != islandFly || sc.text.line() != "orch" || sc.text.l2 != "Claude Code" || sc.text.count != "3 dealt" {
		t.Errorf("join: plan %+v words %+v", plan, sc.text)
	}
	if a := st.shape.Send(sel("animationForKey:"), str("open")); a != 0 {
		t.Error("join: the shape opens again")
	}
	// One card follows: another size, after the old content has left.
	joined := sc
	next := cardsOf(menubar.MotionReport, "d")
	next.Cards[0].Verdict, next.Rejected = ownerview.VerdictNogo, 1
	plan = n.followIsland(next, stageNext, false)
	sc = n.stage.sc
	if !sc.one || plan.in < islandBlurOut {
		t.Fatalf("next: comes in at %v", plan.in)
	}
	if a := joined.sharp.Send(sel("animationForKey:"), str("out-o")); a == 0 || get(a, "beginTime") != base {
		t.Error("next: the old content does not leave at once")
	}
	open := st.shape.Send(sel("animationForKey:"), str("open"))
	if open == 0 || math.Abs(get(open, "beginTime")-base-islandBlurOut.Seconds()) > 1e-6 {
		t.Error("next: the shape does not wait for the old content")
	}
	if st.rest.h != islandOne.h || sc.edge == 0 {
		t.Errorf("next: rests at %.0f pt", st.rest.h)
	}
	// The one after it: the first content is gone from the stage.
	n.followIsland(cardsOf(menubar.MotionCancel, "x", "y"), stageNext, false)
	if joined.sharp.Send(sel("superlayer")) != 0 || sc.sharp.Send(sel("superlayer")) == 0 {
		t.Error("the stage keeps more than the content that leaves")
	}
	if st.rest.h != islandWide.h {
		t.Errorf("a row after one card rests at %.0f pt", st.rest.h)
	}
}

// A report joins a report: the cards that turned stand on their faces; a
// first failure lights the edge and dims those that passed, a second one
// finds them so; the tile turns only when the batch's verdict changes.
func TestIslandReportsJoin(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	report := func(verdict string, tasks ...string) menubar.MotionEvent {
		e := cardsOf(menubar.MotionReport, tasks...)
		for i := range e.Cards {
			e.Cards[i].Verdict = verdict
		}
		if verdict == ownerview.VerdictGo {
			e.Passed = len(tasks)
		} else {
			e.Rejected = len(tasks)
		}
		return e
	}
	n := &native{plugins: plugins}
	root := newLayer("CALayer", square(400))
	row := report(ownerview.VerdictGo, "a", "b")
	n.islandLayers(root, row, islandScreen{band: 30}, 2, false)
	for i, c := range []struct {
		join        menubar.MotionEvent
		tile, flare bool
		grows       bool
	}{{report(ownerview.VerdictNogo, "c"), true, true, true}, {report(ownerview.VerdictNogo, "d"), false, false, false}} {
		mergeInto(&row, c.join)
		n.followIsland(row, stageJoin, false)
		st, sc := n.stage, n.stage.sc
		if sc.tileArt.turns() != c.tile || (st.shape.Send(sel("animationForKey:"), str("grow")) != 0) != c.grows || sc.edge == 0 {
			t.Errorf("join %d: tile %+v", i, sc.tileArt)
		}
		a := sc.layers[0]
		if a.Send(sel("animationForKey:"), str("turn")) != 0 || (a.Send(sel("animationForKey:"), str("flare-o")) != 0) != c.flare || objc.Send[float32](a, sel("opacity")) != islandFlareDim {
			t.Errorf("join %d: the card that passed", i)
		}
		if sc.layers[len(sc.layers)-1].Send(sel("animationForKey:"), str("turn")) == 0 {
			t.Errorf("join %d: the new card does not turn", i)
		}
		if st.rest.h != islandPill.h+islandFlareGrow {
			t.Errorf("join %d: rests at %.0f", i, st.rest.h)
		}
	}
}

// Under Reduce Motion a play that follows changes places with the old one
// by fades, the shape stands at its size, nothing else moves.
func TestReducedIslandPlaysFollow(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	root := newLayer("CALayer", square(400))
	n.islandLayers(root, cardsOf(menubar.MotionDeal, "a", "b"), islandScreen{band: 30}, 2, true)
	old := n.stage.sc
	plan := n.followIsland(cardsOf(menubar.MotionReport, "c"), stageNext, true)
	st := n.stage
	if old.sharp.Send(sel("animationForKey:"), str("out")) == 0 || st.sc.sharp.Send(sel("animationForKey:"), str("in")) == 0 {
		t.Fatal("no fades")
	}
	if d := n.leaveIsland(st.sc.at(plan.last)); d != reducedFade || st.top.Send(sel("animationForKey:"), str("out")) == 0 {
		t.Fatalf("leaves in %v", d)
	}
	if st.shape.Send(sel("animationForKey:"), str("close")) != 0 || st.sc.layers[0].Send(sel("animationKeys")) != 0 || plan.last != 2*reducedFade {
		t.Fatalf("moves: %+v", plan)
	}
}

// Two or more reports are one wave on the layers: every card's turn begins
// at once and none scales at its end; a failure has no light; when all are
// GO a light runs along the row from the last landing on, and after the
// tile's turn to the star a glint in brand crosses it once.
func TestIslandWaveLayers(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	get := func(a objc.ID, key string) float64 { return objc.Send[float64](a, sel(key)) }
	for _, failed := range []bool{false, true} {
		e := cardsOf(menubar.MotionReport, "a", "b", "c")
		for i := range e.Cards {
			e.Cards[i].Verdict = ownerview.VerdictGo
		}
		e.Passed = 3
		if failed {
			e.Cards[1].Verdict, e.Passed, e.Rejected = ownerview.VerdictNogo, 2, 1
		}
		n := &native{plugins: plugins}
		n.islandLayers(newLayer("CALayer", square(400)), e, islandScreen{band: 37, notch: 185, notchH: 37}, 2, false)
		sc := n.stage.sc
		var lights []float64
		for i, l := range sc.layers {
			a := l.Send(sel("animationForKey:"), str("turn"))
			if get(a, "beginTime") != sc.at(sc.plan.starts[0]) {
				t.Errorf("failed %t: card %d lifts apart from the others", failed, i)
			}
			if end := get(a, "beginTime") + get(a, "duration"); math.Abs(end-sc.at(sc.plan.landed(i, sc.plan.waits[i], failed && i == 1))) > 1e-6 {
				t.Errorf("failed %t: card %d lands at %.3f", failed, i, end-base)
			}
			if subs := l.Send(sel("sublayers")); subs != 0 && objc.Send[uint64](subs, sel("count")) == 1 {
				band := subs.Send(sel("objectAtIndex:"), uint64(0)).Send(sel("sublayers")).Send(sel("objectAtIndex:"), uint64(0))
				lights = append(lights, get(band.Send(sel("animationForKey:"), str("sheen-x")), "beginTime")-base)
			}
		}
		glints := sc.tile.Send(sel("sublayers")) != 0
		if failed {
			if len(lights) != 0 || glints {
				t.Error("a light on a row with a failure")
			}
			continue
		}
		if len(lights) != 3 || !slices.IsSorted(lights) || math.Abs(lights[0]-sc.plan.light.Seconds()) > 1e-6 || !glints || sc.tileArt.to != tileGo {
			t.Errorf("all GO: lights %v, glint %t", lights, glints)
		}
	}
}
