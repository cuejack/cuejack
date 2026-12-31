//go:build darwin

package appkit

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type nativeConstants struct {
	mode, aqua, darkAqua, appearances objc.ID
}

// These symbols contain NSString pointers, not their C symbol names. In
// particular NSDefaultRunLoopMode is "kCFRunLoopDefaultMode". Passing the
// symbol's spelling creates an empty mode that does not service AppKit.
func exportedString(name string) (objc.ID, error) {
	address, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
	if err != nil {
		return 0, fmt.Errorf("menubar: constant %s: %w", name, err)
	}
	pointer := *(*unsafe.Pointer)(unsafe.Pointer(&address))
	return requireObject(*(*objc.ID)(pointer), "constant "+name)
}

func newNativeConstants() (nativeConstants, error) {
	var c nativeConstants
	for _, entry := range []struct {
		name string
		id   *objc.ID
	}{
		{"NSDefaultRunLoopMode", &c.mode},
		{"NSAppearanceNameAqua", &c.aqua},
		{"NSAppearanceNameDarkAqua", &c.darkAqua},
	} {
		id, err := exportedString(entry.name)
		if err != nil {
			return c, err
		}
		*entry.id = id // Framework constants live for the process lifetime.
	}
	var err error
	c.appearances, err = requireObject(cls("NSArray").Send(sel("alloc")).Send(sel("initWithObjects:count:"), []objc.ID{c.aqua, c.darkAqua}, uint64(2)), "appearance names")
	return c, err
}

var bridgeProtocols = []string{"WKScriptMessageHandler", "NSPopoverDelegate", "UNUserNotificationCenterDelegate"}

// Validate all native classes before creating any UI. Registered system classes
// remain loaded for the process lifetime; cls/newObject can then use them safely.
// This includes classes used later by owner actions and notification delivery.
var requiredClasses = []string{
	"NSObject", "NSAutoreleasePool", "NSString", "NSArray", "NSDate", "NSBundle",
	"NSApplication", "NSViewController", "NSPopover", "NSStatusBar", "NSImage",
	"WKWebView", "WKWebViewConfiguration", "WKWebsiteDataStore", "WKUserContentController",
	"UNUserNotificationCenter", "UNMutableNotificationContent", "UNNotificationRequest", "UNNotificationAction", "UNNotificationCategory", "NSSet",
	"NSScreen", "NSNotificationCenter", "NSFont", "NSURL", "NSWorkspace",
	"NSPanel", "NSTextField", "NSImageView", "NSRunningApplication", "NSDictionary", "NSButton", "NSColor", "NSBezierPath", "NSNumber", "NSData",
	"CALayer", "CAShapeLayer", "CATextLayer", "CAKeyframeAnimation", "CAMediaTimingFunction", "CATransaction",
}

func loadFrameworks() error {
	for _, name := range []string{"AppKit", "WebKit", "UserNotifications"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			return fmt.Errorf("menubar: load %s: %w", name, err)
		}
	}
	return loadQuartzCore()
}

func validateClasses() error {
	for _, name := range requiredClasses {
		if _, err := requireObject(cls(name), "class "+name); err != nil {
			return err
		}
	}
	return nil
}

func requireObject(id objc.ID, name string) (objc.ID, error) {
	if id == 0 {
		return 0, fmt.Errorf("menubar: %s is unavailable", name)
	}
	return id, nil
}

// These lookups create no application, window, status item, event loop or dialog.
// A nil bundle identifier means an unbundled CLI; notifications are disabled.
func mainBundle() (objc.ID, error) {
	return requireObject(cls("NSBundle").Send(sel("mainBundle")), "main bundle")
}

func webConfiguration() (objc.ID, error) {
	config, err := requireObject(newObject("WKWebViewConfiguration"), "WKWebViewConfiguration")
	if err != nil {
		return 0, err
	}
	store, err := requireObject(cls("WKWebsiteDataStore").Send(sel("nonPersistentDataStore")), "nonpersistent WebKit data store")
	if err != nil {
		config.Send(sel("release"))
		return 0, err
	}
	config.Send(sel("setWebsiteDataStore:"), store)
	if _, err := requireObject(config.Send(sel("userContentController")), "WebKit content controller"); err != nil {
		config.Send(sel("release"))
		return 0, err
	}
	return config, nil
}

// A damaged or unbundled install uses SF Symbols. If both sources fail,
// report a startup error rather than passing a nil image to AppKit.
func statusIcon(assets, state, name string, template *bool) (objc.ID, error) {
	image := cls("NSImage").Send(sel("alloc")).Send(sel("initWithContentsOfFile:"), str(filepath.Join(assets, name+".pdf")))
	if image != 0 {
		return image, nil
	}
	*template = true
	symbol := map[string]string{"idle": "rectangle.stack", "working": "rectangle.stack.fill", "needs-you": "exclamationmark.bubble.fill"}[state]
	if !objc.Send[bool](cls("NSImage"), sel("respondsToSelector:"), sel("imageWithSystemSymbolName:accessibilityDescription:")) {
		return 0, fmt.Errorf("menubar: brand image %s is unavailable and NSImage does not support SF Symbols", name)
	}
	image = cls("NSImage").Send(sel("imageWithSystemSymbolName:accessibilityDescription:"), str(symbol), str("Cuejack "+state))
	if _, err := requireObject(image, "brand image "+name+" and SF Symbol "+symbol); err != nil {
		return 0, err
	}
	image.Send(sel("retain"))
	fmt.Fprintln(os.Stderr, "menubar: brand asset missing; using SF Symbol for", state)
	return image, nil
}
