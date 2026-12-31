package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// Conversation bounds. A page holds at most ConversationItems items and
// conversationPageBytes of items as EncodeJSON writes them; it always holds
// one.
const (
	ConversationItems     = 60
	MaxConversationWait   = 30 * time.Second
	conversationPageBytes = 256 << 10
	convTextLimit         = 16 << 10
	convBriefLimit        = 1 << 10
	convThinkingLimit     = 4 << 10
	convSummaryLimit      = 160
	convInputLimit        = 4 << 10
	convOutputLimit       = 8 << 10
	// convAttempts is how many attempts one store read returns.
	convAttempts = 8
)

// ConversationUnavailable is what a session without a conversation source
// shows: the capability table's unsupported state.
var ConversationUnavailable = capability.Unsupported("A11", capability.NotDeclared, "").Owner

// ConversationRequest reads one agent's conversation: the tail without a
// cursor, the page before Before, or what changed after After, waiting up
// to Wait for it.
type ConversationRequest struct {
	Handle string
	// Epoch is the caller's epoch, returned with the page.
	Epoch  string
	Before string
	After  string
	Wait   time.Duration
}

// Conversation is one page of an agent's conversation, oldest item first.
type Conversation struct {
	Epoch  string `json:"epoch"`
	Handle string `json:"handle"`
	Kind   string `json:"kind"`
	// Unavailable says why this agent has no conversation here; nothing
	// else is set then.
	Unavailable string             `json:"unavailable,omitempty"`
	Items       []ConversationItem `json:"items"`
	// Before is the cursor of the next older page; empty when nothing older
	// is kept.
	Before string `json:"before,omitempty"`
	// After is the cursor of the next live read.
	After string `json:"after,omitempty"`
	// Tail: the items are a fresh tail and replace what the reader holds
	// (a read without a cursor, or Reset).
	Tail bool `json:"tail,omitempty"`
	// Reset: more changed after the cursor than one page holds, or lines
	// after it are no longer kept; the page is a fresh tail.
	Reset bool `json:"reset,omitempty"`
	// Task is an executor's current task, with the attempt and generation
	// a cancel names.
	Task   *ConversationTask `json:"task,omitempty"`
	Closed bool              `json:"closed,omitempty"`
	// Turn is a user's own session's current or last turn, absent when
	// unknown; WaitingOnUser says it waits on its user in its terminal.
	Turn          *ConversationTurn `json:"turn,omitempty"`
	WaitingOnUser bool              `json:"waitingOnUser,omitempty"`
	// Queue is set for a session out of Cuejack's reach: the
	// owner's input waits in its harness's queue, and there is no stop.
	Queue *harness.InputQueue `json:"queue,omitempty"`
	// Prompts are the session's open prompts, oldest first;
	// a change answers a live read at once.
	Prompts []harness.Prompt `json:"prompts,omitempty"`
	// PromptsRevision is the prompt book's revision when Prompts were
	// read: a client keeps the prompts of the higher revision.
	PromptsRevision int64 `json:"promptsRevision,omitempty"`
	// PromptsNotShown counts the session's open prompts left out of
	// Prompts because the answer has no room for them.
	PromptsNotShown int `json:"promptsNotShown,omitempty"`
	// Inputs are a session's open inputs: the owner inputs that
	// its conversation does not carry as an item yet, newest first, at
	// most ConversationInputs, each text bounded (Cut). InputsCut counts
	// the older ones left out. A change answers a live read at once.
	Inputs    []InputView `json:"inputs,omitempty"`
	InputsCut int         `json:"inputsCut,omitempty"`
}

// ConversationTurn is a session's current or last turn.
type ConversationTurn struct {
	ID      string `json:"id"`
	Running bool   `json:"running"`
}

type ConversationTask struct {
	TaskID          string `json:"taskId"`
	State           string `json:"state"`
	Reason          string `json:"reason,omitempty"`
	CancelRequested bool   `json:"cancelRequested,omitempty"`
	// Turn is task.TurnEnding while its report is in and its turn still
	// runs.
	Turn       string `json:"turn,omitempty"`
	AttemptID  string `json:"attemptId,omitempty"`
	Generation int64  `json:"generation"`
}

// ConversationItem is one entry of a session's own view: user, agent,
// thinking, tool, approval, report, plan or note. An executor's timeline names no
// question, so its question lines are notes; the page shows waiting
// questions from the status. Order sorts items; a live
// read's item with a known ID replaces it. Cut counts the bytes left out.
type ConversationItem struct {
	ID     string            `json:"id"`
	Order  int64             `json:"order"`
	Kind   string            `json:"kind"`
	TaskID string            `json:"taskId,omitempty"`
	At     string            `json:"at,omitempty"`
	Text   string            `json:"text,omitempty"`
	Cut    int               `json:"cut,omitempty"`
	Tool   *ConversationTool `json:"tool,omitempty"`
	// Brief is the start of the task's brief, on an executor's prompt that
	// carries it: what a reader shows of the prompt before it is opened.
	Brief string `json:"brief,omitempty"`
	// Plan is the executor's plan as this line set it: the steps that the
	// timeline kept. It does not say how many the plan had, so nothing counts
	// them.
	Plan []host.PlanItem `json:"plan,omitempty"`
	// AttemptID is the attempt that a report is of.
	AttemptID string `json:"attemptId,omitempty"`
	// An approval's ledger id, state and decision now; a report's State is its
	// outcome and its Text the summary.
	ApprovalID string `json:"approvalId,omitempty"`
	State      string `json:"state,omitempty"`
	Decision   string `json:"decision,omitempty"`
	DecidedBy  string `json:"decidedBy,omitempty"`
	// Owner marks a user item that is an owner input: its marker line is
	// taken out, Device names the paired device it came from, and InputID
	// is the input's id when the harness kept it.
	Owner   bool   `json:"owner,omitempty"`
	Device  string `json:"device,omitempty"`
	InputID string `json:"inputId,omitempty"`
	// InputKey is the request key of that input, from the ledger: a client
	// that sent it and has no answer yet knows its key only, and joins it
	// to the item by this.
	InputKey string `json:"inputKey,omitempty"`
	// Event is the daemon's short line for one of Cuejack's own items: on a
	// tool item, a call that gives another agent work or words, with Call what
	// it gave (nil when its input was not read); on a user item, a notice digest
	// Cuejack delivered, with its Notices (nil when the ledger cannot give them
	// back). On a notice item, the harness's own notification, whose Text is the
	// whole of it.
	Event   string               `json:"event,omitempty"`
	Call    *ConversationCall    `json:"call,omitempty"`
	Notices *ConversationNotices `json:"notices,omitempty"`
	// Images are the item's images, read with ConversationImage.
	Images []ConversationImage `json:"images,omitempty"`
	// Files are the other files of an owner input.
	Files []File `json:"files,omitempty"`
	// Deleted is set on the item of kind activity_deleted, which stands
	// before the oldest kept item of an executor whose activity the
	// retention cut; Text is its statement.
	Deleted *DeletedActivity `json:"deletedActivity,omitempty"`
}

// wordless is a thought that says nothing (a harness that keeps its thoughts
// to itself gives such ones): it is no item of any page. The two builders of
// items, buildItems and fromSource, leave it out; a page's cursors still
// count it. A thought whose source left bytes out may have words.
func (it ConversationItem) wordless() bool {
	return it.Kind == "thinking" && it.Cut == 0 && strings.TrimSpace(it.Text) == ""
}

// ConversationTool is a tool call in a page: its name, a one-line summary,
// its last status and whether it failed. Input and Output say there is
// detail to read (ConversationItem).
type ConversationTool struct {
	// adapter is an executor line's own tool name, as the adapter sent it
	// ("" for none): what a hosted plugin finds a bridge call by.
	adapter string
	// acpKind is that line's ACP tool kind.
	acpKind string
	// edit is what the call changed, from its lines.
	edit *harness.Edit
	// words are that line's own on its command, in place of its title.
	words string
	Name  string `json:"name,omitempty"`
	// Step is what the call did, as its plugin says; nil for a tool the
	// plugin does not know.
	Step    *ConversationStep `json:"step,omitempty"`
	Summary string            `json:"summary,omitempty"`
	Status  string            `json:"status,omitempty"`
	Error   bool              `json:"error,omitempty"`
	Input   bool              `json:"input,omitempty"`
	Output  bool              `json:"output,omitempty"`
	// Questions are a question call's questions and answers, as its
	// plugin found them, and AnsweredAt when the answers were recorded.
	Questions  []ConversationQuestion `json:"questions,omitempty"`
	AnsweredAt string                 `json:"answeredAt,omitempty"`
}

// ConversationStep is a tool call's kind (harness.StepKind) and what it worked
// on, each as a short key that only says whether two are the same: a reader
// counts the files of several calls once each. At most convStepKeys; a call
// that worked on more carries that many.
type ConversationStep struct {
	Kind string   `json:"kind"`
	On   []string `json:"on,omitempty"`
	// Lines are what a completed edit added and removed; nil when its harness
	// does not tell it, and then nothing is known, not zero.
	Lines *ConversationLines `json:"lines,omitempty"`
	// Failed is how many of a completed call's own items failed.
	Failed int `json:"failed,omitempty"`
}

// ConversationLines counts the lines that an edit added and removed.
type ConversationLines struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
}

// ConversationQuestion is one question of a question call: its text and
// its answer as the harness recorded it (none without an answer).
type ConversationQuestion struct {
	Text   string `json:"text"`
	Answer string `json:"answer,omitempty"`
}

// ConversationDetail is an opened tool item: its input (the start, 4 KiB)
// and its output (the end, 8 KiB), with the bytes left out. Edit is what a
// completed edit changed: it stands for the input, and for an output that is only
// its diff. Command is an input's command as it is (the start, 4 KiB); Input is
// then the other fields.
type ConversationDetail struct {
	ID         string        `json:"id"`
	Edit       *harness.Edit `json:"edit,omitempty"`
	Command    string        `json:"command,omitempty"`
	CommandCut int           `json:"commandCut,omitempty"`
	Input      string        `json:"input"`
	InputCut   int           `json:"inputCut,omitempty"`
	Output     string        `json:"output"`
	OutputCut  int           `json:"outputCut,omitempty"`
}

var conversationMessages = messages{notFound: "agent or item not found"}

// Conversation reads an agent's conversation for the owner. An executor's
// comes from its context's kept timeline; any other agent's is
// unavailable.
func (s *Service) Conversation(ctx context.Context, role Role, in ConversationRequest) (Conversation, error) {
	if err := require(role, Owner, "reading a conversation"); err != nil {
		return Conversation{}, err
	}
	if in.Before != "" && in.After != "" {
		return Conversation{}, fail(InvalidArgument, "give before or after, not both")
	}
	if in.Wait < 0 || in.Wait > MaxConversationWait {
		return Conversation{}, fail(InvalidArgument, "wait must be between 0s and 30s")
	}
	a, err := s.store.AgentByHandle(ctx, in.Handle)
	if err != nil {
		return Conversation{}, translate(err, conversationMessages)
	}
	out := Conversation{Epoch: in.Epoch, Handle: a.Handle, Kind: a.Kind, Items: []ConversationItem{}}
	if a.Kind == task.KindSession {
		if src, ok := s.conversationSource(a); ok {
			return s.sourceConversation(ctx, out, src, in)
		}
	}
	if a.Kind != task.KindExecutor {
		out.Unavailable = ConversationUnavailable
		return out, nil
	}
	contextID := a.NativeKey
	ev := s.executorEvents(ctx, a.Harness)
	switch {
	case in.Before != "":
		before, err := parseConvCursor(in.Before, "b")
		if err != nil {
			return Conversation{}, err
		}
		cut, err := s.store.ActivityDeletedAt(ctx, task.Scope{ContextID: contextID})
		if err != nil {
			return Conversation{}, translate(err, conversationMessages)
		}
		items, more, err := s.convPage(ctx, ev, contextID, before, 0, envelope(out), cut)
		if err != nil {
			return Conversation{}, translate(err, conversationMessages)
		}
		out.Items = items
		if more {
			out.Before = convCursor("b", items[0].Order)
		}
		return out, nil
	case in.After != "":
		return s.convLive(ctx, ev, out, contextID, in)
	}
	return s.convTail(ctx, ev, out, contextID)
}

// convTail reads the head first, then the items up to it, so every later
// line is the next live read's.
func (s *Service) convTail(ctx context.Context, ev *events, out Conversation, contextID string) (Conversation, error) {
	head, floor, err := s.convHead(ctx, contextID)
	if err != nil {
		return Conversation{}, translate(err, conversationMessages)
	}
	digest, cut, err := s.convStatus(ctx, &out, contextID)
	if err != nil {
		return Conversation{}, err
	}
	items, more, err := s.convPage(ctx, ev, contextID, 0, head, envelope(out), cut)
	if err != nil {
		return Conversation{}, translate(err, conversationMessages)
	}
	out.Items, out.Tail = items, true
	if more {
		out.Before = convCursor("b", items[0].Order)
	}
	out.After = liveCursor(head, digest, floor)
	return out, nil
}

// convHead reads the context's newest line and the oldest kept line of its
// newest attempt: the retention floor a live cursor carries.
func (s *Service) convHead(ctx context.Context, contextID string) (head, floor int64, err error) {
	head, err = s.store.ActivityHead(ctx, task.Scope{ContextID: contextID})
	if err != nil {
		return 0, 0, err
	}
	newest, err := s.store.ConversationAttempts(ctx, contextID, 0, 1)
	if err == nil && len(newest) > 0 {
		floor = newest[0].First
	}
	return head, floor, err
}

// envelope is the encoded size of a page without its items, with cursors
// of the greatest length, so a page's items can be bounded to the page as
// sent.
func envelope(out Conversation) int {
	out.Items = []ConversationItem{}
	out.Before = convCursor("b", math.MaxInt64)
	out.After = liveCursor(math.MaxInt64, strings.Repeat("0", 16), math.MaxInt64)
	out.Tail, out.Reset = true, true
	return itemSize(out)
}

// convLive returns the items that changed after the cursor's sequence (an
// item with a later line, whole) and the task when it changed, waiting up
// to the request's wait and re-reading after commits. More than one page of
// changes, or lines after the cursor that retention dropped, reset it to a
// fresh tail.
func (s *Service) convLive(ctx context.Context, ev *events, out Conversation, contextID string, in ConversationRequest) (Conversation, error) {
	after, known, floor, err := parseLiveCursor(in.After)
	if err != nil {
		return Conversation{}, err
	}
	live, err := task.Await(ctx, s.store, reads(in.Wait), func(l *task.Look) (Conversation, bool, error) {
		head, newFloor, err := s.convHead(ctx, contextID)
		if err != nil {
			return Conversation{}, false, err
		}
		page := out
		digest, cut, err := s.convStatus(ctx, &page, contextID)
		if err != nil {
			return Conversation{}, false, err
		}
		if cut.At != "" && digest != known {
			// The cursor is from before the retention's cut: the items
			// the reader holds may be deleted. It gets a fresh tail, with
			// the cut's item where the tail reaches the oldest kept item,
			// and a cursor that has seen the cut.
			page, err = s.convTail(ctx, ev, out, contextID)
			page.Reset = true
			return page, true, err
		}
		if head > after {
			items, ok, err := s.convChanged(ctx, ev, contextID, after, head, floor, envelope(page))
			if err != nil {
				return Conversation{}, false, err
			}
			if !ok {
				page, err = s.convTail(ctx, ev, out, contextID)
				page.Reset = true
				return page, true, err
			}
			after, floor = head, newFloor
			if len(items) > 0 || digest != known || l.Last {
				page.Items = items
				page.After = liveCursor(head, digest, floor)
				return page, true, nil
			}
		}
		if head <= after && (digest != known || l.Last) {
			page.After = liveCursor(after, digest, floor)
			return page, true, nil
		}
		return Conversation{}, false, nil
	})
	return live, translate(err, conversationMessages)
}

// convChanged builds the items with a line in (after, head]. ok is false
// when they exceed one page (envelope is the rest of the answer), or when
// retention dropped a line of an attempt with new lines since the cursor:
// an item the reader holds may have lost its first line, and so its
// identity, or new lines may be gone. floor is the oldest kept line of the
// newest attempt when the cursor was issued; retention drops only from a
// full attempt, so a full attempt whose oldest kept line is another has
// dropped lines since.
func (s *Service) convChanged(ctx context.Context, ev *events, contextID string, after, head, floor int64, envelope int) ([]ConversationItem, bool, error) {
	attempts, err := s.store.ConversationAttemptsAfter(ctx, contextID, after, convAttempts+1)
	if err != nil || len(attempts) > convAttempts {
		return nil, false, err
	}
	var items []ConversationItem
	size := envelope
	for _, at := range attempts {
		if at.Count >= task.ActivityRetention && at.First != floor {
			return nil, false, nil
		}
		lines, err := s.store.AttemptLines(ctx, at.ID, head)
		if err != nil {
			return nil, false, err
		}
		for _, b := range buildItems(at, lines) {
			if b.last <= after {
				continue
			}
			ev.line(&b.item)
			if size += itemSize(b.item); len(items) == ConversationItems || size > conversationPageBytes {
				return nil, false, nil
			}
			items = append(items, b.item)
		}
	}
	return items, true, nil
}

// convPage builds the newest items that start before a cursor order (0:
// any), from lines up to head (0: all), within the page bounds (envelope is
// the rest of the answer), oldest first. more says older items are kept.
//
// The page that reaches the oldest kept item starts with the item of the
// retention's cut, when the context has one and the page has room for it;
// else that item is the next older page.
func (s *Service) convPage(ctx context.Context, ev *events, contextID string, before, head int64, envelope int, cut task.ActivityDeleted) ([]ConversationItem, bool, error) {
	var page []ConversationItem // newest first
	size := envelope
	// An attempt whose first kept line is at most before/2 has an item
	// ordered before the cursor (its note is ordered just before that line).
	bound := int64(0)
	if before != 0 {
		bound = before/2 + 1
	}
	for {
		attempts, err := s.store.ConversationAttempts(ctx, contextID, bound, convAttempts)
		if err != nil {
			return nil, false, err
		}
		for _, at := range attempts {
			lines, err := s.store.AttemptLines(ctx, at.ID, head)
			if err != nil {
				return nil, false, err
			}
			built := buildItems(at, lines)
			for i := len(built) - 1; i >= 0; i-- {
				it := built[i].item
				if before != 0 && it.Order >= before {
					continue
				}
				ev.line(&it)
				n := itemSize(it)
				if len(page) == ConversationItems || (len(page) > 0 && size+n > conversationPageBytes) {
					reverse(page)
					return page, true, nil
				}
				size += n
				page = append(page, it)
			}
			bound = at.First
		}
		if len(attempts) < convAttempts {
			more := false
			if cut.At != "" {
				it := ConversationItem{ID: KindActivityDeleted, Kind: KindActivityDeleted, At: cut.At, Text: activityDeletedLine(cut), Deleted: deletedActivity(cut)}
				if more = len(page) == ConversationItems || (len(page) > 0 && size+itemSize(it) > conversationPageBytes); !more {
					page = append(page, it)
				}
			}
			reverse(page)
			return page, more, nil
		}
	}
}

func reverse(items []ConversationItem) {
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
}

// itemSize is v's encoded length; for an item, its newline stands for the
// comma between items.
func itemSize(v any) int {
	var b bytes.Buffer
	_ = EncodeJSON(&b, v)
	return b.Len()
}

// convStatus sets an executor's current task and its context's closing,
// and returns their digest with the retention's cut of the context, which
// the digest also covers.
func (s *Service) convStatus(ctx context.Context, out *Conversation, contextID string) (string, task.ActivityDeleted, error) {
	sc := task.Scope{ContextID: contextID}
	list, _, err := s.store.ScopeStatuses(ctx, sc, 1)
	if err != nil {
		return "", task.ActivityDeleted{}, translate(err, conversationMessages)
	}
	closed, err := s.store.ContextClosed(ctx, contextID)
	if err != nil {
		return "", task.ActivityDeleted{}, translate(err, conversationMessages)
	}
	deleted, err := s.store.ActivityDeletedAt(ctx, sc)
	if err != nil {
		return "", task.ActivityDeleted{}, translate(err, conversationMessages)
	}
	out.Task, out.Closed = nil, closed
	if n := len(list); n > 0 {
		t := list[n-1]
		out.Task = &ConversationTask{TaskID: t.ID, State: t.State, Reason: t.Reason, CancelRequested: t.CancelRequested, AttemptID: t.AttemptID,
			Generation: t.Generation, Turn: t.Turn}
	}
	// The statement stands for the cut, as in a digest of before the
	// cut's item.
	b, _ := json.Marshal([]any{out.Task, closed, activityDeletedLine(deleted)})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8]), deleted, nil
}

type builtItem struct {
	item ConversationItem
	last int64 // the sequence of the item's newest line
}

// lineItemID names the item that a line of an executor's activity starts.
func lineItemID(sequence int64) string { return "s" + strconv.FormatInt(sequence, 10) }

// buildItems folds one attempt's kept lines into items. A line starts an
// item, ordered by its sequence (Order is twice it), except a message or
// thought part that continues the line right before it, which joins that
// item, a tool line of a call already seen in the attempt, which updates
// that call's item, and a decision on an approval shown, which updates it.
// A full attempt (the ledger keeps 200 lines) starts with a note that older
// lines are not kept, ordered just before its first line.
func buildItems(at task.ConversationAttempt, lines []task.ConversationLine) []builtItem {
	var out []builtItem
	if len(lines) == 0 {
		return nil
	}
	if at.Count >= task.ActivityRetention {
		first := lines[0].Sequence
		out = append(out, builtItem{item: ConversationItem{ID: "g" + strconv.FormatInt(first, 10), Order: 2*first - 1, Kind: "note",
			TaskID: lines[0].TaskID, Text: "Older history of this task is not kept."}, last: first})
	}
	tools := map[string]int{}
	approvals := map[string]int{}
	part := -1 // the item the line before made, when it was a message or thought part
	for _, l := range lines {
		var e host.Entry
		if l.Entry == "" || json.Unmarshal([]byte(l.Entry), &e) != nil {
			e = host.Entry{Kind: "note", Text: l.Text}
		}
		item := ConversationItem{ID: lineItemID(l.Sequence), Order: 2 * l.Sequence, TaskID: l.TaskID, At: l.At}
		add := func() int { out = append(out, builtItem{item: item, last: l.Sequence}); return len(out) - 1 }
		prev := part
		part = -1
		switch e.Kind {
		case "message", "thought":
			kind, limit := "agent", convTextLimit
			if e.Kind == "thought" {
				kind, limit = "thinking", convThinkingLimit
			}
			if e.Cont && prev >= 0 && out[prev].item.Kind == kind {
				b := &out[prev]
				b.item.Text, b.item.Cut = joinText(b.item.Text, b.item.Cut, e.Text, e.TextCut, limit)
				b.last, part = l.Sequence, prev
				continue
			}
			item.Kind = kind
			item.Text, item.Cut = joinText("", 0, e.Text, e.TextCut, limit)
			part = add()
		case "tool":
			t := e.Tool
			if t == nil {
				t = &host.EntryTool{}
			}
			if i, ok := tools[t.ID]; ok && t.ID != "" {
				b := &out[i]
				updateTool(b.item.Tool, t, l)
				b.last = l.Sequence
				continue
			}
			item.Kind, item.Tool = "tool", &ConversationTool{}
			updateTool(item.Tool, t, l)
			tools[t.ID] = add()
		case "permission":
			item.Kind, item.ApprovalID, item.State, item.Decision, item.DecidedBy = "approval", l.ApprovalID, l.ApprovalState, l.Decision, l.DecidedBy
			if e.Tool != nil {
				item.Text = host.OneLine(e.Tool.Title, convSummaryLimit)
			}
			i := add()
			if l.ApprovalID != "" {
				approvals[l.ApprovalID] = i
			}
		case "decision":
			if i, ok := approvals[l.ApprovalID]; ok && l.ApprovalID != "" {
				b := &out[i]
				b.item.State, b.item.Decision, b.item.DecidedBy, b.last = l.ApprovalState, l.Decision, l.DecidedBy, l.Sequence
				continue
			}
			item.Kind, item.Text = "note", l.Text
			add()
		case "turn":
			item.Kind = "user"
			if e.Text == "" {
				item.Kind, item.Text = "note", l.Text
			} else {
				// The ids are the item's own, not text to read.
				text := strings.TrimPrefix(e.Text, task.TurnHead(l.TaskID, at.ContextID)+"\n")
				item.Text, item.Cut = joinText("", 0, text, e.TextCut, convTextLimit)
				item.Brief = host.Clip(at.Brief, convBriefLimit)
			}
			add()
		case "idle":
		case "turn_end":
			if e.Stop == "end_turn" && e.Error == "" {
				continue
			}
			item.Kind, item.Text = "note", strings.TrimSpace("Turn ended: "+e.Stop+" "+e.Error)
			add()
		case "report":
			item.Kind, item.Text = "note", l.Text
			if r := e.Report; r != nil {
				item.Kind, item.State, item.AttemptID = "report", r.Outcome, at.ID
				item.Text, item.Cut = joinText("", 0, r.Summary, r.SummaryCut, convTextLimit)
			}
			add()
		case "plan":
			item.Kind, item.Plan = "plan", e.Plan
			add()
		default:
			item.Kind = "note"
			text := e.Text
			if text == "" {
				text = l.Text
			}
			item.Text, item.Cut = joinText("", 0, text, e.TextCut, convTextLimit)
			add()
		}
	}
	return slices.DeleteFunc(out, func(b builtItem) bool { return b.item.wordless() })
}

// updateTool takes a tool line into its item: the latest name, title and
// status, and whether any line had input or output.
func updateTool(t *ConversationTool, e *host.EntryTool, l task.ConversationLine) {
	if e.Name != "" {
		t.adapter = e.Name
	}
	if e.Kind != "" {
		t.acpKind = e.Kind
	}
	if name := firstOf(e.Name, e.Kind); name != "" {
		t.Name = host.OneLine(name, convSummaryLimit)
	}
	if l.Input { // a new input takes the words on the one before with it
		t.words = e.Words
	}
	if line := firstOf(t.words, e.Title); line != "" {
		t.Summary = host.OneLine(line, convSummaryLimit)
	}
	if e.Status != "" {
		t.Status = e.Status
		t.Error = e.Status == "failed"
	}
	if e.Edit != nil {
		t.edit = e.Edit
	}
	t.Input = t.Input || l.Input
	t.Output = t.Output || l.Output || e.Edit != nil
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// joinText appends text (with the bytes its source left out) to an item's
// text within limit, keeping the start; cut counts every byte left out.
func joinText(text string, cut int, more string, moreCut, limit int) (string, int) {
	if room := limit - len(text); room < len(more) {
		kept := host.Clip(more, max(room, 0))
		cut += len(more) - len(kept)
		more = kept
	}
	return text + more, cut + moreCut
}

// ConversationItem reads an opened tool item: its input and the end of its
// output.
func (s *Service) ConversationItem(ctx context.Context, role Role, handle, id string) (ConversationDetail, error) {
	if err := require(role, Owner, "reading a conversation"); err != nil {
		return ConversationDetail{}, err
	}
	a, err := s.store.AgentByHandle(ctx, handle)
	if err != nil {
		return ConversationDetail{}, translate(err, conversationMessages)
	}
	if a.Kind == task.KindSession {
		if src, ok := s.conversationSource(a); ok {
			return s.sourceItem(ctx, a, src, id)
		}
	}
	seq, err := strconv.ParseInt(strings.TrimPrefix(id, "s"), 10, 64)
	if a.Kind != task.KindExecutor || !strings.HasPrefix(id, "s") || err != nil || seq <= 0 {
		return ConversationDetail{}, fail(NotFound, "This item has no detail.")
	}
	entries, err := s.store.ToolEntries(ctx, a.NativeKey, seq)
	if err != nil {
		return ConversationDetail{}, translate(err, conversationMessages)
	}
	if len(entries) == 0 {
		return ConversationDetail{}, fail(NotFound, "This item has no detail, or its lines are no longer kept.")
	}
	out := ConversationDetail{ID: id}
	var output, status string
	var edit *harness.Edit
	diffs := 0 // how much of output's start is diffs
	for _, raw := range entries {
		var e host.Entry
		if json.Unmarshal([]byte(raw), &e) != nil || e.Tool == nil {
			continue
		}
		t := e.Tool
		if t.Status != "" {
			status = t.Status
		}
		if t.Edit != nil {
			edit = t.Edit
		}
		if t.HasInput() {
			out.Command, out.CommandCut, out.Input, out.InputCut = t.Command, t.CommandCut, t.Input, t.InputCut
		}
		if t.Output == "" {
			continue
		}
		// An extended output is its new part; another one replaces it.
		if t.OutputCont {
			if t.OutputDiff > 0 {
				diffs = len(output) + t.OutputDiff
			}
			output += t.Output
			out.OutputCut += t.OutputCut
		} else {
			output, out.OutputCut, diffs = t.Output, t.OutputCut, t.OutputDiff
		}
	}
	out.Output = output
	if status != "completed" {
		edit = nil
	}
	return clipDetail(out.changed(edit, diffs)), nil
}

// changed puts what a completed edit changed in place of its input and of the
// diffs, the first bytes of its output.
func (d ConversationDetail) changed(e *harness.Edit, diffs int) ConversationDetail {
	if e != nil {
		d.Edit, d.Input, d.InputCut, d.Output = e, "", 0, strings.TrimPrefix(d.Output[diffs:], "\n")
		if d.Output == "" {
			d.OutputCut = 0
		}
	}
	return d
}

// clipDetail keeps the start of a tool's input and the end of its output
// within their bounds, counting the bytes left out.
func clipDetail(out ConversationDetail) ConversationDetail {
	out.Command, out.CommandCut = joinText("", 0, out.Command, out.CommandCut, convInputLimit)
	out.Input, out.InputCut = joinText("", 0, out.Input, out.InputCut, convInputLimit)
	if len(out.Output) > convOutputLimit {
		start := len(out.Output) - convOutputLimit
		for start < len(out.Output) && !utf8.RuneStart(out.Output[start]) {
			start++
		}
		out.OutputCut += start
		out.Output = out.Output[start:]
	}
	return out
}

// Conversation cursors are opaque to clients: "b<order>" for the page
// before an item, "a<sequence>.<digest>.<floor>" for a live read.
func convCursor(kind string, n int64) string { return kind + strconv.FormatInt(n, 10) }

func parseConvCursor(c, kind string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(c, kind), 10, 64)
	if !strings.HasPrefix(c, kind) || err != nil || n <= 0 {
		return 0, fail(InvalidArgument, "cursor is not a conversation cursor; start again without one")
	}
	return n, nil
}

func liveCursor(head int64, digest string, floor int64) string {
	return convCursor("a", head) + "." + digest + "." + strconv.FormatInt(floor, 10)
}

func parseLiveCursor(c string) (int64, string, int64, error) {
	parts := strings.Split(c, ".")
	bad := fail(InvalidArgument, fmt.Sprintf("cursor %q is not a conversation cursor; start again without one", host.Clip(c, 40)))
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "a") || len(parts[1]) != 16 {
		return 0, "", 0, bad
	}
	n, err := strconv.ParseInt(parts[0][1:], 10, 64)
	floor, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || err2 != nil || n < 0 || floor < 0 {
		return 0, "", 0, bad
	}
	return n, parts[1], floor, nil
}
