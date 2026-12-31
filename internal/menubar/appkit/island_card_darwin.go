//go:build darwin

package appkit

import (
	"container/list"
	"math"
	"strconv"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// bitmap draws f into a w × h point image at scale, in points with y
// down, and returns it as a CGImage the caller owns (one reference: the
// caller releases it once with cfRelease); the bitmap it was drawn in is
// released here. 0 when it cannot be made.
func bitmap(w, h, scale float64, f func()) objc.ID {
	pw, ph := int64(math.Round(w*scale)), int64(math.Round(h*scale))
	if pw <= 0 || ph <= 0 {
		return 0
	}
	rep := cls("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithBitmapDataPlanes:pixelsWide:pixelsHigh:bitsPerSample:samplesPerPixel:hasAlpha:isPlanar:colorSpaceName:bytesPerRow:bitsPerPixel:"),
		uintptr(0), pw, ph, int64(8), int64(4), true, false, str("NSDeviceRGBColorSpace"), int64(0), int64(0))
	if rep == 0 {
		return 0
	}
	defer rep.Send(sel("release"))
	rep.Send(sel("setSize:"), size{W: w, H: h})
	ctx := cls("NSGraphicsContext").Send(sel("graphicsContextWithBitmapImageRep:"), rep)
	if ctx == 0 {
		return 0
	}
	gc := cls("NSGraphicsContext")
	gc.Send(sel("saveGraphicsState"))
	gc.Send(sel("setCurrentContext:"), ctx)
	flip := cls("NSAffineTransform").Send(sel("transform"))
	flip.Send(sel("translateXBy:yBy:"), 0.0, h)
	flip.Send(sel("scaleXBy:yBy:"), 1.0, -1.0)
	flip.Send(sel("concat"))
	f()
	ctx.Send(sel("flushGraphics"))
	gc.Send(sel("restoreGraphicsState"))
	img := rep.Send(sel("CGImage"))
	if img != 0 {
		cfRetain(img)
	}
	return img
}

// imageCache keeps the island's card, tile and badge images by what they
// draw, the newest most, at most most of them: the oldest is released when
// another comes (a layer that shows it keeps its own reference).
type imageCache struct {
	most    int
	order   *list.List // keys, the newest used first
	images  map[string]*list.Element
	release func(objc.ID)
}

type cached struct {
	key   string
	image objc.ID
}

// islandImagesMost bounds the island's images: a few harnesses' sides,
// tiles and badges at two scales fit many times over.
const islandImagesMost = 256

// get is the image kept for key, made by draw (an owned image, or 0) when
// there is none; 0 is not kept.
func (c *imageCache) get(key string, draw func() objc.ID) objc.ID {
	if c.images == nil {
		c.images, c.order = map[string]*list.Element{}, list.New()
		if c.most == 0 {
			c.most = islandImagesMost
		}
		if c.release == nil {
			c.release = cfRelease
		}
	}
	if e, ok := c.images[key]; ok {
		c.order.MoveToFront(e)
		return e.Value.(cached).image
	}
	img := draw()
	if img == 0 {
		return 0
	}
	c.images[key] = c.order.PushFront(cached{key, img})
	for c.order.Len() > c.most {
		old := c.order.Back()
		c.order.Remove(old)
		delete(c.images, old.Value.(cached).key)
		c.release(old.Value.(cached).image)
	}
	return img
}

// Drawing helpers for bitmap, in points, y down.
func setColor(hex string, alpha float64) { nsColor(hex, alpha).Send(sel("set")) }

func rounded(x, y, w, h, r float64) objc.ID { return roundedPath(x, y, w, h, r) }

func strokePath(b objc.ID, width float64) {
	b.Send(sel("setLineWidth:"), width)
	b.Send(sel("stroke"))
}

// withTransform runs f with t's steps applied (translate, rotate in
// degrees, scale), restoring the state after.
func withTransform(f func(t objc.ID), draw func()) {
	gc := cls("NSGraphicsContext")
	gc.Send(sel("saveGraphicsState"))
	t := cls("NSAffineTransform").Send(sel("transform"))
	f(t)
	t.Send(sel("concat"))
	draw()
	gc.Send(sel("restoreGraphicsState"))
}

// drawStar is the app icon's star (starArms, starBar) of radius r.
func drawStar(cx, cy, r float64, color string) {
	b := cls("NSBezierPath").Send(sel("bezierPath"))
	for _, t := range starArms {
		b.Send(sel("moveToPoint:"), point{X: cx - r*math.Cos(t), Y: cy - r*math.Sin(t)})
		b.Send(sel("lineToPoint:"), point{X: cx + r*math.Cos(t), Y: cy + r*math.Sin(t)})
	}
	setColor(color, 1)
	b.Send(sel("setLineCapStyle:"), uint64(0))
	strokePath(b, r*starBar)
}

// artInitial marks the art of a harness without a logo: its initial.
const artInitial = "initial:"

// artOf is what a harness's logo draws, the images' key: the harness for a
// known logo; else (a generic client's open-ended name) its first letter,
// so names that draw the same initial share one image.
func (n *native) artOf(harness string) string {
	if _, ok := n.plugins.Logo(harness); ok {
		return harness
	}
	initial := "?"
	if harness != "" {
		initial = string([]rune(harness)[:1])
	}
	return artInitial + initial
}

// drawLogo draws a harness logo of side s centred at (cx, cy), in mono or
// its maker's colour (currentColor as ink), or its initial for an unknown
// harness. The flip of bitmap is undone for the image, so it stands
// upright.
func (n *native) drawLogo(art, mono, ink string, cx, cy, s float64) {
	harness, generic := strings.CutPrefix(art, artInitial)
	var img objc.ID
	if !generic {
		img = n.logoImage(harness, mono, ink)
	}
	withTransform(func(t objc.ID) {
		t.Send(sel("translateXBy:yBy:"), cx-s/2, cy+s/2)
		t.Send(sel("scaleXBy:yBy:"), 1.0, -1.0)
	}, func() {
		if img != 0 {
			img.Send(sel("drawInRect:fromRect:operation:fraction:"), rect{Size: size{W: s, H: s}}, rect{}, uint64(2), 1.0)
			return
		}
		initial := "?"
		if harness != "" {
			initial = string([]rune(harness)[:1])
		}
		color := ink
		if mono != "" {
			color = mono
		}
		font := cls("NSFont").Send(sel("monospacedSystemFontOfSize:weight:"), s*.8, 0.3)
		fk, _ := exportedString("NSFontAttributeName")
		ck, _ := exportedString("NSForegroundColorAttributeName")
		attrs := cls("NSMutableDictionary").Send(sel("dictionary"))
		if fk != 0 && font != 0 {
			attrs.Send(sel("setObject:forKey:"), font, fk)
		}
		if ck != 0 {
			attrs.Send(sel("setObject:forKey:"), nsColor(color, 1), ck)
		}
		w := objc.Send[size](str(initial), sel("sizeWithAttributes:"), attrs)
		str(initial).Send(sel("drawAtPoint:withAttributes:"), point{X: (s - w.W) / 2, Y: (s - w.H) / 2}, attrs)
	})
}

// cardPicture is a card image (cardImage), drawn once and kept.
func (n *native) cardPicture(k cardImage) objc.ID {
	if k.side == sideFace || k.side == sideWaiting {
		k.art = n.artOf(k.art)
	}
	return n.cards.get(k.key(), func() objc.ID { return bitmap(k.w, k.h, k.scale, func() { n.drawCard(k) }) })
}

// drawCard draws one side of an island card. The face: paper, a hairline
// frame broken around a small brand star in two corners (cardCorners), the
// harness logo; on a verdict one colour band lies over the foot edge to
// edge (GO `live`; NOGO `fail`, the frame rose, the whole card reversed)
// and covers the lower star. The back: the brand card with an unbroken
// white frame and one white star in the middle. The waiting side: a
// dashed text3 outline and the logo in text3. The failed side: the card in
// `fail` with the frame and a cross in ink, no star and no logo (the
// terminal's failed card). A need's two gold sides (drawGold) are the
// question's ? and the cut card of a task with an unknown end. A finalizer's only mark is a rim
// along the card's outer edge, drawn last: brand on the face, paper on the
// back and the failed side. A card larger than the row's is the same
// drawing scaled as vectors.
func (n *native) drawCard(k cardImage) {
	W, H := k.w, k.h
	if W > islandRow.card.W {
		// The one card: the same drawing in the row card's points, at the
		// large card's own pixels.
		s := W / islandRow.card.W
		k.w, k.h = W/s, H/s
		withTransform(func(t objc.ID) { t.Send(sel("scaleBy:"), s) }, func() { n.drawCard(k) })
		return
	}
	f := cardFormOf(W, H)
	big, r, inset := f.stars, f.round, f.inset
	verdict := k.side == sideFace && k.verdict != verdictNone
	lg := math.Min(W, H) * cardLogoSide
	switch k.side {
	case sideWaiting:
		b := rounded(cardDashInset, cardDashInset, W-2*cardDashInset, H-2*cardDashInset, r)
		dash := []float64{cardDash, cardDashGap}
		b.Send(sel("setLineDash:count:phase:"), unsafe.Pointer(&dash[0]), int64(2), 0.0)
		setColor(cardWait, 1)
		strokePath(b, cardDashLine)
		n.drawLogo(k.art, cardWait, cardInk, W/2, H/2, lg*cardWaitLogo)
		return
	case sideFailed:
		setColor(cardNogo, 1)
		rounded(0, 0, W, H, r).Send(sel("fill"))
		drawFrame(W, H, inset, r, nil, cardInk, cardMarkInk, cardFrameLine)
		b := cls("NSBezierPath").Send(sel("bezierPath"))
		mark := markScale(W, H)
		half := cardCrossHalf * mark
		for _, d := range []float64{half, -half} {
			b.Send(sel("moveToPoint:"), point{X: W/2 - d, Y: H/2 - half})
			b.Send(sel("lineToPoint:"), point{X: W/2 + d, Y: H/2 + half})
		}
		b.Send(sel("setLineCapStyle:"), uint64(1))
		setColor(cardInk, 1)
		strokePath(b, cardMarkCross*mark)
		if k.finalizer {
			drawRim(W, H, r, cardPaper)
		}
		return
	case sideQuestion:
		drawGold(W, H, r)
		k := markScale(W, H)
		at := func(i int) point { return point{X: W/2 + cardQuery[i][0]*k, Y: H/2 + cardQuery[i][1]*k} }
		b := cls("NSBezierPath").Send(sel("bezierPath"))
		b.Send(sel("moveToPoint:"), at(0))
		b.Send(sel("curveToPoint:controlPoint1:controlPoint2:"), at(3), at(1), at(2))
		b.Send(sel("curveToPoint:controlPoint1:controlPoint2:"), at(6), at(4), at(5))
		b.Send(sel("setLineCapStyle:"), uint64(1))
		setColor(cardInk, 1)
		strokePath(b, cardMarkQuery*k)
		drawDot(W/2, H/2+cardMarkDot*k, cardQueryDot*k)
		return
	case sideUnsure:
		// The card is cut: what is not seen of it is a dashed outline.
		cut, a := H*cardUnsureCut, cardDashInset
		withTransform(func(objc.ID) {}, func() {
			cls("NSBezierPath").Send(sel("bezierPathWithRect:"), rect{Size: size{W: W, H: cut}}).Send(sel("addClip"))
			drawGold(W, H, r)
		})
		b := cls("NSBezierPath").Send(sel("bezierPath"))
		b.Send(sel("moveToPoint:"), point{X: a, Y: cut + cardUnsureGap})
		b.Send(sel("appendBezierPathWithArcFromPoint:toPoint:radius:"), point{X: a, Y: H - a}, point{X: W - a, Y: H - a}, r)
		b.Send(sel("appendBezierPathWithArcFromPoint:toPoint:radius:"), point{X: W - a, Y: H - a}, point{X: W - a, Y: cut + cardUnsureGap}, r)
		b.Send(sel("lineToPoint:"), point{X: W - a, Y: cut + cardUnsureGap})
		dash := []float64{cardAshDash, cardAshGap}
		b.Send(sel("setLineDash:count:phase:"), unsafe.Pointer(&dash[0]), int64(2), 0.0)
		setColor(cardNeed, 1)
		strokePath(b, cardAshLine)
		k := markScale(W, H)
		for _, dx := range []float64{-cardUnsureStep, 0, cardUnsureStep} {
			drawDot(W/2+dx*k, H*cardUnsureDots, cardUnsureDot*k)
		}
		return
	case sideBack:
		setColor(cardBrand, 1)
		rounded(0, 0, W, H, r).Send(sel("fill"))
		drawFrame(W, H, inset, r, nil, cardWhite, cardBackInk, cardFrameLine)
		drawStar(W/2, H/2, f.backStar, cardWhite)
		if k.finalizer {
			drawRim(W, H, r, cardPaper)
		}
		return
	}
	var idx []cornerIndex
	if big {
		var two [2]cornerIndex
		inset, two = cardCorners(W, H)
		idx = two[:]
	}
	draw := func() {
		setColor(cardPaper, 1)
		rounded(0, 0, W, H, r).Send(sel("fill"))
		band := f.band
		frame, lw, alpha := cardInk, cardFrameLine, cardFrameInk
		if k.verdict == verdictNogo {
			frame, lw, alpha = cardRose, cardNogoLine, 1
		}
		// The band covers the lower index: no star there, and no break
		// in the frame under the band.
		shown := idx
		if verdict && len(idx) == 2 {
			shown = idx[:1]
		}
		drawFrame(W, H, inset, r, shown, frame, alpha, lw)
		drawIndexes(shown)
		n.drawLogo(k.art, "", cardInk, W/2, H/2, lg)
		if verdict {
			withTransform(func(objc.ID) {}, func() {
				rounded(0, 0, W, H, r).Send(sel("addClip"))
				color := cardGo
				if k.verdict == verdictNogo {
					color = cardNogo
				}
				setColor(color, 1)
				cls("NSBezierPath").Send(sel("fillRect:"), rect{Origin: point{Y: H - band}, Size: size{W: W, H: band}})
				setColor(cardInk, cardBandInk)
				cls("NSBezierPath").Send(sel("fillRect:"), rect{Origin: point{Y: H - band}, Size: size{W: W, H: cardBandLine}})
			})
		}
		if k.finalizer {
			drawRim(W, H, r, cardBrand)
		}
	}
	if k.verdict == verdictNogo {
		// Reversed: the image itself is drawn upside down, not animated.
		withTransform(func(t objc.ID) {
			t.Send(sel("translateXBy:yBy:"), W, H)
			t.Send(sel("scaleXBy:yBy:"), -1.0, -1.0)
		}, draw)
		return
	}
	draw()
}

// drawGold is the ground of a need's card: gold, the frame and the corner
// stars in ink.
func drawGold(W, H, r float64) {
	setColor(cardNeed, 1)
	rounded(0, 0, W, H, r).Send(sel("fill"))
	inset, idx := cardCorners(W, H)
	drawFrame(W, H, inset, r, idx[:], cardInk, cardMarkInk, cardFrameLine)
	for _, c := range idx {
		drawStar(c.x, c.y, indexStar, cardInk)
	}
}

// drawDot is a dot of ink of radius r.
func drawDot(x, y, r float64) {
	setColor(cardInk, 1)
	cls("NSBezierPath").Send(sel("bezierPathWithOvalInRect:"), rect{Origin: point{X: x - r, Y: y - r}, Size: size{W: 2 * r, H: 2 * r}}).Send(sel("fill"))
}

// drawRim is the finalizer's mark: a rim along the card's outer edge,
// rimWidth wide, inside the card's rounded shape.
func drawRim(W, H, r float64, color string) {
	e := rimWidth / 2
	setColor(color, 1)
	strokePath(rounded(e, e, W-2*e, H-2*e, r-e), rimWidth)
}

// drawFrame strokes a card's hairline frame inset from its edge, broken
// around each corner index with an even gap.
func drawFrame(W, H, inset, r float64, idx []cornerIndex, color string, alpha, lw float64) {
	withTransform(func(objc.ID) {}, func() {
		if len(idx) > 0 {
			holes := cls("NSBezierPath").Send(sel("bezierPathWithRect:"), rect{Origin: point{X: -1, Y: -1}, Size: size{W: W + 2, H: H + 2}})
			for _, c := range idx {
				e := c.r + indexGap
				holes.Send(sel("appendBezierPath:"), cls("NSBezierPath").Send(sel("bezierPathWithOvalInRect:"), rect{Origin: point{X: c.x - e, Y: c.y - e}, Size: size{W: 2 * e, H: 2 * e}}))
			}
			holes.Send(sel("setWindingRule:"), uint64(1))
			holes.Send(sel("addClip"))
		}
		setColor(color, alpha)
		strokePath(rounded(inset, inset, W-2*inset, H-2*inset, math.Max(.6, r-inset*.6)), lw)
	})
}

// drawIndexes draws a face's corner indexes: small brand stars.
func drawIndexes(idx []cornerIndex) {
	for _, c := range idx {
		drawStar(c.x, c.y, indexStar, cardStar)
	}
}

// The tile's corner radius and its star's, of its side.
const (
	tileRound = .24
	tileStar  = .16
)

// tilePicture is the logo tile's art (tileOf) at side s and scale: the
// chip square with the caller's logo, a ring for no known caller, the
// Cuejack mark, the star (all GO; its glint without the chip) or a crossed
// ring (a failure), drawn once.
func (n *native) tilePicture(art, harness string, s, scale float64) objc.ID {
	logo := ""
	if art == tileLogo {
		logo = n.artOf(harness)
	}
	key := "tile " + art + " " + logo + " " + strconv.FormatFloat(s, 'g', -1, 64) + "@" + strconv.FormatFloat(scale, 'g', -1, 64)
	p := darkPalette
	return n.cards.get(key, func() objc.ID {
		return bitmap(s, s, scale, func() {
			if art != tileGlint {
				setColor(p.chip, 1)
				rounded(0, 0, s, s, s*tileRound).Send(sel("fill"))
			}
			// Glyphs drawn on a 16 (or the mark's 18) unit box of side g.
			box := func(g, unit float64, draw func(k float64)) {
				withTransform(func(t objc.ID) { t.Send(sel("translateXBy:yBy:"), (s-g)/2, (s-g)/2) }, func() { draw(g / unit) })
			}
			switch art {
			case tileLogo:
				n.drawLogo(logo, "", p.text, s/2, s/2, s*.55)
			case tileUnknown:
				box(s*.4, 16, func(k float64) {
					setColor(p.text3, 1)
					strokePath(cls("NSBezierPath").Send(sel("bezierPathWithOvalInRect:"), rect{Origin: point{X: 2.5 * k, Y: 2.5 * k}, Size: size{W: 11 * k, H: 11 * k}}), 1.6*k)
				})
			case tileMark:
				box(s*.55, 18, func(k float64) {
					setColor(p.text, 1)
					strokePath(rounded(4.2*k, 2.2*k, 9.6*k, 13.6*k, 1.8*k), 1.4*k)
					drawStar(9*k, 9*k, 2.6*k, p.text)
				})
			case tileGo:
				drawStar(s/2, s/2, s*tileStar, p.text)
			case tileGlint:
				drawStar(s/2, s/2, s*tileStar, cardBrand)
			case tileNogo:
				box(s*.5, 16, func(k float64) {
					setColor(p.fail, 1)
					strokePath(cls("NSBezierPath").Send(sel("bezierPathWithOvalInRect:"), rect{Origin: point{X: 2 * k, Y: 2 * k}, Size: size{W: 12 * k, H: 12 * k}}), 1.6*k)
					b := cls("NSBezierPath").Send(sel("bezierPath"))
					b.Send(sel("moveToPoint:"), point{X: 5.2 * k, Y: 5.2 * k})
					b.Send(sel("lineToPoint:"), point{X: 10.8 * k, Y: 10.8 * k})
					b.Send(sel("setLineCapStyle:"), uint64(1))
					strokePath(b, 1.6*k)
				})
			}
		})
	})
}

// badgePicture is the tile's badge of a later caller: a chip square of
// side s with that caller's logo, in a black ring that parts it from the
// tile, drawn once.
func (n *native) badgePicture(harness string, s, scale float64) objc.ID {
	logo := n.artOf(harness)
	key := "badge " + logo + " " + strconv.FormatFloat(s, 'g', -1, 64) + "@" + strconv.FormatFloat(scale, 'g', -1, 64)
	p, ring := darkPalette, islandBadgeRing
	return n.cards.get(key, func() objc.ID {
		return bitmap(s+2*ring, s+2*ring, scale, func() {
			setColor("#000000", 1)
			rounded(0, 0, s+2*ring, s+2*ring, s*.28+ring).Send(sel("fill"))
			setColor(p.chip, 1)
			rounded(ring, ring, s, s, s*.28).Send(sel("fill"))
			n.drawLogo(logo, "", p.text, ring+s/2, ring+s/2, s*islandBadgeLogo)
		})
	})
}

// snapshot renders layer (its model tree, w × h points) once and blurs it
// once with CIGaussianBlur (radius pt): the island's blur in and out cross
// fade this image with the sharp content, so no frame does any work. 0
// when it cannot be made.
// The image is the caller's: it releases it once (cfRelease) after the
// layers that show it hold it.
func (n *native) snapshot(layer objc.ID, w, h, scale, radius float64) objc.ID {
	sharp := bitmap(w, h, scale, func() {
		ctx := cls("NSGraphicsContext").Send(sel("currentContext")).Send(sel("CGContext"))
		layer.Send(sel("renderInContext:"), ctx)
	})
	if sharp == 0 {
		return 0
	}
	defer cfRelease(sharp)
	if n.ciContext == 0 {
		n.ciContext = cls("CIContext").Send(sel("contextWithOptions:"), objc.ID(0))
		if n.ciContext == 0 {
			return 0
		}
		n.ciContext.Send(sel("retain"))
	}
	in := cls("CIImage").Send(sel("imageWithCGImage:"), sharp)
	f := cls("CIFilter").Send(sel("filterWithName:"), str("CIGaussianBlur"))
	if in == 0 || f == 0 {
		return 0
	}
	f.Send(sel("setValue:forKey:"), in, str("inputImage"))
	f.Send(sel("setValue:forKey:"), number(radius*scale), str("inputRadius"))
	out := f.Send(sel("outputImage"))
	if out == 0 {
		return 0
	}
	// createCGImage returns a reference the caller owns.
	return n.ciContext.Send(sel("createCGImage:fromRect:"), out, objc.Send[rect](in, sel("extent")))
}
