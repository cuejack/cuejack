//go:build darwin

package appkit

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/ebitengine/purego/objc"
)

// The ear's shape: the notch with a part out of its right side that has room
// for each digit, or the capsule in the place of the plays; its content lies
// in it, and every play covers it whole.
func TestEarShape(t *testing.T) {
	for name, s := range testScreens {
		closed := s.home(earLook{})
		before := closed.bodyW
		for _, needs := range []int{1, 9, 10, 123} {
			e := earLook{needs, true}
			g := s.home(e)
			hand, count, middle := s.earPlaces(e, g)
			left, right := g.cx-g.bodyW/2, g.cx+g.bodyW/2
			end := count + float64(len(e.count()))*earDigit
			if name == "notch" {
				if left-(closed.cx-closed.bodyW/2) > .01 || left-(closed.cx-closed.bodyW/2) < -.01 || g.h != closed.h || g.top != 0 || hand < closed.cx+closed.bodyW/2+4 {
					t.Errorf("%s %d: %+v out of %+v, hand at %.1f", name, needs, g, closed, hand)
				}
				if needs == 1 && (g.bodyW-before-earW > .01 || g.bodyW-before-earW < -.01) {
					t.Errorf("the ear is %.1f wide", g.bodyW-before)
				}
			} else if g.cx != closed.cx || g.top != closed.top || (hand+end)/2-g.cx > .01 || g.cx-(hand+end)/2 > .01 {
				t.Errorf("%s %d: %+v, content from %.1f to %.1f", name, needs, g, hand, end)
			}
			if right-end < earLead || hand < left || middle != g.top+g.h/2 || right > islandWindowW {
				t.Errorf("%s %d: the content %.1f to %.1f in %.1f to %.1f", name, needs, hand, end, left, right)
			}
			_, open, _ := islandShapes(islandWindowW/2, s.notch, s.notchH, s.band, true)
			if needs < 100 && (left < open.cx-open.bodyW/2 || right > open.cx+open.bodyW/2 || g.top != open.top || g.h > open.h) {
				t.Errorf("%s %d: a play does not cover the ear", name, needs)
			}
			if len(islandPath(g)) != len(islandPath(open)) {
				t.Errorf("%s: the ear's outline has other steps than a play's", name)
			}
		}
	}
}

// What the island says of an owner's question and an unknown end: who, what in
// the shared view's words, the task's title; never what is asked.
func TestNeedWords(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	for name, want := range map[string]string{"Botein": "Botein · asks a question", "checker-2": "checker-2 · status unknown"} {
		text := islandWords(needsOf(name), islandOne)
		if text.line() != want || text.l2 != "Fix the release notes" || text.l1[1].tone != toneNeed {
			t.Errorf("%+v, want %q", text, want)
		}
	}
	if text := islandWords(needsOf("Botein", "checker-2"), islandWide); text.line() != "2 need you" || text.l2 != "Botein, checker-2" {
		t.Errorf("a row: %+v", text)
	}
	for e, want := range map[earLook]string{{1, true}: "1 needs you", {12, true}: "12 need you", {2, false}: "2 need you, not updated"} {
		if got := e.spoken(); got != want {
			t.Errorf("the ear says %q, want %q", got, want)
		}
	}
}

// A need has its play in Island mode only.
func TestNeedRoute(t *testing.T) {
	for _, visible := range []bool{false, true} {
		for mode, want := range map[string]string{task.MenuBarMotionIsland: routeIsland, task.MenuBarMotionStrip: routeNone, task.MenuBarMotionOff: routeNone} {
			if got := (motionGate{mode: mode, visible: visible}).route(menubar.MotionNeed); got != want {
				t.Errorf("%s, visible %v: %q, want %q", mode, visible, got, want)
			}
		}
	}
}

// earRun drives the whole tick over real layers off screen.
type earRun struct {
	t       *testing.T
	n       *native
	ds      *earDisplays
	base    float64
	at      time.Duration
	roots   map[islandScreen]objc.ID
	log     []string
	checked int
}

// earDisplays are a notch display (1) and one without (2).
type earDisplays struct {
	focus uint32
	full  map[uint32]bool
}

func (d *earDisplays) where() islandDest {
	s := testScreens["notch"]
	if d.focus == 2 {
		s = testScreens["pill"]
	}
	s.display = d.focus
	return islandDest{display: d.focus, screen: s, full: d.full[d.focus], known: true}
}

func newEarRun(t *testing.T, base float64) *earRun {
	r := &earRun{t: t, ds: &earDisplays{focus: 1, full: map[uint32]bool{}}, base: base, roots: map[islandScreen]objc.ID{}}
	r.n = islandNative(&displays{focus: 1})
	r.n.destOf, r.n.look.reduce, r.n.drawBonds = r.ds.where, false, blankBonds
	r.n.sentinelOf = sentinelsOf(r.ds.full)
	r.n.rootOf = func(s islandScreen) (objc.ID, float64) {
		if r.roots[s] == 0 {
			r.roots[s] = newLayer("CALayer", square(400))
		}
		return r.roots[s], 2
	}
	r.n.logLine = func(s string) { r.log = append(r.log, fmt.Sprintf("%v %s", r.at, s)) }
	r.n.played = r.n.gate()
	return r
}

func (r *earRun) tick() {
	r.at += 100 * time.Millisecond
	clock := r.base + r.at.Seconds()
	caNow = func() float64 { return clock }
	r.n.motionTick(tickClock{time.Unix(500, 0).Add(r.at), clock})
}

func (r *earRun) run(d time.Duration) {
	for end := r.at + d; r.at < end; {
		r.tick()
	}
}

// says is what a screen reader finds: the play's words, and the ear's button.
func (r *earRun) says() string { return r.n.said + r.n.spot.ear.spoken() }

func (r *earRun) fail(format string, a ...any) {
	r.t.Helper()
	r.t.Fatalf("at %v: %s\n%s", r.at, fmt.Sprintf(format, a...), strings.Join(r.log[max(0, len(r.log)-20):], "\n"))
}

// stands checks that the island at rest is want's ear, one shape and nothing
// else, or that there is no island.
func (r *earRun) stands(want earLook) {
	r.t.Helper()
	st := r.n.stage
	if !want.on() {
		if r.n.spot.ear.on() {
			r.fail("a click without an ear: %+v", r.n.spot)
		}
		if st != nil {
			r.fail("the island stays: ear %+v", st.ear)
		}
		return
	}
	if st == nil || st.ear != want || st.sc != nil {
		r.fail("stage %+v, want the ear %+v", st, want)
	}
	count := func(l objc.ID) uint64 { return uint64(l.Send(sel("sublayers")).Send(sel("count"))) }
	if st.rest != st.s.home(want) || count(st.root) != 1 || count(st.content) != 1 {
		r.fail("at rest: %+v, %d stages, %d contents", st.rest, count(st.root), count(st.content))
	}
	if r.n.spot != (earSpot{st.s, want}) || r.n.said != "" {
		r.fail("the click is on %+v, and the island says %q", r.n.spot, r.n.said)
	}
	now := caNow()
	for _, m := range spansOf(st.top) {
		if m.end > now+1e-6 {
			r.fail("the ear moves at rest: %v", m)
		}
	}
	r.checked++
}

// The ear and what is around them: the ear comes, stays, is
// covered by a play and comes back, changes in place, goes dashed without a
// fresh read, and settles away; answered during a play the island goes to the
// notch.
func TestEarStaysUntilNothingWaits(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	for _, reduce := range []bool{false, true} {
		for display := uint32(1); display <= 2; display++ {
			r := newEarRun(t, base)
			r.n.look.reduce, r.ds.focus = reduce, display
			one := earLook{1, true}
			r.run(time.Second)
			r.stands(earLook{})
			// The need's play comes first, and leaves to the ear.
			r.n.withEar(one)
			tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), needsOf("Botein"))
			r.tick()
			if r.n.stage != nil {
				r.fail("the ear comes before the need's play")
			}
			r.run(time.Second)
			if r.n.play.kind != menubar.MotionNeed {
				r.fail("no play: %+v", r.n.play)
			}
			for r.n.play.until.IsZero() {
				r.tick()
			}
			if !r.n.stage.ear.on() || !reduce && r.n.stage.rest != r.n.stage.s.home(one) {
				r.fail("the play leaves to %+v", r.n.stage.rest)
			}
			r.run(2 * time.Second)
			r.stands(one)
			first := r.n.stage
			r.run(time.Minute)
			r.stands(one)
			if r.n.stage != first {
				r.fail("the ear at rest was drawn again")
			}
			// The count and the evidence change in place.
			for _, e := range []earLook{{2, true}, {12, true}, {12, false}, {9, false}, {9, true}, one} {
				r.n.withEar(e)
				r.run(1500 * time.Millisecond)
				r.stands(e)
				if r.n.stage != first {
					r.fail("%+v took the ear away", e)
				}
			}
			// A play covers the ear; it comes back.
			tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), cardsOf(menubar.MotionDeal, "a"))
			r.run(1500 * time.Millisecond)
			if r.n.stage.sc == nil || r.n.stage.ear.on() {
				r.fail("no play over the ear")
			}
			checkScene(t, "over the ear", stageOpen, r.n)
			r.run(8 * time.Second)
			r.stands(one)
			// Answered during a play.
			tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), cardsOf(menubar.MotionDeal, "b"))
			r.run(1500 * time.Millisecond)
			r.n.withEar(earLook{})
			for r.n.play.until.IsZero() {
				r.tick()
			}
			if r.n.stage.ear.on() || r.n.stage.rest != r.n.stage.s.home(earLook{}) && !reduce {
				r.fail("answered during a play, it goes to %+v", r.n.stage.rest)
			}
			r.run(time.Second)
			r.stands(earLook{})
			// Back, without a play; the last need gone, it settles away.
			r.n.withEar(one)
			r.run(1500 * time.Millisecond)
			r.stands(one)
			r.n.withEar(earLook{})
			r.run(time.Second)
			r.stands(earLook{})
			if r.n.play.kind != "" {
				r.fail("the ear's end plays")
			}
		}
	}
}

// Whatever comes in whatever order, reads, plays, the popover, the modes, the
// displays and Reduce Motion: with no play and all calm the island is the ear
// that the newest read asks for, on the display with the focus, and with needs
// it is never gone.
func TestEarFollowsTheNewestRead(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	checked := 0
	for seed := range uint64(12) {
		rnd := rand.New(rand.NewPCG(seed, 23))
		r := newEarRun(t, base)
		want := earLook{}
		for step := range 40 {
			for range 1 + rnd.IntN(3) {
				switch rnd.IntN(10) {
				case 0, 1, 2:
					want = earLook{rnd.IntN(13), rnd.IntN(3) > 0}
					if want.needs == 0 {
						want = earLook{}
					}
					mode := r.n.model.Settings.MenuBarMotion
					r.n.withEar(want)
					r.n.model.Settings.MenuBarMotion = mode
				case 3, 4, 5:
					e := cardsOf([]string{menubar.MotionDeal, menubar.MotionReport}[rnd.IntN(2)], fmt.Sprint(step))
					if rnd.IntN(3) == 0 {
						e = needsOf("Botein")
					}
					tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), e)
				case 6:
					r.n.open.Store(!r.n.open.Load())
				case 7:
					r.ds.focus = 3 - r.ds.focus
				case 8:
					r.n.look.reduce = !r.n.look.reduce
				case 9:
					r.n.model.Settings.MenuBarMotion = []string{"island", "island", "strip", "off"}[rnd.IntN(4)]
				}
				for range rnd.IntN(12) {
					r.tick()
				}
			}
			if rnd.IntN(2) == 0 {
				continue
			}
			for r.n.play.kind != "" || len(r.n.queue.pending) > 0 {
				r.tick()
			}
			r.run(2500 * time.Millisecond)
			rest := want
			if r.n.model.Settings.MenuBarMotion != "island" {
				rest = earLook{}
			}
			r.stands(rest)
			if rest.on() && !r.n.open.Load() && r.n.stage.s != r.ds.where().screen {
				r.fail("the ear is on another display")
			}
		}
		checked += r.checked
	}
	if checked < 60 {
		t.Errorf("only %d ears at rest", checked)
	}
}

// On a covered display (a full-screen app, the screen saver) no ear comes; one
// that stands goes at once and is back after it as the newest read says, and a
// play that waited or ran is not played. One on another display stays.
func TestEarAndFullScreen(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	r := newEarRun(t, base)
	r.ds.full[1] = true
	r.n.withEar(earLook{1, true})
	r.run(3 * time.Second)
	r.stands(earLook{})
	r.ds.full[1] = false
	r.run(3 * time.Second)
	r.stands(earLook{1, true})
	first := r.n.stage
	r.ds.full[2], r.ds.focus = true, 2
	r.run(3 * time.Second)
	if r.n.stage != first {
		r.fail("the ear moved to a full-screen display")
	}
	// The focus is elsewhere, and the screen saver covers every display.
	r.ds.full[1] = true
	r.tick()
	r.stands(earLook{})
	r.n.withEar(earLook{3, true})
	tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), cardsOf(menubar.MotionDeal, "a"))
	r.run(3 * time.Second)
	r.stands(earLook{})
	clear(r.ds.full)
	r.run(1500 * time.Millisecond) // it looks once a second
	r.stands(earLook{3, true})
	if r.n.stage.s.display != 2 || r.n.play.kind != "" {
		r.fail("after the screen saver: display %d, play %q", r.n.stage.s.display, r.n.play.kind)
	}
	// It starts during a play, and while the ear still comes or goes.
	tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), cardsOf(menubar.MotionDeal, "b"))
	r.run(1500 * time.Millisecond)
	if r.n.stage.sc == nil {
		r.fail("no play")
	}
	for _, needs := range []int{0, 1, 0} {
		r.ds.full[2] = true
		r.tick()
		r.stands(earLook{})
		if r.says() != "" {
			r.fail("it says %q", r.says())
		}
		clear(r.ds.full)
		if needs > 0 {
			r.n.withEar(earLook{needs, true})
		} else {
			r.n.withEar(earLook{})
		}
		r.tick()
	}
}

// How an ear comes: a wanted ear that a cover hid fades back; every other one
// is new and grows out of the notch, also when a read in between wanted none.
func TestEarComesBackAsItWent(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	one, two := earLook{1, true}, earLook{2, true}
	cover := func(r *earRun) { r.ds.full[1] = true; r.tick() }
	deal := func(r *earRun) {
		tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), cardsOf(menubar.MotionDeal, "a"))
	}
	stood := func(r *earRun) { r.n.withEar(one); r.run(2 * time.Second); r.stands(one) }
	for name, c := range map[string]struct {
		before func(*earRun)
		want   string
	}{
		"the first need":  {func(r *earRun) { r.n.withEar(two) }, "spring"},
		"hidden":          {func(r *earRun) { stood(r); cover(r); r.n.withEar(two) }, "fade"},
		"hidden for long": {func(r *earRun) { stood(r); cover(r); r.run(time.Minute); r.n.withEar(two) }, "fade"},
		"answered while hidden": {func(r *earRun) {
			stood(r)
			cover(r)
			r.n.withEar(earLook{})
			r.tick()
			r.n.withEar(two)
		}, "spring"},
		"it settled": {func(r *earRun) {
			stood(r)
			r.n.withEar(earLook{})
			r.tick()
			r.n.withEar(two) // read before the cover, while the old ear goes
			cover(r)
		}, "spring"},
		"a play over it is cut": {func(r *earRun) {
			stood(r)
			deal(r)
			r.run(1500 * time.Millisecond)
			cover(r)
			r.n.withEar(two)
		}, "fade"},
		"answered after a play is cut": {func(r *earRun) {
			stood(r)
			deal(r)
			r.run(1500 * time.Millisecond)
			cover(r)
			r.n.withEar(earLook{})
			r.tick()
			r.n.withEar(two)
		}, "spring"},
		"answered as a play is cut": {func(r *earRun) {
			stood(r)
			deal(r)
			r.run(1500 * time.Millisecond)
			r.n.withEar(earLook{})
			cover(r)
			r.n.withEar(two)
		}, "spring"},
		"answered as it is hidden": {func(r *earRun) {
			stood(r)
			r.n.withEar(earLook{})
			cover(r)
			r.n.withEar(two)
		}, "spring"},
		"answered before a play": {func(r *earRun) {
			stood(r)
			cover(r)
			r.ds.full[1] = false
			r.n.withEar(earLook{})
			deal(r)
			for r.n.play.until.IsZero() {
				r.tick()
			}
			r.n.withEar(two)
		}, "spring"},
	} {
		r := newEarRun(t, base)
		c.before(r)
		r.ds.full[1] = false
		for end := r.at + 5*time.Second; r.n.stage == nil || !r.n.stage.ear.on(); r.tick() {
			if r.at > end {
				r.fail("%s: no ear", name)
			}
		}
		how := ""
		if r.n.stage.shape.Send(sel("animationForKey:"), str("open")) != 0 {
			how += "spring"
		}
		if r.n.stage.top.Send(sel("animationForKey:"), str("ear")) != 0 {
			how += "fade"
		}
		if how != c.want {
			t.Errorf("%s: it comes by %q, want %q", name, how, c.want)
		}
		r.run(1500 * time.Millisecond)
		r.stands(two)
	}
}

// needRun is an earRun whose reads are an office's.
type needRun struct {
	*earRun
	o     office
	names *harness.Registry
}

func newNeedRun(t *testing.T, base float64, tasks ...string) *needRun {
	names, err := harness.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	r := &needRun{earRun: newEarRun(t, base), o: office{tasks: tasks}, names: names}
	r.read("whole")
	return r
}

// asks has each of tasks ask the owner.
func (r *needRun) asks(tasks ...string) {
	for _, id := range tasks {
		r.o.queries = append(r.o.queries, query{"q" + id, id, "", true})
	}
}

// read is a read of the office, whole, cut or failed, as the loop takes it.
func (r *needRun) read(how string) {
	n := r.n
	m := menubar.Shape(r.names, r.o.status(how != "cut"))
	m.SettingsRead, m.Settings = true, n.model.Settings
	if how == "failed" {
		m = n.model
		m.StatusRead, m.Stale = false, true
	}
	now := time.Unix(500, 0).Add(r.at)
	n.queue.add(now, n.watch.Next(m)...)
	n.queue.hearNeeds(now, n.watch.Needs)
	n.model = m
}

// row is the words of the next need play that comes within d, "" for none.
func (r *needRun) row(d time.Duration) string {
	before := r.n.play.event.Tasks
	for end := r.at + d; r.at < end; {
		r.tick()
		if p := r.n.play; p.kind == menubar.MotionNeed && !slices.Equal(p.event.Tasks, before) {
			t := r.n.stage.sc.text
			return fmt.Sprintf("%s, %s, %d cards", t.line(), t.l2, len(r.n.stage.sc.e.Cards))
		}
	}
	return ""
}

// A need play that waited behind others is built when its turn comes, from the
// newest read: nothing of a need that was answered, of a read that was cut or
// failed, or of the six cards that an older read would have shown.
func TestNeedsAreReadWhenTheirTurnComes(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	for name, c := range map[string]struct {
		asked, left []string
		read, want  string
	}{
		"unchanged": {[]string{"a"}, []string{"a"}, "whole", "Execa · asks a question, , 1 cards"},
		"answered":  {[]string{"a"}, nil, "whole", ""},
		"cut":       {[]string{"a"}, nil, "cut", ""},
		"failed":    {[]string{"a"}, nil, "failed", ""},
		"past six":  {[]string{"a", "b", "c", "d", "e", "f", "g"}, []string{"g"}, "whole", "Execg · asks a question, , 1 cards"},
	} {
		r := newNeedRun(t, base, "a", "b", "c", "d", "e", "f", "g")
		now := time.Unix(500, 0)
		r.n.queue.add(now, cardsOf(menubar.MotionDeal, "h", "i", "j"), cardsOf(menubar.MotionReport, "r", "s"), cardsOf(menubar.MotionCancel, "n", "o"))
		r.asks(c.asked...)
		r.read("whole")
		r.run(4 * time.Second)
		if r.n.play.kind == menubar.MotionNeed {
			t.Fatalf("%s: it did not wait", name)
		}
		r.o.queries = nil
		r.asks(c.left...)
		r.read(c.read)
		if got := r.row(20 * time.Second); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A row of needs takes no joins: what comes meanwhile has its own play after it.
func TestNeedRowTakesNoJoins(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	r := newNeedRun(t, base, "a", "b", "c")
	r.asks("a", "b")
	r.read("whole")
	if got := r.row(3 * time.Second); got != "2 need you, Execa, Execb, 2 cards" {
		t.Fatalf("the first row: %q", got)
	}
	r.o.queries = r.o.queries[1:]
	r.asks("c")
	r.read("whole")
	if got := r.row(10 * time.Second); got != "Execc · asks a question, , 1 cards" {
		t.Errorf("after it: %q", got)
	}
	r.run(8 * time.Second)
	r.stands(earLook{2, true})
}

// A resting ear goes on leaving Island mode, whatever plays in the strip or
// waits for it.
func TestEarGoesWithTheMode(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	for _, mode := range []string{"strip", "off"} {
		for _, busy := range []bool{false, true} {
			r := newEarRun(t, base)
			r.n.look.inBar = true
			r.n.withEar(earLook{1, true})
			r.run(2 * time.Second)
			r.stands(earLook{1, true})
			r.n.model.Settings.MenuBarMotion = mode
			if busy {
				tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), cardsOf(menubar.MotionDeal, "a"), cardsOf(menubar.MotionReport, "b"))
			}
			r.run(1200 * time.Millisecond)
			r.stands(earLook{})
			if busy && mode == "strip" && r.n.play.route != routeStrip {
				t.Errorf("no strip play: %+v", r.n.play)
			}
		}
	}
}

// A play that is cut gives its place to the ear only when no other play waits;
// the ear has its own words then, not the play's.
func TestEarAfterACutPlay(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	for cause, cut := range map[string]func(*needRun){
		"popover": func(r *needRun) { r.n.open.Store(true) },
		"focus":   func(r *needRun) { r.ds.focus = 2 },
		"reduce":  func(r *needRun) { r.n.look.reduce = true },
		"none":    func(*needRun) {},
	} {
		r := newNeedRun(t, base, "a", "b")
		r.asks("a")
		r.read("whole")
		if r.row(2*time.Second) == "" {
			t.Fatal("no play")
		}
		cut(r)
		r.o.queries = nil
		r.asks("b")
		r.read("whole")
		r.tick()
		waits := len(r.n.queue.pending) > 0
		if ear := r.n.stage != nil && r.n.stage.ear.on(); ear != (cause == "popover") || waits == ear {
			t.Errorf("%s: an ear %v, a play waits %v", cause, ear, waits)
		}
		if cause == "popover" && r.says() != "1 needs you" {
			t.Errorf("the ear says %q", r.says())
		}
		r.run(time.Second)
		r.n.open.Store(false)
		r.run(12 * time.Second)
		r.stands(earLook{1, true})
		if r.says() != "1 needs you" {
			t.Errorf("%s: at rest it says %q", cause, r.says())
		}
	}
}

// The capsule settles in its place, whether it came by itself or a play left it.
func TestCapsuleSettlesInPlace(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	s := testScreens["pill"]
	for _, played := range []bool{false, true} {
		for _, reduce := range []bool{false, true} {
			n := &native{plugins: plugins}
			n.look.reduce = reduce
			root := newLayer("CALayer", square(400))
			n.earStage(root, s, 2, earLook{1, true}, earStands)
			if played {
				n.stage = nil
				n.openDrawn(root, needsOf("A"), s, 2, reduce)
				n.leaveIsland(base + 3)
				n.endIsland(true)
			}
			st := n.stage
			b, at, pos := objc.Send[rect](st.top, sel("bounds")).Size, objc.Send[point](st.top, sel("anchorPoint")), objc.Send[point](st.top, sel("position"))
			y := at.Y * b.H
			if objc.Send[bool](st.top, sel("isGeometryFlipped")) {
				y = b.H - y
			}
			if d := y - (st.rest.top + st.rest.h/2); d > .01 || d < -.01 || at.X*b.W != st.rest.cx || pos.X != at.X*b.W || pos.Y != at.Y*b.H {
				t.Errorf("played %v, reduce %v: it scales about %.1f, %.1f, the capsule is %+v", played, reduce, at.X*b.W, y, st.rest)
			}
		}
	}
}

// A need play that is let go by is logged with its source and its tasks, as one
// that plays.
func TestDroppedNeedsAreLogged(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	for how, set := range map[string]func(*needRun){
		"outcome=drop reason=strip":   func(r *needRun) { r.n.model.Settings.MenuBarMotion = "strip" },
		"outcome=drop reason=full":    func(r *needRun) { r.ds.full[1] = true },
		"outcome=drop reason=popover": func(r *needRun) { r.n.open.Store(true) },
		"outcome=dispatch":            func(*needRun) {},
	} {
		r := newNeedRun(t, base, "a")
		r.asks("a", "a") // two questions of one task
		r.o.queries[1].id = "again"
		r.read("whole")
		set(r)
		r.run(time.Second)
		if len(r.log) != 1 || !strings.Contains(r.log[0], "kind=need count=1 source=local") || !strings.HasSuffix(r.log[0], how) {
			t.Errorf("%s: %q", how, r.log)
		}
	}
}
