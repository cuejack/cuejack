//go:build darwin

// Package appkit is the only native boundary. All Cocoa calls run on the
// process main thread; polling uses Go and sends immutable models to it.
package appkit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/permissions"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/ebitengine/purego/objc"
)

// The entry must stay on the primordial thread, before main can migrate.
// This does not initialize Cocoa or show anything in CLI/test processes.
func init() { runtime.LockOSThread() }

// RegisterName interns a selector; unlike GetProtocol it does not look up
// optional image metadata. System method availability is checked by tests.
func sel(s string) objc.SEL         { return objc.RegisterName(s) }
func cls(s string) objc.ID          { return objc.ID(objc.GetClass(s)) }
func newObject(name string) objc.ID { return cls(name).Send(sel("new")) }

type native struct {
	app, pop, web, button, item, delegate objc.ID
	notifications                         objc.ID
	worker                                *menubar.Worker
	// asks holds the question that waits for the page.
	asks  *menubar.UIQueue
	model menubar.Model
	// plugins give the harnesses' marks.
	plugins       *harness.Registry
	ctx           context.Context
	cancel        context.CancelFunc
	cancelHandoff func()
	// open is whether the popover is shown (toggle, popoverDidClose:).
	open atomic.Bool
	// refused is what the page says once when the popover next opens: each
	// update clears its error, so it cannot be told before.
	refused string
	// opens: the popover has not opened by itself yet, at the first-start page.
	// held: it stays open on a click elsewhere (holds).
	opens       bool
	held        bool
	quit        bool
	given       string // what the page last got (render); any other script ends it
	assets      string
	lastIcon    string
	lastLabel   string
	constants   nativeConstants
	iconRefresh iconRefresh
	permission  objc.Block
	noteRead    objc.Block
	noteState   atomic.Int64 // the notifications' grant (readNotifications)
	noteTold    int64
	guide       guide
	// settingsOf is findSettings, or a test's.
	settingsOf func() settingsWindow
	// The icon's motion (motion_darwin.go).
	mark      markLayers
	look      look
	watch     menubar.MotionWatch
	queue     motionQueue
	play      motionPlay
	played    motionGate // the gate of the last tick, for the cancel path
	island    objc.ID
	stage     *islandStage       // the island's shape and content: a play's, or the ear's at rest
	sentinels map[uint32]objc.ID // one per display (where)
	// destOf, when set, resolves the destination in place of AppKit (a
	// test's displays).
	destOf func() islandDest
	// sentinelOf, when set, is what a display's sentinel says (a test's
	// displays).
	sentinelOf func(display uint32) string
	// earBusy is when the ear's last change of its own ends, earPlaced when
	// it last looked for its display (earTick).
	earBusy, earPlaced time.Time
	earCovered         bool   // a wanted ear was hidden by what covered its display, and each read since wants one
	said               string // the island's words for a screen reader
	// earWindow takes the click on the ear, at spot, with its button and its
	// shape; the popover hangs from anchor when not from the icon
	// (ear_click_darwin.go).
	earWindow, earButton, earShape, anchor objc.ID
	spot                                   earSpot
	// panelOf, when set, makes the windows (a test's).
	panelOf func(panelUse) objc.ID
	// rootOf, when set, gives the island's layer and scale in place of its
	// window (a test's).
	rootOf func(islandScreen) (objc.ID, float64)
	// logLine takes the play log's lines without waiting; nil writes
	// none.
	logLine     func(string)
	strip       objc.ID
	logos       map[string]objc.ID
	logoMissing bool
	// burns are the burn's frame images per size and color; burnMissing
	// reports once that they could not be drawn.
	burns       map[string][2][]objc.ID
	burnMissing bool
	// cards are the island's card and tile images by cardImage.key (and
	// the tile's art); ciContext blurs the island's snapshots.
	cards    imageCache
	bonds    imageCache // the approvals' bonds (bondPicture)
	bondKits map[string]*bondKit
	// bondsDone brings the images that are being drawn off the main thread,
	// nil when none are; bondsFailed are the ones that could not be drawn, by
	// key. drawBonds, when set, draws in place of the package's (a test's).
	bondsDone   chan bondsDrawn
	bondsFailed map[string]bool
	drawBonds   func([]bondImage, chan<- bondsDrawn)
	ciContext   objc.ID
	// theme is the page's dark theme, kept in themes.
	theme  string
	themes menubar.ThemeStore
}

func Run(ctx context.Context, c *menubar.Controller) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := loadFrameworks(); err != nil {
		return err
	}
	if err := validateClasses(); err != nil {
		return err
	}

	n := &native{settingsOf: findSettings, opens: true, ctx: ctx, cancel: cancel, cancelHandoff: c.CancelHandoff, model: c.Model, plugins: c.Plugins}
	if c.Log != nil {
		n.logLine = c.Log.Line
	}
	n.themes = c.Themes
	var err error
	if n.theme, err = n.themes.Load(); err != nil {
		fmt.Fprintln(os.Stderr, "menubar:", err)
	}
	pool, err := requireObject(newObject("NSAutoreleasePool"), "autorelease pool")
	if err != nil {
		return err
	}
	defer pool.Send(sel("drain"))
	n.constants, err = newNativeConstants()
	if err != nil {
		return err
	}
	defer n.constants.appearances.Send(sel("release"))
	n.app, err = requireObject(cls("NSApplication").Send(sel("sharedApplication")), "NSApplication")
	if err != nil {
		return err
	}
	n.app.Send(sel("setActivationPolicy:"), int64(1))
	class, err := n.registerBridge("CuejackMenuBarBridge", objc.GetProtocol)
	if err != nil {
		return fmt.Errorf("menubar: register bridge: %w", err)
	}

	n.delegate, err = requireObject(objc.ID(class).Send(sel("new")), "menu bar bridge")
	if err != nil {
		return err
	}
	bundle, err := mainBundle()
	if err != nil {
		return err
	}
	if goString(bundle.Send(sel("bundleIdentifier"))) == "dev.cuejack.mac" {
		n.notifications, err = requireObject(cls("UNUserNotificationCenter").Send(sel("currentNotificationCenter")), "notification center")
		if err != nil {
			return err
		}
		n.notifications.Send(sel("setDelegate:"), n.delegate)
		n.notificationCategories()
	}
	config, err := webConfiguration()
	if err != nil {
		return err
	}

	content := config.Send(sel("userContentController"))
	content.Send(sel("addScriptMessageHandler:name:"), n.delegate, str("cuejack"))
	n.web, err = requireObject(cls("WKWebView").Send(sel("alloc")).Send(sel("initWithFrame:configuration:"), rect{Size: size{W: 380, H: 720}}, config), "WKWebView")
	config.Send(sel("release"))
	if err != nil {
		return err
	}
	controller, err := requireObject(newObject("NSViewController"), "NSViewController")
	if err != nil {
		return err
	}
	defer controller.Send(sel("release"))
	controller.Send(sel("setView:"), n.web)
	n.pop, err = requireObject(newObject("NSPopover"), "NSPopover")
	if err != nil {
		return err
	}
	n.pop.Send(sel("setContentViewController:"), controller)
	n.pop.Send(sel("setContentSize:"), size{W: 380, H: 720})
	n.pop.Send(sel("setBehavior:"), int64(1))
	n.pop.Send(sel("setDelegate:"), n.delegate)
	// Complete application registration before asking the system menu bar to
	// host an item. The event loop below then services the registration reply.
	n.app.Send(sel("finishLaunching"))
	bar, err := requireObject(cls("NSStatusBar").Send(sel("systemStatusBar")), "NSStatusBar")
	if err != nil {
		return err
	}
	n.item, err = requireObject(bar.Send(sel("statusItemWithLength:"), float64(24)), "status item")
	if err != nil {
		return err
	}
	n.item.Send(sel("retain"))
	defer n.item.Send(sel("release"))
	defer bar.Send(sel("removeStatusItem:"), n.item)
	n.item.Send(sel("setAutosaveName:"), str("Cuejack"))
	n.item.Send(sel("setBehavior:"), uint64(0)) // This is the only owner UI; do not allow drag removal.
	n.item.Send(sel("setVisible:"), true)
	n.button, err = requireObject(n.item.Send(sel("button")), "status item button")
	if err != nil {
		return err
	}
	n.button.Send(sel("setTarget:"), n.delegate)
	n.button.Send(sel("setAction:"), sel("toggle:"))
	// The system moves the item's window when it hides, folds or shows the
	// item; itemMoved: resamples its visibility at once.
	if w := n.button.Send(sel("window")); w != 0 {
		center := cls("NSNotificationCenter").Send(sel("defaultCenter"))
		for _, name := range []string{"NSWindowDidMoveNotification", "NSWindowDidChangeScreenNotification"} {
			center.Send(sel("addObserver:selector:name:object:"), n.delegate, sel("itemMoved:"), str(name), w)
		}
		// Of every window: what covers a sentinel hides the island.
		center.Send(sel("addObserver:selector:name:object:"), n.delegate, sel("itemMoved:"), str("NSWindowDidChangeOcclusionStateNotification"), objc.ID(0))
		defer center.Send(sel("removeObserver:"), n.delegate)
	}
	bin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("menubar: executable path: %w", err)
	}
	n.assets = filepath.Join(filepath.Dir(filepath.Dir(bin)), "Resources", "assets", "brand")
	if err := n.icon("idle"); err != nil {
		return err
	}
	ui := menubar.NewUIQueue(ctx, n.IsOpen)
	n.asks = ui
	n.web.Send(sel("setNavigationDelegate:"), n.delegate)
	n.load()
	c.Published = n.wake
	defer context.AfterFunc(ctx, n.wake)()
	n.worker = menubar.StartWorker(ctx, c, ui)
	wait := tickWait
	startupLogAt := time.Now().Add(time.Second)
	loggedStartup := false
	for !n.quit && ctx.Err() == nil {
		if n.givesWay(c.Replaced) {
			return menubar.ErrReplaced
		}
		deadline := time.Now().Add(tickWait)
		iteration, err := requireObject(newObject("NSAutoreleasePool"), "iteration autorelease pool")
		if err != nil {
			return err
		}
		date, err := requireObject(cls("NSDate").Send(sel("dateWithTimeIntervalSinceNow:"), wait.Seconds()), "event deadline")
		if err != nil {
			iteration.Send(sel("drain"))
			return err
		}
		event := n.app.Send(sel("nextEventMatchingMask:untilDate:inMode:dequeue:"), ^uint64(0), date, n.constants.mode, true)
		if event != 0 {
			n.app.Send(sel("sendEvent:"), event)
		}
		if n.quit || ctx.Err() != nil {
			iteration.Send(sel("drain"))
			break
		}
		n.app.Send(sel("updateWindows"))
		ui.RunNext(n)
		if n.quit || ctx.Err() != nil {
			iteration.Send(sel("drain"))
			break
		}
		select {
		case u := <-n.worker.Updates:
			n.queue.add(time.Now(), n.watch.Next(u.Model)...)
			if e := n.queue.hear(time.Now(), n.watch.Approvals); e.Count > 0 {
				n.log(noteOf(e, n.gate(), outDrop, "settled"))
			}
			n.queue.hearNeeds(time.Now(), n.watch.Needs)
			for _, h := range n.watch.Holds {
				n.log(holdNote(h))
			}
			n.model = u.Model
			n.render(u.Model, u.Busy)
			if u.Error != nil {
				n.evaluate("window.cuejackError(" + jsonString(u.Error.Error()) + ")")
			}
			for _, note := range u.Notifications {
				if !n.open.Load() {
					n.notify(note)
				}
			}
		default:
		}
		n.opensItself()
		if gone := n.guideTick(time.Now()); gone != "" {
			n.evaluate("window.cuejackGuideGone&&window.cuejackGuideGone(" + jsonString(gone) + ")")
		}
		n.tellNotifications(false)
		if err := n.icon(n.model.Icon); err != nil {
			iteration.Send(sel("drain"))
			return err
		}
		clock := readClock()
		n.motionTick(clock)
		wait = n.rest(clock.now)
		if !loggedStartup && !time.Now().Before(startupLogAt) {
			n.logStartup(bundle)
			loggedStartup = true
		}
		iteration.Send(sel("drain"))
		// AppKit may return nil early if a mode has no sources (for example
		// during shutdown). Do not spin, even then. Drain objects before waiting.
		if event == 0 {
			timer := time.NewTimer(time.Until(deadline))
			select {
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
		}
	}
	if n.permission != 0 {
		n.permission.Release()
	}
	return nil
}

// tickWait is the event loop's wait while something moves, is looked at or works.
const tickWait = 100 * time.Millisecond

// rest is the event loop's longest wait after a pass at now: at rest until its
// next look at the screen, for the icon or for the ear's display.
func (n *native) rest(now time.Time) time.Duration {
	if n.open.Load() || n.workerBusy() || n.guide.grant != "" || n.play.kind != "" || len(n.queue.pending) > 0 ||
		now.Before(n.earBusy) || n.opens && pageOpen(n.model.Start) {
		return tickWait
	}
	next := n.iconRefresh.next
	if look := n.earPlaced.Add(time.Second); n.earWanted().on() && look.Before(next) {
		next = look
	}
	return max(tickWait, next.Sub(now))
}

// wake ends the event loop's wait, from any thread.
func (n *native) wake() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	const applicationDefined = 15
	event := cls("NSEvent").Send(sel("otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:"),
		uint64(applicationDefined), point{}, uint64(0), float64(0), int64(0), objc.ID(0), int16(0), int64(0), int64(0))
	n.app.Send(sel("postEvent:atStart:"), event, false)
}

// Log once after the real run loop has serviced asynchronous registration.
// isVisible alone does not prove the system's menu bar host drew the item.
func (n *native) logStartup(bundle objc.ID) {
	frame := objc.Send[rect](n.button, sel("frame"))
	window := n.button.Send(sel("window"))
	image := n.button.Send(sel("image"))
	imageSize := objc.Send[size](image, sel("size"))
	uiElement := bundle.Send(sel("objectForInfoDictionaryKey:"), str("LSUIElement"))
	fmt.Fprintf(os.Stderr, "menubar: startup bundle_id=%q bundle=%q lsui_element=%t activation_policy=%d mode=%q visible=%t autosave=%q behavior=%d length=%.0f button_frame=(%.0f,%.0f,%.0f,%.0f) window_number=%d image=%t image_size=(%.0f,%.0f)\n",
		goString(bundle.Send(sel("bundleIdentifier"))), goString(bundle.Send(sel("bundlePath"))), objc.Send[bool](uiElement, sel("boolValue")), int64(n.app.Send(sel("activationPolicy"))), goString(n.constants.mode),
		objc.Send[bool](n.item, sel("isVisible")), goString(n.item.Send(sel("autosaveName"))), uint64(n.item.Send(sel("behavior"))), objc.Send[float64](n.item, sel("length")),
		frame.Origin.X, frame.Origin.Y, frame.Size.W, frame.Size.H, int64(window.Send(sel("windowNumber"))), image != 0, imageSize.W, imageSize.H)
}

// load loads the page: at the start, and again when its process ended.
func (n *native) load() {
	n.web.Send(sel("loadHTMLString:baseURL:"), str(menubar.Page(n.theme)), objc.ID(0))
}
func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }
func (n *native) evaluate(js string) {
	n.given = ""
	n.web.Send(sel("evaluateJavaScript:completionHandler:"), str(js), objc.ID(0))
}

// busy shows a busy state: an update's own (an action's update stays busy
// until its poll's list), or the worker's after a click or when the
// popover opens.
func (n *native) workerBusy() bool { return n.worker != nil && n.worker.Busy() }
func (n *native) busy(b bool) {
	n.evaluate(fmt.Sprintf("window.cuejackBusy&&window.cuejackBusy(%t)", b))
}

// givesWay: another build is installed and the owner does nothing here now.
func (n *native) givesWay(replaced func() bool) bool {
	return replaced != nil && replaced() && !n.open.Load() && !n.workerBusy()
}

// IsOpen reports whether the popover is shown.
func (n *native) IsOpen() bool { return n.open.Load() }

// render draws m. A closed popover's page gets it when it shows something else
// than the last one: WebKit works for each, also when nobody sees it.
func (n *native) render(m menubar.Model, held bool) {
	n.holds(m.Start)
	shown := fmt.Sprint(m.Shown(), held)
	if n.open.Load() || shown != n.given {
		b, _ := json.Marshal(m)
		n.evaluate("window.cuejackUpdate&&window.cuejackUpdate(" + string(b) + ")")
		n.busy(held)
		n.given = shown
	}
	if err := n.icon(m.Icon); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// opensItself opens the popover once while a first start goes on: in the app that
// was opened, and in the installed menu bar that took over from it. The system can
// place the icon later, so it tries until the popover shows.
func (n *native) opensItself() {
	if n.opens && pageOpen(n.model.Start) {
		if !n.open.Load() {
			n.show(n.button, false)
		}
		n.opens = !n.open.Load()
	}
}

func pageOpen(start *menubar.StartView) bool { return start != nil && !start.Left }

// holds keeps the popover open on a click elsewhere while the first-start page
// is there: NSPopoverBehaviorApplicationDefined, else Transient.
func (n *native) holds(start *menubar.StartView) {
	if hold := pageOpen(start); hold != n.held {
		n.pop.Send(sel("setBehavior:"), map[bool]int64{true: 0, false: 1}[hold])
		n.held = hold
	}
}

// toggle asks the popover to close, or shows it under the icon.
func (n *native) toggle() {
	if !n.closes() {
		n.show(n.button, false)
	}
}

// closes asks the popover to close, when it shows. It has closed when
// popoverDidClose: says so.
func (n *native) closes() bool {
	shown := objc.Send[bool](n.pop, sel("isShown"))
	if shown {
		n.pop.Send(sel("performClose:"), n.delegate)
	}
	return shown
}

// show shows the popover under view, with need at the first need. It shows
// nothing beside an item that is not visible. The island goes behind it before
// it comes.
func (n *native) show(view objc.ID, need bool) {
	n.levelIsland(true)
	bounds := objc.Send[rect](view, sel("bounds"))
	n.pop.Send(sel("showRelativeToRect:ofView:preferredEdge:"), bounds, view, int64(1))
	if !objc.Send[bool](n.pop, sel("isShown")) {
		n.levelIsland(n.open.Load())
		n.unhang()
		return
	}
	n.shown(true, need)
	n.readNotifications()
	n.render(n.model, n.workerBusy())
	if n.refused != "" {
		n.evaluate("window.cuejackError(" + jsonString(n.refused) + ")")
		n.refused = ""
	}
	n.app.Send(sel("activateIgnoringOtherApps:"), true)
}

// shown records whether the popover is open and tells the page: its
// glows move only while it is. The island goes behind the open popover and
// back to the top.
func (n *native) shown(open, need bool) {
	n.open.Store(open)
	n.levelIsland(open)
	if !open {
		n.unhang()
		if n.asks != nil {
			n.asks.Closed()
		}
	}
	n.evaluate(menubar.ShownScript(open, need))
}

// label gives the button its accessible name, only when it changes. The
// button has no title, and no tooltip by the owner's decision.
func (n *native) label(text string) {
	if text == n.lastLabel {
		return
	}
	n.button.Send(sel("setAccessibilityLabel:"), str(text))
	n.lastLabel = text
}

func (n *native) icon(state string) error {
	if state == "" {
		state = "idle"
	}
	n.label("Cuejack · " + state)
	g := n.gate()
	spin, hop, lifted := loops(n.model, state, g)
	if !n.iconRefresh.due(time.Now(), fmt.Sprint(state, "/", g.mode, "/", spin, "/", hop, "/", lifted)) {
		return nil
	}
	// Missing appearance or match selects the light asset.
	appearance := n.button.Send(sel("effectiveAppearance"))
	match := appearance.Send(sel("bestMatchFromAppearancesWithNames:"), n.constants.appearances)
	dark := match != 0 && objc.Send[bool](match, sel("isEqualToString:"), n.constants.darkAqua)
	inBar, occluded := n.itemPlace()
	n.syncSentinels(g.mode != task.MenuBarMotionOff)
	n.look = look{dark: dark, reduce: reduceMotion(), inBar: inBar, occluded: occluded}
	g = n.gate()
	if g.mode != task.MenuBarMotionOff {
		// The mark is drawn by layers; the button has no image.
		if n.lastIcon != "layers" {
			n.button.Send(sel("setImage:"), objc.ID(0))
			n.button.Send(sel("setWantsLayer:"), true)
			n.lastIcon = "layers"
		}
		spin, hop, lifted = loops(n.model, state, g)
		n.applyMark(state, dark, spin, hop, lifted, settleOf(n.mark.state, n.mark.hop || n.mark.lifted, state, g))
		if !n.play.strip {
			n.markPlace(objc.Send[float64](n.item, sel("length")))
		}
		return nil
	}
	n.hideMark()
	name, template := statusImage(state, dark)
	if n.lastIcon == name {
		return nil
	}
	image, err := statusIcon(n.assets, state, name, &template)
	if err != nil {
		return err
	}
	defer image.Send(sel("release"))

	image.Send(sel("setTemplate:"), template)
	image.Send(sel("setSize:"), size{W: 18, H: 18})
	n.button.Send(sel("setImage:"), image)
	n.lastIcon = name
	return nil
}

// Show shows a question in the page; its answer is the page's sheet-answer.
// One that the page does not show is canceled, so nothing waits for it.
func (n *native) Show(s menubar.Sheet) {
	js, err := menubar.AskScript(s)
	if err != nil {
		n.asks.Answer(s.ID, false)
		return
	}
	done := objc.NewBlock(func(_ objc.Block, shown, _ objc.ID) {
		if shown == 0 || !objc.Send[bool](shown, sel("isKindOfClass:"), objc.Class(cls("NSNumber"))) || !objc.Send[bool](shown, sel("boolValue")) {
			n.asks.Answer(s.ID, false)
		}
	})
	defer done.Release()
	n.web.Send(sel("evaluateJavaScript:completionHandler:"), str(js), done)
}

// newPage gives a page that has just loaded what the page before it had. A
// question ends with its page.
func (n *native) newPage() {
	n.asks.Closed()
	n.evaluate(menubar.ShownScript(true, false))
	n.tellNotifications(true)
	n.render(n.model, n.workerBusy())
}

// opensHere: a web address, or a pane of System Settings, which has no host.
func opensHere(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "x-apple.systempreferences" && u.Opaque != "" || (u.Scheme == "https" || u.Scheme == "http") && u.Host != "")
}
func (n *native) OpenURL(raw string) bool {
	if !opensHere(raw) {
		return false
	}
	link := cls("NSURL").Send(sel("URLWithString:"), str(raw))
	return objc.Send[bool](cls("NSWorkspace").Send(sel("sharedWorkspace")), sel("openURL:"), link)
}

// WriteText replaces the general pasteboard's contents with s as plain text.
func (n *native) WriteText(s string) bool {
	board := cls("NSPasteboard").Send(sel("generalPasteboard"))
	board.Send(sel("clearContents"))
	return objc.Send[bool](board, sel("setString:forType:"), str(s), str("public.utf8-plain-text"))
}
func (n *native) exit() {
	n.open.Store(false)
	n.quit = true
	n.cancel()
}
func (n *native) Quit() {
	n.exit()
	if n.cancelHandoff != nil {
		n.cancelHandoff()
	}
}

// Only a successful, committed install uses this exit; ordinary Quit aborts it.
func (n *native) Handoff() { n.exit() }
func (n *native) RequestNotifications() {
	if !n.IsOpen() {
		return
	}
	if n.notifications == 0 {
		n.evaluate("window.cuejackError('Run Cuejack.app to enable notifications.')")
		return
	}
	if n.permission == 0 {
		n.permission = objc.NewBlock(func(_ objc.Block, granted bool, _ objc.ID) { n.readNotifications() })
	}
	// macOS asks once; after a no, only System Settings turns them on.
	if n.noteState.Load() == noteDenied {
		n.OpenURL(permissions.PaneNotifications)
		return
	}
	n.notifications.Send(sel("requestAuthorizationWithOptions:completionHandler:"), uint64(4), n.permission)
}
func (n *native) notify(note menubar.Notification) {
	if !strings.HasSuffix(n.assets, filepath.Join("Resources", "assets", "brand")) {
		return
	}
	if n.notifications == 0 {
		return
	}
	content := newObject("UNMutableNotificationContent")
	defer content.Send(sel("release"))
	content.Send(sel("setTitle:"), str(note.Title))
	content.Send(sel("setBody:"), str(note.Body))
	if note.Category != "" {
		content.Send(sel("setCategoryIdentifier:"), str(note.Category))
	}
	request := cls("UNNotificationRequest").Send(sel("requestWithIdentifier:content:trigger:"), str(note.ID), content, objc.ID(0))
	n.notifications.Send(sel("addNotificationRequest:withCompletionHandler:"), request, objc.ID(0))
}

// notificationCategories registers the paired device's notification with
// its "Revoke…" action. The action brings the app forward (foreground)
// and is marked destructive; it revokes nothing by itself.
func (n *native) notificationCategories() {
	const destructive, foreground = 2, 4
	action := cls("UNNotificationAction").Send(sel("actionWithIdentifier:title:options:"), str(menubar.RevokeAction), str("Revoke…"),
		uint64(destructive|foreground))
	category := cls("UNNotificationCategory").Send(sel("categoryWithIdentifier:actions:intentIdentifiers:options:"), str(menubar.PairedCategory),
		cls("NSArray").Send(sel("arrayWithObject:"), action), cls("NSArray").Send(sel("array")), uint64(0))
	n.notifications.Send(sel("setNotificationCategories:"), cls("NSSet").Send(sel("setWithObject:"), category))
}

// notificationResponse handles a chosen notification action: Revoke… opens
// the popover (showAnywhere) and asks the controller for device-revoke, which
// reads the device again and asks the owner to confirm. A popover that does not
// show refuses it, and its page says so when it next opens. Any other
// response does nothing.
func (n *native) notificationResponse(response objc.ID) {
	request := response.Send(sel("notification")).Send(sel("request"))
	raw, ok := menubar.NotificationAction(goString(request.Send(sel("identifier"))), goString(response.Send(sel("actionIdentifier"))))
	// Before the worker starts (an action that launched the app) there is
	// no controller to ask; the owner revokes from the card.
	if !ok || n.worker == nil {
		return
	}
	if !n.open.Load() {
		n.showAnywhere()
	}
	if !n.open.Load() {
		n.refused = "Nothing was revoked: Cuejack could not open here. Revoke the device in Settings."
		return
	}
	if err := n.worker.Submit(raw); err != nil {
		n.evaluate("window.cuejackError(" + jsonString(err.Error()) + ")")
		return
	}
	n.busy(n.workerBusy())
}

// Delegate delivery uses selectors; formal protocol metadata is optional.
// Loading a framework does not guarantee that its protocol metadata is present.
func (n *native) registerBridge(name string, lookup func(string) *objc.Protocol) (objc.Class, error) {
	super, err := requireObject(cls("NSObject"), "bridge superclass NSObject")
	if err != nil {
		return 0, err
	}
	var protocols []*objc.Protocol
	var missing []string
	for _, name := range bridgeProtocols {
		if protocol := lookup(name); protocol != nil {
			protocols = append(protocols, protocol)
		} else {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		fmt.Fprintln(os.Stderr, "menubar: protocol metadata missing; using delegate selectors:", strings.Join(missing, ", "))
	}
	return objc.RegisterClass(name, objc.Class(super), protocols, nil, []objc.MethodDef{
		{Cmd: sel("userNotificationCenter:willPresentNotification:withCompletionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ objc.ID, completion objc.Block) {
			options := uint64(0)
			if !n.open.Load() {
				options = 16 | 8
			} // banner and Notification Center list
			invokeBlock(completion, uintptr(options))
		}},
		{Cmd: sel("userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, response objc.ID, completion objc.Block) {
			n.notificationResponse(response)
			invokeBlock(completion)
		}},
		{Cmd: sel("toggle:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { n.toggle() }},
		{Cmd: sel("earClicked:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { n.earClicked() }},
		{Cmd: sel("itemMoved:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { n.iconRefresh.resample(); n.wake() }},
		{Cmd: sel("webViewWebContentProcessDidTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { n.asks.Closed(); n.load() }},
		{Cmd: sel("popoverDidClose:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { n.shown(false, false) }},
		{Cmd: sel("userContentController:didReceiveScriptMessage:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, message objc.ID) {
			// Restrict the handler to the main frame of our original page.
			if !objc.Send[bool](message.Send(sel("frameInfo")), sel("isMainFrame")) {
				return
			}
			body := message.Send(sel("body"))
			if !objc.Send[bool](body, sel("isKindOfClass:"), objc.Class(cls("NSString"))) {
				return
			}
			raw := []byte(goString(body))
			a, e := menubar.DecodeAction(raw)
			if e == nil && a.Action == "song" {
				// The page has names while the popover is closed too, and shows them right at the next opening.
				n.evaluate(menubar.SongScript())
				return
			}
			if e == nil && a.Action == "ready" {
				n.given = "" // a page that has loaded had none
			}
			if !n.open.Load() {
				return
			}
			if e == nil && a.Action == "quit" {
				n.Quit() // Quit must remain available during a blocked service call.
				return
			}
			// These two do not go through the worker: it may wait for a question.
			if e == nil && a.Action == "sheet-answer" {
				n.asks.Answer(a.ID, *a.Value)
				return
			}
			if e == nil && a.Action == "ready" {
				n.newPage()
				return
			}
			if e == nil && a.Action == "copy" {
				// A pasteboard write is a UI effect on this thread; it needs no worker.
				n.evaluate(menubar.CopyAnswer(a, n))
				return
			}
			if e == nil && a.Action == "theme" {
				// The page has it already; a page that loads again has it too.
				n.theme = a.Text
				if e = n.themes.Save(a.Text); e == nil {
					return
				}
			} else if e == nil {
				e = n.worker.Submit(raw)
			}
			if e != nil {
				n.evaluate("window.cuejackError(" + jsonString(e.Error()) + ")")
			} else {
				n.busy(n.workerBusy())
			}
		}},
	})
}
