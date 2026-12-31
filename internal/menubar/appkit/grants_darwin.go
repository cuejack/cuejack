//go:build darwin

package appkit

import (
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/cuejack/cuejack/internal/permissions"
)

// allFilesProof is macOS's own list of grants, of this Mac: every account may read
// it, but only a process with Full Disk Access can open it. The list of an account
// is not on every Mac (macOS 27.2 has none).
const allFilesProof = "/Library/Application Support/com.apple.TCC/TCC.db"

// opens says if this process can open a file, which is closed at once and never
// read: Full Disk Access has no call.
func opens(path string) (yes, ok bool) {
	f, err := os.Open(path)
	if err == nil {
		f.Close()
	}
	return granted(err)
}

// granted is what an open says of the grant: macOS refuses with EPERM. Not ok is
// unknown, as when the file is not there or its own mode keeps us out (EACCES).
func granted(err error) (yes, ok bool) {
	return err == nil, err == nil || errors.Is(err, syscall.EPERM)
}

// Grants reads the macOS grants that count for this process: macOS judges the
// process that is responsible for it, so a child of the daemon reads what the
// daemon's agents get. Reading asks nobody anything. With ask, it also asks macOS
// for that one, which puts Cuejack into the list of its System Settings pane. What
// cannot be read is not in the answer.
func Grants(ask string) map[string]bool {
	out := map[string]bool{}
	if yes, ok := opens(allFilesProof); ok {
		out[permissions.AllFiles] = yes
	}
	if loadFrameworks() != nil {
		return out
	}
	call := func(name string) (yes, ok bool) {
		f, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
		if err != nil {
			return false, false
		}
		r, _, _ := purego.SyscallN(f)
		return r&0xff != 0, true
	}
	switch ask {
	case permissions.Screen:
		call("CGRequestScreenCaptureAccess")
	case permissions.Control:
		if f, err := purego.Dlsym(purego.RTLD_DEFAULT, "AXIsProcessTrustedWithOptions"); err == nil {
			options := cls("NSDictionary").Send(sel("dictionaryWithObject:forKey:"), cls("NSNumber").Send(sel("numberWithBool:"), true), str("AXTrustedCheckOptionPrompt"))
			purego.SyscallN(f, uintptr(options))
		}
	}
	for id, name := range map[string]string{permissions.Screen: "CGPreflightScreenCaptureAccess", permissions.Control: "AXIsProcessTrusted"} {
		if yes, ok := call(name); ok {
			out[id] = yes
		}
	}
	return out
}

// guide is the small panel at the System Settings window that says what to turn
// on. It takes no focus and no click.
type guide struct {
	grant string // "" when there is none
	since time.Time
	seen  bool // the window of System Settings was there
	shown bool
	panel objc.ID
}

// settingsWindow is where System Settings is on the screen.
type settingsWindow struct {
	there bool
	front bool // no other app's window is before it
	frame rect // from the main display's top left
}

const guideW, guideH = 330.0, 60.0

// guideWaits bounds the wait for the window of System Settings.
const guideWaits = 20 * time.Second

func (n *native) Guide(grant string) {
	n.guide.grant, n.guide.since, n.guide.seen = grant, time.Now(), false
}

// guideTick keeps the panel at the window while it is in front, and ends it when
// the grant is there or the window is gone; gone is then the grant that is missing.
func (n *native) guideTick(now time.Time) (gone string) {
	g := &n.guide
	if g.grant == "" {
		return ""
	}
	w := n.settingsOf()
	g.seen = g.seen || w.there
	granted := n.model.Setup.Permissions != nil && n.model.Setup.Permissions.Allows(g.grant)
	if granted || !w.there && (g.seen || now.Sub(g.since) > guideWaits) {
		if !granted {
			gone = g.grant
		}
		g.grant = ""
	}
	if g.grant == "" || !w.front {
		if g.shown {
			g.panel.Send(sel("orderOut:"), objc.ID(0))
			g.shown = false
		}
		return gone
	}
	if g.panel == 0 {
		g.panel = n.newGuide()
	}
	screen := objc.Send[rect](cls("NSScreen").Send(sel("screens")).Send(sel("firstObject")), sel("frame")).Size
	g.panel.Send(sel("setFrameOrigin:"), guideAt(w.frame, screen))
	if !g.shown {
		g.panel.Send(sel("orderFrontRegardless"))
		g.shown = true
	}
	return ""
}

// guideAt is the panel's place (AppKit's, from the main display's bottom left):
// under the window, or at its foot when the display ends there.
func guideAt(w rect, screen size) point {
	bottom := screen.H - w.Origin.Y - w.Size.H
	y := bottom - guideH - 8
	if y < 8 {
		y = bottom + 12
	}
	return point{X: w.Origin.X + w.Size.W - guideW - 12, Y: y}
}

// findSettings looks for System Settings in the list of windows on the screen,
// front to back. Names and pictures of windows need a grant; owners and places
// do not.
func findSettings() (w settingsWindow) {
	f, err := purego.Dlsym(purego.RTLD_DEFAULT, "CGWindowListCopyWindowInfo")
	if err != nil {
		return w
	}
	apps := cls("NSRunningApplication").Send(sel("runningApplicationsWithBundleIdentifier:"), str("com.apple.systempreferences"))
	app := apps.Send(sel("firstObject"))
	if app == 0 {
		return w
	}
	pid := objc.Send[int32](app, sel("processIdentifier"))
	const onScreen, noDesktop = 1, 16
	r, _, _ := purego.SyscallN(f, onScreen|noDesktop, 0)
	list := objc.ID(r)
	if list == 0 {
		return w
	}
	defer list.Send(sel("release"))
	number := func(d objc.ID, key string) float64 {
		return objc.Send[float64](d.Send(sel("objectForKey:"), str(key)), sel("doubleValue"))
	}
	w.front = true
	for i := range objc.Send[uint64](list, sel("count")) {
		d := list.Send(sel("objectAtIndex:"), i)
		if number(d, "kCGWindowLayer") != 0 {
			continue
		}
		b := d.Send(sel("objectForKey:"), str("kCGWindowBounds"))
		frame := rect{Origin: point{X: number(b, "X"), Y: number(b, "Y")}, Size: size{W: number(b, "Width"), H: number(b, "Height")}}
		// A window of no use is a small one: a tooltip or a helper.
		if frame.Size.W < 200 || frame.Size.H < 200 {
			continue
		}
		if int32(number(d, "kCGWindowOwnerPID")) == pid {
			w.there, w.frame = true, frame
			return w
		}
		w.front = false
	}
	return settingsWindow{}
}

// newGuide is the panel with its words and the app's icon, over other windows.
func (n *native) newGuide() objc.ID {
	const floating = 3
	p := n.newPanel(panelGuide, rect{Size: size{W: guideW, H: guideH}}, floating)
	p.Send(sel("setHasShadow:"), true)
	fillGuide(p.Send(sel("contentView")), n.app.Send(sel("applicationIconImage")))
	return p
}

func fillGuide(view, image objc.ID) {
	view.Send(sel("setWantsLayer:"), true)
	layer := view.Send(sel("layer"))
	layer.Send(sel("setCornerRadius:"), 12.0)
	layer.Send(sel("setBackgroundColor:"), cls("NSColor").Send(sel("windowBackgroundColor")).Send(sel("CGColor")))
	icon := newObject("NSImageView")
	icon.Send(sel("setImage:"), image)
	icon.Send(sel("setFrame:"), rect{Origin: point{X: 12, Y: 14}, Size: size{W: 32, H: 32}})
	view.Send(sel("addSubview:"), icon)
	for _, l := range []struct {
		words, font string
		size, y     float64
		color       string
	}{
		{"Turn on Cuejack in this list", "boldSystemFontOfSize:", 13, 31, "labelColor"},
		{"Not in the list? Press + and choose Cuejack.", "systemFontOfSize:", 11, 13, "secondaryLabelColor"},
	} {
		t := cls("NSTextField").Send(sel("labelWithString:"), str(l.words))
		t.Send(sel("setFont:"), cls("NSFont").Send(sel(l.font), l.size))
		t.Send(sel("setTextColor:"), cls("NSColor").Send(sel(l.color)))
		t.Send(sel("setFrame:"), rect{Origin: point{X: 54, Y: l.y}, Size: size{W: guideW - 64, H: 17}})
		view.Send(sel("addSubview:"), t)
	}
}

// States of the notifications' grant, as macOS numbers them, after 1: 0 is not
// read. They are the menu bar's own: the daemon sends none.
const noteDenied, noteAllowed = 2, 3

// readNotifications asks macOS for the state and nothing of the owner.
func (n *native) readNotifications() {
	if n.notifications == 0 {
		return
	}
	if n.noteRead == 0 {
		n.noteRead = objc.NewBlock(func(_ objc.Block, s objc.ID) {
			n.noteState.Store(1 + objc.Send[int64](s, sel("authorizationStatus")))
		})
	}
	n.notifications.Send(sel("getNotificationSettingsWithCompletionHandler:"), n.noteRead)
}

// tellNotifications gives the page the state when it changed, or again.
func (n *native) tellNotifications(again bool) {
	state := n.noteState.Load()
	if state == n.noteTold && !again {
		return
	}
	n.noteTold = state
	word := map[int64]string{0: "", noteDenied: "denied", noteAllowed: "allowed"}
	n.evaluate("window.cuejackNotify&&window.cuejackNotify(" + jsonString(word[state]) + ")")
}
