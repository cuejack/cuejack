//go:build darwin

package appkit

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// markup is the card as a whole SVG document, its logo as the page draws it, in
// the default dark theme.
func (c svgCard) markup(art string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%g" height="%g" viewBox="0 0 %g %g"><g`, c.W, c.H, c.W, c.H)
	if c.Reversed {
		fmt.Fprintf(&b, ` transform="rotate(180 %g %g)"`, c.W/2, c.H/2)
	}
	b.WriteString(">")
	for _, p := range c.Paths {
		fmt.Fprintf(&b, `<path d="%s" fill="%s"`, p.D, p.Fill)
		if p.Stroke != "" {
			fmt.Fprintf(&b, ` stroke="%s" stroke-width="%g"`, p.Stroke, p.Width)
		}
		if p.Opacity != 0 {
			fmt.Fprintf(&b, ` opacity="%g"`, p.Opacity)
		}
		if p.Dash != "" {
			fmt.Fprintf(&b, ` stroke-dasharray="%s"`, p.Dash)
		}
		if p.Cap != "" {
			fmt.Fprintf(&b, ` stroke-linecap="%s"`, p.Cap)
		}
		b.WriteString("/>")
	}
	if l, ok := plugins.Logo(art); ok && c.Logo > 0 {
		fill := l.Fill
		if c.Mono || fill == "currentColor" {
			fill = c.Ink
		}
		fmt.Fprintf(&b, `<path transform="translate(%g %g) scale(%g)" fill="%s" fill-rule="evenodd" d="%s"/>`, (c.W-c.Logo)/2, (c.H-c.Logo)/2, c.Logo/24, fill, l.D)
	}
	b.WriteString("</g></svg>")
	doc := b.String()
	for name, t := range tones {
		doc = strings.ReplaceAll(doc, token(name), t.hex)
	}
	return doc
}

// The generated SVG of each face the island draws too
// looks as drawCard draws it, at 8x, by the part of its pixels that differ
// by more than an eighth in a channel. A dashed outline may differ at its
// dashes' ends.
func TestPopoverCardsLookLikeDrawCard(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := &native{plugins: plugins}
	const scale = 8
	pixels := func(img objc.ID, w, h int) [][4]int {
		rep := cls("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithCGImage:"), img)
		defer rep.Send(sel("release"))
		out := make([][4]int, 0, w*h)
		for y := range h {
			for x := range w {
				var p [5]uint64
				rep.Send(sel("getPixel:atX:y:"), unsafe.Pointer(&p[0]), int64(x), int64(y))
				out = append(out, [4]int{int(p[0]), int(p[1]), int(p[2]), int(p[3])})
			}
		}
		return out
	}
	faces := map[string]cardImage{
		"ok": {side: sideFace}, "go": {side: sideFace, verdict: verdictGo}, "nogo": {side: sideFace, verdict: verdictNogo},
		"back": {side: sideBack}, "fail": {side: sideFailed}, "queued": {side: sideWaiting},
		"question": {side: sideQuestion}, "uncertain": {side: sideUnsure},
	}
	for _, s := range pageSizes {
		w, h := s[0], s[1]
		if w < 12 {
			continue // no island card is that small
		}
		for face, k := range faces {
			if (face == "question" || face == "uncertain") && !cardFormOf(w, h).stars {
				continue // the island's need cards are large ones
			}
			for _, finalizer := range []bool{false, true} {
				if finalizer && (rimmedFace[face] == "" || !cardFormOf(w, h).stars) {
					continue // drawCard has no small finalizer
				}
				for _, art := range []string{"claude", "codex"} {
					k.art, k.finalizer, k.w, k.h, k.scale = n.artOf(art), finalizer, w, h, scale
					doc := []byte(cardSVG(face, w, h, finalizer).markup(art))
					data := cls("NSData").Send(sel("dataWithBytes:length:"), doc, uint64(len(doc)))
					runtime.KeepAlive(doc)
					svg := cls("NSImage").Send(sel("alloc")).Send(sel("initWithData:"), data)
					if svg == 0 {
						t.Fatalf("%s: AppKit reads no image from the SVG", face)
					}
					drawn := bitmap(w, h, scale, func() {
						withTransform(func(tr objc.ID) {
							tr.Send(sel("translateXBy:yBy:"), 0.0, h)
							tr.Send(sel("scaleXBy:yBy:"), 1.0, -1.0)
						}, func() {
							svg.Send(sel("drawInRect:fromRect:operation:fraction:"), rect{Size: size{W: w, H: h}}, rect{}, uint64(2), 1.0)
						})
					})
					pw, ph := int(w*scale), int(h*scale)
					a, b := pixels(n.cardPicture(k), pw, ph), pixels(drawn, pw, ph)
					cfRelease(drawn)
					svg.Send(sel("release"))
					off := 0
					for i := range a {
						for c := range 4 {
							if d := a[i][c] - b[i][c]; d > 32 || d < -32 {
								off++
								break
							}
						}
					}
					limit, part := .005, float64(off)/float64(len(a))
					switch face {
					case "queued":
						limit = .08
					case "uncertain":
						limit = .02 // the dashes of its foot
					}
					t.Logf("%s finalizer %v %s %gx%g: %.2f %% differ", face, finalizer, art, w, h, part*100)
					if part > limit {
						t.Errorf("%s (finalizer %v, %s, %g x %g): %.2f %% of the pixels differ from drawCard's", face, finalizer, art, w, h, part*100)
					}
				}
			}
		}
	}
}
