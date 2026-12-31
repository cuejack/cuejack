//go:build darwin

package appkit

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var testBridgeSequence atomic.Uint64

// Exercise the same framework loading, class preflight, bridge registration and
// nonvisual runtime lookups as Run. WebKit objects require the primordial
// thread, so query their factories without constructing them in test goroutines. Never call Run/sharedApplication, create a
// status item/window, enter an event loop, or request notification permission.
func TestNativeStartupWithoutGUI(t *testing.T) {
	// A pool is drained on the thread that made it; the goroutine
	// could move threads while it waits (subtests, -race at load).
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	if err := validateClasses(); err != nil {
		t.Fatal(err)
	}
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	for _, name := range bridgeProtocols {
		t.Logf("protocol %s available=%t", name, objc.GetProtocol(name) != nil)
	}
	n := &native{plugins: plugins}
	class, err := n.registerBridge(fmt.Sprintf("CuejackTestBridge%d", testBridgeSequence.Add(1)), objc.GetProtocol)
	if err != nil {
		t.Fatal(err)
	}
	delegate, err := requireObject(objc.ID(class).Send(sel("new")), "test bridge")
	if err != nil {
		t.Fatal(err)
	}
	defer delegate.Send(sel("release"))
	assertBridgeSelectors(t, delegate)
	bundle, err := mainBundle()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("bundle identifier: %q (empty is unbundled)", goString(bundle.Send(sel("bundleIdentifier"))))
	// Only query method availability for UI factories; do not invoke them.
	for _, check := range []struct {
		class, method string
		instance      bool
	}{
		{"NSApplication", "sharedApplication", false},
		{"WKWebView", "initWithFrame:configuration:", true},
		{"WKWebViewConfiguration", "new", false},
		{"WKWebViewConfiguration", "userContentController", true},
		{"WKWebsiteDataStore", "nonPersistentDataStore", false},
		{"NSPopover", "setContentViewController:", true},
		{"NSStatusBar", "systemStatusBar", false},
		{"NSStatusBar", "statusItemWithLength:", true},
		{"UNUserNotificationCenter", "currentNotificationCenter", false},
		{"UNUserNotificationCenter", "setNotificationCategories:", true},
		{"UNMutableNotificationContent", "setCategoryIdentifier:", true},
		{"UNNotificationAction", "actionWithIdentifier:title:options:", false},
		{"UNNotificationCategory", "categoryWithIdentifier:actions:intentIdentifiers:options:", false},
		{"NSSet", "setWithObject:", false},
		{"NSImage", "initWithContentsOfFile:", true},
		{"NSImage", "imageWithSystemSymbolName:accessibilityDescription:", false},
	} {
		query := "respondsToSelector:"
		if check.instance {
			query = "instancesRespondToSelector:"
		}
		if !objc.Send[bool](cls(check.class), sel(query), sel(check.method)) {
			t.Fatalf("%s does not implement %s", check.class, check.method)
		}
	}
	for _, name := range []string{"menubar-idle", "menubar-working", "menubar-needs-you", "menubar-needs-you-dark"} {
		template := false
		t.Log("loading PDF", name)
		image, err := statusIcon("../../../assets/brand", "idle", name, &template)
		if err != nil {
			t.Fatal(err)
		}
		if template {
			t.Fatalf("bundled PDF %s unexpectedly used SF Symbol", name)
		}
		image.Send(sel("release"))
	}
	template := false
	image, err := statusIcon(t.TempDir(), "idle", "menubar-idle", &template)
	if err != nil {
		t.Fatal(err)
	}
	image.Send(sel("release"))
	if !template {
		t.Fatal("missing PDF did not use template SF Symbol")
	}
	if _, err := statusIcon(t.TempDir(), "unknown", "missing", &template); err == nil {
		t.Fatal("missing PDF and symbol did not return an error")
	}
}

func assertBridgeSelectors(t *testing.T, delegate objc.ID) {
	t.Helper()
	for _, name := range []string{"toggle:", "itemMoved:", "popoverDidClose:", "userContentController:didReceiveScriptMessage:", "userNotificationCenter:willPresentNotification:withCompletionHandler:",
		"userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:"} {
		if !objc.Send[bool](delegate, sel("respondsToSelector:"), sel(name)) {
			t.Fatalf("bridge lacks %s", name)
		}
	}
}

func TestBridgeRegistrationWithMissingProtocols(t *testing.T) {
	// A pool is drained on the thread that made it; the goroutine
	// could move threads while it waits (subtests, -race at load).
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	if err := validateClasses(); err != nil {
		t.Fatal(err)
	}
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	// Each individual nil and all-nil must work, even on systems where all
	// three protocols happen to resolve. Preserve the other actual lookups.
	for _, missing := range append(append([]string{}, bridgeProtocols...), "all") {
		t.Run(missing, func(t *testing.T) {
			n := &native{plugins: plugins}
			n.open.Store(true)
			class, err := n.registerBridge(fmt.Sprintf("CuejackTestBridge%d", testBridgeSequence.Add(1)), func(name string) *objc.Protocol {
				if missing == "all" || name == missing {
					return nil
				}
				return objc.GetProtocol(name)
			})
			if err != nil {
				t.Fatal(err)
			}
			delegate := objc.ID(class).Send(sel("new"))
			defer delegate.Send(sel("release"))
			assertBridgeSelectors(t, delegate)
			delegate.Send(sel("popoverDidClose:"), objc.ID(0))
			if n.open.Load() {
				t.Fatal("delegate selector was not delivered without formal conformance")
			}
		})
	}
}

func TestMissingNativeObjectReturnsError(t *testing.T) {
	if _, err := requireObject(0, "WKWebView"); err == nil || !strings.Contains(err.Error(), "WKWebView is unavailable") {
		t.Fatalf("missing object error: %v", err)
	}
}

// Foundation run loops and NSAppearance values are nonvisual. Reproduce the
// old empty-mode failure without NSApplication, windows or a status item.
func TestNativeConstantsAndDefaultModeWithoutGUI(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	pool := newObject("NSAutoreleasePool")
	c, err := newNativeConstants()
	pool.Send(sel("drain"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.appearances.Send(sel("release"))
	pool = newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	t.Logf("mode=%q aqua=%q darkAqua=%q", goString(c.mode), goString(c.aqua), goString(c.darkAqua))
	if goString(c.mode) == "NSDefaultRunLoopMode" {
		t.Fatal("using the symbol name as the run loop mode")
	}
	for i := 0; i < 100; i++ {
		iteration := newObject("NSAutoreleasePool")
		if c.appearances.Send(sel("objectAtIndex:"), uint64(0)) != c.aqua || c.appearances.Send(sel("objectAtIndex:"), uint64(1)) != c.darkAqua {
			t.Fatal("appearance constants not retained and reused")
		}
		appearance := cls("NSAppearance").Send(sel("appearanceNamed:"), c.darkAqua)
		match := appearance.Send(sel("bestMatchFromAppearancesWithNames:"), c.appearances)
		if match == 0 || !objc.Send[bool](match, sel("isEqualToString:"), c.darkAqua) {
			t.Fatal("real dark appearance is not matched by cached names")
		}
		iteration.Send(sel("drain"))
	}
	fired := false
	block := objc.NewBlock(func(_ objc.Block, _ objc.ID) { fired = true })
	defer block.Release()
	timer := cls("NSTimer").Send(sel("timerWithTimeInterval:repeats:block:"), float64(0), false, block)
	defer timer.Send(sel("invalidate"))
	loop := cls("NSRunLoop").Send(sel("currentRunLoop"))
	loop.Send(sel("addTimer:forMode:"), timer, c.mode)
	var runMode func(objc.ID, float64, bool) int32
	purego.RegisterLibFunc(&runMode, purego.RTLD_DEFAULT, "CFRunLoopRunInMode")
	wrongStart := time.Now()
	wrongResult := runMode(str("NSDefaultRunLoopMode"), .02, true)
	t.Logf("wrong mode result=%d fired=%t elapsed=%s", wrongResult, fired, time.Since(wrongStart))
	if wrongResult != 1 || fired { // kCFRunLoopRunFinished: no sources in this mode.
		t.Fatal("negative control unexpectedly serviced the real default mode")
	}
	start := time.Now()
	for !fired {
		if result := runMode(c.mode, .5, true); result == 1 && !fired { // Finished: the timer is not in this mode.
			t.Fatal("resolved default mode did not service timer")
		}
	}
	t.Logf("correct mode blocked for %s and delivered the timer", time.Since(start))
}
