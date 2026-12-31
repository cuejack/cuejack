package appkit

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/task"
)

func mc(id string, mods ...func(*menubar.MotionCard)) menubar.MotionCard {
	c := menubar.MotionCard{Harness: "codex", Task: id}
	for _, m := range mods {
		m(&c)
	}
	return c
}

func inSwarm(s string) func(*menubar.MotionCard) { return func(c *menubar.MotionCard) { c.Swarm = s } }

func ids(cs []rowCard) []string {
	var out []string
	for _, c := range cs {
		id := c.Task
		if c.held {
			id = "(" + id + ")"
		}
		out = append(out, id)
	}
	return out
}

// deal is a deal event of tasks (each its card, Tasks all of them, Cards
// the first six) with the caller's hand held.
func deal(caller string, ids []string, held ...string) menubar.MotionEvent {
	e := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: len(ids), CallerKey: caller, Tasks: ids}
	for i, id := range ids {
		if i < menubar.MotionCards {
			e.Cards = append(e.Cards, mc(id))
		}
	}
	for _, h := range held {
		e.Held = append(e.Held, mc(h))
	}
	return e
}

// Deals of one caller that merge show the later read's hand, not the
// first's, without any task the play deals, shown or not; each task counts
// once; deals of two callers show no hand.
func TestMotionQueueMergesTheHand(t *testing.T) {
	var q motionQueue
	t0 := time.Unix(1000, 0)
	q.add(t0, deal("/orch", []string{"b"}, "a"))
	q.add(t0.Add(100*time.Millisecond), deal("/orch", []string{"c"}, "a", "b", "z"))
	e, ok := q.next(t0.Add(time.Second), playGap)
	if !ok || e.Count != 2 || !slices.Equal(tasksOf(e.Held), []string{"a", "z"}) || e.CallerKey != "/orch" {
		t.Fatalf("one caller: %+v", e)
	}
	q.ended(t0.Add(2 * time.Second))
	// Seven dealt, then their hand: the seventh (not shown) stays out of
	// the hand and counts once.
	seven := []string{"1", "2", "3", "4", "5", "6", "7"}
	q.add(t0.Add(10*time.Second), deal("/orch", seven))
	q.add(t0.Add(10*time.Second), deal("/orch", []string{"8"}, append([]string{"h"}, seven...)...))
	e, ok = q.next(t0.Add(11*time.Second), playGap)
	cards, hidden, _ := rowCards(e)
	if !ok || e.Count != 8 || !slices.Equal(tasksOf(e.Held), []string{"h"}) || len(cards)+hidden != 9 {
		t.Fatalf("merged above the cap: count %d, held %v, %d shown +%d", e.Count, tasksOf(e.Held), len(cards), hidden)
	}
	q.ended(t0.Add(12 * time.Second))
	q.add(t0.Add(20*time.Second), deal("/orch", []string{"d"}, "a"))
	q.add(t0.Add(20*time.Second), deal("mini/lead", []string{"e"}, "f"))
	e, ok = q.next(t0.Add(21*time.Second), playGap)
	if !ok || e.Count != 2 || e.Held != nil || e.CallerKey != "" {
		t.Fatalf("two callers: %+v", e)
	}
}

func tasksOf(cs []menubar.MotionCard) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Task)
	}
	return out
}

// A swarm dealt from the watch through the queue to the row: six cards
// and "+N" for the rest, every task once (7: six and +1; 32: six and +26).
func TestMotionPlayCountsEachTaskOnce(t *testing.T) {
	for _, size := range []int{6, 7, 32} {
		m := motionModel("", true)
		m.Status.Complete = true
		var watch menubar.MotionWatch
		watch.Next(m)
		ws := ownerview.WorkspacePresentation{Card: &ownerview.BranchCard{}}
		for i := 0; i < size; i++ {
			id := fmt.Sprintf("task_%d", i)
			var a ownerview.AgentPresentation
			a.Handle, a.Originator = id, "orch"
			ws.Agents = append(ws.Agents, a)
			ws.SwarmRows = append(ws.SwarmRows, ownerview.TaskRow{TaskID: id, Handle: id, Kind: ownerview.RowWorking, Swarm: "s"})
		}
		m.Presentation.Repositories = []ownerview.RepositoryPresentation{{Workspaces: []ownerview.WorkspacePresentation{ws}}}
		var q motionQueue
		now := time.Unix(2000, 0)
		q.add(now, watch.Next(m)...)
		e, _ := q.next(now.Add(time.Second), playGap)
		cards, hidden, _ := rowCards(e)
		if want := min(size, menubar.MotionCards); len(cards) != want || hidden != size-want || len(e.Held) != 0 {
			t.Errorf("%d dealt: %d shown and %q, held %d", size, len(cards), more(hidden), len(e.Held))
		}
	}
}

// The row shows at most six cards: the play's own first, then the newest
// of the hand that fit; a swarm's cards stand together; "+N" counts the
// rest and stands in front when only held cards were left out.
func TestRowCardsKeepTheNewestHeld(t *testing.T) {
	e := menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 2, Cards: []menubar.MotionCard{mc("x"), mc("y")},
		Held: []menubar.MotionCard{mc("h0"), mc("h1"), mc("h2"), mc("h3"), mc("h4"), mc("h5"), mc("h6"), mc("h7")}}
	cards, hidden, front := rowCards(e)
	if !slices.Equal(ids(cards), []string{"(h4)", "(h5)", "(h6)", "(h7)", "x", "y"}) || hidden != 4 || !front {
		t.Fatalf("%v +%d front %v", ids(cards), hidden, front)
	}
	e = menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 9, Cards: []menubar.MotionCard{mc("1"), mc("2"), mc("3"), mc("4"), mc("5"), mc("6")}, Held: []menubar.MotionCard{mc("h")}}
	cards, hidden, front = rowCards(e)
	if len(cards) != 6 || hidden != 4 || front {
		t.Fatalf("new past the cap: %v +%d front %v", ids(cards), hidden, front)
	}
	// A new member joins its swarm's hand on the table.
	e = menubar.MotionEvent{Kind: menubar.MotionDeal, Count: 2, Cards: []menubar.MotionCard{mc("n"), mc("m3", inSwarm("s"))},
		Held: []menubar.MotionCard{mc("m1", inSwarm("s")), mc("a"), mc("m2", inSwarm("s"))}}
	cards, _, _ = rowCards(e)
	if !slices.Equal(ids(cards), []string{"(m1)", "(m2)", "m3", "(a)", "n"}) {
		t.Fatalf("grouped %v", ids(cards))
	}
}

// A swarm's hand fans: its cards step half a card, turn outward about a
// pivot below them, no more than the limit; single cards stand upright;
// the row is wide enough for the hand's outer cards.
func TestRowLayoutFansAHand(t *testing.T) {
	cards := []rowCard{{MotionCard: mc("a")}}
	for _, id := range []string{"1", "2", "3", "4", "5"} {
		cards = append(cards, rowCard{MotionCard: mc(id, inSwarm("s"))})
	}
	places, _, width := stripRow.layout(cards, true, 0, false)
	if places[0].rot != 0 || places[0].x != stripRow.deck+4 {
		t.Fatalf("single %+v", places[0])
	}
	hand := places[1:]
	for i, p := range hand {
		if i > 0 && (p.rot <= hand[i-1].rot || math.Abs(p.x-hand[i-1].x-stripRow.card.W*.5) > 1e-9) {
			t.Fatalf("hand %+v", hand)
		}
		if p.rot > fanMax || p.rot < -fanMax {
			t.Fatalf("turned past the limit: %+v", p)
		}
	}
	if hand[2].rot != 0 || hand[0].rot != -hand[4].rot || hand[0].y <= hand[2].y {
		t.Fatalf("not a fan: %+v", hand)
	}
	if width < hand[4].x+stripRow.card.W+stripRow.card.W*.35-1e-9 {
		t.Fatalf("width %.1f", width)
	}
	// Seven in a hand: the outer cards would turn 30°; they stop at 24°.
	var seven []rowCard
	for _, id := range []string{"1", "2", "3", "4", "5", "6", "7"} {
		seven = append(seven, rowCard{MotionCard: mc(id, inSwarm("s"))})
	}
	wide, _, _ := stripRow.layout(seven, false, 0, false)
	if wide[0].rot != -fanMax || wide[6].rot != fanMax || wide[1].rot != -20*math.Pi/180 {
		t.Fatalf("clamp: %+v", wide)
	}
	_, moreX, _ := stripRow.layout(cards, true, 20, true)
	if moreX != stripRow.deck+4 {
		t.Fatalf("front +N at %.1f", moreX)
	}
}

// The mark settles from a need that ended: it lowers when the hop may
// move, fades under Reduce Motion, and does nothing when it was not up,
// the need goes on, or motion is off.
func TestSettleEndsTheHop(t *testing.T) {
	moving := motionGate{mode: task.MenuBarMotionIsland, repeat: true}
	reduced := motionGate{mode: task.MenuBarMotionIsland, reduce: true}
	off := motionGate{mode: task.MenuBarMotionOff}
	for _, c := range []struct {
		prev  string
		up    bool
		state string
		g     motionGate
		want  string
	}{
		{"needs-you", true, "working", moving, settleMove},
		{"needs-you", true, "idle", reduced, settleFade},
		{"needs-you", true, "working", motionGate{mode: task.MenuBarMotionIsland}, settleNone},
		{"needs-you", false, "working", moving, settleNone},
		{"needs-you", true, "needs-you", moving, settleNone},
		{"working", false, "idle", moving, settleNone},
		{"needs-you", true, "working", off, settleNone},
	} {
		if got := settleOf(c.prev, c.up, c.state, c.g); got != c.want {
			t.Fatalf("%+v: %q", c, got)
		}
	}
}

// The burn's frames: eight, the first the whole card, the last two
// empty, each face inside the one before; the ember only at the front;
// the fire starts at the bottom-right corner (y down).
func TestBurnFramesShrinkFromTheCorner(t *testing.T) {
	const w, h = 28, 38
	frames := burnFrames(w, h, 6, 4)
	if len(frames) != burnFrameCount || burnFrameCount != 8 {
		t.Fatalf("%d frames", len(frames))
	}
	inside := roundedInside(w, h, 6)
	if count(frames[0].keep) != count(inside) || count(frames[len(frames)-1].keep) != 0 {
		t.Fatal("the burn does not run from whole to gone")
	}
	for k := 1; k < len(frames); k++ {
		for i := range frames[k].keep {
			if frames[k].keep[i] && !frames[k-1].keep[i] {
				t.Fatalf("frame %d grew back at %d", k, i)
			}
			if frames[k].ember[i] && !frames[k].keep[i] {
				t.Fatalf("frame %d: ember outside the face", k)
			}
		}
	}
	for k := 1; k < len(frames)-2; k++ {
		if count(frames[k].ember) == 0 {
			t.Fatalf("frame %d has no ember edge", k)
		}
	}
	gone := func(x, y int) bool { return !frames[2].keep[y*w+x] }
	if !gone(w-2, h-2) || gone(2, 2) {
		t.Fatal("the fire does not start at the bottom-right corner")
	}
	times := burnTimes()
	for i := 1; i < burnFrameCount; i++ {
		if (times[i]-times[i-1])*burnLength.Seconds() < 1.0/15 {
			t.Fatalf("frame %d is faster than 15 frames a second: %v", i, times)
		}
	}
	if times[0] != 0 || times[burnFrameCount-1] != 1 {
		t.Fatalf("times %v", times)
	}
}

func count(b []bool) (n int) {
	for _, v := range b {
		if v {
			n++
		}
	}
	return n
}

// No frame keeps a pixel, or shows an ember, outside the card's rounded
// shape, in the island, in Strip and on the mark's ghost (no corners).
func TestBurnFramesStayInTheCard(t *testing.T) {
	for _, c := range []struct{ w, h, r, island int }{{36, 48, 5, 4}, {18, 26, 4, 4}, {42, 57, 9, 6}, {36, 36, 0, 4}} {
		inside := roundedInside(c.w, c.h, float64(c.r))
		if c.r > 0 && (inside[0] || inside[c.w-1] || inside[(c.h-1)*c.w] || inside[c.w*c.h-1]) {
			t.Fatalf("%+v: a corner pixel counts as inside", c)
		}
		for k, f := range burnFrames(c.w, c.h, float64(c.r), c.island) {
			for i := range f.keep {
				if (f.keep[i] || f.ember[i]) && !inside[i] {
					t.Fatalf("%+v frame %d: pixel %d outside the card", c, k+1, i)
				}
			}
		}
	}
}

// The burn ends one frame early: frame 6 still shows the last piece,
// frames 7 and 8 are empty; no frame keeps an island under the size.
func TestBurnEndsWithoutSpecks(t *testing.T) {
	for _, c := range []struct{ w, h, r, island int }{{28, 38, 6, 4}, {18, 26, 4, 4}, {42, 57, 9, 6}, {14, 19, 3, 2}} {
		frames := burnFrames(c.w, c.h, float64(c.r), c.island)
		n := len(frames)
		if count(frames[n-3].keep) == 0 || count(frames[n-2].keep) != 0 || count(frames[n-1].keep) != 0 {
			t.Fatalf("%+v: kept %d, %d, %d in the last three frames", c, count(frames[n-3].keep), count(frames[n-2].keep), count(frames[n-1].keep))
		}
		for k, f := range frames {
			keep := slices.Clone(f.keep)
			dropIslands(keep, c.w, c.h, c.island*c.island)
			if !slices.Equal(keep, f.keep) {
				t.Fatalf("%+v frame %d keeps an island under %d px", c, k+1, c.island*c.island)
			}
		}
	}
	// A lone pixel and a 3×3 block go, a 4×4 block and a diagonal line
	// of 16 stay.
	const w = 40
	keep := make([]bool, w*w)
	set := func(x, y int) { keep[y*w+x] = true }
	set(1, 1)
	for i := 0; i < 9; i++ {
		set(5+i%3, 5+i/3)
	}
	for i := 0; i < 16; i++ {
		set(20+i%4, 5+i/4)
		set(20+i, 20+i)
	}
	dropIslands(keep, w, w, 16)
	if keep[1*w+1] || keep[5*w+5] || !keep[5*w+20] || !keep[35*w+35] || count(keep) != 32 {
		t.Fatalf("islands: %d kept", count(keep))
	}
}

// The ash outline's dashes divide its path exactly, so no dash joins
// the first where the path closes, and the first corner's middle is a
// dash's middle; the dash stays about 2 pt and the gap about 1.5 pt.
func TestAshDashDividesThePath(t *testing.T) {
	for _, r := range []miniRow{islandRow, stripRow} {
		e := r.edge / 2
		w, h := r.card.W-2*e, r.card.H-2*e
		dash, gap, phase := ashDash(w, h, r.radius)
		length := ashLength(w, h, r.radius)
		n := length / (dash + gap)
		if math.Abs(n-math.Round(n)) > 1e-9 {
			t.Fatalf("%v: %.4f periods", r.card, n)
		}
		if math.Abs(dash-2) > .25 || math.Abs(gap-1.5) > .2 || phase < 0 || phase >= dash+gap {
			t.Fatalf("%v: dash %.3f gap %.3f phase %.3f", r.card, dash, gap, phase)
		}
		mid := math.Mod(math.Pi*r.radius/4+phase, dash+gap)
		if math.Abs(mid-dash/2) > 1e-9 {
			t.Fatalf("%v: the first corner's middle is at %.3f of the pattern", r.card, mid)
		}
	}
}
