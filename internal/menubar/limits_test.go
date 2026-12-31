package menubar

import (
	"cmp"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/limitsview/limitstest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// st0 is the canvases' state of that name.
func st0(name string) limitstest.State {
	for _, s := range limitstest.States() {
		if s.Name == name {
			return s
		}
	}
	panic(name)
}

// limitStates are the canvases' states as the menu bar draws them: the
// document of limitsview.Shape, worded at the canvases' clock.
func limitStates(t *testing.T, now time.Time) map[string]LimitsView {
	t.Helper()
	out := map[string]LimitsView{}
	for i, s := range limitstest.States() {
		out[s.Name] = shapeLimits(plugins, limitsview.Shape(s.Parts, int64(i+1), limitstest.Now, &limitstest.Reader{Names: plugins}), now)
	}
	return out
}

// The canvases' states, worded at the document's clock.
func TestLimitCards(t *testing.T) {
	st := limitStates(t, limitstest.Now)
	over := st["over"]
	if len(over.Cards) != 2 || over.Cards[0].Provider != "claude" || over.Cards[1].Provider != "codex" {
		t.Fatalf("over = %+v", over.Cards)
	}
	claude := over.Cards[0]
	// A fresh card: no caption; the tooltip names the source and machine.
	if claude.Qualifier != "" || claude.Source != "from Claude Code · Mac mini · 3 min ago" || claude.Plan != "Max" || claude.Fresh != (LimitFresh{State: limitsview.Fresh}) {
		t.Fatalf("claude = %+v", claude)
	}
	five, week := claude.Windows[0], claude.Windows[1]
	if five.Text != "68%" || five.Fill != 68 || five.To != 100 || !five.Full || five.Words != "full in 1 h 10 min at this pace" || five.ResetLabel != "resets in 2 h 30 min" || five.Hot ||
		!five.Note || five.Label != "5h" || five.Title != "5h" {
		t.Fatalf("5h = %+v", five)
	}
	// No reason to show the reset under the row.
	if week.To != 85 || week.Full || week.Words != "" || week.Note {
		t.Fatalf("week = %+v", week)
	}
	// Full days ahead: amber, with words in days.
	if w := st["two"].Cards[0].Windows[1]; w.To != 100 || !w.Full || w.Words != "full in 1 d 21 h at this pace" || w.ResetLabel != "resets Tue 09:00" {
		t.Fatalf("two = %+v", w)
	}
	// Full beyond half the week: amber always has its words.
	if w := st["far"].Cards[0].Windows[1]; w.To != 100 || !w.Full || w.Words != "full in 4 d 4 h at this pace" || !w.Note {
		t.Fatalf("far = %+v", w)
	}
	// Too early, unknown length: no projection.
	if w := st["early"].Cards[0].Windows[0]; w.To != 0 || w.Words != "" {
		t.Fatalf("early = %+v", w)
	}
	if w := st["nolen"].Cards[0].Windows[1]; w.To != 0 || w.Full {
		t.Fatalf("nolen = %+v", w)
	}
	// Over 90 %: hot, and the words stay.
	if w := st["hot"].Cards[0].Windows[0]; !w.Hot || w.Words != "full in 15 min at this pace" || !w.Note {
		t.Fatalf("hot = %+v", w)
	}
	// Old, a pushed reading: its age, grey, and its projection with the
	// words.
	old := st["old"].Cards[0]
	if old.Fresh != (LimitFresh{State: limitsview.Old, Age: "42 min ago", Tip: "Updated 42 min ago"}) || old.Windows[0].To != 100 || !old.Windows[0].Full ||
		old.Windows[0].Words != "full in 10 min at this pace" || old.Windows[1].To != 86 || old.Windows[1].Full ||
		old.Qualifier != "" || !old.Windows[0].Note || old.Windows[0].Time.Faded {
		t.Fatalf("old = %+v", old)
	}
	// Stale, a pulled reading: its age and machine; "Stale" only in the
	// tooltip; faded; no projection.
	stale := st["stale"].Cards[0]
	if stale.Fresh != (LimitFresh{State: limitsview.Stale, Age: "42 min ago", Machine: "Mac mini", Tip: "Stale · not read since 42 min ago on Mac mini"}) ||
		stale.Windows[0].To != 0 || stale.Qualifier != "" || !stale.Windows[0].Time.Faded {
		t.Fatalf("stale = %+v", stale)
	}
	if w := st["reset"].Cards[0].Windows[0]; !w.Reset || w.Say != "Reset · waiting for a read" || w.To != 0 || w.Note || w.Hot {
		t.Fatalf("reset = %+v", w)
	}
	// The newer machine's reading, whole.
	if c := st["newer"].Cards[0]; c.Source != "from Claude Code · MacBook Pro · 2 min ago" || c.Windows[0].Text != "68%" {
		t.Fatalf("newer = %+v", c)
	}
	// Antigravity's card is named by its provider, also in the tooltip;
	// no tier, no tag; the groups are headings.
	if c := st["agy"].Cards; len(c) != 3 || c[0].Provider != "antigravity" || c[0].Source != "from Antigravity · Mac mini · 4 min ago" || c[0].Plan != "" ||
		c[0].Windows[0].Group != "Claude and GPT models" || c[0].Windows[1].Group != "" || c[0].Windows[2].Group != "Gemini Models" || c[0].Windows[0].Label != "5h" ||
		c[0].Windows[0].Title != "Claude and GPT models · 5h" || c[2].Plan != "Pro" {
		t.Fatalf("agy = %+v", c)
	}
	// Two keys on two machines: two cards, the keys tell them apart.
	if a := st["accounts"].Cards; len(a) != 2 || a[0].Source == a[1].Source || a[0].Qualifier != "default home" || a[1].Qualifier != "/Users/x/.claude-work" {
		t.Fatalf("accounts = %+v", a)
	}
	// Two account keys of one provider: each card names its key; the
	// default home has its words.
	two := limitstest.States()[1].Parts
	r := two[0].Readings.Readings[0]
	r.Account = "/Users/x/.claude-work"
	two[0].Readings.Readings = append(two[0].Readings.Readings, r)
	keys := shapeLimits(plugins, limitsview.Shape(two, 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.Now).Cards
	if len(keys) != 3 || keys[0].Qualifier != "default home" || keys[1].Qualifier != "/Users/x/.claude-work" || keys[0].Top.Line != "5h" || keys[0].Top.Status != "full in 1 h 10 min" {
		t.Fatalf("keys = %+v", keys)
	}
	// One machine only: the stale slot still names it: it says where to
	// look.
	one := shapeLimits(plugins, limitsview.Shape(st0("stale").Parts[:1], 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.Now)
	if c := one.Cards[0]; c.Fresh.Machine != "Mac mini" || c.Source != "from Codex app-server · Mac mini · 42 min ago" {
		t.Fatalf("one machine = %+v", c)
	}
}

func TestLimitReachedOnTheCard(t *testing.T) {
	out := limitStates(t, limitstest.Now)["out"].Cards[0]
	five := out.Windows[0]
	if !five.Reached || five.Words != "Limit reached" || !five.Hot || five.ResetLabel != "resets in 1 h 20 min" || len(out.Lines) != 0 {
		t.Fatalf("out = %+v", out)
	}
	parts := st0("out").Parts
	r := parts[0].Readings
	r.Reached = append(r.Reached, service.Reached{Provider: "claude", Model: "claude-opus-5-5", Name: "seven_day_opus", ResetsAt: "2026-11-15T09:00:00Z", SeenAt: "2026-11-14T15:20:00Z"})
	card := shapeLimits(plugins, limitsview.Shape(parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.Now).Cards[0]
	if len(card.Lines) != 1 || card.Lines[0] != "Limit reached · claude-opus-5-5 · resets in 17 h 30 min" {
		t.Fatalf("lines = %+v", card.Lines)
	}
	// The cached reading's window reset at 15:29, the refusal seen at
	// 15:30 resets at 20:30: it stays, as a line with its own reset, until
	// 20:30 on this clock.
	outlived := limitStates(t, limitstest.Now)["outlived"].Cards[0]
	if w := outlived.Windows[0]; w.Reached || !w.Reset || len(outlived.Lines) != 1 || outlived.Lines[0] != "Limit reached · resets in 5 h 0 min" {
		t.Fatalf("outlived = %+v", outlived)
	}
	outlivedDoc := limitsview.Shape(st0("outlived").Parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins})
	if c := shapeLimits(plugins, outlivedDoc, limitstest.At(14, 20, 29)).Cards[0]; len(c.Lines) != 1 {
		t.Fatalf("at 20:29 = %+v", c)
	}
	if c := shapeLimits(plugins, outlivedDoc, limitstest.At(14, 20, 30)).Cards[0]; len(c.Lines) != 0 {
		t.Fatalf("at 20:30 = %+v", c)
	}
	// After the reset on this clock, the limit is no longer shown.
	later := shapeLimits(plugins, limitsview.Shape(st0("out").Parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.At(14, 16, 51))
	if w := later.Cards[0].Windows[0]; w.Reached || w.Words != "" || !w.Reset {
		t.Fatalf("after the reset = %+v", w)
	}
}

func TestLimitCardsAgeOnThisClock(t *testing.T) {
	doc := limitsview.Shape(st0("over").Parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins})
	soon := shapeLimits(plugins, doc, limitstest.At(14, 15, 41))
	if c := soon.Cards[0]; c.Fresh.State != limitsview.Fresh || c.Windows[0].Words == "" || c.Source != "from Claude Code · Mac mini · 14 min ago" {
		t.Fatalf("at 15:41 = %+v", c)
	}
	late := shapeLimits(plugins, doc, limitstest.At(14, 15, 43))
	if c := late.Cards[0]; c.Fresh != (LimitFresh{State: limitsview.Old, Age: "16 min ago", Tip: "Updated 16 min ago"}) || c.Windows[0].To != 100 || c.Windows[0].Words != "full in 1 h at this pace" ||
		c.Windows[0].Time.Passed != 54 || c.Windows[0].Time.Faded {
		t.Fatalf("at 15:43 = %+v", c)
	}
	if doc.Accounts[1].Windows[0].Project == nil {
		t.Fatal("the fresh Codex window has no projection in the document")
	}
	if c := shapeLimits(plugins, doc, limitstest.At(14, 15, 45)).Cards[1]; c.Fresh.State != limitsview.Stale || c.Fresh.Age != "16 min ago" || !c.Windows[0].Time.Faded ||
		c.Windows[0].To != 0 || c.Windows[0].Words != "" {
		t.Fatalf("codex at 15:45 = %+v", c)
	}
}

// The old card's 5h window is full at 15:40: the document of 15:30 says 10
// minutes at 15:30 and, with no new read, 5 minutes at 15:35, in the
// window's line and the summary row, as a new document of the same reading
// does; at 15:40 the words go and the amber stays.
func TestKeptLimitsDocumentCountsDown(t *testing.T) {
	parts := st0("old").Parts
	doc := limitsview.Shape(parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins})
	for _, c := range []struct {
		at    time.Time
		short string
	}{{limitstest.Now, "full in 10 min"}, {limitstest.At(14, 15, 33), "full in 10 min"}, {limitstest.At(14, 15, 35), "full in 5 min"}, {limitstest.At(14, 15, 39), "full in 5 min"}} {
		kept, fresh := shapeLimits(plugins, doc, c.at).Cards[0], shapeLimits(plugins, limitsview.Shape(parts, 2, c.at, &limitstest.Reader{Names: plugins}), c.at).Cards[0]
		if w := kept.Windows[0]; w.Words != c.short+" at this pace" || kept.Top.Status != c.short || !w.Full || !w.Note {
			t.Fatalf("at %s: kept = %+v, top %+v, want %q", c.at.Format("15:04"), w, kept.Top, c.short)
		}
		if kept.Windows[0].Words != fresh.Windows[0].Words || kept.Top.Status != fresh.Top.Status {
			t.Fatalf("at %s: kept says %q, a new document %q", c.at.Format("15:04"), kept.Windows[0].Words, fresh.Windows[0].Words)
		}
	}
	if w := shapeLimits(plugins, doc, limitstest.At(14, 15, 40)).Cards[0].Windows[0]; w.Words != "" || !w.Full || w.To != 100 {
		t.Fatalf("at 15:40 = %+v", w)
	}
}

// The reviewer's window: Claude's 5h at 85 %, read at 14:50:21, resets at
// 15:41:30; the document of 15:30 has it full at 15:40. Kept, it says
// "full in 10 min · resets in 12 min" at 15:30, no words at 15:33 (they
// would be "full in 10 min · resets in 9 min"), and "full in 5 min ·
// resets in 7 min" at 15:35; the amber segment stays throughout. The
// table that Go and the iPhone share pairs the two words: here the menu
// bar's reset words are checked on its paired rows.
func TestFullWordsBeforeTheReset(t *testing.T) {
	r := service.Reading{Provider: "claude", Source: "mod", Arrival: harness.UsagePushed, ObservedAt: "2026-11-14T14:50:21Z",
		Windows: []harness.UsageWindow{{ID: "five_hour", Label: "5h", WindowMinutes: 300, UsedPercent: 85, ResetsAt: "2026-11-14T15:41:30Z"}}}
	parts := []service.ReadingsPart{{Machine: service.UsageMachine{ID: limitstest.Mini, Name: "Mac mini", State: service.UsageAnswered},
		Readings: &service.Readings{Readings: []service.Reading{r}, Reached: []service.Reached{}}}}
	doc := limitsview.Shape(parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins})
	if p := doc.Accounts[0].Windows[0].Project; p == nil || !p.Full || p.FullAt != "2026-11-14T15:40:00Z" {
		t.Fatalf("projection = %+v", p)
	}
	for _, c := range []struct {
		at           time.Time
		words, reset string
	}{
		{limitstest.Now, "full in 10 min at this pace", "resets in 12 min"},
		{limitstest.At(14, 15, 33), "", "resets in 9 min"},
		{limitstest.At(14, 15, 35), "full in 5 min at this pace", "resets in 7 min"},
	} {
		card := shapeLimits(plugins, doc, c.at).Cards[0]
		w := card.Windows[0]
		if w.Words != c.words || w.ResetLabel != c.reset || !w.Full || w.To != 100 || card.Top.Status != strings.TrimSuffix(c.words, limitsview.AtThisPace) {
			t.Fatalf("at %s: %+v, top %+v; want %q · %q", c.at.Format("15:04"), w, card.Top, c.words, c.reset)
		}
	}
	const words = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/limits-words.json"
	testenv.PhoneApp(t, words)
	raw, err := os.ReadFile(words)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		FullAt, ResetsAt, Want, WantReset string
		NowMs                             int64
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	paired := 0
	for _, c := range cases {
		if c.WantReset == "" {
			continue
		}
		paired++
		clock := time.UnixMilli(c.NowMs).UTC()
		if got := resetLabel(c.ResetsAt, clock); got != c.WantReset || limitsview.FullIn(c.FullAt, c.ResetsAt, clock) != c.Want {
			t.Errorf("%s at %s: %q · %q, want %q · %q", c.FullAt, clock.Format(time.RFC3339Nano), limitsview.FullIn(c.FullAt, c.ResetsAt, clock), got, c.Want, c.WantReset)
		}
	}
	if paired < 5 {
		t.Fatalf("the table pairs %d rows", paired)
	}
}

// The machines without an answer, the cut and no reading.
func TestLimitCardsLines(t *testing.T) {
	st := limitStates(t, limitstest.Now)
	if a := st["away"].Away; len(a) != 1 || a[0].Line != "MacBook Pro was slow to answer" || a[0].Reason == "" {
		t.Fatalf("away = %+v", a)
	}
	if n := st["none"]; len(n.Cards) != 0 || !n.Read || len(n.Away) != 1 {
		t.Fatalf("none = %+v", n)
	}
	v := limitsview.View{Accounts: []limitsview.Account{}, Cut: 3, CutLine: "3 older readings are not shown."}
	if got := shapeLimits(plugins, v, limitstest.Now); got.CutLine != v.CutLine {
		t.Fatalf("cut = %+v", got)
	}
}

// The canvases' states for render.cjs, written when CUEJACK_LIMITS_FIXTURE
// names a file, with the canvases' clock.
func TestLimitsFixture(t *testing.T) {
	st := limitStates(t, limitstest.Now)
	if len(st) != len(limitstest.States()) {
		t.Fatalf("states = %d", len(st))
	}
	path := testenv.FixtureOption(t, "CUEJACK_LIMITS_FIXTURE")
	if path == "" {
		return
	}
	raw, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLimitsRead(t *testing.T) {
	var mu sync.Mutex
	reads, fail := 0, false
	doc := limitsview.Shape(limitstest.States()[1].Parts, 0, limitstest.Now, &limitstest.Reader{Names: plugins})
	c := &Controller{clock: func() time.Time { return limitstest.Now }, Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/limits/view" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		reads++
		if fail {
			http.Error(w, `{"error":{"code":"unavailable","message":"no"}}`, http.StatusServiceUnavailable)
			return
		}
		doc.Seq, _ = strconv.ParseInt(r.URL.Query().Get("seq"), 10, 64)
		json.NewEncoder(w).Encode(doc)
	})}
	c.Model.Online = true
	count := func() int { mu.Lock(); defer mu.Unlock(); return reads }
	if c.limitsDue(true) {
		t.Fatal("due before the Usage tab asked")
	}
	ui := &fakeUI{}
	if err := c.Handle(t.Context(), []byte(`{"action":"tokens","seq":1,"period":"today","by":"model"}`), ui); err != nil {
		t.Fatal(err)
	}
	if c.limitsDue(false) || !c.limitsDue(true) {
		t.Fatal("the first read is due only while open")
	}
	m := c.readLimits(t.Context())
	if count() != 1 || m.Limits == nil || !m.Limits.Read || m.Limits.Failed || len(m.Limits.Cards) != 2 || m.Limits.Cards[0].Windows[0].Words == "" {
		t.Fatalf("%d reads, %+v", count(), m.Limits)
	}
	// Another choice of the Tokens page does not read the cards again.
	if err := c.Handle(t.Context(), []byte(`{"action":"tokens","seq":2,"period":"7d","by":"model"}`), ui); err != nil || c.limitsDue(true) {
		t.Fatal("a choice reads the cards again", err)
	}
	c.limitsAt = time.Now().Add(-tokensEvery)
	if !c.limitsDue(true) {
		t.Fatal("the minute")
	}
	mu.Lock()
	fail = true
	mu.Unlock()
	m = c.readLimits(t.Context())
	if !m.Limits.Failed || !m.Limits.Read || len(m.Limits.Cards) != 2 {
		t.Fatalf("a failed read: %+v", m.Limits)
	}
	if c.limitsDue(true) {
		t.Fatal("due again at once after a failure")
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"refresh"}`), ui); err != nil || !c.limitsDue(true) {
		t.Fatal("Retry does not read", err)
	}
	// The poll words the cards again from the kept document.
	if p := c.presentLimits(limitstest.At(14, 15, 43)); p.Cards[0].Fresh.State != limitsview.Old || !p.Failed {
		t.Fatalf("the kept cards at 15:43: %+v", p)
	}
}

func TestUnknownResetLimitLine(t *testing.T) {
	parts := st0("out").Parts
	r := parts[0].Readings
	r.Reached = append(r.Reached, service.Reached{Provider: "claude", Model: "fable", SeenAt: "2026-11-14T15:10:00Z"},
		service.Reached{Provider: "claude", Model: "sonnet", SeenAt: "2026-11-12T09:00:00Z"})
	card := shapeLimits(plugins, limitsview.Shape(parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.Now).Cards[0]
	want := []string{"Limit reached · fable · reset time unknown · seen 20 min ago",
		"Limit reached · sonnet · reset time unknown · seen " + time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC).In(limitstest.Now.Location()).Format("Mon 15:04")}
	if !slices.Equal(card.Lines, want) {
		t.Fatalf("lines = %q, want %q", card.Lines, want)
	}
}

func TestKeptLimitDocumentEndsAtUntil(t *testing.T) {
	seen := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	bound := seen.Add(service.UnknownReset)
	for _, typed := range []bool{false, true} {
		name := "unknown"
		l := service.Reached{Provider: "claude", Model: "fable", SeenAt: seen.Format(time.RFC3339)}
		if typed {
			name = "typed"
			l.ResetsAt = bound.Format(time.RFC3339)
		}
		t.Run(name, func(t *testing.T) {
			parts := []service.ReadingsPart{{Machine: service.UsageMachine{ID: "m", Name: "Mac", State: service.UsageAnswered}, Readings: &service.Readings{Reached: []service.Reached{l}}}}
			doc := limitsview.Shape(parts, 1, bound.Add(-time.Second), &limitstest.Reader{Names: plugins})
			if got := shapeLimits(plugins, doc, bound.Add(-time.Second)); len(got.Cards) != 1 || len(got.Cards[0].Lines) != 1 {
				t.Fatalf("before bound: %+v", got)
			}
			fresh := limitsview.Shape(parts, 2, bound, &limitstest.Reader{Names: plugins})
			if fresh.Soon != nil || len(fresh.Accounts) != 0 {
				t.Fatalf("fresh document retained refusal: %+v", fresh)
			}
			kept := shapeLimits(plugins, doc, bound)
			if len(kept.Cards[0].Lines) != 0 {
				t.Fatalf("kept document disagrees with fresh document at bound: %q", kept.Cards[0].Lines)
			}
		})
	}
}

func TestLimitSummaryRows(t *testing.T) {
	st := limitStates(t, limitstest.Now)
	for _, c := range []struct {
		state  string
		card   int
		win    int
		line   string
		status string
		tone   string
	}{
		// 5h at 68 % will be full: it beats a higher week.
		{"over", 0, 0, "5h", "full in 1 h 10 min", "amber"},
		{"over", 1, 0, "week", "", ""},
		{"two", 0, 1, "week", "full in 1 d 21 h", "amber"},
		{"hot", 0, 0, "5h", "full in 15 min", "amber"},
		{"out", 0, 0, "5h", "Limit reached", "warn"},
		// An old card keeps its status, beside its age.
		{"old", 0, 0, "5h", "full in 10 min", "amber"},
		{"stale", 0, 0, "week", "", ""},
		// The 5h window reset: the week is the row.
		{"reset", 0, 1, "week", "", ""},
		// Antigravity: the 92 % window, named with its group.
		{"compact", 0, 0, "Claude and GPT models · 5h", "full in 20 min", "amber"},
		{"compact", 1, 0, "5h", "full in 1 h 10 min", "amber"},
		{"compact", 2, 0, "week", "", ""},
	} {
		cards := st[c.state].Cards
		got := cards[c.card].Top
		if got.Window != c.win || got.Line != c.line || got.Status != c.status || got.Tone != c.tone {
			t.Errorf("%s card %d: top = %+v, want window %d %q %q %q", c.state, c.card, got, c.win, c.line, c.status, c.tone)
		}
	}
	// A card of refusals only: its line, no window.
	parts := []service.ReadingsPart{{Machine: service.UsageMachine{ID: "m", Name: "Mac mini", State: service.UsageAnswered},
		Readings: &service.Readings{Readings: []service.Reading{}, Reached: []service.Reached{{Provider: "claude", Name: "five_hour", ResetsAt: "2026-11-14T16:50:00Z", SeenAt: "2026-11-14T15:12:00Z"}}}}}
	c := shapeLimits(plugins, limitsview.Shape(parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.Now).Cards[0]
	if c.Top.Window != -1 || c.Top.Status != "Limit reached · resets in 1 h 20 min" || c.Top.Tone != "warn" || c.Qualifier != "Mac mini · no reading" || c.Fresh.State != "" {
		t.Fatalf("refusals only = %+v", c)
	}
}

func TestLimitTimeState(t *testing.T) {
	st := limitStates(t, limitstest.Now)
	five := st["over"].Cards[0].Windows[0]
	// 13:00-18:00 at 15:30: half passed, 2 h 30 min left; full: amber.
	if tm := five.Time; !tm.Bar || tm.Passed != 50 || tm.Value != "2h 30m" || tm.Marker != "full" || tm.Faded || tm.Say != "" || tm.Tip != "resets Sat 18:00" {
		t.Fatalf("5h = %+v", tm)
	}
	if five.Aria != "5h, 68% used, 50% of the time passed, resets Sat 18:00, full in 1 h 10 min at this pace" {
		t.Fatalf("aria = %q", five.Aria)
	}
	if tm := st["over"].Cards[0].Windows[1].Time; tm.Value != "2d 17h" || tm.Marker != "" || tm.Passed != 61 {
		t.Fatalf("week = %+v", tm)
	}
	if tm := st["hot"].Cards[0].Windows[0].Time; tm.Marker != "hot" {
		t.Fatalf("hot = %+v", tm)
	}
	if tm := st["old"].Cards[0].Windows[0].Time; !tm.Bar || tm.Faded {
		t.Fatalf("old = %+v", tm)
	}
	if tm := st["stale"].Cards[0].Windows[0].Time; !tm.Bar || !tm.Faded {
		t.Fatalf("stale = %+v", tm)
	}
	if tm := st["nolen"].Cards[0].Windows[1].Time; tm.Bar || tm.Say != "Length unknown" || tm.Value != "2h 30m" {
		t.Fatalf("no length = %+v", tm)
	}
	if tm := st["reset"].Cards[0].Windows[0].Time; tm.Bar || tm.Say != "Reset · waiting for a read" || tm.Value != "—" {
		t.Fatalf("reset = %+v", tm)
	}
	agy := st["compact"].Cards[0]
	for _, i := range []int{4, 5} {
		w := agy.Windows[i]
		if !w.NotStarted || w.Time.Say != "Starts at first use" || w.Time.Value != "—" || w.Time.Bar || w.Note || w.Text != "0%" || w.Aria != "Gemini 4 Argon · "+w.Label+", 0% used, not started" {
			t.Fatalf("not started %d = %+v", i, w)
		}
	}
	for d, want := range map[time.Duration]string{30 * time.Second: "1m", 45 * time.Minute: "45m", 3 * time.Hour: "3h", 2*time.Hour + 29*time.Minute + 10*time.Second: "2h 30m",
		42 * time.Hour: "1d 18h", 91*time.Hour + 30*time.Minute: "3d 19h", 0: "0m", 48*time.Hour + 30*time.Minute: "2d"} {
		if got := countdown(d); got != want {
			t.Errorf("countdown(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestLimitUnreadLine(t *testing.T) {
	c := limitStates(t, limitstest.Now)["unread"].Cards[0]
	if !slices.Equal(c.Notes, []string{"1 of 5 windows unread"}) || len(c.Lines) != 0 || c.Plan != "" {
		t.Fatalf("unread = %+v", c)
	}
}

// Four rows, each with another freshness: the two Macs' Antigravity
// readings of one key show two accounts, so each card names its Mac and the
// Mac mini's stale slot does not name it again; Claude's pushed reading is
// old (grey age, not faded), Codex fresh (an empty slot).
func TestLimitFreshnessSlot(t *testing.T) {
	cards := limitStates(t, limitstest.Now)["morning"].Cards
	type row struct {
		provider, qualifier, line string
		fresh                     LimitFresh
	}
	want := []row{
		{"antigravity", "MacBook Pro", "Gemini Models · week", LimitFresh{State: limitsview.Fresh}},
		{"antigravity", "Mac mini", "Claude and GPT models · 5h", LimitFresh{State: limitsview.Stale, Age: "19 h ago", Tip: "Stale · not read since 19 h ago on Mac mini"}},
		{"claude", "", "week", LimitFresh{State: limitsview.Old, Age: "6 h ago", Tip: "Updated 6 h ago"}},
		{"codex", "", "week", LimitFresh{State: limitsview.Fresh}},
	}
	if len(cards) != len(want) {
		t.Fatalf("cards = %+v", cards)
	}
	for i, w := range want {
		c := cards[i]
		if got := (row{c.Provider, c.Qualifier, c.Top.Line, c.Fresh}); got != w {
			t.Errorf("row %d = %+v, want %+v", i, got, w)
		}
	}
}

func TestUsageRelativeTimesAndSources(t *testing.T) {
	now := time.Date(2026, 10, 11, 21, 10, 0, 0, time.FixedZone("local", 8*60*60))
	for _, tc := range []struct {
		delta time.Duration
		want  string
	}{
		{290 * time.Minute, "resets in 4 h 50 min"}, {30 * time.Second, "resets in 1 min"}, {24 * time.Hour, "resets Mon 21:10"}, {32*time.Hour + 50*time.Minute, "resets Tue 06:00"}, {-time.Second, "reset time passed"},
	} {
		if got := resetLabel(now.Add(tc.delta).UTC().Format(time.RFC3339), now); got != tc.want {
			t.Errorf("%s: %s != %s", tc.delta, got, tc.want)
		}
	}
	if resetLabel("invalid", now) != "reset time unknown" || ageLabel("invalid", now) != "no reading yet" {
		t.Fatal("invalid time")
	}
	for _, tc := range []struct{ provider, source, want string }{{"claude", "executor", "Claude executor"}, {"codex", "chatgpt", "ChatGPT"}, {"claude", "new-source", "Claude"}, {"other", "new-source", "usage provider"}} {
		if got := cmp.Or(plugins.UsageFrom(tc.provider, tc.source), "usage provider"); got != tc.want {
			t.Fatalf("source %q: %q", tc.source, got)
		}
	}
}
