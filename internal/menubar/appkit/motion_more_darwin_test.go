//go:build darwin

package appkit

import (
	"fmt"
	"math"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The "+N" of the 500-task limit fits whole in the strip and the island: its text frame
// and the row are sized from the rendered count (AppKit is loaded for the
// font, no application is made).
func TestMoreCountFitsAtTheTaskLimit(t *testing.T) {
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		t.Fatal(err)
	}
	e := deals("a", "b", "c", "d", "e", "f")
	e.Count = task.MaxStatusTasks
	for name, r := range map[string]miniRow{"island": islandRow, "strip": stripRow} {
		_, hidden, _ := rowCards(e)
		text := more(hidden)
		if text != "+494" {
			t.Fatalf("%s: %q", name, text)
		}
		glyphs := textWidth(text, r.fontPt, moreWeight)
		if glyphs < 3*r.fontPt*.5 {
			t.Fatalf("%s: the font was not measured: %.1f", name, glyphs)
		}
		cards := float64(len(e.Cards))*(r.card.W+r.gap) - r.gap
		if r.deck > 0 {
			cards += r.deck + 4
		}
		if r.moreWidth(e) < glyphs || r.width(e) < cards+3+glyphs {
			t.Fatalf("%s: frame %.1f, row %.1f for %.1f pt of text", name, r.moreWidth(e), r.width(e), glyphs)
		}
	}
	if _, hidden, _ := rowCards(menubar.MotionEvent{Count: 1, Cards: []menubar.MotionCard{{}}}); more(hidden) != "" {
		t.Fatal("a +N without hidden cards")
	}
}

// In the strip's start, each held card keeps its own queued edge, as in
// a deal; only the cards that started take the working face. The burn's
// frames are drawn once per size and color.
func TestHeldCardsKeepTheirQueuedEdge(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for _, f := range []string{"AppKit", "QuartzCore"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+f+".framework/"+f, purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			t.Fatal(err)
		}
	}
	if err := loadQuartzCore(); err != nil {
		t.Fatal(err)
	}
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	n := &native{plugins: plugins}
	p := darkPalette
	strip := stripRow
	strip.mono = p.tint
	for _, r := range []miniRow{strip} {
		for _, reduce := range []bool{false} {
			for _, kind := range []string{menubar.MotionDeal, menubar.MotionStart} {
				e := menubar.MotionEvent{Kind: kind, Count: 1, Tasks: []string{"started"}, Cards: []menubar.MotionCard{{Harness: "claude", Task: "started"}}, Held: []menubar.MotionCard{{Harness: "codex", Task: "waiting", Queued: true}}}
				root := newLayer("CALayer", square(100))
				transaction(func() { n.fillRow(root, r, e, 0, 0, p, 2, .15) })
				layers := root.Send(sel("sublayers"))
				first := uint64(0)
				if kind == menubar.MotionDeal {
					first = 1 // the deck
				}
				live, queued, _, _ := r.edges(p)
				edge := func(i uint64) objc.ID { return layers.Send(sel("objectAtIndex:"), i).Send(sel("borderColor")) }
				if !objc.Send[bool](edge(first), sel("isEqual:"), queued) {
					t.Errorf("%s, strip %t, reduced %t: the held queued card lost its queued edge", kind, r.mono != "", reduce)
				}
				if !objc.Send[bool](edge(first+1), sel("isEqual:"), live) {
					t.Errorf("%s, strip %t, reduced %t: the play's card has no working edge", kind, r.mono != "", reduce)
				}
			}
		}
	}
	for i := 0; i < 3; i++ {
		masks, embers := n.burnImages(28, 38, 2, stripRow.radius, p.glow)
		if len(masks) != burnFrameCount || len(embers) != burnFrameCount || len(n.burns) != 1 {
			t.Fatalf("the burn's frames were drawn again: %d sizes", len(n.burns))
		}
	}
}

// A failure in the strip is the whole card, solid: its face covers the
// card and does not reach the next one. A NOGO is reversed, also when its
// task failed too, a failed task
// has no logo on its face; a GO has no such face.
func TestStripNogoStaysInItsCard(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	strip := stripRow
	strip.mono = darkPalette.tint
	e := menubar.MotionEvent{Kind: menubar.MotionReport, Count: 3, Cards: []menubar.MotionCard{{Harness: "claude", Verdict: ownerview.VerdictNogo, Broken: true}, {Harness: "claude", Verdict: ownerview.VerdictGo}, {Harness: "claude", Broken: true}}}
	root := newLayer("CALayer", square(100))
	transaction(func() { n.fillRow(root, strip, e, 0, 0, darkPalette, 2, 0) })
	cards := root.Send(sel("sublayers"))
	nogo, goes := cards.Send(sel("objectAtIndex:"), uint64(0)), cards.Send(sel("objectAtIndex:"), uint64(1))
	if got := objc.Send[uint64](goes.Send(sel("sublayers")), sel("count")); got != 1 {
		t.Fatalf("a GO card has %d layers, want its logo only", got)
	}
	whole := func(name string, card objc.ID) (face objc.ID) {
		for i := range objc.Send[uint64](card.Send(sel("sublayers")), sel("count")) {
			f := objc.Send[rect](card.Send(sel("sublayers")).Send(sel("objectAtIndex:"), i), sel("frame"))
			if f.Origin.X < 0 || f.Origin.Y < 0 || f.Origin.X+f.Size.W > strip.card.W || f.Origin.Y+f.Size.H > strip.card.H {
				t.Errorf("layer %d of a %s lies outside its card: %+v", i, name, f)
			}
		}
		face = card.Send(sel("sublayers")).Send(sel("lastObject"))
		if f := objc.Send[rect](face, sel("frame")); f.Size.W != strip.card.W || f.Size.H != strip.card.H {
			t.Errorf("a %s's face is %+v, want the whole card", name, f)
		}
		return face
	}
	face, broken := whole("NOGO", nogo), whole("failed task", cards.Send(sel("objectAtIndex:"), uint64(2)))
	if mark := broken.Send(sel("sublayers")).Send(sel("firstObject")); !objc.Send[bool](mark, sel("isKindOfClass:"), cls("CAShapeLayer")) {
		t.Error("a failed task's face has no cross")
	}
	logo := face.Send(sel("sublayers")).Send(sel("firstObject"))
	if a := objc.Send[float64](logo.Send(sel("valueForKeyPath:"), str("transform.rotation.z")), sel("doubleValue")); math.Abs(math.Abs(a)-math.Pi) > 1e-6 {
		t.Errorf("a NOGO's logo is turned by %v, want half a circle", a)
	}
}

// The reduced island fades in from 0 and out to 0 and stays clear after
// the fade-out: the delayed leave must not hold opacity 1 before it
// starts. An offscreen CARenderer draws frames at chosen times, so no
// sleep and no window.
func TestReducedIslandFadesInAndOut(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		t.Fatal(err)
	}
	if err := loadQuartzCore(); err != nil {
		t.Fatal(err)
	}
	metal, err := purego.Dlopen("/System/Library/Frameworks/Metal.framework/Metal", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		t.Fatal(err)
	}
	var device func() objc.ID
	purego.RegisterLibFunc(&device, metal, "MTLCreateSystemDefaultDevice")
	dev := device()
	if dev == 0 {
		t.Skip("no Metal device")
	}
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	desc := cls("MTLTextureDescriptor").Send(sel("texture2DDescriptorWithPixelFormat:width:height:mipmapped:"), uint64(80), uint64(4), uint64(4), false)
	desc.Send(sel("setUsage:"), uint64(1|4))
	desc.Send(sel("setStorageMode:"), uint64(0))
	tex := dev.Send(sel("newTextureWithDescriptor:"), desc)
	queue := dev.Send(sel("newCommandQueue"))
	qc, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		t.Fatal(err)
	}
	key, err := purego.Dlsym(qc, "kCARendererMetalCommandQueue")
	if err != nil {
		t.Fatal(err)
	}
	opts := cls("NSDictionary").Send(sel("dictionaryWithObject:forKey:"), queue, *(*objc.ID)(unsafe.Add(nil, key)))
	ren := cls("CARenderer").Send(sel("rendererWithMTLTexture:options:"), tex, opts)
	type region struct{ x, y, z, w, h, d uint64 }
	real := caNow
	t0 := real()
	caNow = func() float64 { return t0 }
	defer func() { caNow = real }()
	alpha := func(at float64) float64 {
		// The renderer draws over the texture: clear it first.
		clear := make([]byte, 4*4*4)
		tex.Send(sel("replaceRegion:mipmapLevel:withBytes:bytesPerRow:"), region{w: 4, h: 4, d: 1}, uint64(0), &clear[0], uint64(16))
		cls("CATransaction").Send(sel("flush"))
		ren.Send(sel("beginFrameAtTime:timeStamp:"), at, uintptr(0))
		ren.Send(sel("addUpdateRect:"), square(4))
		ren.Send(sel("render"))
		ren.Send(sel("endFrame"))
		done := queue.Send(sel("commandBuffer"))
		done.Send(sel("commit"))
		done.Send(sel("waitUntilCompleted"))
		px := make([]byte, 4*4*4)
		tex.Send(sel("getBytes:bytesPerRow:fromRegion:mipmapLevel:"), &px[0], uint64(16), region{w: 4, h: 4, d: 1}, uint64(0))
		return float64(px[3]) / 255
	}
	for _, reduce := range []bool{true} {
		in, out := reducedFade.Seconds(), reducedFade.Seconds()
		total := (planIsland(playSpec{kind: menubar.MotionDeal, n: 1, reduce: true}).last + playHold).Seconds()
		bg := newLayer("CALayer", square(4))
		bg.Send(sel("setBackgroundColor:"), cgColor("#ffffff"))
		root := newLayer("CALayer", square(4))
		root.Send(sel("addSublayer:"), bg)
		t0 = real()
		transaction(func() {
			ren.Send(sel("setLayer:"), root)
			ren.Send(sel("setBounds:"), square(4))
			reducedEnter(bg, caNow())
			reducedLeave(bg, caNow()+total-out)
		})
		for _, c := range []struct {
			s, lo, hi float64
		}{
			{0, 0, .02},
			{in / 2, .4, .6},
			{in + .01, .98, 1},
			{total - out - .01, .98, 1},
			{total - out/2, .02, .98},
			{total + .01, 0, .02},
			{total + 5, 0, .02},
		} {
			if got := alpha(t0 + c.s); got < c.lo || got > c.hi {
				t.Errorf("reduce %t at %.3f s: opacity %.3f, want %.2f..%.2f", reduce, c.s, got, c.lo, c.hi)
			}
		}
	}
}

// A move of the item's window, delivered to the bridge as itemMoved:,
// makes the next icon check due at once, so a fold or unfold changes the
// gate without waiting for the 1 s sample.
func TestItemMoveResamplesAtOnce(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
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
	now := time.Now()
	if !n.iconRefresh.due(now, "idle") || n.iconRefresh.due(now, "idle") {
		t.Fatal("refresh not limited")
	}
	delegate.Send(sel("itemMoved:"), objc.ID(0))
	if !n.iconRefresh.due(now, "idle") {
		t.Fatal("itemMoved: did not resample")
	}
}
