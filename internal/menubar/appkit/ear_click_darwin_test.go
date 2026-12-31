//go:build darwin

package appkit

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/ebitengine/purego/objc"
)

// The ear's window is drawn on the ear's shape and nowhere else: not on the
// notch, nor in the corners. It lies on the ear on the screen.
func TestEarClickShape(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	for name, s := range testScreens {
		s.frame = rect{Origin: point{X: 1000, Y: 500}, Size: size{W: 1500, H: 900}}
		s.notchX = 1657.5
		for _, needs := range []int{1, 12} {
			p := earSpot{s, earLook{needs, true}}
			r := p.rect()
			middle := 1750.
			if name == "notch" {
				middle = s.notchX + s.notch + r.Size.W/2
			}
			if g := s.home(p.ear); r.Origin.X+r.Size.W/2 != middle || r.Origin.Y+r.Size.H != 1400-g.top || r.Size.H != g.h {
				t.Errorf("%s %d: the ear is at %+v", name, needs, r)
			}
			root, shape := newLayer("CALayer", rect{Size: r.Size}), newLayer("CAShapeLayer", rect{})
			root.Send(sel("addSublayer:"), shape)
			// Placed twice: the second must not start from the first's turn.
			p.shape(shape)
			p.shape(shape)
			rep := cls("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithCGImage:"), bitmap(r.Size.W, r.Size.H, 1, func() {
				root.Send(sel("renderInContext:"), cls("NSGraphicsContext").Send(sel("currentContext")).Send(sel("CGContext")))
			}))
			// From the upper left; the picture has the window's foot at its top.
			takes := func(x, y float64) bool {
				return objc.Send[float64](rep.Send(sel("colorAtX:y:"), int64(x), int64(r.Size.H-1-y)), sel("alphaComponent")) > earTint/2
			}
			w, h := r.Size.W, r.Size.H
			got := []bool{takes(w/2, h/2), takes(w/2, 0), takes(w/2, h-1), takes(w-1, h/2), takes(0, 0), takes(w-1, h-1)}
			if want := []bool{true, true, true, true, name == "notch", false}; !slices.Equal(got, want) {
				t.Errorf("%s %d: middle, top, foot, right, upper left, lower right: %v, want %v", name, needs, got, want)
			}
		}
	}
}

// The ear is a button for a screen reader too, and acts as the mouse goes down.
func TestEarButton(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	r := newEarRun(t, base)
	f := newFakeScreen(t, r.n)
	r.n.withEar(earLook{2, true})
	r.run(2 * time.Second)
	b := r.n.earButton
	if role, label, help := goString(b.Send(sel("accessibilityRole"))), goString(b.Send(sel("accessibilityLabel"))), goString(b.Send(sel("accessibilityHelp"))); role != "AXButton" || label != "2 need you" || help != "Opens Cuejack" {
		t.Errorf("a screen reader finds %q %q %q", role, label, help)
	}
	if mask := int64(b.Send(sel("sendActionOn:"), uint64(1<<1))); mask != 1<<1 {
		t.Errorf("it acts on the events %b", mask)
	}
	r.n.withEar(earLook{3, false})
	r.run(2 * time.Second)
	if label := goString(b.Send(sel("accessibilityLabel"))); label != "3 need you, not updated" {
		t.Errorf("a screen reader finds %q", label)
	}
	// A window that ignores the mouse, or was told not to, does so as a whole.
	if _, set := f.ignores["ear"]; set || !f.ignores[""] {
		t.Errorf("mouse events ignored: %v", f.ignores)
	}
	b.Send(sel("performClick:"), objc.ID(0))
	if !f.shown {
		t.Error("a press opens nothing")
	}
}

// A click on the ear opens the popover under it, on Home at the first need, and
// a second one closes it; a click on the icon opens it there as it was left.
// What it hangs from stays until it has closed, also when the ear goes.
func TestEarOpensThePopover(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	r := newEarRun(t, base)
	f := newFakeScreen(t, r.n)
	click := func() { f.delegate.Send(sel("earClicked:"), objc.ID(0)) }
	shows := func() string {
		defer func() { f.scripts = nil }()
		for _, s := range f.scripts {
			if strings.Contains(s, "cuejackShown(") {
				return s[strings.LastIndex(s, "("):]
			}
		}
		return ""
	}
	click()
	if f.shown {
		t.Fatal("it opens without an ear")
	}
	r.n.withEar(earLook{2, true})
	r.run(2 * time.Second)
	f.took()
	click()
	if got := f.took(); !slices.Contains(got, "show anchor") || !slices.Contains(got, "anchor level 25") || shows() != "(true,true)" {
		t.Errorf("a click on the ear: %q", got)
	}
	r.n.withEar(earLook{})
	r.run(2 * time.Second)
	if got := f.took(); r.n.stage != nil || !slices.Contains(got, "ear out") || slices.Contains(got, "anchor out") {
		t.Errorf("the last need answered: %q", got)
	}
	r.n.withEar(earLook{1, true})
	r.run(2 * time.Second)
	f.took()
	click()
	if got := f.took(); !slices.Equal(got, []string{"close"}) {
		t.Errorf("a second click: %q", got)
	}
	f.closed()
	if got := f.took(); !slices.Contains(got, "anchor out") {
		t.Errorf("closed: %q", got)
	}
	f.scripts = nil
	r.n.toggle()
	if got := f.took(); !slices.Contains(got, "show") || shows() != "(true,false)" {
		t.Errorf("a click on the icon: %q", got)
	}
}

// The ear takes no click under a play that still fades out, nor after its mode
// was left, also while it changes in place.
func TestEarClickGoesAtOnce(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	for _, reduce := range []bool{false, true} {
		r := newEarRun(t, base)
		newFakeScreen(t, r.n)
		r.n.look.reduce = reduce
		r.n.withEar(earLook{1, true})
		tellQueue(&r.n.queue, time.Unix(500, 0), needsOf("Botein"))
		leaves := 0
		for range 150 {
			r.tick()
			if r.n.play.kind == "" {
				continue
			}
			if !r.n.play.until.IsZero() {
				leaves++
			}
			if r.n.spot.ear.on() {
				t.Fatalf("reduce %v: a click under a play that leaves until %v", reduce, r.n.play.until)
			}
		}
		if leaves == 0 || !r.n.spot.ear.on() {
			t.Errorf("reduce %v: %d ticks of leaving, then the click is on %+v", reduce, leaves, r.n.spot.ear)
		}
	}
	for _, mode := range []string{"off", "strip"} {
		r := newEarRun(t, base)
		f := newFakeScreen(t, r.n)
		r.n.withEar(earLook{10, true})
		r.run(2 * time.Second)
		r.n.withEar(earLook{9, true})
		r.tick()
		f.took()
		r.n.model.Settings.MenuBarMotion = mode
		r.tick()
		if got := f.took(); r.n.spot.ear.on() || !slices.Contains(got, "ear out") {
			t.Errorf("%s: the click is on %+v, %q", mode, r.n.spot.ear, got)
		}
	}
}

// Revoke… in a notification with a hidden icon: the popover opens under the
// ear, else under the middle of the menu bar, and the action goes its way with
// it open. When nothing shows, nothing is read and nothing asks.
func TestRevokeFromANotification(t *testing.T) {
	for name, c := range map[string]struct {
		ear, visible, shows bool
		want                string
	}{
		"the icon shows":      {true, true, true, "show"},
		"under the ear":       {true, false, true, "show anchor"},
		"under the menu bar":  {false, false, true, "show anchor"},
		"it cannot show":      {true, false, false, "show anchor"},
		"no display is known": {false, false, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			base, done := islandTest(t)
			defer done()
			r := newEarRun(t, base)
			f := newFakeScreen(t, r.n)
			f.shows = c.shows
			if c.ear {
				r.n.withEar(earLook{1, true})
				r.run(2 * time.Second)
			}
			r.n.look.inBar, r.n.look.occluded = c.visible, false
			if c.want == "" {
				r.n.destOf = func() islandDest { return islandDest{} }
			}
			d := newFakeOwner(t)
			plugins, err := harness.NewRegistry()
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				for {
					select {
					case <-d.held:
						d.release <- service.Status{}
					case <-t.Context().Done():
						return
					}
				}
			}()
			q := menubar.NewUIQueue(t.Context(), r.n.IsOpen)
			r.n.asks = q
			ui := &recordingUI{native: r.n}
			r.n.worker = menubar.StartWorker(t.Context(), &menubar.Controller{Client: d.client, Plugins: plugins}, q)
			f.took()
			f.delegate.Send(sel("userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:"), objc.ID(0), fakeResponse(t, "paired:dev_12345678", menubar.RevokeAction), objc.NewBlock(func(objc.Block) {}))
			got := slices.DeleteFunc(f.took(), func(s string) bool { return !strings.HasPrefix(s, "show") })
			if strings.Join(got, ",") != c.want {
				t.Errorf("it opens with %q, want %q", got, c.want)
			}
			opens := c.want != "" && c.shows
			for ; r.n.workerBusy(); time.Sleep(time.Millisecond) {
				q.RunNext(ui)
				select {
				case <-r.n.worker.Updates:
				default:
				}
			}
			if r.n.open.Load() != opens || (len(ui.did) == 1) != opens || (d.devices.Load() > 0) != opens {
				t.Errorf("open %v, asked %q, %d device reads", r.n.open.Load(), ui.did, d.devices.Load())
			}
		})
	}
}
