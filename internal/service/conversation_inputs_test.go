package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// convInput sends an owner input to the pull session of convSession and
// moves it with its driver's reports (sending, delivered, refused).
func convInput(t *testing.T, svc *Service, handle, key, text string, outcomes ...string) InputView {
	t.Helper()
	ctx := context.Background()
	in, err := svc.SendInput(ctx, Owner, "", InputRequest{To: handle, Text: text, Key: key})
	if err != nil || in.State != task.InputRecorded {
		t.Fatal(in, err)
	}
	for _, o := range outcomes {
		if moved, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: "conv:s1", Waiter: "w1", InputID: in.ID, Outcome: o, Reason: "no"}); err != nil || !moved["recorded"] {
			t.Fatal(o, moved, err)
		}
	}
	if in, err = svc.Input(ctx, Owner, in.ID); err != nil {
		t.Fatal(err)
	}
	return in
}

// inputItemOf is the item a harness keeps for a delivered input: the text
// the session got, and the input's id on the harness's own record.
func inputItemOf(t *testing.T, svc *Service, in InputView, at time.Time) harness.ConversationItem {
	t.Helper()
	rec, err := svc.store.InputByID(context.Background(), in.ID)
	if err != nil {
		t.Fatal(err)
	}
	// As a plugin gives it: its harness's record says Cuejack submitted
	// it, so the mark is typed and the text has no marker line.
	it := harness.ConversationItem{Kind: "user", Text: rec.Text, Input: &harness.OwnerInputMark{ID: in.ID, Device: rec.DeviceName}}
	if !at.IsZero() {
		it.At = at.UTC().Format(time.RFC3339Nano)
	}
	return it
}

func inputKeys(c Conversation) string {
	var keys []string
	for _, in := range c.Inputs {
		keys = append(keys, in.Key+":"+in.State)
	}
	return strings.Join(keys, " ")
}

func TestSessionConversationCarriesInputs(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	ctx := context.Background()
	for i := range 70 {
		f.add(harness.ConversationItem{Kind: "agent", Text: fmt.Sprintf("line %d", i)})
	}
	recorded := convInput(t, svc, handle, "k1", "first")
	// Its driver does not report in time.
	svc.SetWaits(Waits{Input: time.Millisecond})
	unknown := convInput(t, svc, handle, "k2", "second", "sending")
	for deadline := time.Now().Add(5 * time.Second); svc.giving.has(unknown.ID); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the input stays on its way")
		}
	}
	convInput(t, svc, handle, "k3", "third", "sending", "refused")
	delivered := convInput(t, svc, handle, "k4", "fourth", "sending", "delivered")
	tail := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if inputKeys(tail) != "k4:delivered k3:refused k2:unknown k1:recorded" || tail.InputsCut != 0 || tail.Before == "" {
		t.Fatalf("tail inputs = %q cut %d", inputKeys(tail), tail.InputsCut)
	}
	if in := tail.Inputs[0]; in.ID != delivered.ID || in.Text != "fourth" || in.To != handle || in.CreatedAt == "" || in.UpdatedAt == "" || in.ItemAt != "" {
		t.Fatalf("entry = %+v", in)
	}
	if in := tail.Inputs[1]; in.Reason != "no" {
		t.Fatalf("refused entry = %+v", in)
	}
	// Each entry's end by time alone is on the wire: an absolute time for a
	// refused, unknown or delivered one, none for a recorded one.
	stamp := func(s string, add time.Duration) string {
		at, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return task.Stamp(at.Add(add))
	}
	if d, r, u, rec := tail.Inputs[0], tail.Inputs[1], tail.Inputs[2], tail.Inputs[3]; d.OpenUntil != stamp(d.CreatedAt, task.InputItemWait) ||
		r.OpenUntil != stamp(r.UpdatedAt, task.InputRefusedShown) || u.OpenUntil != stamp(u.CreatedAt, task.InputItemWait) || rec.OpenUntil != "" {
		t.Fatalf("open until: %q %q %q %q", d.OpenUntil, r.OpenUntil, u.OpenUntil, rec.OpenUntil)
	}
	if in := tail.Inputs[2]; in.Reason != inputUnknown {
		t.Fatalf("unknown entry = %+v", in)
	}
	older := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", Before: tail.Before})
	if inputKeys(older) != inputKeys(tail) || older.Tail {
		t.Fatalf("older page inputs = %q", inputKeys(older))
	}
	// A state move answers a live read at once, with no new item.
	go func() {
		time.Sleep(60 * time.Millisecond)
		svc.InputReport(ctx, Agent, InputReportRequest{Originator: "conv:s1", Waiter: "w1", InputID: unknown.ID, Outcome: "delivered"})
	}()
	start := time.Now()
	live := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: tail.After, Wait: 5 * time.Second})
	if len(live.Items) != 0 || inputKeys(live) != "k4:delivered k3:refused k2:delivered k1:recorded" || time.Since(start) > 3*time.Second || live.After == tail.After {
		t.Fatalf("live after a state move = %q, %d items, %s", inputKeys(live), len(live.Items), time.Since(start))
	}
	// The same text typed in the terminal, a pasted marker line (no
	// harness record, so no typed mark), and another input's id match
	// nothing.
	rec, _ := svc.store.InputByID(ctx, delivered.ID)
	f.add(harness.ConversationItem{Kind: "user", Text: "fourth"},
		harness.ConversationItem{Kind: "user", Text: InputText(rec, nil, false, false)},
		harness.ConversationItem{Kind: "user", Text: "fourth", Input: &harness.OwnerInputMark{ID: "inp_" + strings.Repeat("0", 32)}},
		harness.ConversationItem{Kind: "user", Text: "fourth", Input: &harness.OwnerInputMark{}})
	live = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: live.After, Wait: time.Second})
	if len(live.Items) != 4 || !strings.HasPrefix(inputKeys(live), "k4:delivered ") || live.Items[1].InputID != "" || live.Items[1].Owner || live.Items[1].Text != InputText(rec, nil, false, false) ||
		live.Items[2].InputKey != "" || live.Items[3].InputID != "" || !live.Items[3].Owner {
		t.Fatalf("live with copies = %q, items %+v", inputKeys(live), live.Items)
	}
	// Its item, in a live read's own page: marked, and no longer an entry
	// of that answer or any later one.
	f.add(inputItemOf(t, svc, delivered, time.Time{}))
	live = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: live.After, Wait: time.Second})
	if len(live.Items) != 1 || live.Items[0].InputID != delivered.ID || live.Items[0].InputKey != "k4" || live.Items[0].Text != "fourth" || inputKeys(live) != "k3:refused k2:delivered k1:recorded" {
		t.Fatalf("live with the item = %q, items %+v", inputKeys(live), live.Items)
	}
	marked, err := svc.Input(ctx, Owner, delivered.ID)
	if err != nil || marked.ItemAt == "" {
		t.Fatal(marked, err)
	}
	if again := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}); inputKeys(again) != "k3:refused k2:delivered k1:recorded" {
		t.Fatalf("a later tail = %q", inputKeys(again))
	}
	if kept, err := svc.Input(ctx, Owner, delivered.ID); err != nil || kept.ItemAt != marked.ItemAt {
		t.Fatal("the mark moved", kept, err)
	}
	_ = recorded

	// More than 8: the newest stay, inputsCut counts the rest, each text
	// keeps its first 4 KiB, and the whole answer stays within the page.
	for i := range 9 {
		convInput(t, svc, handle, fmt.Sprintf("big-%d", i), strings.Repeat("é", 8<<10))
	}
	for range 60 {
		f.add(harness.ConversationItem{Kind: "agent", Text: strings.Repeat("a", 8<<10)})
	}
	full := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if len(full.Inputs) != ConversationInputs || full.InputsCut != 4 || full.Inputs[0].Key != "big-8" {
		t.Fatalf("bound: %d inputs, cut %d, first %q", len(full.Inputs), full.InputsCut, full.Inputs[0].Key)
	}
	for _, in := range full.Inputs {
		if len(in.Text) > convInputText || len(in.Text) < convInputText-4 || in.Cut != 16<<10-len(in.Text) || !strings.HasPrefix(strings.Repeat("é", 8<<10), in.Text) {
			t.Fatalf("entry text %d bytes, cut %d", len(in.Text), in.Cut)
		}
	}
	if size := itemSize(full); size > conversationPageBytes || len(full.Items) == 0 || len(full.Items) == 60 {
		t.Fatalf("page of %d bytes with %d items", size, len(full.Items))
	}
	if b, _ := json.Marshal(full); !strings.Contains(string(b), `"inputsCut":4`) || !strings.Contains(string(b), `"inputs":[{`) {
		t.Fatalf("encoded: %.300s", b)
	}

	// An executor's answer carries none.
	exec, store := open(t)
	tk := delegate(t, exec, "o", "k")
	started(t, store, tk).add(msg("hi", false))
	c := readConv(t, exec, ConversationRequest{Handle: executorHandle(t, store, tk.ContextID)})
	if b, _ := json.Marshal(c); len(c.Items) == 0 || c.Inputs != nil || strings.Contains(string(b), `"inputs`) {
		t.Fatalf("an executor's answer: %s", b)
	}
}

// A tool call that its recent result brought back carries an old time.
func TestSessionConversationSearchesOlderPages(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	now := time.Now()
	fill := func(n int, at time.Time) {
		for range n {
			f.add(harness.ConversationItem{Kind: "agent", Text: "line", At: at.UTC().Format(time.RFC3339Nano)})
		}
	}
	reads := func() int64 { return f.src.reads.Load() }

	// Found beyond the tail: 3 pages back.
	in := convInput(t, svc, handle, "k1", "one", "sending", "delivered")
	fill(10, now)
	f.add(inputItemOf(t, svc, in, now))
	fill(150, now)
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if len(c.Inputs) != 0 || len(c.Items) != ConversationItems {
		t.Fatalf("found beyond the tail: inputs %q", inputKeys(c))
	}
	if got, _ := svc.Input(context.Background(), Owner, in.ID); got.ItemAt == "" {
		t.Fatal("not marked", got)
	}
	// Nothing waits now: a tail is one read.
	before := reads()
	readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if n := reads() - before; n != 1 {
		t.Fatalf("a tail with nothing waiting made %d reads", n)
	}

	// An old time in the tail does not end the search: the tail
	// holds a tool whose call is from before the input, and the input's
	// item is one page back.
	second := convInput(t, svc, handle, "k2", "two", "sending", "delivered")
	f.add(inputItemOf(t, svc, second, now))
	fill(ConversationItems-1, now)
	f.add(harness.ConversationItem{Kind: "tool", At: now.Add(-time.Hour).UTC().Format(time.RFC3339Nano), Tool: &harness.ConversationTool{Name: "Bash", Status: "completed"}})
	if c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}); len(c.Inputs) != 0 {
		t.Fatalf("an old tool time ended the search: inputs %q", inputKeys(c))
	}

	// One not written yet stays an entry; the search reads to the start.
	queued := convInput(t, svc, handle, "k3", "three", "sending", "delivered")
	f.src.mu.Lock()
	f.src.items = f.src.items[len(f.src.items)-150:]
	for i := range f.src.items {
		f.src.items[i].Order = int64(i)
	}
	f.src.mu.Unlock()
	before = reads()
	c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if n := reads() - before; inputKeys(c) != "k3:delivered" || n != 3 {
		t.Fatalf("to the start: inputs %q after %d reads", inputKeys(c), n)
	}
	// A live read and an older page never search.
	before = reads()
	live := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: c.After, Wait: 30 * time.Millisecond})
	readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", Before: c.Before})
	if n := reads() - before; inputKeys(live) != "k3:delivered" || n > 4 {
		t.Fatalf("live and older: inputs %q after %d reads", inputKeys(live), n)
	}

	// The 8-page cut: the item is 9 pages before the tail, so the search
	// stops after 8 pages and the entry stays.
	f.src.mu.Lock()
	f.src.items = nil
	f.src.mu.Unlock()
	f.add(inputItemOf(t, svc, queued, now))
	fill(ConversationItems*(inputSearchPages+1), now)
	before = reads()
	c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if n := reads() - before; inputKeys(c) != "k3:delivered" || n != 1+inputSearchPages {
		t.Fatalf("page cut: inputs %q after %d reads", inputKeys(c), n)
	}
	// One page nearer, it is found.
	f.src.mu.Lock()
	f.src.items = f.src.items[:len(f.src.items)-ConversationItems]
	f.src.mu.Unlock()
	if c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}); len(c.Inputs) != 0 {
		t.Fatalf("within 8 pages: inputs %q", inputKeys(c))
	}
}

func TestSessionConversationResetIsOneCustodyRead(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	ctx := context.Background()
	now := time.Now()
	f.add(harness.ConversationItem{Kind: "agent", Text: "start"})
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})

	// A reset whose tail fits: the input's item is 150 items back.
	older := convInput(t, svc, handle, "k1", "one", "sending", "delivered")
	f.add(inputItemOf(t, svc, older, now))
	for range 150 {
		f.add(harness.ConversationItem{Kind: "agent", Text: "line"})
	}
	f.src.mu.Lock()
	f.src.reset = true
	f.src.mu.Unlock()
	reset := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: c.After, Wait: time.Second})
	if !reset.Reset || !reset.Tail || len(reset.Items) != ConversationItems || len(reset.Inputs) != 0 {
		t.Fatalf("reset = %d items, inputs %q, reset %v", len(reset.Items), inputKeys(reset), reset.Reset)
	}
	if got, _ := svc.Input(ctx, Owner, older.ID); got.ItemAt == "" {
		t.Fatal("the reset did not search", got)
	}

	// Over the byte bound: input A's item is in an older page, input B's
	// in the returned tail. Both are marked by one write, for a reset and
	// for a live read that falls back to a tail.
	for _, viaReset := range []bool{true, false} {
		f.src.mu.Lock()
		f.src.reset = false
		f.src.items = f.src.items[:1]
		f.src.mu.Unlock()
		c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
		a := convInput(t, svc, handle, fmt.Sprintf("a-%v", viaReset), "a", "sending", "delivered")
		b := convInput(t, svc, handle, fmt.Sprintf("b-%v", viaReset), "b", "sending", "delivered")
		f.add(inputItemOf(t, svc, a, now))
		for range 30 {
			f.add(harness.ConversationItem{Kind: "agent", Text: strings.Repeat("a", 8<<10)})
		}
		f.add(inputItemOf(t, svc, b, now))
		for range 20 {
			f.add(harness.ConversationItem{Kind: "agent", Text: strings.Repeat("a", 8<<10)})
		}
		f.src.mu.Lock()
		f.src.reset = viaReset
		f.src.mu.Unlock()
		got := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: c.After, Wait: time.Second})
		if !got.Reset || !got.Tail || len(got.Inputs) != 0 || len(got.Items) >= 50 || itemSize(got) > conversationPageBytes {
			t.Fatalf("reset %v: %d items, %d bytes, inputs %q", viaReset, len(got.Items), itemSize(got), inputKeys(got))
		}
		ia, _ := svc.Input(ctx, Owner, a.ID)
		ib, _ := svc.Input(ctx, Owner, b.ID)
		if ia.ItemAt == "" || ia.ItemAt != ib.ItemAt {
			t.Fatalf("reset %v: two writes in one read: item_at %q and %q", viaReset, ia.ItemAt, ib.ItemAt)
		}
	}
}

// Prompts larger than the answer's room, and an item too large by itself
// (an id of 300 KiB: the contract does not bound it).
func TestSessionConversationFitsOneBudget(t *testing.T) {
	t.Parallel()
	f := promptHookFake{convFake{src: &convSource{}}}
	svc, store := openRoster(t, f)
	holdPrompts(t, svc)
	ctx := context.Background()
	h := registerSession(t, svc, store, "conv:s1")
	for i := range 3 {
		p := fullForm(fmt.Sprintf("form-%d", i), 'q')
		p.Created = time.Unix(int64(i+1), 0)
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: p}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 8 {
		convInput(t, svc, h, fmt.Sprintf("budget-%d", i), strings.Repeat("é", 8<<10))
	}
	check := func(c Conversation, items bool) {
		t.Helper()
		if size := itemSize(c); size > conversationPageBytes {
			t.Fatalf("the answer is %d bytes", size)
		}
		if len(c.Inputs) != ConversationInputs || len(c.Prompts) != 1 || c.Prompts[0].ID != "form-0" || c.PromptsNotShown != 2 || (len(c.Items) > 0) != items {
			t.Fatalf("%d inputs, %d prompts, %d not shown, %d items", len(c.Inputs), len(c.Prompts), c.PromptsNotShown, len(c.Items))
		}
		for _, in := range c.Inputs {
			if len(in.Text) != convInputText || in.Cut != 16<<10-convInputText {
				t.Fatalf("entry text %d bytes, cut %d", len(in.Text), in.Cut)
			}
		}
	}
	check(readConv(t, svc, ConversationRequest{Handle: h, Epoch: "e"}), false)
	f.add(harness.ConversationItem{Kind: "agent", Text: strings.Repeat("a", 16<<10)}, harness.ConversationItem{Kind: "agent", Text: strings.Repeat("b", 10<<10)})
	tail := readConv(t, svc, ConversationRequest{Handle: h, Epoch: "e"})
	check(tail, true)
	if tail.Items[len(tail.Items)-1].Text != strings.Repeat("b", 10<<10) {
		t.Fatal("the newest item is not the one kept")
	}
	// An item too large by itself.
	f.add(harness.ConversationItem{ID: strings.Repeat("i", 300<<10), Kind: "agent", Text: "x"})
	for _, in := range []ConversationRequest{{Handle: h, Epoch: "e"}, {Handle: h, Epoch: "e", After: tail.After}} {
		if _, err := svc.Conversation(ctx, Owner, in); CodeOf(err) != Unavailable || !strings.Contains(err.Error(), "its newest item is too large") || len(err.Error()) > 400 {
			t.Fatalf("an item over the budget: %v", err)
		}
	}
}

func TestOwnerMarkerNeedsHarnessEvidence(t *testing.T) {
	t.Parallel()
	id := "inp_" + strings.Repeat("ab", 16)
	for _, text := range []string{
		harness.OwnerInputText("phone", id, "hello", 0, false),
		harness.OwnerInputText("", id, "hello", 0, false),
		"[From the user on device \"phone\", through Cuejack]\n\nhello",
		"[From the user, through Cuejack]\n\nhello",
	} {
		if it := boundItem(harness.ConversationItem{Kind: "user", Text: text}); it.Owner || it.Device != "" || it.InputID != "" || it.Text != text {
			t.Fatalf("a pasted line %q = %+v", text, it)
		}
	}
	it := boundItem(harness.ConversationItem{Kind: "user", Text: "hello", Input: &harness.OwnerInputMark{ID: id, Device: `phone "1"`}})
	if !it.Owner || it.Device != `phone "1"` || it.InputID != id || it.Text != "hello" {
		t.Fatalf("item = %+v", it)
	}
	// A notice item is never an owner input.
	if n := boundItem(harness.ConversationItem{Kind: "user", Text: "x", Notice: "Task notification", Input: &harness.OwnerInputMark{ID: id}}); n.Owner || n.InputID != "" {
		t.Fatalf("notice = %+v", n)
	}
}

// The marker line carries the first digits of the input's id, or none for a
// harness that records the id; the reader gives the device, the digits and
// the text after it, and reads both older forms.
func TestOwnerInputMarkerCarriesTheId(t *testing.T) {
	t.Parallel()
	digits := strings.Repeat("ab", 16)
	id := "inp_" + digits
	local := InputText(task.OwnerInput{ID: id, Text: "hello"}, nil, false, false)
	phone := InputText(task.OwnerInput{ID: id, DeviceID: "dev_1", DeviceName: "Ada's iPhone", Text: "hello"}, nil, false, false)
	recorded := InputText(task.OwnerInput{ID: id, DeviceID: "dev_1", DeviceName: "iPhone", Text: "hello"}, nil, true, false)
	first := InputText(task.OwnerInput{ID: id, DeviceID: "dev_1", DeviceName: "iPhone", Text: "hello"}, nil, false, true)
	odd := InputText(task.OwnerInput{ID: id, DeviceID: "dev_1", DeviceName: "a]\n\n[b · 01234567", Text: "hello"}, nil, false, false)
	if local != "[From the user · abababab]\n\nhello" || phone != "[From the user, Ada's iPhone · abababab]\n\nhello" ||
		recorded != "[From the user, iPhone]\n\nhello" ||
		first != "[From the user, iPhone · abababab]\n[The user's phone shows ```mermaid blocks as diagrams.]\n\nhello" {
		t.Fatalf("%q\n%q\n%q\n%q", local, phone, recorded, first)
	}
	for text, want := range map[string]harness.OwnerInputMark{
		local:    {Short: "abababab"},
		phone:    {Short: "abababab", Device: "Ada's iPhone"},
		recorded: {Device: "iPhone"},
		first:    {Short: "abababab", Device: "iPhone"},
		"[From the user, iPhone · 1 file]\n\nhello":             {Device: "iPhone"},
		"[From the user, iPhone · 2 files · abababab]\n\nhello": {Device: "iPhone", Short: "abababab"},
		"[From the user · 2 files · abababab]\n\nhello":         {Short: "abababab"},
		odd:                        {Short: "abababab", Device: "a)  (b - 01234567"},
		"[From the user]\n\nhello": {},
		"[From the user, through Cuejack]\n\nhello":                                      {},
		"[From the user on device \"phone\", through Cuejack]\n\nhello":                  {Device: "phone"},
		"[From the user, through Cuejack · " + id + "]\n\nhello":                         {ID: id},
		`[From the user on device "phone \"1\"", through Cuejack · ` + id + "]\n\nhello": {ID: id, Device: `phone "1"`},
	} {
		mark, rest, ok := harness.OwnerInputIn(text)
		if !ok || mark != want || rest != "hello" {
			t.Fatalf("%q = %+v, %q, %v", text, mark, rest, ok)
		}
	}
	for _, text := range []string{"hello", " " + local, "[From the user · abababab]hello", "[From the users]\n\nhello", "[From the user]\n[Another line.]\n\nhello"} {
		if _, rest, ok := harness.OwnerInputIn(text); ok || rest != text {
			t.Fatalf("%q read as a marker", text)
		}
	}
	if !harness.IsOwnerInputID(id) || harness.IsOwnerInputID("in_1") || harness.IsOwnerInputID(id+"0") {
		t.Fatal("input id form")
	}
}

// An item whose line has only the first digits of its input's id is
// matched with that input of its session; digits of no input match none.
func TestOwnerInputShortIdIsCompleted(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	in := convInput(t, svc, handle, "k", "one", "sending", "delivered")
	mark := func(short string) *harness.OwnerInputMark { return &harness.OwnerInputMark{Short: short} }
	f.add(harness.ConversationItem{Kind: "user", Text: "one", Input: mark(in.ID[4:12])}, harness.ConversationItem{Kind: "user", Text: "two", Input: mark("zzzzzzzz")})
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if n := len(c.Items); n < 2 || c.Items[n-2].InputID != in.ID || c.Items[n-2].InputKey != "k" || !c.Items[n-1].Owner || c.Items[n-1].InputID != "" || len(c.Inputs) != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestOwnerInputLookupByKey(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	ctx := context.Background()
	recorded := convInput(t, svc, handle, "k-recorded", "one")
	matched := convInput(t, svc, handle, "k-matched", "two", "sending", "delivered")
	convInput(t, svc, handle, "k-refused", "three", "sending", "refused")
	f.add(inputItemOf(t, svc, matched, time.Now()))
	readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	rows := func() string {
		var n, moved int
		list, _, _ := svc.store.OpenInputs(ctx, "conv:s1", handle, time.Now())
		n = len(list)
		for _, r := range list {
			if r.State != task.InputRecorded && r.State != task.InputRefused {
				moved++
			}
		}
		return fmt.Sprint(n, moved)
	}
	before := rows()
	out, err := svc.Inputs(ctx, Owner, InputsRequest{Handle: handle, Epoch: "e", Keys: []string{"k-matched", "k-none", "k-recorded", "k-refused"}})
	if err != nil || len(out.Keys) != 4 || out.Epoch != "e" || out.Handle != handle {
		t.Fatal(out, err)
	}
	if k := out.Keys[0]; k.Key != "k-matched" || !k.Recorded || k.Open || k.Input == nil || k.Input.ID != matched.ID || k.Input.ItemAt == "" || k.Input.State != task.InputDelivered || k.Input.Text != "" || k.Input.Cut != 3 {
		t.Fatalf("matched = %+v %+v", k, k.Input)
	}
	if k := out.Keys[1]; k.Key != "k-none" || k.Recorded || k.Open || k.Input != nil {
		t.Fatalf("not recorded = %+v", k)
	}
	if k := out.Keys[2]; !k.Recorded || !k.Open || k.Input.ID != recorded.ID || k.Input.State != task.InputRecorded || k.Input.ItemAt != "" {
		t.Fatalf("recorded = %+v %+v", k, k.Input)
	}
	if k := out.Keys[3]; !k.Recorded || !k.Open || k.Input.State != task.InputRefused || k.Input.Reason != "no" {
		t.Fatalf("refused = %+v %+v", k, k.Input)
	}
	var open []string
	for _, in := range out.Inputs {
		open = append(open, in.Key+":"+in.State)
	}
	if strings.Join(open, " ") != "k-refused:refused k-recorded:recorded" || out.InputsCut != 0 || out.Inputs[1].Text != "one" {
		t.Fatalf("open list = %v", open)
	}
	if b, _ := json.Marshal(out); !strings.Contains(string(b), `{"key":"k-none","recorded":false}`) {
		t.Fatalf("encoded: %s", b)
	}
	// A lookup records and gives nothing, and moves no state.
	if after := rows(); after != before {
		t.Fatalf("the lookup changed the ledger: %s then %s", before, after)
	}
	if _, err := svc.store.InputsByKey(ctx, "conv:s1", handle, []string{"k-none"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// The ledger's own reading of open: a refused input past its time and
	// a key of another session.
	keyed, err := svc.store.InputsByKey(ctx, "conv:s1", handle, []string{"k-refused"}, time.Now().Add(task.InputRefusedShown+time.Minute))
	if err != nil || len(keyed) != 1 || !keyed[0].Recorded || keyed[0].Open {
		t.Fatal(keyed, err)
	}
	if keyed, err = svc.store.InputsByKey(ctx, "conv:other", handle, []string{"k-recorded"}, time.Now()); err != nil || keyed[0].Recorded {
		t.Fatal("another session's key", keyed, err)
	}
	// Bounds and role.
	if _, err := svc.Inputs(ctx, Owner, InputsRequest{Handle: handle, Keys: make([]string, InputKeys+1)}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	if _, err := svc.Inputs(ctx, Owner, InputsRequest{Handle: handle, Keys: []string{""}}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	if _, err := svc.Inputs(ctx, Agent, InputsRequest{Handle: handle}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	if _, err := svc.Inputs(ctx, Owner, InputsRequest{Handle: "nobody"}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
}
