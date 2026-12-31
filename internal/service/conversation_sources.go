package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// A user's own session's conversation comes from its attached plugin's
// optional harness.Conversation: the Claude Code transcript, the
// Codex thread's stored items. Every source read is made in a request a
// device holds open, under its context; nothing reads a conversation no
// device has open, and a device that leaves cancels its read.

// sourcePoll is the live read's interval when the source names none.
const sourcePoll = 2 * time.Second

// conversationSource is the session's plugin when it reads conversations.
func (s *Service) conversationSource(a task.Agent) (harness.Conversation, bool) {
	p, ok := s.plugins.For(a.Originator)
	if !ok {
		return nil, false
	}
	src, ok := p.(harness.Conversation)
	return src, ok
}

// sourceTarget is what the plugin reads the session by: the native session
// that serves its role and its address, from one snapshot of the entry and
// its binding, and, from the session's current waiter only,
// the report of its driver.
func (s *Service) sourceTarget(ctx context.Context, handle string) (harness.Target, error) {
	a, native, err := s.store.AgentBinding(ctx, handle)
	if err != nil {
		return harness.Target{}, err
	}
	t := harness.Target{Originator: a.Originator, Native: native, Address: a.Address}
	if a.Generation != "" && a.Generation == a.Waiter {
		t.Report = a.Observation
	}
	return t, nil
}

// Source cursors wrap the plugin's own: "p<cursor>" for an older page,
// "q<digest>.<cursor>" for a live read, the digest being the turn and
// waiting state the reader holds.
func sourceQuery(s *Service, cursor string) harness.ConversationQuery {
	return harness.ConversationQuery{Cursor: cursor, Limit: ConversationItems, StateDir: s.setup.StateDir}
}

func badCursor() error {
	return fail(InvalidArgument, "cursor is not a conversation cursor; start again without one")
}

// sourceConversation reads the tail, an older page or a live read from the
// session's plugin, within the page bounds of an executor's conversation.
func (s *Service) sourceConversation(ctx context.Context, out Conversation, src harness.Conversation, in ConversationRequest) (Conversation, error) {
	t, err := s.sourceTarget(ctx, out.Handle)
	if err != nil {
		return Conversation{}, translate(err, conversationMessages)
	}
	out.Prompts, out.PromptsRevision = s.prompts.list(t.Originator)
	c, err := s.sourceRead(ctx, out, src, t, in)
	if err != nil {
		return Conversation{}, err
	}
	// The items and open inputs are fitted first, with the count
	// of prompts not shown at its largest; the prompts take the room left,
	// and the others stay open and are counted. The answer
	// as encoded is the last word: one over the bound is never sent.
	if !FitPrompts([]PromptSlot{{Prompts: &c.Prompts, NotShown: &c.PromptsNotShown}}, func() int { return itemSize(c) }, conversationPageBytes) ||
		itemSize(c) > conversationPageBytes {
		return Conversation{}, tooLarge()
	}
	return c, nil
}

// sourceRead is sourceConversation's read, with every open prompt.
func (s *Service) sourceRead(ctx context.Context, out Conversation, src harness.Conversation, t harness.Target, in ConversationRequest) (Conversation, error) {
	switch {
	case in.Before != "":
		c, ok := strings.CutPrefix(in.Before, "p")
		if !ok || c == "" {
			return Conversation{}, badCursor()
		}
		return s.sourcePage(ctx, s.sessionEvents(ctx, t.Originator), out, src, t, nil, nil, false, func(q harness.ConversationQuery) (harness.ConversationPage, error) {
			q.Cursor = c
			return src.Before(ctx, t, q)
		})
	case in.After != "":
		return s.sourceLive(ctx, out, src, in)
	}
	out.Tail = true
	return s.sourceTail(ctx, s.sessionEvents(ctx, t.Originator), out, src, t, nil, nil)
}

// sourceTail reads a fresh tail, with the search for the items of the
// session's given inputs. cu is the read's custody when it has
// one already (a live read that falls back to a tail), and first the tail
// page when the plugin gave it already (a live read's reset).
func (s *Service) sourceTail(ctx context.Context, ev *events, out Conversation, src harness.Conversation, t harness.Target, cu *custody, first *harness.ConversationPage) (Conversation, error) {
	return s.sourcePage(ctx, ev, out, src, t, cu, first, true, func(q harness.ConversationQuery) (harness.ConversationPage, error) {
		return src.Tail(ctx, t, q)
	})
}

// sourcePage reads a tail or an older page. A page over the bounds is read
// again with as many items as fit, so its older cursor stays exact; the
// first read leaves room for that read's cursors. A page still over them
// (one row of many parts) keeps its newest items. The session's open
// inputs are one custody read: one snapshot, the matches of
// every page looked at, one write at the end; tail says the page is a
// fresh tail, which searches older pages for their items.
func (s *Service) sourcePage(ctx context.Context, ev *events, out Conversation, src harness.Conversation, t harness.Target, cu *custody, first *harness.ConversationPage, tail bool, read func(harness.ConversationQuery) (harness.ConversationPage, error)) (Conversation, error) {
	var err error
	if cu == nil {
		if cu, err = s.newCustody(ctx, src, t, out.Handle); err != nil {
			return Conversation{}, err
		}
	}
	q := sourceQuery(s, "")
	var page harness.ConversationPage
	if first != nil {
		page = *first
	} else if page, err = read(q); err != nil {
		return Conversation{}, sourceError(err)
	}
	if err := cu.see(ctx, page.Items); err != nil {
		return Conversation{}, err
	}
	if tail && page.Unavailable == "" {
		if err := cu.searchOlder(ctx, page.Before); err != nil {
			return Conversation{}, err
		}
	}
	c, fits, err := s.fit(ctx, ev, out, cu, page, conversationPageBytes-1024)
	if err != nil {
		return Conversation{}, err
	}
	if fits < len(c.Items) {
		q.Limit = fits
		if page, err = read(q); err != nil {
			return Conversation{}, sourceError(err)
		}
		if err := cu.see(ctx, page.Items); err != nil {
			return Conversation{}, err
		}
		if c, fits, err = s.fit(ctx, ev, out, cu, page, conversationPageBytes); err != nil {
			return Conversation{}, err
		}
		if fits < len(c.Items) {
			c.Items = c.Items[len(c.Items)-fits:]
		}
	}
	return c, cu.commit(ctx)
}

// fit shapes a plugin page as the answer within one encoded budget over
// its metadata, the open inputs and the items: bound bytes as
// EncodeJSON writes them. The inputs come first at their usual text
// bound, and the items fill the rest. When the metadata and inputs alone
// are over the budget, or a page that has items has no room for its
// newest one, the inputs' texts are cut further, with their cut counts;
// the prompts stay whole. When that is not enough the read fails
// (tooLarge): no answer is ever over the budget. It returns how many of
// the newest items fit, at least one of a page that has some.
func (s *Service) fit(ctx context.Context, ev *events, out Conversation, cu *custody, page harness.ConversationPage, bound int) (Conversation, int, error) {
	sent, err := cu.inputsOf(ctx, page.Items)
	if err != nil {
		return Conversation{}, 0, err
	}
	for limit := convInputText; ; limit /= 2 {
		if limit < 64 {
			limit = 0
		}
		out.Inputs, out.InputsCut = cu.views(limit)
		c, fits, room := s.fromSource(ev, out, page, sent, cu.files, bound)
		if room >= 0 && (len(c.Items) == 0 || fits > 0) {
			return c, fits, nil
		}
		if limit == 0 {
			return Conversation{}, 0, tooLarge()
		}
	}
}

// sourceError keeps a plugin's error out of the answer: a cancelled read is
// unavailable, any other a refused cursor or an unread source.
func sourceError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return translate(err, conversationMessages)
	}
	return fail(Unavailable, "The conversation could not be read: "+host.OneLine(err.Error(), 400))
}

// fromSource shapes a plugin page as the answer, and counts how many of
// its newest items fit in ConversationItems and bound bytes as encoded,
// and the room that the answer without items leaves of bound (negative:
// it is over the bound by itself). sent are the page's owner inputs, and
// files their files, by input id.
func (s *Service) fromSource(ev *events, out Conversation, page harness.ConversationPage, sent map[string]task.OwnerInput, files map[string]sentFiles, bound int) (_ Conversation, fits, room int) {
	// The prompts are not measured here: they take the room the answer
	// leaves. The count of those not shown is, at its largest (none shown),
	// so it is inside the budget the items and inputs are fitted to.
	withoutPrompts := func(e Conversation) Conversation {
		e.Prompts, e.PromptsNotShown = nil, len(e.Prompts)
		return e
	}
	out.Unavailable = page.Unavailable
	if page.Unavailable != "" {
		return out, 0, bound - itemSize(withoutPrompts(out))
	}
	if page.Turn != nil {
		out.Turn = &ConversationTurn{ID: host.OneLine(page.Turn.ID, 256), Running: page.Turn.Running}
	}
	out.WaitingOnUser = page.WaitingOnUser
	out.Queue = page.Queue
	out.Tail = page.Reset || out.Tail
	out.Reset = page.Reset
	if page.Before != "" {
		out.Before = "p" + page.Before
	}
	if page.After != "" {
		out.After = "q" + sourceDigest(out) + "." + page.After
	}
	out.Items = make([]ConversationItem, 0, len(page.Items))
	for _, in := range page.Items {
		var from sentFiles
		if in.Kind == "user" && in.Input != nil {
			if f, ok := files[in.Input.ID]; ok {
				// The session's own text names the files by their paths.
				in.Text, in.Images, from = sent[in.Input.ID].Text, nil, f
			}
		}
		it := boundItem(in)
		if it.wordless() {
			continue
		}
		it.InputKey = sent[it.InputID].Key
		it.Images, it.Files = append(it.Images, from.Images...), from.Files
		ev.marked(&it, in)
		out.Items = append(out.Items, it)
	}
	size := itemSize(func() Conversation { e := withoutPrompts(out); e.Items = []ConversationItem{}; return e }())
	room = bound - size
	for i := len(out.Items) - 1; i >= 0; i-- {
		if size += itemSize(out.Items[i]); fits == ConversationItems || size > bound {
			break
		}
		fits++
	}
	return out, fits, room
}

// sourceDigest is the turn, waiting state, open prompts and open inputs
// (each one's id and state) a live cursor holds: a change answers a live
// read at once.
func sourceDigest(out Conversation) string {
	inputs := make([][2]string, 0, len(out.Inputs))
	for _, in := range out.Inputs {
		inputs = append(inputs, [2]string{in.ID, in.State})
	}
	b, _ := json.Marshal([]any{out.Turn, out.WaitingOnUser, out.Prompts, out.Queue, inputs, out.InputsCut})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// boundItem bounds a plugin's item as an executor's is bounded, marks an
// owner input by its plugin's typed statement (the core never reads a
// marker line from the text), and makes a user item the harness marked as
// its own notice a notice item with its line.
func boundItem(in harness.ConversationItem) ConversationItem {
	it := ConversationItem{ID: in.ID, Order: in.Order, Kind: in.Kind, At: in.At, Images: boundImages(in.Images)}
	text := in.Text
	if in.Kind == "user" && in.Notice != "" {
		it.Kind, it.Event = "notice", host.OneLine(in.Notice, convSummaryLimit)
	} else if in.Kind == "user" && in.Input != nil {
		it.Owner, it.Device, it.InputID = true, host.OneLine(in.Input.Device, 128), in.Input.ID
	}
	limit := convTextLimit
	if in.Kind == "thinking" {
		limit = convThinkingLimit
	}
	it.Text, it.Cut = joinText("", 0, text, in.Cut, limit)
	if t := in.Tool; t != nil {
		it.Tool = &ConversationTool{Name: host.OneLine(t.Name, convSummaryLimit), Summary: host.OneLine(t.Summary, convSummaryLimit),
			Status: t.Status, Error: t.Error, Input: t.HasInput, Output: t.HasOutput,
			Questions: boundQuestions(t.Questions), Step: toolStep(t.Step)}
		it.Tool.changed(t.Changed())
		if it.Tool.Questions != nil {
			it.Tool.AnsweredAt = t.AnsweredAt
		}
		it.Text, it.Cut = "", 0
	}
	return it
}

// convStepKeys bounds the keys of one step.
const convStepKeys = 64

// toolStep is a step as it is sent: none for a tool the plugin does not know,
// and a short key in place of each path or address.
func toolStep(in harness.ToolStep) *ConversationStep {
	if in.Kind == "" || in.Kind == harness.StepOther {
		return nil
	}
	out := &ConversationStep{Kind: string(in.Kind)}
	for _, v := range in.On {
		h := fnv.New32a()
		h.Write([]byte(v))
		if key := strconv.FormatUint(uint64(h.Sum32()), 36); !slices.Contains(out.On, key) {
			out.On = append(out.On, key)
		}
		if len(out.On) == convStepKeys {
			break
		}
	}
	return out
}

// changed gives a completed edit its lines and, when it is of one file, that
// file's name with its folder as its summary.
func (t *ConversationTool) changed(e *harness.Edit) {
	if t.Step == nil || t.Step.Kind != string(harness.StepEdit) || e == nil {
		return
	}
	t.Step.Lines = &ConversationLines{Added: e.Added, Removed: e.Removed}
	if len(e.Files) == 1 && e.More == 0 {
		dir, name := path.Split(e.Files[0].Path)
		t.Summary = host.OneLine(path.Join(path.Base(dir), name), convSummaryLimit)
	}
}

// Bounds of a question call's questions.
const (
	convQuestions     = 8
	convQuestionLimit = 1 << 10
	convAnswerLimit   = 2 << 10
)

// boundQuestions bounds a question call's questions: at most 8, each text
// 1 KiB, each answer 2 KiB.
func boundQuestions(in []harness.ConversationQuestion) []ConversationQuestion {
	if len(in) == 0 {
		return nil
	}
	out := make([]ConversationQuestion, 0, min(len(in), convQuestions))
	for _, q := range in[:min(len(in), convQuestions)] {
		out = append(out, ConversationQuestion{Text: host.Clip(q.Text, convQuestionLimit), Answer: host.Clip(q.Answer, convAnswerLimit)})
	}
	return out
}

// sourceLive is the live read: the plugin reads once after the cursor,
// and again on a plugin hint or after its interval until something changed
// (items, the turn, waiting) or the wait ends. The report is read each time.
// A plugin's reset, or more changes than a page holds, give a fresh tail.
// Each read takes the session's target anew; a role now served by another
// native session (a continuation) gives that session's fresh tail.
func (s *Service) sourceLive(ctx context.Context, out Conversation, src harness.Conversation, in ConversationRequest) (Conversation, error) {
	digest, cursor, ok := strings.Cut(strings.TrimPrefix(in.After, "q"), ".")
	if !strings.HasPrefix(in.After, "q") || !ok || len(digest) != 16 || cursor == "" {
		return Conversation{}, badCursor()
	}
	deadline := time.Now().Add(in.Wait)
	first, err := s.sourceTarget(ctx, out.Handle)
	if err != nil {
		return Conversation{}, translate(err, conversationMessages)
	}
	var changed <-chan struct{}
	if changes, ok := src.(harness.ConversationChanges); ok && in.Wait > 0 {
		var stop func()
		changed, stop = changes.WatchConversation(ctx, first)
		defer stop()
	}
	var ev *events
	for t := first; ; {
		if t.Native != first.Native {
			tail, err := s.sourceTail(ctx, s.sessionEvents(ctx, t.Originator), out, src, t, nil, nil)
			tail.Tail, tail.Reset = true, true
			return tail, err
		}
		out.Prompts, out.PromptsRevision = s.prompts.list(t.Originator)
		page, err := src.After(ctx, t, sourceQuery(s, cursor))
		if err != nil {
			return Conversation{}, sourceError(err)
		}
		if ev == nil {
			ev = s.sessionEvents(ctx, t.Originator)
		}
		// One custody for this read, whatever page answers it.
		cu, err := s.newCustody(ctx, src, t, out.Handle)
		if err != nil {
			return Conversation{}, err
		}
		// A reset is a fresh tail: the same read as a tail, with its search.
		if page.Reset && page.Unavailable == "" {
			tail, err := s.sourceTail(ctx, ev, out, src, t, cu, &page)
			tail.Tail, tail.Reset = true, true
			return tail, err
		}
		// A live read matches its own new items and never searches.
		if err := cu.see(ctx, page.Items); err != nil {
			return Conversation{}, err
		}
		c, fits, err := s.fit(ctx, ev, out, cu, page, conversationPageBytes)
		if err != nil {
			return Conversation{}, err
		}
		if c.Unavailable != "" {
			return c, cu.commit(ctx)
		}
		if fits < len(c.Items) {
			tail, err := s.sourceTail(ctx, ev, out, src, t, cu, nil)
			tail.Tail, tail.Reset = true, true
			return tail, err
		}
		if len(c.Items) > 0 || sourceDigest(c) != digest || !time.Now().Before(deadline) {
			return c, cu.commit(ctx)
		}
		cursor = page.After
		wait := page.Poll
		if wait <= 0 {
			wait = sourcePoll
		}
		timer := time.NewTimer(min(wait, time.Until(deadline)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return Conversation{}, translate(ctx.Err(), conversationMessages)
		case <-timer.C:
		case <-changed:
			timer.Stop()
		}
		if t, err = s.sourceTarget(ctx, out.Handle); err != nil {
			return Conversation{}, translate(err, conversationMessages)
		}
	}
}

// conversationReported gives the plugin a hint only after the report was
// stored under its registration fence. The core never reads its format.
func (s *Service) conversationReported(originator string, report json.RawMessage) {
	if p, ok := s.plugins.For(originator); ok {
		if changes, ok := p.(harness.ConversationChanges); ok {
			changes.ReportConversation(originator, report)
		}
	}
}

// sourceItem reads an opened tool item of a session from its plugin.
func (s *Service) sourceItem(ctx context.Context, a task.Agent, src harness.Conversation, id string) (ConversationDetail, error) {
	t, err := s.sourceTarget(ctx, a.Handle)
	if err != nil {
		return ConversationDetail{}, translate(err, conversationMessages)
	}
	tool, ok, err := src.Item(ctx, t, sourceQuery(s, ""), id)
	if err != nil {
		return ConversationDetail{}, sourceError(err)
	}
	if !ok {
		return ConversationDetail{}, fail(NotFound, "This item has no detail, or it is no longer in the conversation.")
	}
	d := ConversationDetail{ID: id, Input: tool.Input, InputCut: tool.InputCut, Output: tool.Output, OutputCut: tool.OutputCut}
	if command, rest := host.CommandInput(tool.Args, host.OneLine(tool.Summary, convSummaryLimit)); command != "" {
		d.Command, d.Input, d.InputCut = command, rest, 0
	}
	return clipDetail(d.changed(tool.Changed(), 0)), nil
}
