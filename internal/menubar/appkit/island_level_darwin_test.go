//go:build darwin

package appkit

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/wire"
	"github.com/ebitengine/purego/objc"
)

// fakeScreen stands for AppKit in place of the island's window, the popover
// and its page: it keeps the calls that decide what is in front, in order.
type fakeScreen struct {
	calls []string
	// shows is whether the popover can show; shown is isShown.
	shows, shown bool
	// Each is one object of the fake's class: the popover's, and the windows by
	// their use.
	pop, web, popWindow objc.ID
	windows             map[panelUse]objc.ID
	delegate            objc.ID
	scripts             []string        // the page's, in order
	fails               bool            // the page does not run a script
	loads               int             // of the page
	ignores             map[string]bool // what a window's ignoresMouseEvents was set to, by its name
}

// fakeObject is one of a fake's objects: its layer, and what its calls begin
// with (none for the island and the sentinels).
type fakeObject struct {
	*fakeScreen
	name  string
	layer objc.ID
}

func (f fakeObject) did(format string, a ...any) {
	f.fakeScreen.did(strings.TrimSpace(f.name + " " + fmt.Sprintf(format, a...)))
}

const fakePopNumber = 77

func (f *fakeScreen) took() []string {
	c := f.calls
	f.calls = nil
	return c
}

func (f *fakeScreen) did(call string) { f.calls = append(f.calls, call) }

// closed is the end of the popover's closing.
func (f *fakeScreen) closed() {
	f.shown = false
	f.delegate.Send(sel("popoverDidClose:"), objc.ID(0))
}

// fakeScreens are the fakes by their objects, and fakeScreenClass the objects'
// class: one for the process, as purego frees no callback. The methods with
// structs take none of their arguments; a layer is the superclass, as it has a
// frame.
var (
	fakeScreens     = map[objc.ID]fakeObject{}
	fakeScreenClass = sync.OnceValues(func() (objc.Class, error) {
		methods := []objc.MethodDef{
			{Cmd: sel("setLevel:"), Fn: func(self objc.ID, _ objc.SEL, l int64) { fakeScreens[self].did("level %d", l) }},
			{Cmd: sel("orderFrontRegardless"), Fn: func(self objc.ID, _ objc.SEL) { fakeScreens[self].did("front") }},
			{Cmd: sel("orderWindow:relativeTo:"), Fn: func(self objc.ID, _ objc.SEL, how, to int64) { fakeScreens[self].did("order %d of %d", how, to) }},
			{Cmd: sel("orderOut:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) { fakeScreens[self].did("out") }},
			{Cmd: sel("setFrame:display:"), Fn: func(objc.ID, objc.SEL) {}},
			{Cmd: sel("setFrameOrigin:"), Fn: func(objc.ID, objc.SEL) {}},
			{Cmd: sel("contentView"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return self }},
			{Cmd: sel("layer"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return fakeScreens[self].layer }},
			{Cmd: sel("windowNumber"), Fn: func(self objc.ID, _ objc.SEL) int64 { return fakePopNumber }},
			{Cmd: sel("window"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return fakeScreens[self].popWindow }},
			{Cmd: sel("setIgnoresMouseEvents:"), Fn: func(self objc.ID, _ objc.SEL, on bool) { fakeScreens[self].ignores[fakeScreens[self].name] = on }},
			{Cmd: sel("addSubview:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {}},
			{Cmd: sel("evaluateJavaScript:completionHandler:"), Fn: func(self objc.ID, _ objc.SEL, js, done objc.ID) {
				f := fakeScreens[self]
				f.scripts = append(f.scripts, goString(js))
				if done != 0 {
					invokeBlock(objc.Block(done), uintptr(cls("NSNumber").Send(sel("numberWithBool:"), !f.fails)), 0)
				}
			}},
			{Cmd: sel("loadHTMLString:baseURL:"), Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID) {
				fakeScreens[self].loads++
			}},
			{Cmd: sel("isShown"), Fn: func(self objc.ID, _ objc.SEL) bool { return fakeScreens[self].shown }},
			{Cmd: sel("setBehavior:"), Fn: func(self objc.ID, _ objc.SEL, b int64) { fakeScreens[self].did("behavior %d", b) }},
			{Cmd: sel("performClose:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) { fakeScreens[self].did("close") }},
			{Cmd: sel("showRelativeToRect:ofView:preferredEdge:"), Fn: func(self objc.ID, _ objc.SEL, view objc.ID, _ int64) {
				f := fakeScreens[self]
				f.did("show %s", fakeScreens[view].name)
				f.shown = f.shown || f.shows
			}},
		}
		for _, s := range []string{"setReleasedWhenClosed:", "setOpaque:", "setBackgroundColor:", "setHasShadow:", "setHidesOnDeactivate:", "setAnimationBehavior:", "setCollectionBehavior:", "setWantsLayer:", "setAccessibilityElement:", "setAccessibilityRole:", "setAccessibilityValue:", "setAccessibilityLabel:"} {
			methods = append(methods, objc.MethodDef{Cmd: sel(s), Fn: func(objc.ID, objc.SEL) {}})
		}
		return objc.RegisterClass("CuejackTestScreen", objc.Class(cls("CALayer")), nil, nil, methods)
	})
)

// newFakeScreen gives n the fakes.
func newFakeScreen(t *testing.T, n *native) *fakeScreen {
	t.Helper()
	f := &fakeScreen{shows: true, windows: map[panelUse]objc.ID{}, ignores: map[string]bool{}}
	class, err := fakeScreenClass()
	if err != nil {
		t.Fatal(err)
	}
	object := func(name string) objc.ID {
		o := objc.ID(class).Send(sel("new"))
		fakeScreens[o] = fakeObject{f, name, newLayer("CALayer", square(400)).Send(sel("retain"))}
		return o
	}
	f.pop, f.web, f.popWindow = object(""), object(""), object("")
	bridge, err := n.registerBridge(fmt.Sprintf("CuejackTestBridge%d", testBridgeSequence.Add(1)), objc.GetProtocol)
	if err != nil {
		t.Fatal(err)
	}
	f.delegate = objc.ID(bridge).Send(sel("new"))
	n.pop, n.web, n.delegate, n.rootOf = f.pop, f.web, f.delegate, nil
	// The icon is as the last sample left it: it reads no real screen.
	n.iconRefresh = iconRefresh{"idle/island/false/false/false", time.Now().Add(time.Hour)}
	n.panelOf = func(use panelUse) objc.ID {
		name := string(use)
		if use == panelIsland || use == panelSentinel {
			name = ""
		}
		f.windows[use] = object(name)
		return f.windows[use]
	}
	return f
}

// At a first start the popover opens once by itself, when it has its page and the
// icon has its place; it stays open on a click elsewhere until the page is left.
func TestPopoverOpensItselfAtTheFirstStart(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	n := newEarRun(t, base).n
	f := newFakeScreen(t, n)
	did := func(what string, open bool, want ...string) {
		t.Helper()
		got := slices.DeleteFunc(f.took(), func(c string) bool { return c != "show" && !strings.HasPrefix(c, "behavior") })
		if !slices.Equal(got, want) || n.open.Load() != open {
			t.Errorf("%s: %q, open %v", what, got, n.open.Load())
		}
	}
	n.opens = true
	n.opensItself()
	did("no page yet", false)
	n.model.Start = &menubar.StartView{State: menubar.StartLooking}
	f.shows = false
	n.opensItself()
	did("no place for the icon yet", false, "show")
	f.shows = true
	n.opensItself()
	did("the page is there", true, "show", "behavior 0")
	n.model.Start = &menubar.StartView{State: menubar.StartOffer, Left: true}
	n.render(n.model, false)
	did("left", true, "behavior 1")
	f.closed()
	n.opensItself()
	did("only once", false)
}

// The island is at the maximum level, but at the popover's (25) and behind it
// from before that shows until it has closed; a popover that does not show
// changes nothing. The sentinels are at 25.
func TestIslandLevel(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	const top, low, behind = "level 2147483631", "level 25", "order -1 of 77"
	r := newEarRun(t, base)
	f := newFakeScreen(t, r.n)
	did := func(what string, want ...string) {
		t.Helper()
		if got := f.took(); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	r.n.newSentinel()
	did("a sentinel", low, "front")
	one := earLook{1, true}
	r.n.withEar(one)
	r.run(2 * time.Second)
	did("the ear comes", top, "front", "ear "+top, "ear front")

	f.shows = false
	r.n.toggle()
	did("a show beside an item that is not visible", low, "ear "+low, "show", top, "ear "+top)
	if r.n.open.Load() {
		t.Error("the popover counts as open, and none shows")
	}
	f.shows = true
	for range 2 {
		r.n.toggle()
		did("open", low, "ear "+low, "show", low, "ear "+low)
		stood := r.n.stage
		r.ds.focus = 3 - r.ds.focus
		r.run(1500 * time.Millisecond)
		did("the focus goes to the other display")
		if r.n.stage != stood {
			t.Error("the ear moves while the popover is open")
		}
		r.n.toggle()
		r.run(time.Second)
		did("a close that has not ended", "close")
		if !r.n.open.Load() {
			t.Error("the popover counts as closed, and it shows")
		}
		f.closed()
		did("closed", top, "ear "+top)
		if r.n.open.Load() {
			t.Error("the popover counts as open after its close")
		}
		r.run(1500 * time.Millisecond)
		did("the ear follows the focus", "front", "ear out", "ear front")
	}

	// Windows that are made while the popover is open.
	r = newEarRun(t, base)
	f = newFakeScreen(t, r.n)
	r.n.toggle()
	did("open without an island", "show")
	r.n.withEar(one)
	r.run(2 * time.Second)
	did("the ear comes beside the popover", low, behind, "ear "+low, "ear "+behind)
	f.closed()
	did("closed", top, "ear "+top)
}

// A play that is cut as something covers its display goes at once: no ear
// comes in its place first, and nothing is left to say.
func TestCoveredCutShowsNoEar(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	r := newEarRun(t, base)
	f := newFakeScreen(t, r.n)
	for _, needs := range []earLook{{}, {1, true}} {
		clear(r.ds.full)
		tellQueue(&r.n.queue, time.Unix(500, 0).Add(r.at), cardsOf(menubar.MotionDeal, "a"))
		r.run(1500 * time.Millisecond)
		if r.n.stage == nil || r.n.stage.sc == nil || r.n.said == "" {
			r.fail("no play")
		}
		r.n.withEar(needs)
		f.took()
		r.ds.full[1] = true
		r.tick()
		if got := f.took(); !slices.Equal(got, []string{"out"}) || r.n.said != "" {
			t.Errorf("%+v: %q, and it says %q", needs, got, r.n.said)
		}
	}
}

// recordingUI is the event thread's UI: the popover's real state, and what
// would ask or act.
type recordingUI struct {
	*native
	did []string
}

// Show takes the question and cancels it: nobody is there to answer.
func (u *recordingUI) Show(s menubar.Sheet) {
	u.did = append(u.did, s.Title)
	u.asks.Answer(s.ID, false)
}
func (u *recordingUI) OpenURL(s string) bool { u.did = append(u.did, s); return false }
func (u *recordingUI) Guide(string)          {}
func (u *recordingUI) RequestNotifications() { u.did = append(u.did, "notifications") }

// Revoke… on a notification while the popover cannot show is refused, and the
// page says so. It arms nothing: a page's action that was admitted before the
// close neither reads nor asks, and a need read then is told by a notification.
func TestNotificationActionWithoutAPopover(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := islandNative(&displays{focus: 1})
	f := newFakeScreen(t, n)
	d := newFakeOwner(t)
	plugins, err := harness.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	q := menubar.NewUIQueue(ctx, n.IsOpen)
	n.asks = q
	n.worker = menubar.StartWorker(ctx, &menubar.Controller{Client: d.client, Plugins: plugins}, q)
	ui := &recordingUI{native: n}
	// until runs the event loop until done, which sees each update of the
	// worker, and a zero one between two. The worker also polls by its own clock,
	// so a status read can be of any poll: answer, when there is one, is for each
	// that comes.
	until := func(what string, answer *service.Status, done func(menubar.Update) bool) {
		t.Helper()
		reads := d.held
		if answer == nil {
			reads = nil
		}
		for end := time.Now().Add(testenv.Scale(time.Minute)); ; {
			q.RunNext(ui)
			var u menubar.Update
			select {
			case u = <-n.worker.Updates:
			case <-reads:
				d.answer(t, *answer)
			case <-time.After(time.Millisecond):
			}
			if done(u) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("no end of the wait for %s; the worker is busy: %v", what, n.worker.Busy())
			}
		}
	}
	held := func() {
		t.Helper()
		until("a status read", nil, func(menubar.Update) bool {
			select {
			case <-d.held:
				return true
			default:
				return false
			}
		})
	}
	idle := func(menubar.Update) bool { return !n.worker.Busy() }
	submit := func(raw string) {
		t.Helper()
		if err := n.worker.Submit([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	// open opens the popover; its last word is the refusal, when there was one.
	open := func(refusal bool) {
		t.Helper()
		f.shows, f.scripts = true, nil
		n.toggle()
		if said := strings.Contains(f.scripts[len(f.scripts)-1], "Nothing was revoked"); said != refusal {
			t.Errorf("the refusal is told: %v, want %v: %q", said, refusal, f.scripts)
		}
	}
	// The popover closes, and Revoke… is chosen while its item is hidden.
	refused := func() {
		t.Helper()
		f.closed()
		f.shows = false
		n.notificationResponse(fakeResponse(t, "paired:dev_12345678", menubar.RevokeAction))
		if n.IsOpen() {
			t.Error("it counts as open")
		}
	}

	// A page's action waits for the first poll.
	held()
	open(false)
	submit(`{"action":"device-revoke","id":"dev_12345678"}`)
	refused()
	d.answer(t, service.Status{})
	until("the error of the page's action", nil, func(u menubar.Update) bool { return u.Error != nil })
	if d.devices.Load() != 0 || len(ui.did) != 0 {
		t.Errorf("the page's action: %d device reads, asked %q", d.devices.Load(), ui.did)
	}
	// Its error is out before the worker takes the next action.
	until("the end of the page's action", nil, idle)

	// A whole read with the popover open, then one that ends after its close.
	open(true)
	submit(`{"action":"refresh"}`)
	until("the end of the whole read", &service.Status{}, idle)
	submit(`{"action":"refresh"}`)
	held()
	refused()
	// When the held read is of a poll that began before the action, that poll
	// tells nothing, for a click waits; the next one tells.
	need := service.Status{Approvals: []service.StatusApproval{{ID: "apr_new", TaskID: "task_x", Summary: "Run a command", Escalated: true, OwnerOnly: true}}}
	d.answer(t, need)
	var notes []menubar.Notification
	until("the notification of the new need", &need, func(u menubar.Update) bool {
		notes = u.Notifications
		return len(notes) > 0
	})
	if len(notes) != 1 || notes[0].ID != "approval:apr_new" || len(ui.did) != 0 {
		t.Errorf("told %+v, asked %q", notes, ui.did)
	}
	if err := n.worker.Submit([]byte(`{"action":"refresh"}`)); err == nil {
		t.Error("an action was taken with no popover")
	}
	open(true)
	f.closed()
	open(false)
}

// fakeOwner is a daemon's owner socket that holds each status read until the
// test gives its answer.
type fakeOwner struct {
	client  *local.Client
	held    chan struct{}
	release chan service.Status
	devices atomic.Int64 // reads of the device list
}

// answer is for the read that was held last.
func (d *fakeOwner) answer(t *testing.T, s service.Status) {
	t.Helper()
	select {
	case d.release <- s:
	case <-time.After(testenv.Scale(time.Minute)):
		t.Fatal("the held status read took no answer; the client gave it up")
	}
}

func newFakeOwner(t *testing.T) *fakeOwner {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cj-ak-") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Mkdir(filepath.Join(dir, "owner"), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "owner", "owner.sock"))
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeOwner{client: local.NewClient(dir, service.Owner), held: make(chan struct{}), release: make(chan service.Status)}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.Header, wire.Text)
		w.Header().Set("Content-Type", "application/json")
		var body any = struct{}{}
		switch {
		case r.Method != http.MethodGet:
			t.Errorf("%s %s with no owner", r.Method, r.URL.Path)
		case r.URL.Path == "/v1/status":
			select {
			case d.held <- struct{}{}:
			case <-r.Context().Done():
				return
			}
			select {
			case body = <-d.release:
			case <-r.Context().Done():
				return
			}
		case r.URL.Path == "/v1/devices":
			d.devices.Add(1)
			body = service.DeviceList{Devices: []service.Device{{ID: "dev_12345678", Name: "phone"}}}
		}
		json.NewEncoder(w).Encode(body)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close(); d.client.Close() })
	return d
}

// fakeResponse is a notification's response: one object is all its parts.
func fakeResponse(t *testing.T, id, action string) objc.ID {
	t.Helper()
	self := func(self objc.ID, _ objc.SEL) objc.ID { return self }
	class, err := objc.RegisterClass(fmt.Sprintf("CuejackTestResponse%d", testBridgeSequence.Add(1)), objc.Class(cls("NSObject")), nil, nil, []objc.MethodDef{
		{Cmd: sel("notification"), Fn: self},
		{Cmd: sel("request"), Fn: self},
		{Cmd: sel("identifier"), Fn: func(objc.ID, objc.SEL) objc.ID { return str(id) }},
		{Cmd: sel("actionIdentifier"), Fn: func(objc.ID, objc.SEL) objc.ID { return str(action) }},
	})
	if err != nil {
		t.Fatal(err)
	}
	return objc.ID(class).Send(sel("new"))
}
