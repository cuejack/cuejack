//go:build darwin

package appkit

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/ebitengine/purego/objc"
)

// drawNow has the images of list that are not there drawn, and waits for them.
func (n *native) drawNow(list []bondImage) {
	if missing := n.bondsMissing(list); len(missing) > 0 {
		done := make(chan bondsDrawn, 1)
		drawBonds(missing, done)
		n.keepBonds(<-done)
	}
}

// openDrawn and followDrawn are islandLayers and followIsland once an
// approval's images are there, as the tick has it.
func (n *native) openDrawn(root objc.ID, e menubar.MotionEvent, s islandScreen, scale float64, reduce bool) islandPlan {
	n.drawNow(islandBonds(e, s, scale, reduce))
	return n.islandLayers(root, e, s, scale, reduce)
}

func (n *native) followDrawn(e menubar.MotionEvent, how string, reduce bool) islandPlan {
	n.drawNow(islandBonds(e, n.stage.s, n.stage.scale, reduce))
	return n.followIsland(e, how, reduce)
}

// blankBonds stands in for drawBonds where nothing shows: an image each, at
// once.
func blankBonds(list []bondImage, done chan<- bondsDrawn) {
	d := bondsDrawn{images: map[string]objc.ID{}}
	for _, b := range list {
		d.images[b.key()] = 1
	}
	done <- d
}

// The drawing of a bond is never on the thread that ticks: with the real tick
// and the real drawing, an approval that opens the island and its answer each
// ask for their images, wait for them and then show them.
func TestBondsAreDrawnOffTheTick(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	thread := func() objc.ID { return cls("NSThread").Send(sel("currentThread")) }
	tick, draws := thread(), make(chan objc.ID, 64)
	onBondDraw = func() { draws <- thread() }
	defer func() { onBondDraw = nil }()
	for name, tasks := range map[string][]string{"one": {"/a"}, "row": {"/a", "/b", "/c"}} {
		n := islandNative(&displays{focus: 1})
		n.look = look{inBar: true}
		n.played = n.gate()
		at := time.Unix(500, 0)
		tellQueue(&n.queue, at, bonds("", "caller", tasks...))
		at = at.Add(mergeWindow)
		// The clock of the ticks stands: only the drawing's end lets it start.
		step := func(want string) motionDecision {
			t.Helper()
			for ; ; time.Sleep(time.Millisecond) {
				if s := n.motionStep(at); s.ok {
					if s.how != want {
						t.Fatalf("%s: %s, want %s", name, s.how, want)
					}
					return s
				}
			}
		}
		asked := func(e menubar.MotionEvent) {
			t.Helper()
			if m := n.bondsMissing(islandBonds(e, testScreens["pill"], 2, false)); len(m) > 0 {
				t.Errorf("%s: %+v were not asked for", name, m)
			}
		}
		s := step(stageOpen)
		asked(s.e)
		n.islandLayers(newLayer("CALayer", square(400)), s.e, testScreens["pill"], 2, false)
		n.play.last = at.Add(n.stage.sc.plan.last)
		at = n.play.last
		tellQueue(&n.queue, at, bonds("caller", "allowed", tasks...))
		caNow = func() float64 { return base + 10 }
		step(stageJoin)
		asked(n.play.event)
		n.followIsland(n.play.event, stageJoin, false)
		if len(draws) == 0 {
			t.Errorf("%s: nothing was drawn", name)
		}
		for len(draws) > 0 {
			if <-draws == tick {
				t.Fatalf("%s: a bond is drawn on the thread that ticks", name)
			}
		}
	}
}

// A drawing that takes too long keeps neither the tick nor the play: the
// approval waits bondDrawMost, then shows its card and its words without the
// bond, and one drawing runs at a time; the next play has what came late.
func TestLateBondsAreLeftOut(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := islandNative(&displays{focus: 1})
	n.look = look{inBar: true}
	n.played = n.gate()
	var lists [][]bondImage
	var out chan<- bondsDrawn
	n.drawBonds = func(list []bondImage, d chan<- bondsDrawn) { lists, out = append(lists, list), d }
	t0 := time.Unix(500, 0)
	tellQueue(&n.queue, t0, bonds("", "rejected", "/a"))
	for at := time.Duration(0); at < bondDrawMost; at += 100 * time.Millisecond {
		if s := n.motionStep(t0.Add(at)); s.ok {
			t.Fatalf("it starts after %v", at)
		}
	}
	s := n.motionStep(t0.Add(bondDrawMost))
	if !s.ok || len(lists) != 1 || !s.undrawn {
		t.Fatalf("starts %t, %d drawings", s.ok, len(lists))
	}
	// Nothing of a bond is on the stage; the card, its fall and its words are.
	n.islandLayers(newLayer("CALayer", square(400)), s.e, testScreens["pill"], 2, false)
	checkScene(t, "late", stageOpen, n)
	bare := below(n.stage.sc.layers[0], func(objc.ID) {})
	if got := n.stage.sc.text; got.l2 != "Rejected by cuejack-orchestrator" {
		t.Errorf("words %+v", got)
	}
	n.play = motionPlay{}
	n.queue.ended(t0.Add(bondDrawMost))
	real := make(chan bondsDrawn, 1)
	drawBonds(lists[0], real)
	out <- <-real
	tellQueue(&n.queue, t0.Add(time.Minute), bonds("", "rejected", "/a-"))
	if s := n.motionStep(t0.Add(time.Minute + mergeWindow)); !s.ok || len(lists) != 1 || s.undrawn {
		t.Errorf("the next play: starts %t, %d drawings", s.ok, len(lists))
	}
	n.islandLayers(newLayer("CALayer", square(400)), s.e, testScreens["pill"], 2, false)
	if full := below(n.stage.sc.layers[0], func(objc.ID) {}); full <= bare+5 {
		t.Errorf("%d layers with the bond, %d without", full, bare)
	}
}

// The wait for drawings belongs to its play and goes with it, and an image that
// cannot be drawn holds up only the plays that need it, once.
func TestBondWaitsAreTheirPlays(t *testing.T) {
	const ms = time.Millisecond
	n := islandNative(&displays{focus: 1})
	n.played = n.gate()
	var out chan<- bondsDrawn
	var asked []bondImage
	n.drawBonds = func(list []bondImage, d chan<- bondsDrawn) { asked, out = list, d }
	t0 := time.Unix(500, 0)
	starts := func(from, to time.Duration) (motionDecision, time.Duration) {
		for at := from; at <= to; at += 50 * ms {
			if s := n.motionStep(t0.Add(at)); s.ok {
				return s, at
			}
		}
		return motionDecision{}, -1
	}
	a, b := boundTasks[0], boundTasks[1]
	tellQueue(&n.queue, t0, bonds("", "caller", a))
	if _, at := starts(0, 1400*ms); at >= 0 {
		t.Fatalf("starts at %v without its images", at)
	}
	// One read ends its approval and brings another: that one's play has a whole
	// wait of its own.
	n.queue.hear(t0.Add(1450*ms), heard(nil, bonds("", "caller", b)))
	s, at := starts(1450*ms, 5000*ms)
	if at != 1450*ms+bondDrawMost || !s.undrawn {
		t.Fatalf("the next play starts at %v (undrawn %v), want a wait of %v", at, s.undrawn, bondDrawMost)
	}
	n.play = motionPlay{}
	n.queue.ended(t0.Add(5 * time.Second))
	// The first task's images fail: its plays go on without them at once, the
	// other one's have theirs.
	d := bondsDrawn{images: map[string]objc.ID{}}
	for _, x := range asked {
		d.images[x.key()] = 0
	}
	out <- d
	n.drawBonds = blankBonds
	for i, c := range []struct {
		id      string
		undrawn bool
	}{{a, true}, {b, false}, {a, true}} {
		from := time.Duration(10*(i+1)) * time.Second
		n.queue.hear(t0.Add(from), nil)
		tellQueue(&n.queue, t0.Add(from), bonds("", "caller", c.id))
		if s, at := starts(from, from+3*time.Second); at != from+mergeWindow || s.undrawn != c.undrawn {
			t.Errorf("play %d starts at %v (undrawn %v), want %v (%v)", i, at, s.undrawn, from+mergeWindow, c.undrawn)
		}
		n.play = motionPlay{}
		n.queue.ended(t0.Add(from + 4*time.Second))
	}
}

// Whatever a row counts, its words fit in the fonts and the layouts they show
// in, whole; and they are one text for a screen reader.
func TestApprovalWordsFitAndAreSpoken(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	for name, s := range testScreens {
		_, _, l := islandShapes(0, s.notch, s.notchH, s.band, false)
		room := l.w - l.lineX - l.countR
		for of := range 1 << 5 {
			for _, each := range []int{1, 2, 12} {
				var cards []menubar.MotionCard
				kinds := 0
				for k, b := range menubar.BondOrder {
					if of>>k&1 == 1 {
						kinds++
						for i := range each {
							cards = append(cards, bonds("", b, fmt.Sprintf("/%s%d", b, i)).Cards...)
						}
					}
				}
				if len(cards) < 2 {
					continue
				}
				text := islandWords(menubar.ApprovalEvent(cards), l)
				counts := text.count
				if kinds > 2 {
					counts = text.l2
				}
				if w := textWidth(counts, islandSubPt, islandSubWeight); counts == "" || strings.Contains(counts, "…") || w > room {
					t.Errorf("%s: %q is %.0f pt in %.0f", name, counts, w, room)
				}
			}
		}
	}
	view := newObject("NSView")
	defer view.Send(sel("release"))
	speak(view, "Botein · Command, Waits for Alpha")
	if !objc.Send[bool](view, sel("isAccessibilityElement")) || goString(view.Send(sel("accessibilityValue"))) != "Botein · Command, Waits for Alpha" || goString(view.Send(sel("accessibilityRole"))) != "AXStaticText" {
		t.Error("the view does not say its words")
	}
}

// The images asked for are those that a card shows, for every change of a
// bond: no layer of it stays without its picture.
func TestBondImagesCoverEachChange(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	all := []menubar.Bond{"", "caller", "owner", "allowed", "rejected", "ended"}
	for _, was := range all[:3] {
		for _, to := range all[1:] {
			for _, reduce := range []bool{false, true} {
				card := menubar.MotionCard{Task: "/a", Was: was, Bond: to}
				c := extent{18, 24}
				list := bondImagesOf(card, c, 2, reduce)
				fresh := &native{bondKits: n.bondKits}
				n.drawNow(list)
				// Only what was asked for is there.
				fresh.bondKits = n.bondKits
				for _, b := range list {
					fresh.bonds.get(b.key(), func() objc.ID { return cfKept(n.bondPicture(b)) })
				}
				group := newLayer("CALayer", rect{Size: size{W: c.W, H: c.H}})
				b := fresh.bindCard(group, 0, card, c, 2.5, 2, 14, 100, reduce)
				if (b.kit != nil) != (len(list) > 0) {
					t.Errorf("%q to %q reduce %t: a bond %t, %d images", was, to, reduce, b.kit != nil, len(list))
				}
				if b.kit == nil {
					continue
				}
				var strands func(l objc.ID)
				strands = func(l objc.ID) {
					subs := l.Send(sel("sublayers"))
					n := objc.Send[uint64](subs, sel("count"))
					for i := range n {
						strands(subs.Send(sel("objectAtIndex:"), i))
					}
					if n == 0 && l.Send(sel("contents")) == 0 {
						t.Errorf("%q to %q reduce %t: a strand has no picture", was, to, reduce)
					}
				}
				strands(b.under)
				strands(b.over)
			}
		}
	}
}

// cfKept is img with one more reference.
func cfKept(img objc.ID) objc.ID {
	cfRetain(img)
	return img
}

// Approvals go through the island's one buffer: the answer to the one card
// that shows changes its bond in the open island, another task's waits as a
// play; in a row they join; what was allowed before its bond showed plays
// once, bound and let go; an answer after the island has closed opens it again.
func TestIslandApprovalsBuffer(t *testing.T) {
	const s = time.Second
	type at = map[time.Duration][]menubar.MotionEvent
	for name, c := range map[string]struct {
		in   at
		want []string
	}{
		"answered while it shows": {at{0: {bonds("", "caller", "/a")}, 2 * s: {bonds("caller", "allowed", "/a")}}, []string{"open approval+1@400", "join approval+1@2000"}},
		"another task's":          {at{0: {bonds("", "caller", "/a")}, 2 * s: {bonds("", "caller", "/b")}}, []string{"open approval+1@400", "next approval+1@2400"}},
		"both at once": {at{0: {bonds("", "caller", "/a")}, 2 * s: {bonds("", "caller", "/b"), bonds("caller", "owner", "/a")}},
			[]string{"open approval+1@400", "join approval+1@2000", "next approval+1@4000"}},
		"a row": {at{0: {bonds("", "caller", "/a", "/b")}, 2 * s: {bonds("caller", "rejected", "/a"), bonds("", "caller", "/c")}},
			[]string{"open approval+2@400", "join approval+2@2000"}},
		"allowed in the buffer": {at{0: {cardsOf(menubar.MotionReport, "r")}, 500 * time.Millisecond: {bonds("", "caller", "/a")}, time.Second: {bonds("caller", "allowed", "/a")}},
			[]string{"open report+1@400", "next approval+1@2400"}},
		"answered later": {at{0: {bonds("", "caller", "/a")}, 10 * s: {bonds("caller", "allowed", "/a")}}, []string{"open approval+1@400", "open approval+1@10400"}},
	} {
		if got := bufferRun(t, "island", time.Second, c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A quick allow that joins the rejection of another approval of its task: the
// card that was dragged down is there again while the briar binds it. Only the
// release starts later.
func TestQuickAllowShowsItsBinding(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	for _, s := range followCases()["bond-quick-again"] {
		if s.how == stageOpen {
			n.openDrawn(newLayer("CALayer", square(400)), s.e, testScreens["pill"], 2, false)
		} else {
			n.followDrawn(s.e, s.how, false)
		}
	}
	sc, fades := n.stage.sc, 0
	badge := sc.layers[0].Send(sel("sublayers")).Send(sel("lastObject"))
	for _, m := range spansOf(sc.layers[0]) {
		if m.path == "opacity" && (m.layer == sc.layers[0] || m.layer == badge) {
			if fades++; m.begin != sc.start {
				t.Errorf("the card or its badge comes %.3f s after the play's start", m.begin-sc.start)
			}
		}
	}
	if fades != 2 {
		t.Errorf("%d fades, want the card's and its badge's", fades)
	}
}

// Beside a drawn item in Strip an approval plays nowhere and does not wait
// for the item to go; the other plays go on.
func TestStripDropsApprovals(t *testing.T) {
	n := islandNative(&displays{focus: 1})
	n.model.Settings.MenuBarMotion = "strip"
	n.look = look{inBar: true}
	n.played = n.gate()
	now := time.Unix(500, 0)
	tellQueue(&n.queue, now, bonds("", "caller", "/a"), cardsOf(menubar.MotionDeal, "d"))
	s := n.motionStep(now)
	if len(n.queue.pending) != 1 || n.queue.pending[0].Kind != menubar.MotionDeal || len(s.notes) != 1 || s.notes[0].outcome != outDrop || s.notes[0].reason != "strip" {
		t.Errorf("%+v waits, notes %+v", n.queue.pending, s.notes)
	}
}

// The real tick with the item drawn and time that passes inside it, as for
// the other plays: a bond comes, turns to the owner and is answered, on one card
// and in a row, each change at the first moment the tick takes it and not a
// nanosecond before; by then everything on the stage has ended, and the end is
// no guess. The mark has no motion of its own.
func TestTickApprovalsCutNothing(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	kits := &native{plugins: plugins}
	for _, cards := range [][]string{{"/task_a"}, {"/task_a", "/task_b", "/task_c"}} {
		for _, end := range []menubar.Bond{menubar.BondAllowed, menubar.BondRejected, menubar.BondEnded} {
			for _, reduce := range []bool{false, true} {
				for _, shape := range []string{"notch", "pill"} {
					label := fmt.Sprintf("%d cards %s reduce %t %s", len(cards), end, reduce, shape)
					at, step := time.Duration(0), time.Duration(0)
					t0 := time.Unix(500, 0)
					caNow = func() float64 { at += step; return base + at.Seconds() }
					clock := func() tickClock { return tickClock{t0.Add(at), base + at.Seconds()} }
					n := islandNative(&displays{focus: 1})
					n.bonds, n.bondKits, n.cards = kits.bonds, kits.bondKits, kits.cards
					n.look = look{inBar: true, reduce: reduce}
					n.played = n.gate()
					n.buildMark()
					e := bonds("", "caller", cards...)
					n.openDrawn(newLayer("CALayer", square(400)), e, testScreens[shape], 2, reduce)
					checkScene(t, label+" bind", stageOpen, n)
					n.play = motionPlay{kind: e.Kind, route: routeIsland, dest: n.where(), event: e}
					n.play.last = t0.Add(n.stage.sc.plan.last)
					for i, next := range []menubar.MotionEvent{bonds("caller", "owner", cards...), bonds("owner", end, cards...)} {
						tellQueue(&n.queue, t0.Add(at), next)
						shown, _ := n.queue.joined(n.play.event)
						n.drawNow(islandBonds(shown, n.where().screen, 2, reduce))
						old := n.stage.sc
						at = n.play.last.Sub(t0) - 1
						n.motionTick(clock())
						if n.stage.sc != old {
							t.Fatalf("%s: change %d comes before the end", label, i)
						}
						at++
						for _, m := range spansOf(n.stage.top) {
							if m.end > clock().layer+1e-6 {
								t.Errorf("%s: change %d cuts %v by %.3f s", label, i, m, m.end-clock().layer)
							}
						}
						n.destOf = func() islandDest { at += 40 * time.Millisecond; return islandDest{display: 1, known: true} }
						step = time.Millisecond
						n.motionTick(clock())
						step = 0
						n.destOf = (&displays{focus: 1}).where
						if n.stage.sc == old {
							t.Fatalf("%s: change %d does not come at the end", label, i)
						}
						checkScene(t, fmt.Sprintf("%s change %d", label, i), stageJoin, n)
					}
					if spans := spansOf(n.mark.root); len(spans) != 0 {
						t.Errorf("%s: the mark plays %v", label, spans)
					}
					kits.bonds, kits.bondKits, kits.cards = n.bonds, n.bondKits, n.cards
				}
			}
		}
	}
}

// below counts l and the layers under it, masks too, and calls each.
func below(l objc.ID, each func(objc.ID)) int {
	n := 1
	each(l)
	if m := l.Send(sel("mask")); m != 0 {
		n += below(m, each)
	}
	subs := l.Send(sel("sublayers"))
	for i := range objc.Send[uint64](subs, sel("count")) {
		n += below(subs.Send(sel("objectAtIndex:"), i), each)
	}
	return n
}

// imageBytes is the memory of a CGImage's pixels.
func imageBytes(img objc.ID) int {
	rep := cls("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithCGImage:"), img)
	defer rep.Send(sel("release"))
	return int(objc.Send[int64](rep, sel("bytesPerRow")) * objc.Send[int64](rep, sel("pixelsHigh")))
}

// What a row of six bound cards costs: its layers and its images are bounded,
// a second play of the same tasks draws no image, and no layer that holds
// others is scaled in z (Core Animation then draws what it holds at one pixel
// a point). CUEJACK_ISLAND_FRAMES=DIR writes the numbers to DIR/bond-cost.txt.
func TestBondCostIsBounded(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	cost := ""
	six := []string{"/a0", "/a1", "/a2", "/a3", "/a4", "/a5"}
	play := func(was, to menubar.Bond) (layers int, drew, took time.Duration) {
		root, e := newLayer("CALayer", square(400)), bonds(was, to, six...)
		began := time.Now()
		n.drawNow(islandBonds(e, testScreens["notch"], 2, false))
		drew, began = time.Since(began), time.Now()
		n.islandLayers(root, e, testScreens["notch"], 2, false)
		took = time.Since(began)
		for _, group := range n.stage.sc.layers {
			layers += below(group, func(l objc.ID) {
				keys := l.Send(sel("animationKeys"))
				for i := range objc.Send[uint64](keys, sel("count")) {
					if k := goString(keys.Send(sel("objectAtIndex:"), i)); strings.HasSuffix(k, "transform.scale") {
						t.Errorf("a layer is scaled in z")
					}
				}
			})
		}
		return layers, drew, took
	}
	bytes := func() (n0 int) {
		for _, e := range n.bonds.images {
			img := e.Value.(cached).image
			n0 += imageBytes(img)
		}
		return n0
	}
	for _, c := range []struct{ was, to menubar.Bond }{{"", "caller"}, {"caller", "owner"}, {"caller", "allowed"}, {"caller", "rejected"}, {"", "allowed"}} {
		layers, drew, took := play(c.was, c.to)
		images := n.bonds.size()
		again, _, warm := play(c.was, c.to)
		cost += fmt.Sprintf("%s to %s: %d layers, drawn off the tick in %v, set up in %v, again in %v; %d bond images, %d KB\n", c.was, c.to, layers, drew.Round(time.Millisecond), took.Round(time.Millisecond), warm.Round(time.Millisecond), images, bytes()/1024)
		if layers > 300 || again != layers || n.bonds.size() != images {
			t.Errorf("%s to %s: %d layers, then %d; %d images, then %d", c.was, c.to, layers, again, images, n.bonds.size())
		}
	}
	if dir := os.Getenv("CUEJACK_ISLAND_FRAMES"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "bond-cost.txt"), []byte(cost), 0o600); err != nil {
			t.Error(err)
		}
	}
	if b := bytes(); b > 4<<20 {
		t.Errorf("%d bytes of images", b)
	}
}
