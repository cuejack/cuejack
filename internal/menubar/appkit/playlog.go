package appkit

import (
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/menubar"
)

// Outcomes of a play in the play log.
const (
	outDispatch = "dispatch" // the play starts
	outJoin     = "join"     // cards join the row that shows
	outDrop     = "drop"     // a pending play is forgotten
	outEnd      = "end"      // a running play ends before its time
	outHold     = "hold"     // the watch gave no deal for a read
)

// playNote is one line of the play log, from the tick's decision's own
// typed data: no names, no task text.
type playNote struct {
	kind    string
	count   int
	local   bool // the cards came from this Mac
	peer    bool // the cards came from a paired Mac
	outcome string
	reason  string
	// The gate and the route of the tick (not for a hold).
	g     motionGate
	route string
	// d is the destination when checked (resolved this tick).
	d       islandDest
	checked bool
	// A dispatch's window: its number and frame on screen.
	window int64
	frame  rect
}

// noteOf is a note about e with the tick's gate.
func noteOf(e menubar.MotionEvent, g motionGate, outcome, reason string) playNote {
	return playNote{kind: e.Kind, count: e.Count, local: e.Local, peer: e.Peer, g: g, outcome: outcome, reason: reason}
}

// holdNote is the watch's hold of a read (menubar.MotionHold): the deals
// it kept from playing.
func holdNote(h menubar.MotionHold) playNote {
	return playNote{kind: menubar.MotionDeal, count: h.Rows, local: !h.Peer, peer: h.Peer, outcome: outHold, reason: h.Reason}
}

// source is where a play's cards came from: local, peer, both or none.
func (p playNote) source() string {
	switch {
	case p.local && p.peer:
		return "both"
	case p.local:
		return "local"
	case p.peer:
		return "peer"
	}
	return "none"
}

// destWord is the destination's state: unchecked (not resolved this
// tick), unknown (no display), full (it shows a full-screen app) or open.
func (p playNote) destWord() string {
	switch {
	case !p.checked:
		return "unchecked"
	case !p.d.known:
		return "unknown"
	case p.d.full:
		return "full"
	}
	return "open"
}

// line is the note as one menubar.log line, without its time (the
// writer stamps it). The fields come in a fixed order; a hold has no
// gate, route or destination.
func (p playNote) line() string {
	var b strings.Builder
	f := func(k, v string) { b.WriteString(" " + k + "=" + v) }
	b.WriteString("menubar: play")
	f("kind", p.kind)
	f("count", strconv.Itoa(p.count))
	f("source", p.source())
	if p.outcome != outHold {
		mode := p.g.mode
		if mode == "" {
			mode = "off"
		}
		f("mode", mode)
		f("item", p.g.item())
		f("occluded", strconv.FormatBool(p.g.occluded))
		f("popover", strconv.FormatBool(p.g.open))
		f("reduce", strconv.FormatBool(p.g.reduce))
		route := p.route
		if route == "" {
			route = "none"
		}
		f("route", route)
		f("dest", p.destWord())
		if p.checked && p.d.known {
			f("display", strconv.FormatUint(uint64(p.d.display), 10))
			if p.d.sentinel != "" {
				f("sentinel", p.d.sentinel)
			}
		}
	}
	if p.outcome == outDispatch || p.outcome == outJoin {
		if p.route == routeIsland {
			shape := "pill"
			if p.d.screen.notch > 0 {
				shape = "notch"
			}
			f("shape", shape)
		}
		f("frame", "("+num(p.frame.Origin.X)+","+num(p.frame.Origin.Y)+","+num(p.frame.Size.W)+","+num(p.frame.Size.H)+")")
		f("window", strconv.FormatInt(p.window, 10))
	}
	f("outcome", p.outcome)
	if p.reason != "" {
		f("reason", p.reason)
	}
	return b.String()
}

// num is a coordinate in points in its shortest form.
func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
