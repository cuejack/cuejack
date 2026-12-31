package service

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
)

// Bounds of the lines that say homes could not be listed,
// each measured as EncodeJSON writes it: per plugin at most maxGapLines
// lines, the last of them for every other reason when there are more;
// each line is at most maxGapLine bytes and names at most maxGapPlaces
// places, chosen while the line without its reason keeps minGapReason
// bytes for it, the rest of its places counted; a short reason is at
// most maxGapShort bytes.
const (
	maxGapLines  = 4
	maxGapPlaces = 3
	maxGapLine   = 2048
	minGapReason = 512
	maxGapShort  = 80
)

// gapCut ends a reason that was cut to fit.
const gapCut = "…"

// gapHome is one home a roster read could not list: its address as
// canonical JSON, its place, the plugin's reason text and
// its short reason.
type gapHome struct {
	home, place, reason, short string
}

// newGapHome is the home of address key whose listing failed with err.
func newGapHome(key, place string, err error) gapHome {
	g := gapHome{home: key, place: place, reason: err.Error()}
	var short harness.Gap
	if errors.As(err, &short) {
		g.short = fitText("", short.Short(), maxGapShort)
	}
	return g
}

// fitText is head and as much of tail as fits in bound bytes as
// EncodeJSON writes the whole: tail whole when it fits, else its longest
// prefix that ends on a rune boundary, then gapCut. JSON escapes one
// byte up to six, so only the encoded whole is measured. head must fit
// with gapCut alone.
func fitText(head, tail string, bound int) string {
	if encodedSize(head+tail) <= bound {
		return head + tail
	}
	cut := func(n int) string {
		for n > 0 && !utf8.RuneStart(tail[n]) {
			n--
		}
		return head + tail[:n] + gapCut
	}
	// The longest n in [0, len(tail)) whose cut fits: encoded sizes grow
	// with n, so a binary search finds it.
	lo, hi := 0, len(tail)
	for lo+1 < hi {
		if mid := (lo + hi) / 2; encodedSize(cut(mid)) <= bound {
			lo = mid
		} else {
			hi = mid
		}
	}
	return cut(lo)
}

// unlisted is one notCovered line of homes a roster read could not list:
// its index in notCovered, its plugin, the homes it covers (canonical
// JSON), the places it names, the count of the others, and its short
// reason.
type unlisted struct {
	line   int
	plugin string
	homes  map[string]bool
	places []string
	more   int
	reason string
}

// gapLines appends to notCovered the lines for a plugin's homes that
// could not be listed: one line per reason, so equal sentences for many
// homes are said once, within the bounds above.
func gapLines(plugin string, gaps []gapHome, notCovered []string) ([]string, []unlisted) {
	type group struct {
		reason, short string
		gaps          []gapHome
	}
	var groups []*group
	at := map[string]*group{}
	for _, g := range gaps {
		if at[g.reason] == nil {
			at[g.reason] = &group{reason: g.reason, short: g.short}
			groups = append(groups, at[g.reason])
		}
		at[g.reason].gaps = append(at[g.reason].gaps, g)
	}
	if len(groups) > maxGapLines {
		rest := &group{short: "other reasons"}
		for _, g := range groups[maxGapLines-1:] {
			rest.gaps = append(rest.gaps, g.gaps...)
		}
		rest.reason = fmt.Sprintf("There are %d other reasons.", len(groups)-maxGapLines+1)
		groups = append(groups[:maxGapLines-1], rest)
	}
	var out []unlisted
	for _, g := range groups {
		u := unlisted{line: len(notCovered), plugin: plugin, homes: map[string]bool{}, reason: g.short}
		for _, h := range g.gaps {
			u.homes[h.home] = true
		}
		// Places while the line without its reason leaves room for it; the
		// whole line is then fitted with its reason (fitText).
		for i, h := range g.gaps {
			if len(u.places) == maxGapPlaces || encodedSize(gapLine(plugin, append(u.places, h.place), len(g.gaps)-i-1, "")) > maxGapLine-minGapReason {
				break
			}
			u.places = append(u.places, h.place)
		}
		u.more = len(g.gaps) - len(u.places)
		text := fitText(gapLine(plugin, u.places, u.more, ""), g.reason, maxGapLine)
		notCovered, out = append(notCovered, text), append(out, u)
	}
	return notCovered, out
}

// gapLine is the line for places and more others: "Cuejack cannot list
// the codex sessions in /a, /b and 3 more places. <reason>".
func gapLine(plugin string, places []string, more int, reason string) string {
	where := strings.Join(places, ", ")
	if more > 0 {
		others := fmt.Sprintf("%d more places", more)
		if more == 1 {
			others = "1 more place"
		}
		if where == "" {
			others = fmt.Sprintf("%d places", more)
			if more == 1 {
				others = "1 place"
			}
			where = others
		} else {
			where += " and " + others
		}
	}
	return "Cuejack cannot list the " + plugin + " sessions in " + where + ". " + reason
}
