//go:build darwin

package appkit

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/ebitengine/purego/objc"
)

// withEar is a native in Island mode whose newest read says e.
func (n *native) withEar(e earLook) *native {
	n.model.SettingsRead, n.model.Settings.MenuBarMotion = true, "island"
	n.model.StatusRead, n.model.Online = true, true
	n.model.Counted, n.model.NeedsFresh = make([]menubar.NeedRef, e.needs), e.fresh
	return n
}

// earStage puts e's ear in root as how says; it returns how long it takes.
func (n *native) earStage(root objc.ID, s islandScreen, scale float64, e earLook, how string) (takes time.Duration) {
	n.withEar(e)
	transaction(func() {
		root.Send(sel("setSublayers:"), objc.ID(0))
		n.stage = newStage(root, s, scale)
		takes = n.stage.earComes(n, e, how, caNow(), n.look.reduce)
	})
	return takes
}

// needsOf is a need play of the tasks, each a question but the names in unsure.
func needsOf(names ...string) menubar.MotionEvent {
	e := menubar.MotionEvent{Kind: menubar.MotionNeed, Local: true}
	for i, name := range names {
		c := menubar.MotionCard{Harness: "claude", Task: fmt.Sprintf("/need%d", i), Name: name, Title: "Fix the release notes", Need: "question"}
		if i%2 == 1 || name == "checker-2" {
			c.Need = "uncertain"
		}
		e.Cards, e.Tasks, e.Count = append(e.Cards, c), append(e.Tasks, c.Task), e.Count+1
	}
	return e
}

// TestEarFrames writes the ear at rest at the screen's own pixels and
// enlarged (ear-still-*), and every change of its shape (ear-move-*).
func TestEarFrames(t *testing.T) {
	dir := os.Getenv("CUEJACK_ISLAND_FRAMES")
	if dir == "" {
		t.Skip("CUEJACK_ISLAND_FRAMES names no directory")
	}
	base, done := islandTest(t)
	defer done()
	one := earLook{1, true}
	for shape, s := range testScreens {
		h := islandWindowH(s)
		for _, zoom := range []float64{1, 2} {
			var frames []*image.NRGBA
			for _, dark := range []bool{false, true} {
				for _, e := range []earLook{one, {9, true}, {12, true}, {1, false}, {12, false}} {
					n := &native{plugins: plugins}
					root, host := stageOf(dark, islandWindowW, h, s.band, zoom)
					n.earStage(host, s, zoom, e, earStands)
					full := newZoomCamera(t, root, islandWindowW, h, zoom).at(base)
					x0, y1 := int(170*zoom), int(60*zoom)
					frames = append(frames, crop(full, image.Rect(x0, 0, int(350*zoom), y1)))
				}
			}
			sheet(t, filepath.Join(dir, fmt.Sprintf("ear-still-%s-%gx.png", shape, zoom)), frames, 5, 1)
			sheet(t, filepath.Join(dir, fmt.Sprintf("ear-still-%s-%gx-large.png", shape, zoom)), frames, 5, int(8/zoom))
		}
		for _, reduce := range []bool{false, true} {
			for name, move := range map[string]func(n *native, host objc.ID) time.Duration{
				"comes": func(n *native, host objc.ID) time.Duration { return n.earStage(host, s, 2, one, earComes) },
				"nine-ten": func(n *native, host objc.ID) time.Duration {
					n.earStage(host, s, 2, earLook{9, true}, earStands)
					return n.stage.changeEar(n, earLook{10, true}, caNow(), reduce)
				},
				"stale": func(n *native, host objc.ID) time.Duration {
					n.earStage(host, s, 2, one, earStands)
					return n.stage.changeEar(n, earLook{1, false}, caNow(), reduce)
				},
				"settles": func(n *native, host objc.ID) time.Duration {
					n.earStage(host, s, 2, one, earStands)
					return n.stage.settleEar(caNow(), reduce)
				},
				"play-opens": func(n *native, host objc.ID) time.Duration {
					n.earStage(host, s, 2, one, earStands)
					return n.openDrawn(host, needsOf("Botein"), s, 2, reduce).last
				},
				"play-leaves": func(n *native, host objc.ID) time.Duration {
					n.earStage(host, s, 2, one, earStands)
					n.openDrawn(host, needsOf("Botein"), s, 2, reduce)
					return n.leaveIsland(caNow() + 3)
				},
				"answered": func(n *native, host objc.ID) time.Duration {
					n.earStage(host, s, 2, one, earStands)
					n.openDrawn(host, needsOf("checker-2"), s, 2, reduce)
					n.withEar(earLook{})
					return n.leaveIsland(caNow() + 3)
				},
				"needs-row": func(n *native, host objc.ID) time.Duration {
					n.withEar(one)
					return n.openDrawn(host, needsOf("Botein", "checker-2", "Errai"), s, 2, reduce).last
				},
			} {
				n := &native{plugins: plugins}
				n.look.reduce = reduce
				root, host := stageOf(false, islandWindowW, h, s.band, 2)
				cam := newFrameCamera(t, root, islandWindowW, h)
				takes := move(n, host)
				from := 0.
				if name == "play-leaves" || name == "answered" {
					from = 3
				}
				var frames []*image.NRGBA
				for i := range 12 {
					frames = append(frames, cam.at(base+from+takes.Seconds()*float64(i)/11))
				}
				look := "moves"
				if reduce {
					look = "reduce"
				}
				sheet(t, filepath.Join(dir, fmt.Sprintf("ear-%s-%s-%s.png", name, shape, look)), frames, 3, 1)
			}
		}
	}
}

// crop is r of img.
func crop(img *image.NRGBA, r image.Rectangle) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := range r.Dy() {
		copy(out.Pix[y*out.Stride:(y+1)*out.Stride], img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):])
	}
	return out
}
