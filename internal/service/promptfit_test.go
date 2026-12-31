package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// fullForm is a question prompt at every field bound, its texts made of c: '"'
// encodes in two bytes in EncodeJSON, the most that a cleaned prompt text can
// take.
func fullForm(id string, c byte) harness.Prompt {
	s := func(n int) string { return strings.Repeat(string(c), n) }
	p := harness.Prompt{ID: id, Kind: harness.QuestionPrompt, Title: s(512), Detail: s(2048), Note: s(256)}
	for range 8 {
		q := harness.PromptQuestion{Text: s(2048), Header: s(64)}
		for o := range 16 {
			q.Options = append(q.Options, harness.PromptLabel{Label: fmt.Sprintf("%02d", o) + s(254), Description: s(512)})
		}
		p.Questions = append(p.Questions, q)
	}
	return p
}

// ordinaryPrompt is a question prompt of about n bytes as encoded, the
// size of a real one (2 to 4 KiB).
func ordinaryPrompt(id string, n int) harness.Prompt {
	p := harness.Prompt{ID: id, Kind: harness.QuestionPrompt, Title: "Which test suite?"}
	for itemSize(p) < n && len(p.Questions) < 8 {
		q := harness.PromptQuestion{Options: []harness.PromptLabel{{Label: "Unit"}, {Label: "All"}}}
		p.Questions = append(p.Questions, q)
		q.Text = strings.Repeat("q", min(n-itemSize(p), 2048))
		p.Questions[len(p.Questions)-1] = q
	}
	return p
}

// holdPrompts acts as the hooks' wait loops for the whole test: a hook waits
// on its prompt, so none leaves by its 15 s lease however long a loaded run
// takes between opening and reading.
func holdPrompts(t *testing.T, svc *Service) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}
			svc.prompts.mu.Lock()
			for _, session := range svc.prompts.open {
				for _, op := range session {
					op.idle = time.Now()
				}
			}
			svc.prompts.mu.Unlock()
		}
	}()
}

// registerSession puts one more session of the fake on the roster.
func registerSession(t *testing.T, svc *Service, store *task.Store, originator string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: originator, Waiter: "w-" + originator, Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	agents, err := store.AgentsOf(ctx, originator)
	if err != nil || len(agents) != 1 {
		t.Fatal(agents, err)
	}
	return agents[0].Handle
}

func TestFitPromptsOrder(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return time.Unix(int64(m), 0) }
	p := func(id string, m, n int) harness.Prompt {
		return harness.Prompt{ID: id, Kind: harness.PermissionPrompt, Title: strings.Repeat("t", n), Created: at(m)}
	}
	type answer struct {
		Pad   string        `json:"pad"`
		Slots []StatusAgent `json:"slots"`
	}
	build := func(pad int) *answer {
		return &answer{Pad: strings.Repeat("x", pad), Slots: []StatusAgent{
			{Prompts: []harness.Prompt{p("a1", 1, 1000), p("a2", 2, 1000), p("a3", 3, 1000)}},
			{Prompts: []harness.Prompt{p("b1", 5, 1000), p("b2", 6, 1000)}},
			{Prompts: []harness.Prompt{p("c1", 4, 9000), p("c2", 7, 1000)}},
		}}
	}
	slotsOf := func(a *answer) []PromptSlot {
		var out []PromptSlot
		for i := range a.Slots {
			out = append(out, PromptSlot{Prompts: &a.Slots[i].Prompts, NotShown: &a.Slots[i].PromptsNotShown})
		}
		return out
	}
	ids := func(a *answer) (out []string) {
		for _, s := range a.Slots {
			for _, p := range s.Prompts {
				out = append(out, p.ID)
			}
			out = append(out, fmt.Sprint(s.PromptsNotShown))
		}
		return out
	}

	a := build(0)
	if !FitPrompts(slotsOf(a), func() int { return encodedSize(a) }, 1<<20) || strings.Join(ids(a), " ") != "a1 a2 a3 0 b1 b2 0 c1 c2 0" {
		t.Fatalf("all fit: %v", ids(a))
	}
	// Room for four 1 KiB prompts beside the pad. Order: rank 0 by age
	// a1, c1 (too large: skipped), b1; rank 1 by age a2, b2, c2.
	a = build(4000)
	empty := build(4000)
	for i := range empty.Slots {
		empty.Slots[i].PromptsNotShown, empty.Slots[i].Prompts = len(empty.Slots[i].Prompts), nil
	}
	bound := encodedSize(empty) + 4*itemSize(p("x", 0, 1000)) + 2*promptSlotRoom + 10
	if !FitPrompts(slotsOf(a), func() int { return encodedSize(a) }, bound) || encodedSize(a) > bound {
		t.Fatalf("over the bound: %d of %d", encodedSize(a), bound)
	}
	if got := strings.Join(ids(a), " "); got != "a1 a2 1 b1 b2 0 2" {
		t.Fatalf("kept %s", got)
	}
	// Over the bound with no prompt at all.
	a = build(4000)
	if FitPrompts(slotsOf(a), func() int { return encodedSize(a) }, 100) || strings.Join(ids(a), " ") != "3 2 2" {
		t.Fatalf("no room: %v", ids(a))
	}
}

// 32 sessions with an ordinary permission each, and 256 sessions with a 3 KiB
// prompt each, before any status was built, all open.
func TestFederationViewFitsPrompts(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, promptHookFake{convFake{src: &convSource{}}})
	holdPrompts(t, svc)
	ctx := context.Background()
	grant := MachineGrant{ID: "g", Scopes: federation.Scopes{View: true}}
	originator := map[string]string{}
	for i := range 256 {
		o := fmt.Sprintf("conv:s%03d", i)
		originator[registerSession(t, svc, store, o)] = o
	}
	for i := range 256 {
		p := ordinaryPrompt("p", 3<<10)
		if i%2 == 0 {
			p = fullForm("p", '"')
		}
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: fmt.Sprintf("conv:s%03d", i), Prompt: p}); err != nil {
			t.Fatalf("prompt %d: %v", i, err)
		}
	}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s000", Prompt: ordinaryPrompt("q", 1<<10)}); CodeOf(err) != Unavailable || !strings.Contains(err.Error(), "Too many prompts") {
		t.Fatalf("a 257th prompt: %v", err)
	}
	check := func(want int) map[string]bool {
		t.Helper()
		v, err := svc.LinkView(ctx, grant, "", 0)
		if err != nil {
			t.Fatalf("federation view: %v", err)
		}
		var st Status
		if err := json.Unmarshal(v.Status, &st); err != nil || len(v.Status) > viewBytes {
			t.Fatalf("view %d bytes: %v", len(v.Status), err)
		}
		all, shown := 0, map[string]bool{}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					if len(a.Prompts) > 0 {
						shown[a.Handle] = true
					}
					all += len(a.Prompts) + a.PromptsNotShown
				}
			}
		}
		if all != want || st.Attention.Prompts != want || len(shown) == 0 || len(shown) == want {
			t.Fatalf("view %d B: %d shown of %d counted, %d open, attention %d", len(v.Status), len(shown), all, want, st.Attention.Prompts)
		}
		// The fit left prompts out, so the view is not complete.
		if st.Complete {
			t.Fatal("a fitted view says complete")
		}
		t.Logf("federation view %d B: %d of %d prompts shown", len(v.Status), len(shown), want)
		return shown
	}
	before := check(256)
	// The owner status is not cut: every prompt on its agent, none counted
	// as not shown.
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	owned, notShown := 0, 0
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				owned, notShown = owned+len(a.Prompts), notShown+a.PromptsNotShown
			}
		}
	}
	if owned != 256 || notShown != 0 || !st.Complete {
		t.Fatalf("owner status: %d prompts shown, %d not shown, complete %v", owned, notShown, st.Complete)
	}
	for i := 256; i < 261; i++ {
		registerSession(t, svc, store, fmt.Sprintf("conv:s%03d", i))
	}
	check(256)
	// Answer (here: release) every shown prompt: prompts that were not
	// shown come in, with no action by their hooks.
	for h := range before {
		if _, err := svc.ClosePrompt(ctx, Agent, PromptClose{PromptRef{originator[h], "p"}, harness.HookReleased}); err != nil {
			t.Fatal(err)
		}
	}
	for o := range check(256 - len(before)) {
		if before[o] {
			t.Fatalf("%s was answered and is still shown", o)
		}
	}

	// One session: 16 open, the 17th refused.
	for i := range 15 {
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s260", Prompt: ordinaryPrompt(fmt.Sprint(i), 1<<10)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s260", Prompt: ordinaryPrompt("15", 1<<10)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s260", Prompt: ordinaryPrompt("16", 1<<10)}); CodeOf(err) != Unavailable {
		t.Fatalf("a 17th prompt of a session: %v", err)
	}
}

// reviewEnvelope is a conversation source whose envelope is at its legal
// worst: control bytes in the cursors and the turn id.
type reviewEnvelope struct{ promptHookFake }

func (f reviewEnvelope) Tail(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	p, e := f.promptHookFake.Tail(ctx, t, q)
	p.Before = strings.Repeat("\x00", 512)
	p.After = strings.Repeat("\x00", 512)
	p.Turn = &harness.Turn{ID: strings.Repeat("\x00", 256), Running: true}
	p.Queue = &harness.InputQueue{Note: strings.Repeat(`"`, 160), Pending: strings.Repeat(`"`, 160), Detail: strings.Repeat(`"`, 1024)}
	return p, e
}

// A large newest item (control bytes and ids at length), 8 inputs with
// control-byte keys and turn ids, a worst envelope and 16 prompts at every
// field bound.
func TestConversationFitsPrompts(t *testing.T) {
	t.Parallel()
	f := reviewEnvelope{promptHookFake{convFake{src: &convSource{}}}}
	svc, store := openRoster(t, f)
	holdPrompts(t, svc)
	ctx := context.Background()
	h := registerSession(t, svc, store, "conv:s1")
	for i := range 8 {
		r, _, err := store.RecordInput(ctx, task.OwnerInput{Key: fmt.Sprint(i) + strings.Repeat("\x00", 255), To: h, Text: "owner words", Timing: "steer",
			TurnID: strings.Repeat("\x00", 256)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = store.RefuseInput(ctx, r.ID, strings.Repeat(`"`, 1024)); err != nil {
			t.Fatal(err)
		}
	}
	nul := strings.Repeat("\x00", 16<<10)
	newest := harness.ConversationItem{ID: strings.Repeat("\x00", 4<<10), Kind: "user", Text: nul}
	for range 8 {
		newest.Images = append(newest.Images, harness.ConversationImage{Ref: strings.Repeat("\x00", 512), Mime: "image/png"})
	}
	f.add(harness.ConversationItem{Kind: "agent", Text: "older"}, newest)
	for i := range 16 {
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: fullForm(fmt.Sprintf("p%02d", i), '"')}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() Conversation {
		t.Helper()
		c := readConv(t, svc, ConversationRequest{Handle: h, Epoch: "e"})
		if size := itemSize(c); size > conversationPageBytes || len(c.Items) == 0 || c.Items[len(c.Items)-1].ID != newest.ID || len(c.Inputs) != ConversationInputs {
			t.Fatalf("answer %d B, %d items, %d inputs", size, len(c.Items), len(c.Inputs))
		}
		return c
	}
	c := read()
	if len(c.Prompts)+c.PromptsNotShown != 16 || c.PromptsNotShown == 0 {
		t.Fatalf("%d prompts shown, %d not shown", len(c.Prompts), c.PromptsNotShown)
	}
	t.Logf("answer %d B: %d prompts shown, %d not shown", itemSize(c), len(c.Prompts), c.PromptsNotShown)
	// Smaller prompts: some fit; the oldest first.
	for i := range 16 {
		closeWith := PromptClose{PromptRef{"conv:s1", fmt.Sprintf("p%02d", i)}, harness.HookReleased}
		if _, err := svc.ClosePrompt(ctx, Agent, closeWith); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 16 {
		p := ordinaryPrompt(fmt.Sprintf("o%02d", i), 6<<10)
		p.Created = time.Unix(int64(100+i), 0)
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: p}); err != nil {
			t.Fatal(err)
		}
	}
	c = read()
	if len(c.Prompts) == 0 || c.Prompts[0].ID != "o00" || len(c.Prompts)+c.PromptsNotShown != 16 {
		t.Fatalf("%d shown (first %v), %d not shown", len(c.Prompts), c.Prompts, c.PromptsNotShown)
	}
	shown := len(c.Prompts)
	for i := range shown {
		if _, err := svc.ClosePrompt(ctx, Agent, PromptClose{PromptRef{"conv:s1", fmt.Sprintf("o%02d", i)}, harness.HookReleased}); err != nil {
			t.Fatal(err)
		}
	}
	if c = read(); len(c.Prompts) == 0 || c.Prompts[0].ID != fmt.Sprintf("o%02d", shown) || len(c.Prompts)+c.PromptsNotShown != 16-shown {
		t.Fatalf("after %d answers: %d shown, %d not shown", shown, len(c.Prompts), c.PromptsNotShown)
	}
}

func TestWatchKeepsNoRecordOfItsOwn(t *testing.T) {
	t.Parallel()
	b := &promptBook{}
	sink := &promptSink{b: b, originator: "conv:s"}
	for i := range 1000 {
		id := fmt.Sprintf("p%d", i)
		sink.Open(harness.Prompt{ID: id, Kind: harness.PermissionPrompt, Title: "Allow"})
		sink.Open(fullForm(id, 'a'))
		sink.Close(id)
	}
	if len(b.open) != 0 {
		t.Fatalf("%d sessions left in the book", len(b.open))
	}
}

// The federation view with one ordinary prompt of 2 KiB in each of 256
// sessions shows them all: the view is not cut before its bound. Larger
// prompts, cut and counted, are TestFederationViewFitsPrompts'.
func TestFederationViewOrdinaryPrompts(t *testing.T) {
	t.Parallel()
	const n = 2 << 10
	svc, store := openRoster(t, promptHookFake{convFake{src: &convSource{}}})
	holdPrompts(t, svc)
	ctx := context.Background()
	for i := range 256 {
		registerSession(t, svc, store, fmt.Sprintf("conv:s%03d", i))
	}
	for i := range 256 {
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: fmt.Sprintf("conv:s%03d", i), Prompt: ordinaryPrompt("p", n)}); err != nil {
			t.Fatal(err)
		}
	}
	v, err := svc.LinkView(ctx, MachineGrant{ID: "g", Scopes: federation.Scopes{View: true}}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var st Status
	_ = json.Unmarshal(v.Status, &st)
	shown, notShown := 0, 0
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				shown, notShown = shown+len(a.Prompts), notShown+a.PromptsNotShown
			}
		}
	}
	t.Logf("%d B prompts: federation view %d B, %d shown, %d not shown", n, len(v.Status), shown, notShown)
	if shown != 256 || notShown != 0 || len(v.Status) > viewBytes {
		t.Fatalf("%d shown, %d not shown, %d B", shown, notShown, len(v.Status))
	}
}

func TestWatchPromptsFitTheView(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, promptHookFake{convFake{src: &convSource{}}})
	holdPrompts(t, svc)
	ctx := context.Background()
	registerSession(t, svc, store, "conv:s1")
	sink := &promptSink{b: &svc.prompts, originator: "conv:s1"}
	for i := range 16 {
		p := fullForm(fmt.Sprintf("r%02d", i), '"')
		p.Created = time.Unix(int64(i+1), 0)
		sink.Open(p)
	}
	view := func() (shown []string, notShown int) {
		t.Helper()
		v, err := svc.LinkView(ctx, MachineGrant{ID: "g", Scopes: federation.Scopes{View: true}}, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		var st Status
		_ = json.Unmarshal(v.Status, &st)
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					for _, p := range a.Prompts {
						shown = append(shown, p.ID)
					}
					notShown += a.PromptsNotShown
				}
			}
		}
		return shown, notShown
	}
	shown, notShown := view()
	if len(shown) == 0 || len(shown)+notShown != 16 || shown[0] != "r00" {
		t.Fatalf("%v shown, %d not shown", shown, notShown)
	}
	sink.Close("r00")
	if again, n := view(); len(again)+n != 15 || again[0] != "r01" || again[len(again)-1] != fmt.Sprintf("r%02d", len(shown)) {
		t.Fatalf("after r00 resolved: %v shown, %d not shown", again, n)
	}
}

// A live answer whose newest item fills 256 KiB to 16 bytes past it once the
// count is added is never sent over the bound; the same item with no prompt
// open fits.
func TestConversationCountFitsAtExactBoundary(t *testing.T) {
	t.Parallel()
	f := promptHookFake{convFake{src: &convSource{}}}
	s, st := openRoster(t, f)
	holdPrompts(t, s)
	h := registerSession(t, s, st, "conv:s1")
	ctx := context.Background()
	if _, e := s.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: fullForm("p", '"')}); e != nil {
		t.Fatal(e)
	}
	tail := readConv(t, s, ConversationRequest{Handle: h, Epoch: "e"})
	n := (256 << 10) - 1024
	f.add(harness.ConversationItem{ID: strings.Repeat("i", n), Kind: "agent"})
	first, e := s.Conversation(ctx, Owner, ConversationRequest{Handle: h, Epoch: "e", After: tail.After})
	if e != nil {
		t.Fatal(e)
	}
	if len(first.Prompts) != 0 || first.PromptsNotShown != 1 {
		t.Fatal("fixture", len(first.Prompts), first.PromptsNotShown)
	}
	n += (256 << 10) + 16 - itemSize(first)
	f.src.mu.Lock()
	f.src.items[0].ID = strings.Repeat("i", n)
	f.src.mu.Unlock()
	c, e := s.Conversation(ctx, Owner, ConversationRequest{Handle: h, Epoch: "e", After: tail.After})
	if e == nil && itemSize(c) > conversationPageBytes {
		t.Fatalf("prompt count made a successful conversation answer exceed its bound by %d B", itemSize(c)-conversationPageBytes)
	}
	if e == nil && (len(c.Prompts)+c.PromptsNotShown != 1 || len(c.Items) == 0) {
		t.Fatalf("%d shown, %d not shown, %d items", len(c.Prompts), c.PromptsNotShown, len(c.Items))
	}
	if e != nil && (CodeOf(e) != Unavailable || !strings.Contains(e.Error(), "does not fit in one answer")) {
		t.Fatal(e)
	}
	t.Logf("id bytes=%d answer bytes=%d error=%v", n, itemSize(c), e)
	if _, e := s.ClosePrompt(ctx, Agent, PromptClose{PromptRef{"conv:s1", "p"}, harness.HookReleased}); e != nil {
		t.Fatal(e)
	}
	without, e := s.Conversation(ctx, Owner, ConversationRequest{Handle: h, Epoch: "e", After: tail.After})
	if e != nil || itemSize(without) > conversationPageBytes || len(without.Items) == 0 {
		t.Fatal("no-prompt control", e, itemSize(without))
	}
}
