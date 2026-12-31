//go:build darwin

package appkit

import (
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/ebitengine/purego/objc"
)

// heroRow is the one card's size as a row's, for the burn, the ash outline,
// the sheen and the embers: the row's card scaled.
func heroRow(l islandLayout) miniRow {
	k := l.card.Size.W / islandRow.card.W
	r := islandRow
	r.card, r.radius, r.edge = extent{W: l.card.Size.W, H: l.card.Size.H}, islandRow.radius*k, 1.5
	return r
}

// islandHero adds the one card (O2) to head at its place with its motion:
// a deal brings it down from the island's top edge, then its caller's
// badge; a report lifts it, turns it with a sheen and lands it, a failure
// heavier, nothing scaled; a cancel burns it, its embers falling in sharp;
// a start lifts the waiting card, which lands as a face.
func (n *native) islandHero(sc *islandScene, sharp, head objc.ID) {
	r, e, c := sc.row, sc.e, sc.cards[0]
	at, w, h := sc.l.card.Origin, r.card.W, r.card.H
	from, to := sidesOf(e.Kind, c, w, h, sc.scale)
	if e.Kind == menubar.MotionApproval {
		n.islandBond(sc, head)
		return
	}
	card := newLayer("CALayer", sc.l.card)
	card.Send(sel("setName:"), str("card"))
	card.Send(sel("setContentsScale:"), sc.scale)
	card.Send(sel("setContents:"), n.cardPicture(to))
	head.Send(sel("addSublayer:"), card)
	sc.layers = []objc.ID{card}
	add := func(l, a objc.ID, begin float64, key string) {
		a.Send(sel("setBeginTime:"), begin)
		a.Send(sel("setFillMode:"), str("backwards"))
		l.Send(sel("addAnimation:forKey:"), a, str(key))
	}
	side := func(k cardImage) func() { return func() { card.Send(sel("setContents:"), n.cardPicture(k)) } }
	hide := func(l objc.ID, hidden bool) func() { return func() { l.Send(sel("setHidden:"), hidden) } }
	start := sc.start
	if len(sc.plan.starts) > 0 {
		start = sc.at(sc.plan.starts[0])
	}
	switch e.Kind {
	case menubar.MotionReport:
		if sc.reduce {
			return
		}
		card.Send(sel("addAnimation:forKey:"), cardTurn(start, 0, n.cardPicture(from), n.cardPicture(to), oneRise, oneOver, sc.failed), str("turn"))
		card.Send(sel("addSublayer:"), sheen(r, start+turnLift.Seconds(), turnLength.Seconds()))
		sc.shot(side(from), side(to))
	case menubar.MotionCancel:
		ash := n.ashLayer(r, cardPlace{pivot: .5}, at.X, at.Y, sc.p, 0, start-caNow()+burnLength.Seconds())
		head.Send(sel("addSublayer:"), ash)
		if sc.reduce {
			card.Send(sel("setHidden:"), true)
			ash.Send(sel("removeAllAnimations"))
			ash.Send(sel("setOpacity:"), float32(1))
			return
		}
		n.burnIslandCard(card, r, sc, start)
		n.embers(sc, sharp, 0, at, start)
		burnt := func(gone bool) func() {
			return func() {
				card.Send(sel("setHidden:"), gone)
				o := float32(0)
				if gone {
					o = 1
				}
				ash.Send(sel("setOpacity:"), o)
			}
		}
		// The model stays as it stands before the burn: the burn's own
		// animations hold its end.
		sc.shot(burnt(false), burnt(true))
		sc.settle = burnt(false)
	case menubar.MotionStart:
		if sc.reduce {
			return
		}
		add(card, cardStart(n.cardPicture(from), n.cardPicture(to)), start, "lift")
		sc.shot(side(from), side(to))
	case menubar.MotionNeed:
		if !sc.reduce {
			card.Send(sel("addAnimation:forKey:"), hopOnce(start, needRise), str("hop"))
		}
	default:
		var badge objc.ID
		if b := badgeOf(e); b != "" {
			badge = n.badgeLayer(b, oneBadge, point{X: at.X + w - oneBadge + oneBadgeOut, Y: at.Y + h - oneBadge + oneBadgeOut}, sc.scale)
			head.Send(sel("addSublayer:"), badge)
		}
		if sc.reduce {
			return
		}
		// From under the top edge at half size: whole in the shape at
		// every frame.
		home := point{X: at.X + w/2, Y: at.Y + h/2}
		top := point{X: home.X, Y: 2 + h*oneFlyScale/2}
		t := []float64{0, .18, 1}
		fly := cls("CAAnimationGroup").Send(sel("animation"))
		fly.Send(sel("setAnimations:"), array([]objc.ID{
			keyframes("position", array([]objc.ID{pointValue(top), pointValue(point{X: home.X, Y: top.Y + (home.Y-top.Y)*.18}), pointValue(home)}), t, islandFly.Seconds(), 0),
			keyframes("transform.scale", numbers(oneFlyScale, oneFlyScale+(1-oneFlyScale)*.18, 1), t, islandFly.Seconds(), 0),
			keyframes("opacity", numbers(0, 1, 1), t, islandFly.Seconds(), 0),
		}))
		fly.Send(sel("setDuration:"), islandFly.Seconds())
		fly.Send(sel("setTimingFunction:"), easeOut())
		add(card, fly, start, "deal")
		sc.shot(hide(card, true), hide(card, false))
		if badge != 0 {
			d := islandWordIn.Seconds()
			add(badge, keyframes("opacity", numbers(0, 1), []float64{0, 1}, d, 0, easeOut()), sc.at(sc.plan.word), "in-o")
			add(badge, keyframes("transform.scale", numbers(.6, 1), []float64{0, 1}, d, 0, easeOut()), sc.at(sc.plan.word), "in-s")
			sc.shot(hide(badge, true), hide(badge, false))
		}
	}
}

// islandBond adds the one card that an approval binds, and, when an agent has
// answered it, that agent's badge at the card's upper right corner.
func (n *native) islandBond(sc *islandScene, head objc.ID) {
	c, l := sc.cards[0], sc.l.card
	group := newLayer("CALayer", l)
	group.Send(sel("setName:"), str("card"))
	head.Send(sel("addSublayer:"), group)
	sc.layers = []objc.ID{group}
	b := n.bond(sc, group, c, 0)
	if sc.prev != nil && sc.prev.cards[0].Bond == menubar.BondRejected && !b.still {
		// The card that was dragged down comes again.
		b.curve(group, "opacity", 0, turnLift, func(t time.Duration) float64 { return t.Seconds() / turnLift.Seconds() })
	}
	before, after, settle := b.shots()
	if badge := badgeOf(sc.e); badge != "" {
		layer := n.badgeLayer(badge, oneBadge, point{X: l.Size.W - oneBadge + oneBadgeOut, Y: -oneBadgeOut}, sc.scale)
		group.Send(sel("addSublayer:"), layer)
		if !b.still && sc.prev != nil {
			b.begin = sc.start
			b.curve(layer, "opacity", 0, islandWordIn, func(t time.Duration) float64 { return cubicOut(t.Seconds() / islandWordIn.Seconds()) })
			before, after, settle = b.shots()
		}
	}
	if !b.still {
		sc.shot(before, after)
		sc.settle = settle
	}
}

// bond fills group with the approval card c, the k-th of the play's that
// change.
func (n *native) bond(sc *islandScene, group objc.ID, c rowCard, k int) *boundCard {
	start := sc.start
	if k < len(sc.plan.starts) {
		start = sc.at(sc.plan.starts[k])
	}
	face, _ := sidesOf(sc.e.Kind, c, sc.row.card.W, sc.row.card.H, sc.scale)
	return n.bindCard(group, n.cardPicture(face), c.MotionCard, sc.row.card, sc.row.radius, sc.scale, sc.l.sink, start, sc.reduce)
}

// hopOnce is a need's card as it comes: it hops once, rise pt high, and stands
// still.
func hopOnce(begin, rise float64) objc.ID {
	a := keyframes("transform.translation.y", numbers(0, -rise, 0, -rise*.3, 0), []float64{0, .35, .68, .84, 1}, needHop.Seconds(), 0, easeOut(), easeIn(), easeOut(), easeIn())
	a.Send(sel("setBeginTime:"), begin)
	a.Send(sel("setFillMode:"), str("backwards"))
	return a
}

// cardStart is a waiting card's start in a play of one card: it lifts,
// shows its face and lands.
func cardStart(from, to objc.ID) objc.ID {
	d := (turnLift + turnLength).Seconds()
	up := turnLift.Seconds() / d
	land := up + turnLand.Seconds()/d
	g := cls("CAAnimationGroup").Send(sel("animation"))
	g.Send(sel("setAnimations:"), array([]objc.ID{
		keyframes("transform.translation.y", numbers(0, -oneRise, oneRise*.3, 0, 0), []float64{0, up, up + (land-up)*.6, land, 1}, d, 0, easeOut(), easeOut(), easeOut(), linear()),
		keyframes("opacity", numbers(1, 1, .6, 1), []float64{0, up - 1e-4, up, 1}, d, 0, linear(), linear(), easeOut()),
		discrete("contents", []objc.ID{from, to}, []float64{0, up, 1}, d, 0),
	}))
	g.Send(sel("setDuration:"), d)
	return g
}

// The one card's badge: its side, and how far it stands out of the card's
// lower right corner.
const (
	oneBadge    = 16.0
	oneBadgeOut = 5.0
)

// cardTurn is a report card's motion beginning at begin: it lifts rise pt,
// waits there, closes to edge-on, where its side swaps as a discrete
// keyframe of the same group (never a timer), opens past full to over and
// lands, heavy (a failure) deeper and longer. Its scale is 1 at the end.
func cardTurn(begin float64, wait time.Duration, from, to objc.ID, rise, over float64, heavy bool) objc.ID {
	land := landing(heavy)
	d := (turnLift + wait + turnLength + land).Seconds()
	at := func(t time.Duration) float64 { return t.Seconds() / d }
	turn := func(f float64) float64 {
		return at(turnLift+wait) + f*at(turnLength)
	}
	width := keyframes("transform.scale.x", numbers(1, 1, .05, over, 1, 1), []float64{0, turn(0), turn(turnEdge), turn(turnPast), turn(1), 1}, d, 0, linear(), easeIn(), easeOut(), easeOut(), linear())
	settle := func(f float64) float64 { return turn(1) + f*at(land) }
	lift := keyframes("transform.translation.y", numbers(0, -rise, -rise, rise*.3, 0), []float64{0, at(turnLift), turn(1), settle(.6), 1}, d, 0, easeOut(), linear(), easeOut(), easeOut())
	if heavy {
		thud := func() objc.ID { return timing(.5, 0, .3, 1) }
		lift = keyframes("transform.translation.y", numbers(0, -rise, -rise, rise*.8, -rise*.25, 0), []float64{0, at(turnLift), turn(1), settle(.45), settle(.75), 1}, d, 0, easeOut(), linear(), thud(), thud(), thud())
	}
	g := cls("CAAnimationGroup").Send(sel("animation"))
	g.Send(sel("setAnimations:"), array([]objc.ID{width, discrete("contents", []objc.ID{from, to}, []float64{0, turn(turnEdge), 1}, d, 0), lift}))
	g.Send(sel("setDuration:"), d)
	g.Send(sel("setBeginTime:"), begin)
	g.Send(sel("setFillMode:"), str("backwards"))
	return g
}
