//go:build darwin

package appkit

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The island's frames, off screen: a CARenderer draws the island's real
// layers with their animations at any moment of the layer clock, so every
// frame of a play can be looked at enlarged without a
// window. CUEJACK_ISLAND_FRAMES names a directory; without it nothing runs.
//
//	CUEJACK_ISLAND_FRAMES=DIR make test PKGS=./internal/menubar/appkit RUN=TestIslandFrames

// frameCamera renders a layer tree at 2x into a Metal texture.
type frameCamera struct {
	queue, texture, renderer objc.ID
	w, h                     int // pixels
}

func newFrameCamera(t *testing.T, root objc.ID, w, h float64) *frameCamera {
	t.Helper()
	return newZoomCamera(t, root, w, h, 2)
}

// newZoomCamera renders at zoom pixels a point.
func newZoomCamera(t *testing.T, root objc.ID, w, h, zoom float64) *frameCamera {
	t.Helper()
	metal, err := purego.Dlopen("/System/Library/Frameworks/Metal.framework/Metal", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		t.Fatal(err)
	}
	var create func() objc.ID
	purego.RegisterLibFunc(&create, metal, "MTLCreateSystemDefaultDevice")
	device := create()
	c := &frameCamera{w: int(w * zoom), h: int(h * zoom)}
	if device == 0 {
		t.Skip("no Metal device")
	}
	d := cls("MTLTextureDescriptor").Send(sel("texture2DDescriptorWithPixelFormat:width:height:mipmapped:"), uint64(80), uint64(c.w), uint64(c.h), false) // BGRA8Unorm
	d.Send(sel("setUsage:"), uint64(1|4))
	d.Send(sel("setStorageMode:"), uint64(0)) // shared
	c.texture = device.Send(sel("newTextureWithDescriptor:"), d)
	c.queue = device.Send(sel("newCommandQueue"))
	key, err := exportedString("kCARendererMetalCommandQueue")
	if err != nil {
		t.Fatal(err)
	}
	opts := cls("NSDictionary").Send(sel("dictionaryWithObject:forKey:"), c.queue, key)
	c.renderer = cls("CARenderer").Send(sel("rendererWithMTLTexture:options:"), c.texture, opts)
	c.renderer.Send(sel("retain"))
	c.renderer.Send(sel("setLayer:"), root)
	c.renderer.Send(sel("setBounds:"), rect{Size: size{W: w * zoom, H: h * zoom}})
	return c
}

// at is the frame at the layer clock's moment t.
func (c *frameCamera) at(t float64) *image.NRGBA {
	cls("CATransaction").Send(sel("flush"))
	c.renderer.Send(sel("beginFrameAtTime:timeStamp:"), t, uintptr(0))
	c.renderer.Send(sel("addUpdateRect:"), rect{Size: size{W: float64(c.w), H: float64(c.h)}})
	c.renderer.Send(sel("render"))
	c.renderer.Send(sel("endFrame"))
	done := c.queue.Send(sel("commandBuffer"))
	done.Send(sel("commit"))
	done.Send(sel("waitUntilCompleted"))
	buf := make([]byte, c.w*c.h*4)
	type region struct{ x, y, z, w, h, d uint64 }
	c.texture.Send(sel("getBytes:bytesPerRow:fromRegion:mipmapLevel:"), unsafe.Pointer(&buf[0]), uint64(c.w*4), region{w: uint64(c.w), h: uint64(c.h), d: 1}, uint64(0))
	img := image.NewNRGBA(image.Rect(0, 0, c.w, c.h))
	// The texture's first row is the picture's last.
	for y := range c.h {
		src, dst := buf[(c.h-1-y)*c.w*4:], img.Pix[y*img.Stride:]
		for i := 0; i < c.w*4; i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 255
		}
	}
	return img
}

// stageOf is a white (or dark) desktop with a menu bar band, a layer for the
// island's window at its top.
func stageOf(dark bool, w, h, band, zoom float64) (root, host objc.ID) {
	root = newLayer("CALayer", rect{Size: size{W: w * zoom, H: h * zoom}})
	root.Send(sel("setGeometryFlipped:"), true)
	scaled := newLayer("CALayer", rect{Size: size{W: w, H: h}})
	scaled.Send(sel("setAnchorPoint:"), point{})
	scaled.Send(sel("setPosition:"), point{})
	setKey(scaled, "transform.scale", zoom)
	desk, bar := "#f3efe6", "#dfe5df"
	if dark {
		desk, bar = "#3b4650", "#20272d"
	}
	scaled.Send(sel("setBackgroundColor:"), cgColor(desk))
	strip := newLayer("CALayer", rect{Size: size{W: w, H: band}})
	strip.Send(sel("setBackgroundColor:"), cgColor(bar))
	scaled.Send(sel("addSublayer:"), strip)
	host = newLayer("CALayer", rect{Size: size{W: w, H: h}})
	host.Send(sel("setGeometryFlipped:"), true)
	scaled.Send(sel("addSublayer:"), host)
	root.Send(sel("addSublayer:"), scaled)
	return root, host
}

// sheet writes frames, enlarged zoom times (nearest), in rows of cols.
func sheet(t *testing.T, path string, frames []*image.NRGBA, cols, zoom int) {
	t.Helper()
	b := frames[0].Bounds()
	const gap = 6
	rows := (len(frames) + cols - 1) / cols
	out := image.NewNRGBA(image.Rect(0, 0, cols*(b.Dx()*zoom+gap), rows*(b.Dy()*zoom+gap)))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.NRGBA{200, 40, 200, 255}), image.Point{}, draw.Src)
	for i, f := range frames {
		x0, y0 := (i%cols)*(b.Dx()*zoom+gap), (i/cols)*(b.Dy()*zoom+gap)
		row := make([]byte, b.Dx()*zoom*4)
		for y := range b.Dy() {
			src := f.Pix[y*f.Stride:]
			for x := range b.Dx() * zoom {
				copy(row[x*4:], src[x/zoom*4:x/zoom*4+4])
			}
			for k := range zoom {
				copy(out.Pix[out.PixOffset(x0, y0+y*zoom+k):], row)
			}
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(f, out); err != nil {
		t.Fatal(err)
	}
}

// frameCases are the plays, one card and rows.
func frameCases() map[string]menubar.MotionEvent {
	caller := []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "cuejack-orchestrator"}}
	event := func(kind string, cards ...menubar.MotionCard) menubar.MotionEvent {
		e := menubar.MotionEvent{Kind: kind, CallerKey: "/o", Callers: caller}
		for i, c := range cards {
			c.Task = fmt.Sprint(kind, i)
			if c.Harness == "" {
				c.Harness = "codex"
			}
			if c.Name == "" {
				c.Name = "Botein"
			}
			if c.Title == "" {
				c.Title = "Fix the release notes"
			}
			e.Cards, e.Tasks = append(e.Cards, c), append(e.Tasks, c.Task)
			e.Count++
			switch {
			case c.Verdict == ownerview.VerdictNogo:
				e.Rejected++
			case c.Broken:
				e.Broken++
			case c.Verdict == ownerview.VerdictGo:
				e.Passed++
			}
		}
		return e
	}
	report := func(cards ...menubar.MotionCard) menubar.MotionEvent {
		return event(menubar.MotionReport, cards...)
	}
	goCard, nogo, none, failed := menubar.MotionCard{Verdict: ownerview.VerdictGo}, menubar.MotionCard{Verdict: ownerview.VerdictNogo}, menubar.MotionCard{}, menubar.MotionCard{Broken: true}
	claude := func(c menubar.MotionCard) menubar.MotionCard { c.Harness = "claude"; return c }
	fin := func(c menubar.MotionCard) menubar.MotionCard { c.Finalizer = true; return c }
	cases := map[string]menubar.MotionEvent{
		"one-go": report(goCard), "one-nogo": report(nogo), "one-reported": report(none), "one-failed": report(failed),
		"one-deal": event(menubar.MotionDeal, none), "one-cancel": event(menubar.MotionCancel, none), "one-start": event(menubar.MotionStart, none),
		"one-finalizer":  report(fin(claude(goCard))),
		"one-long-name":  report(menubar.MotionCard{Harness: "claude", Verdict: ownerview.VerdictNogo, Name: "release-notes-reviewer-2026-12-for-the-island"}),
		"one-long-title": report(menubar.MotionCard{Verdict: ownerview.VerdictGo, Title: "Fix the release gate for the notch island and its settlement"}),
		"one-chinese":    report(menubar.MotionCard{Harness: "claude", Verdict: ownerview.VerdictNogo, Title: "修复刘海岛的单张报告排版和结算动画，再检查每一帧有没有重叠和对齐"}),
		"row-nogo-first": report(nogo, claude(goCard)),
		"row-nogo-mid":   report(claude(goCard), nogo, goCard),
		"row-6":          report(claude(nogo), goCard, claude(goCard), goCard, claude(goCard), nogo),
		"row-failed":     report(claude(none), failed, nogo, goCard),
		"row-go":         report(goCard, claude(goCard), goCard, claude(goCard)),
		"row-deal":       event(menubar.MotionDeal, none, claude(none), none),
		"row-cancel":     event(menubar.MotionCancel, none, claude(none)),
		"row-start":      event(menubar.MotionStart, none, claude(none)),
		"one-deal-long":  event(menubar.MotionDeal, none),
	}
	long := cases["one-deal-long"]
	long.Callers = []menubar.MotionCaller{{Key: "/o", Harness: "claude", HarnessName: "Claude Code", Name: "release-notes-orchestrator-for-the-island-2026"}}
	cases["one-deal-long"] = long
	for i, w := range boundTasks {
		n := fmt.Sprint(i + 1)
		cases["bond-bind-"+n] = bonds("", "caller", w)
		cases["bond-needs-"+n] = bonds("", "owner", w)
		cases["bond-turn-"+n] = bonds("caller", "owner", w)
		cases["bond-allow-"+n] = bonds("caller", "allowed", w)
		cases["bond-reject-"+n] = bonds("caller", "rejected", w)
		cases["bond-quick-"+n] = bonds("", "allowed", w)
	}
	cases["bond-reject-alone"] = bonds("", "rejected", boundTasks[0])
	cases["bond-quick-row"] = bonds("", "allowed", boundTasks[0], boundTasks[1], boundTasks[2])
	cases["bond-yours"] = bonds("owner", "allowed", boundTasks[1])
	cases["bond-ended"] = bonds("caller", "ended", boundTasks[2])
	cases["bond-row"] = bonds("", "caller", boundTasks[0], boundTasks[1], boundTasks[2])
	cases["bond-row-turn"] = bonds("caller", "owner", boundTasks[0], boundTasks[1], boundTasks[2])
	cases["bond-row-allow"] = bonds("caller", "allowed", boundTasks[0], boundTasks[1], boundTasks[2])
	cases["bond-row-reject"] = bonds("caller", "rejected", boundTasks[0], boundTasks[1], boundTasks[2])
	six := bonds("", "caller", "/a0", "/a1", "/a2", "/a3", "/a4", "/a5")
	cases["bond-row-six"] = six
	var mixed []menubar.MotionCard
	for i, to := range []menubar.Bond{menubar.BondCaller, menubar.BondOwner, menubar.BondRejected, menubar.BondAllowed, menubar.BondEnded} {
		was := menubar.BondCaller
		if to == was {
			was = menubar.BondNone
		}
		mixed = append(mixed, bonds(was, to, fmt.Sprintf("/m%d", i)).Cards...)
		mixed[i].Name = []string{"Botein", "checker-2", "Errai", "Gacrux", "Alcor"}[i]
	}
	cases["bond-row-mixed"] = menubar.ApprovalEvent(mixed)
	return cases
}

// islandStep is one play of a sequence on one open island: how it comes on,
// the whole row it shows and Reduce Motion then.
type islandStep struct {
	how    string
	e      menubar.MotionEvent
	reduce bool
}

// followCases are plays that follow each other in one open island.
func followCases() map[string][]islandStep {
	cases := frameCases()
	// join is name's play and with's cards joined to it.
	join := func(name, with string) menubar.MotionEvent {
		a, b := frameCases()[name], frameCases()[with]
		for i := range b.Tasks {
			b.Tasks[i] += "+"
			b.Cards[i].Task += "+"
		}
		mergeInto(&a, b)
		return a
	}
	two := frameCases()["row-deal"]
	bot := frameCases()["row-deal"]
	bot.CallerKey, bot.Callers = "/b", []menubar.MotionCaller{{Key: "/b", Harness: "codex", HarnessName: "Codex", Name: "bot"}}
	for i := range bot.Tasks {
		bot.Tasks[i] += "+"
		bot.Cards[i].Task += "+"
	}
	mergeInto(&two, bot)
	then := joinedBy
	t1, t2, t3 := boundTasks[0], boundTasks[1], boundTasks[2]
	three := bonds("", "caller", t1, t2, t3)
	some := then(three, bonds("caller", "allowed", t1, t2))
	return map[string][]islandStep{
		"bond-one-allow":   {{stageOpen, bonds("", "caller", t2), false}, {stageJoin, then(bonds("", "caller", t2), bonds("caller", "allowed", t2)), false}},
		"bond-quick-joins": {{stageOpen, three, false}, {stageJoin, then(three, bonds("", "allowed", "/task_new")), false}},
		"bond-one-reject":  {{stageOpen, bonds("", "caller", t1), false}, {stageJoin, then(bonds("", "caller", t1), bonds("caller", "rejected", t1)), false}},
		"bond-one-turn":    {{stageOpen, bonds("", "caller", t3), false}, {stageJoin, then(bonds("", "caller", t3), bonds("caller", "owner", t3)), false}},
		"bond-row-joins":   {{stageOpen, three, false}, {stageJoin, some, false}},
		"bond-row-mixed":   {{stageOpen, three, false}, {stageJoin, then(some, bonds("caller", "rejected", t3)), false}},
		"bond-row-needs":   {{stageOpen, three, false}, {stageJoin, then(three, bonds("caller", "owner", t2)), false}},
		"bond-row-more":    {{stageOpen, three, false}, {stageJoin, some, false}, {stageJoin, then(some, then(bonds("caller", "rejected", t3), bonds("", "caller", "/task_new"))), false}},
		"bond-again":       {{stageOpen, bonds("caller", "rejected", t1), false}, {stageJoin, then(bonds("caller", "rejected", t1), bonds("", "caller", t1)), false}},
		"bond-quick-again": {{stageOpen, bonds("caller", "rejected", t1), false}, {stageJoin, then(bonds("caller", "rejected", t1), bonds("", "allowed", t1)), false}},
		"bond-next":        {{stageOpen, cases["one-deal"], false}, {stageNext, bonds("caller", "rejected", t2), false}},
		"bond-reduce":      {{stageOpen, bonds("", "caller", t1), true}, {stageJoin, then(bonds("", "caller", t1), bonds("caller", "rejected", t1)), true}},
		"one-to-row":       {{stageOpen, cases["one-nogo"], false}, {stageNext, cases["row-deal"], false}},
		"row-to-one":       {{stageOpen, cases["row-nogo-mid"], false}, {stageNext, cases["one-deal"], false}},
		"deal-joins":       {{stageOpen, cases["row-deal"], false}, {stageJoin, two, false}},
		"nogo-joins":       {{stageOpen, cases["row-nogo-first"], false}, {stageJoin, join("row-nogo-first", "row-nogo-mid"), false}},
		"go-joined":        {{stageOpen, cases["row-go"], false}, {stageJoin, join("row-go", "one-nogo"), false}},
		"go-go":            {{stageOpen, cases["row-go"], false}, {stageJoin, join("row-go", "one-go"), false}},
		"cancel-next":      {{stageOpen, cases["one-cancel"], false}, {stageNext, cases["one-failed"], false}},
		"cancel-deal":      {{stageOpen, cases["row-cancel"], false}, {stageNext, cases["row-deal"], false}},
		"cancel-joins":     {{stageOpen, cases["row-cancel"], false}, {stageJoin, join("row-cancel", "one-cancel"), false}},
		"start-joins":      {{stageOpen, cases["row-start"], false}, {stageJoin, join("row-start", "one-start"), false}},
		"reduce-off":       {{stageOpen, cases["one-nogo"], true}, {stageNext, cases["row-6"], false}},
		"reduce-join":      {{stageOpen, cases["one-go"], true}, {stageNext, cases["row-nogo-first"], true}, {stageJoin, join("row-nogo-first", "row-nogo-mid"), true}},
	}
}

// TestIslandFollowFrames writes the frames of plays that follow each other in
// one open island: seq-NAME-SHAPE.png, the end of each play but the last and
// then the last one's from its start on.
func TestIslandFollowFrames(t *testing.T) {
	dir := os.Getenv("CUEJACK_ISLAND_FRAMES")
	if dir == "" {
		t.Skip("CUEJACK_ISLAND_FRAMES names no directory")
	}
	only := os.Getenv("CUEJACK_ISLAND_CASE")
	base, done := islandTest(t)
	defer done()
	for name, steps := range followCases() {
		if ok, _ := filepath.Match(only, name); only != "" && !ok {
			continue
		}
		for shape, s := range map[string]islandScreen{"notch": {band: 37, notch: 185, notchH: 37}, "pill": {band: 30}} {
			n := &native{plugins: plugins}
			h := islandWindowH(s)
			root, host := stageOf(false, islandWindowW, h, s.band, 2)
			var frames []*image.NRGBA
			cam := newFrameCamera(t, root, islandWindowW, h)
			now := base
			for i, st := range steps {
				caNow = func() float64 { return now }
				if st.how == stageOpen {
					n.openDrawn(host, st.e, s, 2, st.reduce)
				} else {
					n.followDrawn(st.e, st.how, st.reduce)
				}
				plan := n.stage.sc.plan
				if i < len(steps)-1 {
					now += plan.last.Seconds()
					if steps[i+1].how == stageNext {
						now += bufferHold.Seconds()
					}
					frames = append(frames, cam.at(now-.001))
					continue
				}
				n.leaveIsland(n.stage.sc.at(plan.last + playHold))
				for _, m := range momentsOf(plan) {
					frames = append(frames, cam.at(now+m.Seconds()))
				}
			}
			sheet(t, filepath.Join(dir, "seq-"+name+"-"+shape+".png"), frames, 3, 2)
		}
	}
}

// momentsOf are the moments of a sheet: a play's motion in 40 even steps up
// to its plan's end, then its leave.
func momentsOf(p islandPlan) []time.Duration {
	var out []time.Duration
	for i := range 41 {
		out = append(out, p.last*time.Duration(i)/40)
	}
	for _, d := range []time.Duration{0, 60, 120, 200} {
		out = append(out, p.last+playHold+d*time.Millisecond)
	}
	return out
}

// TestIslandFrames writes each play's frames: NAME-SHAPE-LOOK.png, a sheet
// of momentsOf, 4 pixels a point.
func TestIslandFrames(t *testing.T) {
	dir := os.Getenv("CUEJACK_ISLAND_FRAMES")
	if dir == "" {
		t.Skip("CUEJACK_ISLAND_FRAMES names no directory")
	}
	only := os.Getenv("CUEJACK_ISLAND_CASE")
	base, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	const w = islandWindowW
	for name, e := range frameCases() {
		if ok, _ := filepath.Match(only, name); only != "" && !ok {
			continue
		}
		for _, shape := range []string{"notch", "pill"} {
			for _, look := range []string{"light", "dark", "reduce"} {
				s := islandScreen{band: 37, notch: 185, notchH: 37}
				if shape == "pill" {
					s = islandScreen{band: 30}
				}
				_, open, _ := islandShapes(0, s.notch, s.notchH, s.band, false)
				h := open.top + open.h + islandFlareGrow + islandOvershoot // the window's
				root, host := stageOf(look == "dark", w, h, s.band, 2)
				n.openDrawn(host, e, s, 2, look == "reduce")
				cam := newFrameCamera(t, root, w, h)
				var frames []*image.NRGBA
				plan := n.stage.sc.plan
				n.leaveIsland(n.stage.sc.at(plan.last + playHold))
				moments := momentsOf(plan)
				if look != "light" {
					moments = []time.Duration{plan.last + time.Second}
				}
				for _, m := range moments {
					frames = append(frames, cam.at(base+m.Seconds()))
				}
				cols := 3
				if len(frames) < 3 {
					cols = len(frames)
				}
				sheet(t, filepath.Join(dir, name+"-"+shape+"-"+look+".png"), frames, cols, 2)
			}
		}
	}
}

// bondStills are the moments a bond is looked at, by play: the canvas's.
var bondStills = []struct {
	name    string
	was, to menubar.Bond
	at      []int // ms
}{
	{"bind", "", "caller", []int{0, 70, 140, 210, 280, 350, 420, 540}},
	{"allow", "caller", "allowed", []int{0, 60, 140, 220, 300, 380, 480, 640, 700, 760, 820}},
	{"quick", "", "allowed", []int{0, 140, 280, 420, 530, 545, 600, 680, 760, 850, 940, 1040, 1100, 1180}},
	{"reject", "caller", "rejected", []int{0, 150, 300, 450, 600, 750, 900, 1150}},
	{"needs", "caller", "owner", []int{0, 80, 160, 240, 320, 400, 460}},
}

// TestBondFrames writes one card's bond alone, on black: PLAY-WINDING-SIZE-MS
// .png at CUEJACK_BOND_ZOOM pixels a point (8), to hold beside the canvas.
func TestBondFrames(t *testing.T) {
	dir := os.Getenv("CUEJACK_ISLAND_FRAMES")
	if dir == "" {
		t.Skip("CUEJACK_ISLAND_FRAMES names no directory")
	}
	zoom, only := 8., os.Getenv("CUEJACK_ISLAND_CASE")
	if v, err := strconv.ParseFloat(os.Getenv("CUEJACK_BOND_ZOOM"), 64); err == nil {
		zoom = v
	}
	base, done := islandTest(t)
	defer done()
	const pad = 9.0
	for size0, c := range map[string]extent{"big": {36, 48}, "small": {18, 24}} {
		for w, id := range boundTasks {
			for _, b := range bondStills {
				name := fmt.Sprintf("%s-%d-%s", b.name, w+1, size0)
				if ok, _ := filepath.Match(only, name); only != "" && !ok {
					continue
				}
				n := &native{plugins: plugins}
				W, H := c.W+2*pad, c.H+2*pad+22
				root := newLayer("CALayer", rect{Size: size{W: W * zoom, H: H * zoom}})
				root.Send(sel("setGeometryFlipped:"), true)
				root.Send(sel("setBackgroundColor:"), cgColor("#000000"))
				scaled := newLayer("CALayer", rect{Size: size{W: W, H: H}})
				scaled.Send(sel("setAnchorPoint:"), point{})
				scaled.Send(sel("setPosition:"), point{})
				setKey(scaled, "transform.scale", zoom)
				root.Send(sel("addSublayer:"), scaled)
				group := newLayer("CALayer", rect{Origin: point{X: pad, Y: pad}, Size: size{W: c.W, H: c.H}})
				scaled.Send(sel("addSublayer:"), group)
				card := menubar.MotionCard{Harness: "claude", Task: id, Was: b.was, Bond: b.to}
				face := cardImage{side: sideFace, art: "claude", w: c.W, h: c.H, scale: zoom}
				sink := 22.
				if c.W < 30 {
					sink = 14
				}
				n.drawNow(bondImagesOf(card, c, zoom, false))
				transaction(func() {
					n.bindCard(group, n.cardPicture(face), card, c, 2.5*c.W/18, zoom, sink, base, false)
				})
				cam := newZoomCamera(t, root, W, H, zoom)
				for _, ms := range b.at {
					sheet(t, filepath.Join(dir, fmt.Sprintf("%s-%04d.png", name, ms)), []*image.NRGBA{cam.at(base + float64(ms)/1000 + .0005)}, 1, 1)
				}
			}
		}
	}
}

// TestBondDesktops writes the approval plays in the island at the screen's own
// pixels, for one card, a row and a join: desktop-SHAPE-LOOK-SCALEx.png, a row
// a play.
func TestBondDesktops(t *testing.T) {
	dir := os.Getenv("CUEJACK_ISLAND_FRAMES")
	if dir == "" {
		t.Skip("CUEJACK_ISLAND_FRAMES names no directory")
	}
	base, done := islandTest(t)
	defer done()
	t1, t2, t3 := boundTasks[0], boundTasks[1], boundTasks[2]
	plays := []menubar.MotionEvent{bonds("", "caller", t1), bonds("caller", "allowed", t2), bonds("caller", "rejected", t1), bonds("", "owner", t3),
		bonds("", "caller", t1, t2, t3), bonds("caller", "allowed", t1, t2, t3), bonds("caller", "rejected", t1, t2, t3), bonds("caller", "owner", t1, t2, t3)}
	mixed := bonds("", "caller", t1, t2, t3)
	mixed = joinedBy(joinedBy(mixed, bonds("caller", "allowed", t1, t2)), bonds("caller", "rejected", t3))
	for shape, s := range testScreens {
		for _, dark := range []bool{false, true} {
			for _, zoom := range []float64{1, 2} {
				h := islandWindowH(s)
				var frames []*image.NRGBA
				n := &native{plugins: plugins}
				for i, e := range append(plays, mixed) {
					now := base
					caNow = func() float64 { return now }
					root, host := stageOf(dark, islandWindowW, h, s.band, zoom)
					if i == len(plays) {
						n.openDrawn(host, bonds("", "caller", t1, t2, t3), s, zoom, false)
						now += n.stage.sc.plan.last.Seconds()
						n.followDrawn(e, stageJoin, false)
					} else {
						n.openDrawn(host, e, s, zoom, false)
					}
					cam, p := newZoomCamera(t, root, islandWindowW, h, zoom), n.stage.sc.plan
					first := p.starts[0]
					for _, part := range []float64{.3, .6, 1} {
						frames = append(frames, cam.at(now+first.Seconds()+part*(p.last-first).Seconds()))
					}
				}
				look := "light"
				if dark {
					look = "dark"
				}
				sheet(t, filepath.Join(dir, fmt.Sprintf("desktop-%s-%s-%gx.png", shape, look, zoom)), frames, 3, 1)
			}
		}
	}
}
