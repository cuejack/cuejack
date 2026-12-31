//go:build darwin

package appkit

import (
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/ebitengine/purego/objc"
)

// The click on the ear. The island's window lets every click through, so a
// second small one lies on the ear at rest and takes the clicks on its shape.

// earSpot is an ear at rest: its look and its screen. Without needs, none.
type earSpot struct {
	s   islandScreen
	ear earLook
}

// rect is the ear on the screen.
func (p earSpot) rect() rect { return p.s.onScreen(p.s.earRect(p.ear)) }

// earTint is how dark the ear's window is on the ear, which is black: a clear
// part takes no click, and this much does (measured at .01).
const earTint = .02

// earTakesClicks keeps the ear's window on the ear that stands. An ear that
// comes has it when it is there, one that changes in place keeps it meanwhile.
// As the ear goes, until a play in the island is over (the ear lies under one
// that fades out) and in another mode there is none.
func (n *native) earTakesClicks(now time.Time) {
	var want earSpot
	if st := n.stage; st != nil && st.ear.on() && n.play.route != routeIsland && n.gate().mode == task.MenuBarMotionIsland {
		want = earSpot{st.s, st.ear}
	}
	if want == n.spot {
		return
	}
	if want.ear.on() && now.Before(n.earBusy) {
		if want.s == n.spot.s {
			return
		}
		want = earSpot{}
	}
	was := n.spot
	n.spot = want
	switch {
	case n.rootOf != nil: // a test without windows
	case want.ear.on():
		n.placeEarWindow()
	case was.ear.on():
		n.earWindow.Send(sel("orderOut:"), objc.ID(0))
	}
}

// placeEarWindow puts the ear's window on spot: a button without a picture, and
// the island's shape there, which the window cuts to the ear.
func (n *native) placeEarWindow() {
	r := n.spot.rect()
	if n.earWindow == 0 {
		n.earWindow = n.newPanel(panelEar, r, islandLevel(n.open.Load()))
		view := n.earWindow.Send(sel("contentView"))
		view.Send(sel("setWantsLayer:"), true)
		n.earButton, n.earShape = newEarButton(n.delegate), newLayer("CAShapeLayer", rect{})
		n.earShape.Send(sel("setFillColor:"), nsColor("#000000", earTint).Send(sel("CGColor")))
		n.earShape.Send(sel("retain"))
		view.Send(sel("addSubview:"), n.earButton)
		view.Send(sel("layer")).Send(sel("addSublayer:"), n.earShape)
	}
	n.earWindow.Send(sel("setFrame:display:"), r, true)
	n.earButton.Send(sel("setFrameSize:"), r.Size)
	n.earButton.Send(sel("setAccessibilityLabel:"), str(n.spot.ear.spoken()))
	transaction(func() { n.spot.shape(n.earShape) })
	n.frontIsland(n.earWindow)
}

// shape gives layer the ear's shape, where layer lies in a window at the ear's
// rect whose vertical axis goes up: the path's goes down.
func (p earSpot) shape(layer objc.ID) {
	in, h := p.s.earRect(p.ear), islandWindowH(p.s)
	setKey(layer, "transform.scale.y", 1)
	layer.Send(sel("setFrame:"), rect{Origin: point{X: -in.Origin.X, Y: in.Origin.Y + in.Size.H - h}, Size: size{W: islandWindowW, H: h}})
	setKey(layer, "transform.scale.y", -1)
	layer.Send(sel("setPath:"), cgPath(false, islandPath(p.s.home(p.ear))))
}

// newEarButton is the ear for the mouse and for a screen reader. It acts as the
// mouse goes down: the popover closes by itself as the mouse goes up outside it,
// and a button that acted then would open it again (measured).
func newEarButton(target objc.ID) objc.ID {
	b := newObject("NSButton")
	b.Send(sel("setBordered:"), false)
	b.Send(sel("setTitle:"), str(""))
	b.Send(sel("setButtonType:"), int64(5)) // NSButtonTypeMomentaryChange: a press draws nothing
	b.Send(sel("setTarget:"), target)
	b.Send(sel("setAction:"), sel("earClicked:"))
	b.Send(sel("sendActionOn:"), uint64(1<<1)) // NSEventMaskLeftMouseDown
	b.Send(sel("setAccessibilityRole:"), str("AXButton"))
	b.Send(sel("setAccessibilityHelp:"), str("Opens Cuejack"))
	return b
}

// earClicked closes the popover, or opens it under the ear at the first need.
func (n *native) earClicked() {
	if !n.closes() && n.spot.ear.on() {
		n.show(n.hang(n.spot.rect()), true)
	}
}

// showAnywhere shows the popover under the icon, under the ear when the icon is
// hidden, or under the middle of the menu bar on the display with the focus. An
// icon that is hidden is parked at a corner of the screen, so the popover never
// hangs from that one.
func (n *native) showAnywhere() {
	switch {
	case n.gate().visible:
		n.show(n.button, false)
	case n.spot.ear.on():
		n.show(n.hang(n.spot.rect()), false)
	default:
		if d := n.where(); d.known {
			n.show(n.hang(d.screen.topMiddle()), false)
		}
	}
}

// hang gives the view that the popover hangs from at r on the screen, in a
// window of its own: the ear may change and go while the popover is open. The
// popover takes the window's level. It may be on a full-screen display.
func (n *native) hang(r rect) objc.ID {
	const fullScreenAuxiliary = 1 << 8
	if n.anchor == 0 {
		n.anchor = n.newPanel(panelAnchor, r, islandStatusLevel)
		n.anchor.Send(sel("setCollectionBehavior:"), uint64(islandSpaces|fullScreenAuxiliary))
	}
	n.anchor.Send(sel("setFrame:display:"), r, true)
	n.anchor.Send(sel("orderFrontRegardless"))
	return n.anchor.Send(sel("contentView"))
}

// unhang takes hang's window away, once the popover has closed.
func (n *native) unhang() {
	if n.anchor != 0 {
		n.anchor.Send(sel("orderOut:"), objc.ID(0))
	}
}
