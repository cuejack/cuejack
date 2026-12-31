//go:build darwin

package appkit

import (
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/ebitengine/purego/objc"
)

// A closed popover's page gets each model that shows something else, at once,
// and none that says the same; an open one gets every one. What the page got
// besides, and a page that loaded, ask for the next model.
func TestClosedPageGetsWhatChanged(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := islandNative(&displays{focus: 1})
	f := newFakeScreen(t, n)
	m := menubar.Model{Icon: "idle", Online: true, StatusRead: true, Status: service.Status{Revision: "a"}}
	read := func(what string, want bool) {
		t.Helper()
		m.LastRead += "."
		f.scripts = nil
		n.model = m
		n.render(m, false)
		if got := strings.Contains(strings.Join(f.scripts, ""), "cuejackUpdate("); got != want {
			t.Errorf("%s: a model %v, want %v", what, got, want)
		}
	}
	read("the first", true)
	read("the same", false)
	m.Status.Revision = "b"
	read("another status", true)
	read("the same again", false)
	f.delegate.Send(sel("userContentController:didReceiveScriptMessage:"), objc.ID(0), pageMessage(t, `{"action":"ready"}`, true))
	read("a page that has loaded", true)
	n.evaluate("window.cuejackError('no')")
	read("after an error", true)
	read("without one", false)
	n.toggle()
	read("open", true)
	read("open, the same", true)
	f.closed()
	read("closed", true)
	read("closed, the same", false)
}

// The event loop rests only when no pass has work, and never past its next look
// at the screen.
func TestLoopRestsOnlyWithNothingToDo(t *testing.T) {
	now := time.Unix(500, 0)
	for name, set := range map[string]func(*native){
		"the popover is open":      func(n *native) { n.open.Store(true) },
		"the guide shows":          func(n *native) { n.guide.grant = "screen" },
		"a play runs":              func(n *native) { n.play.kind = menubar.MotionDeal },
		"a play waits":             func(n *native) { n.queue.pending = make([]menubar.MotionEvent, 1) },
		"the ear changes":          func(n *native) { n.earBusy = now.Add(1) },
		"the popover opens itself": func(n *native) { n.opens, n.model.Start = true, &menubar.StartView{} },
	} {
		n := &native{iconRefresh: iconRefresh{next: now.Add(time.Second)}}
		if got := n.rest(now); got != time.Second {
			t.Errorf("at rest it waits %v", got)
		}
		if set(n); n.rest(now) != tickWait {
			t.Errorf("%s: it waits %v", name, n.rest(now))
		}
		n = &native{iconRefresh: iconRefresh{next: now.Add(300 * time.Millisecond)}}
		if got := n.rest(now); got != 300*time.Millisecond {
			t.Errorf("0.3 s before the look it waits %v", got)
		}
	}
}

// An ear follows the focus to another display within 1.1 s, as without the rest,
// also when something wakes the loop right before it looks.
func TestRestingEarFollowsTheFocus(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	r := newEarRun(t, base)
	r.n.withEar(earLook{1, true})
	r.run(2 * time.Second)
	now := func() time.Time { return time.Unix(500, 0).Add(r.at) }
	for looked := r.n.earPlaced; r.n.earPlaced.Equal(looked); {
		r.tick()
	}
	r.ds.focus = 2
	from, woken := r.at, false
	for r.n.stage.s.display != 2 {
		r.n.iconRefresh.next = now().Add(time.Second)
		wait := r.n.rest(now())
		if at := from + 900*time.Millisecond; !woken && r.at+wait > at {
			wait, woken = at-r.at, true
		}
		if r.at += wait - 100*time.Millisecond; r.at-from > 3*time.Second {
			t.Fatal("the ear does not come")
		}
		r.tick()
	}
	if took := r.at - from; !woken || took > 1100*time.Millisecond {
		t.Errorf("the ear moved after %v, woken %v", took, woken)
	}
}
