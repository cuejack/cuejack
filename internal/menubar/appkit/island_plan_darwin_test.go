//go:build darwin

package appkit

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"weak"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/ebitengine/purego/objc"
)

// motionSpan is one property's animation on one layer: from begin to end on
// the layer clock; held before begin or after end by its fill.
type motionSpan struct {
	layer         objc.ID
	key, path     string
	begin, end    float64
	before, after bool
}

func (m motionSpan) String() string {
	return fmt.Sprintf("%s %s on %x [%.3f %.3f]", m.key, m.path, uintptr(m.layer), m.begin, m.end)
}

// spansOf are all the animations on l and below it, a group's by property.
func spansOf(l objc.ID) []motionSpan {
	each := func(a objc.ID, f func(objc.ID)) {
		for i := range objc.Send[uint64](a, sel("count")) {
			f(a.Send(sel("objectAtIndex:"), i))
		}
	}
	var out []motionSpan
	each(l.Send(sel("animationKeys")), func(key objc.ID) {
		a := l.Send(sel("animationForKey:"), key)
		begin, fill := objc.Send[float64](a, sel("beginTime")), goString(a.Send(sel("fillMode")))
		if begin == 0 {
			begin = caNow()
		}
		m := motionSpan{layer: l, key: goString(key), begin: begin, end: begin + objc.Send[float64](a, sel("duration"))}
		m.before = fill == "backwards" || fill == "both"
		m.after = (fill == "forwards" || fill == "both") && !objc.Send[bool](a, sel("isRemovedOnCompletion"))
		if objc.Send[bool](a, sel("respondsToSelector:"), sel("animations")) {
			each(a.Send(sel("animations")), func(x objc.ID) {
				m.path = goString(x.Send(sel("keyPath")))
				out = append(out, m)
			})
			return
		}
		m.path = goString(a.Send(sel("keyPath")))
		out = append(out, m)
	})
	each(l.Send(sel("sublayers")), func(x objc.ID) { out = append(out, spansOf(x)...) })
	if mask := l.Send(sel("mask")); mask != 0 {
		out = append(out, spansOf(mask)...)
	}
	return out
}

// checkScene checks the scene that has just come on the stage, on its real
// layers, against its one timeline: everything it shows ends by plan.last,
// something ends right then (the value is no guess; a join may only change
// its places and words, for which its plan takes islandPack), and nothing of its
// leave is there; and no animation's fill hides another one while
// that runs.
func checkScene(t *testing.T, name, how string, n *native) {
	t.Helper()
	const eps = 1e-6
	sc := n.stage.sc
	last := sc.at(sc.plan.last)
	spans := spansOf(n.stage.top)
	end := 0.
	for _, m := range spans {
		end = max(end, m.end)
		if m.end > last+eps {
			t.Errorf("%s: %v ends %.3f s after the plan's end", name, m, m.end-last)
		}
	}
	if last-end > eps && (how != stageJoin || sc.plan.last > islandPack) {
		t.Errorf("%s: everything has ended %.3f s before the plan's end", name, last-end)
	}
	type property struct {
		layer objc.ID
		path  string
	}
	of := map[property][]motionSpan{}
	for _, m := range spans {
		if m.path == "transform.scale" && objc.Send[uint64](m.layer.Send(sel("sublayers")), sel("count")) > 0 {
			t.Errorf("%s: %v scales z: what the layer holds is drawn at one pixel a point", name, m)
		}
		k := property{m.layer, m.path}
		of[k] = append(of[k], m)
	}
	for _, same := range of {
		for _, a := range same {
			for _, b := range same {
				if (a.before && a.begin > b.begin+eps) || (a.after && a.end < b.end-eps) {
					t.Errorf("%s: the fill of %v hides %v", name, a, b)
				}
			}
		}
	}
	if sc.prev != nil || sc.before != nil || sc.after != nil {
		t.Errorf("%s: the scene keeps its set-up", name)
	}
}

var testScreens = map[string]islandScreen{"notch": {band: 37, notch: 185, notchH: 37}, "pill": {band: 30}}

// Every kind of play, one card and rows, on a notch and as the pill, with
// and without Reduce Motion, keeps to its plan (checkScene).
func TestIslandPlanKnowsItsEnd(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	cases := frameCases()
	// A row of six hands, whose light runs longer than the glint, and a deal
	// and an all-GO row past six cards.
	wide := cases["row-go"]
	wide.Cards, wide.Tasks, wide.Count, wide.Passed = nil, nil, 9, 9
	for i := range 6 {
		wide.Tasks = append(wide.Tasks, fmt.Sprint(i))
		wide.Cards = append(wide.Cards, menubar.MotionCard{Harness: "codex", Task: fmt.Sprint(i), Swarm: fmt.Sprint(i), Verdict: ownerview.VerdictGo})
	}
	cases["row-hands"] = wide
	many := cases["row-deal"]
	many.Count = 40
	cases["row-many"] = many
	waiting := cases["row-start"]
	waiting.Held = []menubar.MotionCard{{Harness: "codex", Task: "w", Queued: true}, {Harness: "codex", Task: "h"}}
	cases["row-packs"] = waiting
	for name, e := range cases {
		for shape, s := range testScreens {
			for _, reduce := range []bool{false, true} {
				n := &native{plugins: plugins}
				n.openDrawn(newLayer("CALayer", square(400)), e, s, 2, reduce)
				checkScene(t, fmt.Sprintf("%s %s reduce %t", name, shape, reduce), stageOpen, n)
			}
		}
	}
}

// Plays that follow and join each other in one open island, each at the
// first moment it may: the scene before has ended whole (but for its leave,
// which begins with the new one), and the new one keeps to its own plan.
func TestIslandScenesBeginAtTheEnd(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	for name, steps := range followCases() {
		for shape, s := range testScreens {
			n := &native{plugins: plugins}
			now := base
			caNow = func() float64 { return now }
			for i, st := range steps {
				label := fmt.Sprintf("%s %s step %d", name, shape, i)
				if i == 0 {
					n.openDrawn(newLayer("CALayer", square(400)), st.e, s, 2, st.reduce)
				} else {
					old := n.stage.sc
					now = old.at(old.plan.last)
					for _, m := range spansOf(n.stage.top) {
						if m.end > now+1e-6 {
							t.Errorf("%s: cuts %v", label, m)
						}
					}
					n.followDrawn(st.e, st.how, st.reduce)
				}
				if n.stage.sc.reduce != st.reduce {
					t.Errorf("%s: plays with Reduce Motion %t", label, !st.reduce)
				}
				checkScene(t, label, st.how, n)
			}
		}
	}
}

// stageRun drives the tick's decision over real scenes off screen, a tick
// each 100 ms, the layers set up 20 ms after it.
type stageRun struct {
	t    *testing.T
	n    *native
	base float64
	at   time.Duration
	got  []string
	seen func()
}

func (r *stageRun) until(end time.Duration, arrivals map[time.Duration][]menubar.MotionEvent) {
	r.t.Helper()
	n, t0 := r.n, time.Unix(500, 0)
	for ; r.at < end; r.at += 100 * time.Millisecond {
		now := t0.Add(r.at)
		clock := r.base + r.at.Seconds()
		caNow = func() float64 { return clock }
		tellQueue(&n.queue, now, arrivals[r.at]...)
		s := n.motionStep(now)
		if s.end {
			n.play, n.stage = motionPlay{}, nil
			n.queue.ended(now)
		}
		if s.leave {
			n.play.until = now.Add(n.leaveIsland(clock))
		}
		if !s.ok {
			continue
		}
		if s.how != stageOpen {
			for _, m := range spansOf(n.stage.top) {
				if m.end > clock+1e-6 {
					r.t.Errorf("at %v %s %s cuts %v", r.at, s.how, s.e.Kind, m)
				}
			}
		}
		caNow = func() float64 { return clock + .02 }
		if s.how == stageOpen {
			n.openDrawn(newLayer("CALayer", square(400)), s.e, testScreens["notch"], 2, s.g.reduce)
		} else {
			n.followDrawn(n.play.event, s.how, s.g.reduce)
		}
		n.play.last = tickClock{now, clock}.wall(n.stage.sc.start).Add(n.stage.sc.plan.last)
		checkScene(r.t, fmt.Sprintf("at %v", r.at), s.how, n)
		r.got = append(r.got, s.how+" "+s.e.Kind)
		if r.seen != nil {
			r.seen()
		}
	}
}

func newStageRun(t *testing.T, base float64, reduce bool) *stageRun {
	n := islandNative(&displays{focus: 1})
	n.look.reduce = reduce
	n.played = n.gate()
	return &stageRun{t: t, n: n, base: base}
}

// What waits comes on at the first tick that may take it and cuts nothing:
// not the star's glint of an all-GO row, not a cancel's sparks, not the
// second fade of a change under Reduce Motion.
func TestIslandWaitingJoinCutsNothing(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	type at = map[time.Duration][]menubar.MotionEvent
	const s = time.Second
	passed := func(tasks ...string) menubar.MotionEvent {
		e := cardsOf(menubar.MotionReport, tasks...)
		for i := range e.Cards {
			e.Cards[i].Verdict = ownerview.VerdictGo
		}
		e.Passed = len(tasks)
		return e
	}
	for name, c := range map[string]struct {
		reduce bool
		in     at
		want   []string
	}{
		"all GO":  {false, at{0: {passed("a", "b")}, s: {passed("c")}}, []string{"open report", "join report"}},
		"cancels": {false, at{0: {cardsOf(menubar.MotionCancel, "a", "b", "c")}, s: {cardsOf(menubar.MotionCancel, "d")}}, []string{"open cancel", "join cancel"}},
		// The row that follows is joined while it still fades in.
		"reduced": {true, at{0: {cardsOf(menubar.MotionDeal, "a")}, s: {cardsOf(menubar.MotionReport, "b", "c")}, 1700 * time.Millisecond: {cardsOf(menubar.MotionReport, "d")}},
			[]string{"open deal", "next report", "join report"}},
	} {
		r := newStageRun(t, base, c.reduce)
		r.until(12*s, c.in)
		if !slices.Equal(r.got, c.want) {
			t.Errorf("%s: %q, want %q", name, r.got, c.want)
		}
	}
}

// Under Reduce Motion a row that others join fades in as the old one fades
// out; when the setting goes off while the island is open, the content that
// shows leaves by its fade, the next play moves, and the island closes by
// its springs.
func TestIslandReduceMotionGoesOff(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	has := func(l objc.ID, key string) bool { return l.Send(sel("animationForKey:"), str(key)) != 0 }
	r := newStageRun(t, base, true)
	n := r.n
	type at = map[time.Duration][]menubar.MotionEvent
	r.until(500*time.Millisecond, at{0: {cardsOf(menubar.MotionReport, "a", "b")}})
	old := n.stage.sc
	r.until(1000*time.Millisecond, at{500 * time.Millisecond: {cardsOf(menubar.MotionReport, "c")}})
	joined := n.stage.sc
	if joined == old || !has(joined.sharp, "in") || !has(old.sharp, "out") || old.sharp.Send(sel("superlayer")) == 0 {
		t.Fatal("a reduced join does not fade")
	}
	n.look.reduce = false
	r.until(3*time.Second, at{1000 * time.Millisecond: {cardsOf(menubar.MotionDeal, "d", "e")}})
	st, sc := n.stage, n.stage.sc
	if !slices.Equal(r.got, []string{"open report", "join report", "next deal"}) || sc.reduce {
		t.Fatalf("%q, reduced %t", r.got, sc.reduce)
	}
	if !has(joined.sharp, "out") || has(joined.sharp, "out-o") {
		t.Error("the reduced content does not leave by its fade")
	}
	if !has(sc.layers[0], "deal-p") || !has(sc.sharp, "in-o") {
		t.Error("the play after it does not move")
	}
	r.until(8*time.Second, nil)
	if !has(st.shape, "close") || has(st.top, "out") || n.stage != nil {
		t.Error("the island only fades, or stays")
	}
}

// Cards that keep joining one row (a stress: one each second, each at once
// joined) keep nothing of the rows before: one scene, and the layers of one.
// All of them play, and what comes then plays after.
func TestIslandJoinsKeepOneScene(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	r := newStageRun(t, base, false)
	var scenes []weak.Pointer[islandScene]
	most := 0
	r.seen = func() {
		scenes = append(scenes, weak.Make(r.n.stage.sc))
		most = max(most, len(spansOf(r.n.stage.top)))
	}
	in := map[time.Duration][]menubar.MotionEvent{0: {cardsOf(menubar.MotionDeal, "a", "b")}}
	const joins = 40
	for i := range joins {
		at := time.Duration(i+1) * time.Second
		in[at] = append(in[at], cardsOf(menubar.MotionDeal, fmt.Sprint(i)))
	}
	r.until((joins+1)*time.Second, in)
	if e := r.n.play.event; e.Count != joins+2 || len(e.Tasks) != joins+2 {
		t.Fatalf("%d cards, %d tasks", e.Count, len(e.Tasks))
	}
	runtime.GC()
	runtime.GC()
	kept := 0
	for _, w := range scenes {
		if w.Value() != nil {
			kept++
		}
	}
	if len(scenes) != joins+1 || kept != 1 {
		t.Errorf("%d of %d scenes kept", kept, len(scenes))
	}
	if most > 120 {
		t.Errorf("%d animations on the stage", most)
	}
	r.until((joins+20)*time.Second, map[time.Duration][]menubar.MotionEvent{(joins + 1) * time.Second: {cardsOf(menubar.MotionReport, "r")}})
	if last := r.got[len(r.got)-1]; last != "next report" || len(r.n.queue.pending) != 0 || r.n.stage != nil {
		t.Errorf("the report that waited: %q, %d pending", last, len(r.n.queue.pending))
	}
}

// The real tick, with the item drawn, so that the mark plays too, and time
// that passes inside it: while it reads the display (every other tick only)
// and at each read of the layer clock. A second join comes at the first
// moment the tick takes it, not a nanosecond before, and by then everything
// on the stage and on the mark has ended.
func TestTickJoinsCutNothing(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	deal, report, cancel, start := menubar.MotionDeal, menubar.MotionReport, menubar.MotionCancel, menubar.MotionStart
	six := []string{"1", "2", "3", "4", "5", "6"}
	for _, kind := range []string{deal, report, cancel, start} {
		for name, first := range map[string][]string{"room": six[:2], "full": six} {
			for _, swarm := range []bool{false, true} {
				for _, reduce := range []bool{false, true} {
					for _, slow := range []int{0, 1} { // which tick is slow
						label := fmt.Sprintf("%s %s swarm %t reduce %t slow %d", kind, name, swarm, reduce, slow)
						at, step := time.Duration(0), time.Duration(0)
						t0 := time.Unix(500, 0)
						caNow = func() float64 { at += step; return base + at.Seconds() }
						clock := func() tickClock { return tickClock{t0.Add(at), base + at.Seconds()} }
						event := func(tasks ...string) menubar.MotionEvent {
							e := cardsOf(kind, tasks...)
							if swarm {
								e.Swarms = []string{"/p"}
								for i := range e.Cards {
									e.Cards[i].Swarm = "/p"
								}
							}
							return e
						}
						n := islandNative(&displays{focus: 1})
						n.look = look{inBar: true, reduce: reduce}
						n.played = n.gate()
						n.buildMark()
						e := event(first...)
						n.openDrawn(newLayer("CALayer", square(400)), e, testScreens["notch"], 2, reduce)
						n.play = motionPlay{kind: kind, route: routeIsland, dest: n.where(), event: e}
						n.play.last = t0.Add(n.stage.sc.plan.last)
						for i := range 2 {
							at = n.play.last.Sub(t0)
							n.queue.add(t0.Add(at), event(fmt.Sprint("join", i)))
							n.destOf = func() islandDest {
								if i == slow {
									at += 40 * time.Millisecond
								}
								return islandDest{display: 1, known: true}
							}
							old := n.stage.sc
							step = time.Millisecond
							n.motionTick(clock())
							step = 0
							if n.stage.sc == old {
								t.Fatalf("%s: join %d does not come at the end", label, i)
							}
							n.destOf = (&displays{focus: 1}).where
							// The next one waits: it does not come before the end.
							n.queue.add(t0.Add(at), event("early"))
							sc := n.stage.sc
							at = n.play.last.Sub(t0) - 1
							n.motionTick(clock())
							n.queue.drop(nil)
							if n.stage.sc != sc {
								t.Fatalf("%s: a join before the end of join %d", label, i)
							}
							at++
							end := 0.
							for tree, root := range map[string]objc.ID{"stage": n.stage.top, "mark": n.mark.root} {
								spans := spansOf(root)
								if len(spans) == 0 {
									t.Errorf("%s: nothing plays on the %s", label, tree)
								}
								for _, m := range spans {
									end = max(end, m.end)
									if m.end > clock().layer+1e-6 {
										t.Errorf("%s: after join %d a join cuts %v on the %s by %.3f s", label, i, m, tree, m.end-clock().layer)
									}
								}
							}
							if sc.plan.last > islandPack && clock().layer-end > 1e-6 {
								t.Errorf("%s: join %d ends %.3f s before the plan's end", label, i, clock().layer-end)
							}
						}
					}
				}
			}
		}
	}
}

// The mark's one-shot is the same whatever played before it: in the open
// island no end comes between two plays, so each starts from the still
// mark (a burnt ghost would keep its mask and hide the next deal's card).
func TestMarkEventsStartFromTheStillMark(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	swarm := cardsOf(menubar.MotionDeal, "s")
	swarm.Swarms = []string{"/p"}
	plays := map[string]menubar.MotionEvent{"swarm": swarm}
	for _, k := range []string{menubar.MotionDeal, menubar.MotionReport, menubar.MotionCancel, menubar.MotionStart} {
		plays[k] = cardsOf(k, "a")
	}
	look := func(reduce bool, es ...menubar.MotionEvent) string {
		n := &native{plugins: plugins}
		n.buildMark()
		for _, e := range es {
			n.markEvent(e, reduce)
		}
		m := &n.mark
		var out []string
		for i, l := range []objc.ID{m.lift, m.turn, m.body, m.ghost1, m.ghost2, m.fan[0], m.fan[1], m.fan[2], m.fill, m.star} {
			keys := l.Send(sel("animationKeys"))
			var names []string
			for k := range objc.Send[uint64](keys, sel("count")) {
				names = append(names, goString(keys.Send(sel("objectAtIndex:"), k)))
			}
			slices.Sort(names)
			out = append(out, fmt.Sprint(i, names, l.Send(sel("mask")) != 0))
		}
		return strings.Join(out, " ")
	}
	for first, a := range plays {
		for then, b := range plays {
			for _, reduce := range []bool{false, true} {
				if got, want := look(reduce, a, b), look(reduce, b); got != want {
					t.Errorf("%s after %s (reduce %t): %s, alone %s", then, first, reduce, got, want)
				}
			}
		}
	}
}

// One motion hands over to the next at one moment, with no gap that would
// show the end early and no overlap: the opening spring to a failure's
// growth, a failed card's turn to its rise.
func TestIslandFailureHandsOver(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	span := func(l objc.ID, key string) motionSpan {
		for _, m := range spansOf(l) {
			if m.layer == l && m.key == key && (key != "turn" || m.path == "transform.translation.y") {
				return m
			}
		}
		t.Fatalf("no %s", key)
		return motionSpan{}
	}
	for _, name := range []string{"row-nogo-first", "row-6", "row-failed"} {
		n := &native{plugins: plugins}
		n.openDrawn(newLayer("CALayer", square(400)), frameCases()[name], testScreens["notch"], 2, false)
		sc := n.stage.sc
		for _, l := range []objc.ID{n.stage.shape, n.stage.mask} {
			opening, grow := span(l, "open"), span(l, "grow")
			if !opening.before || opening.begin != sc.start || math.Abs(opening.end-grow.begin) > 1e-6 || math.Abs(grow.begin-sc.at(sc.plan.flare)) > 1e-6 || grow.before {
				t.Errorf("%s: %v (held before %t), then %v (held before %t)", name, opening, opening.before, grow, grow.before)
			}
		}
		for i, c := range sc.cards {
			if !c.Failed() {
				continue
			}
			turn, rise := span(sc.layers[i], "turn"), span(sc.layers[i], "flare-y")
			if math.Abs(turn.end-rise.begin) > 1e-6 || rise.before || rise.end <= sc.at(sc.plan.flare) {
				t.Errorf("%s card %d: %v, then %v (held before %t)", name, i, turn, rise, rise.before)
			}
		}
	}
}

// The words of a row on its layers: until the wave ends the line says how
// many reported; the counts come in as the tile turns (without a turn, when
// the last card has landed), at the same left edge. Under Reduce Motion the
// counts alone stand there.
func TestIslandRowWordsComeWithTheTile(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	child := func(l objc.ID, name string) objc.ID {
		subs := l.Send(sel("sublayers"))
		for i := range objc.Send[uint64](subs, sel("count")) {
			x := subs.Send(sel("objectAtIndex:"), i)
			if v := x.Send(sel("name")); v != 0 && goString(v) == name {
				return x
			}
		}
		return 0
	}
	for _, reduce := range []bool{false, true} {
		n := &native{plugins: plugins}
		n.openDrawn(newLayer("CALayer", square(400)), frameCases()["row-6"], testScreens["notch"], 2, reduce)
		sc := n.stage.sc
		head := child(sc.sharp, "head")
		early := child(head, "untold")
		if sc.text.line() != "4 GO · 2 NOGO" || (early != 0) == reduce {
			t.Fatalf("reduce %t: %q, untold %t", reduce, sc.text.line(), early != 0)
		}
		if reduce {
			continue
		}
		word := early.Send(sel("sublayers")).Send(sel("objectAtIndex:"), uint64(0))
		if got := goString(word.Send(sel("string"))); got != "6 reported" || objc.Send[rect](word, sel("frame")).Origin.X != sc.l.lineX {
			t.Fatalf("untold %q", got)
		}
		out := spansOf(early)[0]
		if math.Abs(out.begin-sc.at(sc.plan.tileTurn)) > 1e-6 || !out.before || !out.after || objc.Send[float32](early, sel("opacity")) != 0 {
			t.Errorf("the untold line leaves at %v", out)
		}
		counts := 0
		for _, m := range spansOf(head) {
			if m.key == "word" && m.layer != early {
				counts++
				if math.Abs(m.begin-out.end) > 1e-6 || !m.before {
					t.Errorf("a count comes in at %v, the untold line leaves at %v", m, out)
				}
			}
		}
		if counts != len(sc.text.l1) {
			t.Errorf("%d of %d parts come in", counts, len(sc.text.l1))
		}
	}
	// A NOGO joins a row of GOs: "4 GO" stands still from one row to the
	// next and through the wave; only what comes after it changes.
	steps := followCases()["go-joined"]
	m := &native{plugins: plugins}
	m.openDrawn(newLayer("CALayer", square(400)), steps[0].e, testScreens["notch"], 2, false)
	m.followDrawn(steps[1].e, steps[1].how, false)
	head := child(m.stage.sc.sharp, "head")
	for _, l := range []objc.ID{head, child(head, "untold")} {
		subs := l.Send(sel("sublayers"))
		for i := range objc.Send[uint64](subs, sel("count")) {
			x := subs.Send(sel("objectAtIndex:"), i)
			if !objc.Send[bool](x, sel("respondsToSelector:"), sel("string")) {
				continue
			}
			s, moves := goString(x.Send(sel("string"))), len(spansOf(x)) > 0
			if moves != (s != "4 GO") {
				t.Errorf("a join: %q changes %t", s, moves)
			}
		}
	}
	// A GO and a report without a verdict: the tile keeps the mark.
	e := cardsOf(menubar.MotionReport, "a", "b")
	e.Cards[0].Verdict, e.Passed = ownerview.VerdictGo, 1
	n := &native{plugins: plugins}
	n.openDrawn(newLayer("CALayer", square(400)), e, testScreens["notch"], 2, false)
	if p := n.stage.sc.plan; p.tileTurn != 0 || p.word != p.landed(1, p.waits[1], false)+islandWordOut {
		t.Errorf("without a turn the counts come at %v", p.word)
	}
}

// A cancel joins a row of ash: the cards burnt before keep their outlines
// and the specks of their embers, each at its place.
func TestIslandJoinKeepsTheAsh(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	specks := func(sc *islandScene) (at []point) {
		subs := sc.sharp.Send(sel("sublayers"))
		for i := range objc.Send[uint64](subs, sel("count")) {
			l := subs.Send(sel("objectAtIndex:"), i)
			if v := l.Send(sel("name")); v != 0 && goString(v) == "speck" && len(spansOf(l)) == 0 {
				at = append(at, objc.Send[point](l, sel("position")))
			}
		}
		return at
	}
	steps := followCases()["cancel-joins"]
	n := &native{plugins: plugins}
	n.openDrawn(newLayer("CALayer", square(400)), steps[0].e, testScreens["notch"], 2, false)
	var want []point
	first := n.stage.sc
	for i := range first.cards {
		for _, em := range embersOf(i) {
			_, end := first.emberWay(em, point{X: first.l.rowX + first.places[i].x, Y: first.l.rowY + first.places[i].y})
			want = append(want, end)
		}
	}
	for range 2 { // a second join finds them still
		n.followDrawn(steps[1].e, stageJoin, false)
		if got := specks(n.stage.sc); len(want) != 8 || len(got) < 8 || !slices.Equal(got[:8], want) {
			t.Fatalf("specks at %v, want %v", got, want)
		}
	}
}
