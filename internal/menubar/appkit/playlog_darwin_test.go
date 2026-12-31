//go:build darwin

package appkit

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
)

// The play log: one line for each dispatch, drop and early
// end, from the tick's decision, in its order; a play whose time is over
// ends without a line. The investigation's example is the popover's drop.
func TestPlayLogFromTheDecision(t *testing.T) {
	t0 := time.Unix(500, 0)
	three := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 3, Peer: true, Tasks: []string{"p/a", "p/b", "p/c"}, Cards: []menubar.MotionCard{{Task: "p/a"}, {Task: "p/b"}, {Task: "p/c"}}}
	report := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 1, Local: true, Tasks: []string{"/r"}, Cards: []menubar.MotionCard{{Task: "/r"}}}
	logs := map[*native][]string{}
	lines := func(n *native) []string { return logs[n] }
	fresh := func(mode string, l look) (*native, *displays) {
		ds := &displays{focus: 1, full: map[uint32]bool{}}
		n := islandNative(ds)
		n.model.Settings.MenuBarMotion = mode
		n.look = l
		n.logLine = func(s string) { logs[n] = append(logs[n], s) }
		return n, ds
	}

	// The popover is open: the deal drops before the destination is read.
	n, _ := fresh("island", look{inBar: true})
	n.open.Store(true)
	n.queue.add(t0, three)
	n.motionTick(tickClock{now: t0})
	if got := lines(n); len(got) != 1 || got[0] != "menubar: play kind=deal count=3 source=peer mode=island item=visible occluded=false popover=true reduce=false route=none dest=unchecked outcome=drop reason=popover" {
		t.Fatalf("popover: %q", got)
	}

	// Off: nothing plays, and no drop is logged.
	n, _ = fresh("off", look{inBar: true})
	n.queue.add(t0, three)
	n.motionTick(tickClock{now: t0})
	if got := lines(n); len(got) != 0 || len(n.queue.pending) != 0 {
		t.Fatalf("off: %q, pending %d", got, len(n.queue.pending))
	}

	// A dispatch (Strip under Reduce Motion: the mark's fade, no window
	// here), then the play ends early when its display goes full screen,
	// and the deal pending beside it drops: end first, then the drop.
	n, ds := fresh("strip", look{inBar: true, reduce: true})
	n.queue.add(t0, three)
	n.motionTick(tickClock{now: t0.Add(400 * time.Millisecond)})
	n.queue.add(t0.Add(500*time.Millisecond), report)
	ds.full[1] = true
	n.motionTick(tickClock{now: t0.Add(600 * time.Millisecond)})
	want := []string{
		"menubar: play kind=deal count=3 source=peer mode=strip item=visible occluded=false popover=false reduce=true route=mark dest=open display=1 frame=(0,0,0,0) window=0 outcome=dispatch",
		"menubar: play kind=deal count=3 source=peer mode=strip item=visible occluded=false popover=false reduce=true route=mark dest=full display=1 outcome=end reason=full",
		"menubar: play kind=report count=1 source=local mode=strip item=visible occluded=false popover=false reduce=true route=mark dest=full display=1 outcome=drop reason=full",
	}
	if got := lines(n); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("dispatch, end, drop:\n%s", strings.Join(got, "\n"))
	}

	// A play whose time is over ends without a line; a mode change ends
	// the next one early.
	n, _ = fresh("island", look{reduce: true})
	n.played = n.gate()
	n.queue.playing = true
	n.play = motionPlay{until: t0.Add(time.Second), kind: menubar.MotionDeal, route: routeIsland, dest: islandDest{display: 1, known: true}, event: three}
	n.motionTick(tickClock{now: t0.Add(2 * time.Second)})
	if got := lines(n); len(got) != 0 || n.queue.playing {
		t.Fatalf("over: %q, playing %t", got, n.queue.playing)
	}
	n.queue.playing = true
	n.play = motionPlay{until: t0.Add(10 * time.Second), kind: menubar.MotionDeal, route: routeIsland, dest: islandDest{display: 1, known: true}, event: three}
	n.model.Settings.MenuBarMotion = "strip"
	n.motionTick(tickClock{now: t0.Add(3 * time.Second)})
	if got := lines(n); len(got) != 1 || !strings.HasSuffix(got[0], " mode=strip item=parked occluded=false popover=false reduce=true route=island dest=open display=1 outcome=end reason=mode") {
		t.Fatalf("mode change: %q", got)
	}
}

// A dispatch line carries the display, the island's shape, the window's
// frame and number and the sentinel's state; the watch's hold carries
// its reason and the rows it held back. No names, no task text.
func TestPlayLogLine(t *testing.T) {
	g := motionGate{mode: "island", occluded: true}
	e := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 1, Local: true, Peer: true, Callers: []menubar.MotionCaller{{Name: "secret-name"}}, Tasks: []string{"/t"}}
	p := noteOf(e, g, outDispatch, "")
	p.route, p.checked = routeIsland, true
	p.d = islandDest{display: 69733632, known: true, sentinel: "visible", screen: islandScreen{notch: 185}}
	p.window, p.frame = 2551, rect{Origin: point{X: 1130, Y: 1338.5}, Size: size{W: 300, H: 102}}
	if got := p.line(); got != "menubar: play kind=deal count=1 source=both mode=island item=parked occluded=true popover=false reduce=false route=island dest=open display=69733632 sentinel=visible shape=notch frame=(1130,1338.5,300,102) window=2551 outcome=dispatch" {
		t.Fatalf("dispatch: %q", got)
	}
	p.d.screen.notch = 0
	if !strings.Contains(p.line(), " shape=pill ") {
		t.Fatalf("pill: %q", p.line())
	}
	if got := holdNote(menubar.MotionHold{Peer: true, Reason: "return", Rows: 3}).line(); got != "menubar: play kind=deal count=3 source=peer outcome=hold reason=return" {
		t.Fatalf("hold: %q", got)
	}
}

// blocked is a log sink whose writes never return before the test ends.
type blocked chan struct{}

func (b blocked) Write(p []byte) (int, error) { <-b; return len(p), nil }

// The event loop keeps running while the log's sink is stalled: 2,000
// ticks that each drop a play (the popover is open) give their lines to
// the play log and go on before any time passes.
func TestPlayLogDoesNotStallTheLoop(t *testing.T) { synctest.Test(t, playLogDoesNotStallTheLoop) }

func playLogDoesNotStallTheLoop(t *testing.T) {
	sink := make(blocked)
	l := menubar.NewLineLog(sink, menubar.LineLogQueue, time.Now)
	n := islandNative(&displays{focus: 1})
	n.look = look{inBar: true}
	n.open.Store(true)
	n.logLine = l.Line
	t0 := time.Unix(500, 0)
	began := time.Now()
	for i := range 2000 {
		n.queue.add(t0, oneDeal)
		n.motionTick(tickClock{now: t0.Add(time.Duration(i) * time.Millisecond)})
	}
	if d := time.Since(began); d != 0 {
		t.Errorf("the ticks waited %v for the stalled log", d)
	}
	close(sink)
	l.Close(time.Second)
}

// The early end comes before the drops of the same tick on every path:
// a Strip deal plays with a report pending, the item is parked and its
// display goes full screen: the deal ends (its route changed), then the
// report drops (the destination is full screen).
func TestPlayLogEndBeforeTheDrops(t *testing.T) {
	t0 := time.Unix(500, 0)
	var got []string
	ds := &displays{focus: 1, full: map[uint32]bool{}}
	n := islandNative(ds)
	n.model.Settings.MenuBarMotion = "strip"
	n.look = look{inBar: true}
	n.logLine = func(s string) { got = append(got, s) }
	n.played = n.gate()
	n.queue.playing = true
	deal := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 1, Local: true, Tasks: []string{"/d"}, Cards: []menubar.MotionCard{{Task: "/d"}}}
	report := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 1, Local: true, Tasks: []string{"/r"}, Cards: []menubar.MotionCard{{Task: "/r"}}}
	n.play = motionPlay{until: t0.Add(10 * time.Second), kind: menubar.MotionDeal, route: routeStrip, strip: true, dest: islandDest{display: 1, known: true}, event: deal}
	n.queue.add(t0, report)
	n.look = look{}
	ds.full[1] = true
	s := n.motionStep(t0.Add(time.Second))
	for _, p := range s.notes {
		got = append(got, p.line())
	}
	want := []string{
		"menubar: play kind=deal count=1 source=local mode=strip item=parked occluded=false popover=false reduce=false route=strip dest=full display=1 outcome=end reason=route",
		"menubar: play kind=report count=1 source=local mode=strip item=parked occluded=false popover=false reduce=false route=island dest=full display=1 outcome=drop reason=full",
	}
	if !s.end || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("end %t:\n%s", s.end, strings.Join(got, "\n"))
	}
}
