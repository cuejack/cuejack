package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// A session's open inputs: the owner inputs that its conversation does not
// carry as an item yet. Every answer of the session's conversation gives
// them, so a client keeps no custody of its own: the input stays visible
// from its record until its item shows.

// Bounds of the open inputs in a conversation answer.
const (
	// ConversationInputs is how many an answer carries, the newest.
	ConversationInputs = 8
	// convInputText bounds each one's text, in bytes, when the answer has
	// room; an answer with less room cuts it further.
	convInputText = 4 << 10
	// convItemRoom is the room that the answer's metadata and inputs leave
	// for the items of a page that has some: one item at its bounds fits.
	convItemRoom = 24 << 10
	// inputSearchPages bounds a tail read's search of older pages for the
	// items of inputs its own page does not hold.
	inputSearchPages = 8
	// InputKeys bounds the request keys of one lookup.
	InputKeys = 16
)

// custody is one public read's view of the session's open inputs: one
// bounded snapshot of the ledger's list, the typed matches of every page
// that the read looks at, and one write at its end. A read that falls back
// to another page (a live read to a fresh tail) keeps the same custody, so
// it never snapshots or writes twice.
type custody struct {
	s      *Service
	src    harness.Conversation
	t      harness.Target
	rows   []task.OwnerInput
	more   int
	byID   map[string]task.OwnerInput
	wait   map[string]bool // given inputs whose item no page showed yet
	found  []string
	seen   map[string]bool
	search bool                 // the older pages were searched
	files  map[string]sentFiles // of the open inputs and of the pages' items
}

// openInputs reads the session's open inputs as a reader sees them now.
func (s *Service) openInputs(ctx context.Context, originator, handle string, at time.Time) ([]task.OwnerInput, int, error) {
	rows, more, err := s.store.OpenInputs(ctx, originator, handle, at)
	for i := range rows {
		if err == nil {
			rows[i], err = s.inputNow(ctx, rows[i])
		}
	}
	return rows, more, err
}

// newCustody takes the snapshot.
func (s *Service) newCustody(ctx context.Context, src harness.Conversation, t harness.Target, handle string) (*custody, error) {
	rows, more, err := s.openInputs(ctx, t.Originator, handle, time.Now())
	if err != nil {
		return nil, translate(err, conversationMessages)
	}
	c := &custody{s: s, src: src, t: t, rows: rows, more: more, byID: map[string]task.OwnerInput{}, wait: map[string]bool{}, seen: map[string]bool{}, files: map[string]sentFiles{}}
	for _, r := range rows {
		c.byID[r.ID] = r
		if r.State == task.InputUnknown || r.State == task.InputDelivered {
			c.wait[r.ID] = true
		}
	}
	return c, translate(s.sentFiles(ctx, c.files, slices.Collect(maps.Keys(c.byID))...), conversationMessages)
}

// see takes the inputs whose items are in items: an item that its plugin
// marked as an owner input with that input's id, or with its first digits,
// which it completes in items from the session's inputs. Never the text.
func (c *custody) see(ctx context.Context, items []harness.ConversationItem) error {
	var short []string
	for _, it := range items {
		if it.Input != nil && it.Input.ID == "" && it.Input.Short != "" {
			short = append(short, it.Input.Short)
		}
	}
	ids, err := c.s.store.InputIDs(ctx, c.t.Originator, short)
	if err != nil {
		return translate(err, conversationMessages)
	}
	for i, it := range items {
		if it.Input != nil && it.Input.ID == "" && ids[it.Input.Short] != "" {
			mark := *it.Input
			mark.ID = ids[mark.Short]
			items[i].Input = &mark
		}
	}
	for _, it := range items {
		if it.Kind != "user" || it.Input == nil || it.Input.ID == "" {
			continue
		}
		if id := it.Input.ID; c.byID[id].ID != "" && !c.seen[id] {
			c.seen[id] = true
			delete(c.wait, id)
			c.found = append(c.found, id)
		}
	}
	return nil
}

// searchOlder looks, once per read, in the pages before cursor for the
// items of the given inputs that no page showed yet: until each
// is found, the conversation starts, or 8 pages. An older page that cannot
// be read ends the search, and the input stays in the list, as one whose
// item is not written yet does. No time ends it: an item's time says
// nothing about the pages not read (a tool call found again by its result
// carries its old time).
func (c *custody) searchOlder(ctx context.Context, cursor string) error {
	if c.search {
		return nil
	}
	c.search = true
	for n := 0; n < inputSearchPages && len(c.wait) > 0 && cursor != ""; n++ {
		p, err := c.src.Before(ctx, c.t, sourceQuery(c.s, cursor))
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return sourceError(err)
		}
		if err != nil || p.Unavailable != "" {
			return nil
		}
		if err := c.see(ctx, p.Items); err != nil {
			return err
		}
		cursor = p.Before
	}
	return nil
}

// inputsOf reads the owner inputs that items carry, by input id, and their
// files, once per page of the read.
func (c *custody) inputsOf(ctx context.Context, items []harness.ConversationItem) (map[string]task.OwnerInput, error) {
	var ids []string
	for _, it := range items {
		if it.Kind == "user" && it.Input != nil && it.Input.ID != "" && len(ids) < task.MaxOpenInputs {
			ids = append(ids, it.Input.ID)
		}
	}
	rows, err := c.s.store.InputsOf(ctx, c.t.Originator, ids)
	if err == nil {
		err = c.s.sentFiles(ctx, c.files, ids...)
	}
	return rows, translate(err, conversationMessages)
}

// views are the newest ConversationInputs open inputs that no seen item
// carries, each text cut to limit bytes, and how many older ones are left
// out.
func (c *custody) views(limit int) ([]InputView, int) {
	var out []InputView
	more := c.more
	for _, r := range c.rows {
		switch {
		case c.seen[r.ID]:
		case len(out) == ConversationInputs:
			more++
		default:
			v := inputView(r)
			v.sentFiles = c.files[r.ID]
			v.Text, v.Cut = joinText("", 0, v.Text, 0, limit)
			if until, ok := r.OpenUntil(); ok {
				v.OpenUntil = task.Stamp(until)
			}
			out = append(out, v)
		}
	}
	return out, more
}

// commit marks the inputs whose items the read saw, in one write; it writes
// nothing when it saw none.
func (c *custody) commit(ctx context.Context) error {
	if len(c.found) == 0 {
		return nil
	}
	found := c.found
	c.found = nil
	_, err := c.s.store.MarkInputItems(ctx, c.t.Originator, found)
	return translate(err, conversationMessages)
}

// tooLarge is the answer of a page whose required data does not fit in
// one answer: never an oversized answer.
func tooLarge() error {
	return fail(Unavailable, "This conversation's page does not fit in one answer now: its newest item is too large.")
}

// InputsRequest asks for the custody state of a session's owner inputs: its
// open inputs, and what the ledger holds for each of the request keys. It
// is a lookup: it never records or gives an input.
type InputsRequest struct {
	Handle string   `json:"handle"`
	Keys   []string `json:"keys,omitempty"`
	Epoch  string   `json:"-"`
}

// InputsView answers InputsRequest. Inputs and InputsCut are the open
// inputs as a conversation answer gives them, for a client
// whose conversation has no live read; Keys has one entry per asked key,
// in the request's order.
type InputsView struct {
	Epoch     string       `json:"epoch"`
	Handle    string       `json:"handle"`
	Inputs    []InputView  `json:"inputs,omitempty"`
	InputsCut int          `json:"inputsCut,omitempty"`
	Keys      []KeyedInput `json:"keys,omitempty"`
}

// KeyedInput is what the ledger holds for a request key of the session:
// not recorded, or the input (without its text: the asker holds the
// request) and whether it is still one of the session's open inputs. An
// input that is recorded and not open has left the Mac's list: its item was
// seen (Input.ItemAt) or its time ended.
type KeyedInput struct {
	Key      string     `json:"key"`
	Recorded bool       `json:"recorded"`
	Open     bool       `json:"open,omitempty"`
	Input    *InputView `json:"input,omitempty"`
}

// Inputs reads the custody state of a session's owner inputs.
func (s *Service) Inputs(ctx context.Context, role Role, in InputsRequest) (InputsView, error) {
	if err := require(role, Owner, "reading a session's inputs"); err != nil {
		return InputsView{}, err
	}
	if len(in.Keys) > InputKeys {
		return InputsView{}, fail(InvalidArgument, "Give at most 16 keys.")
	}
	for _, k := range in.Keys {
		if k == "" || len(k) > 256 {
			return InputsView{}, fail(InvalidArgument, "Each key is 1 to 256 bytes.")
		}
	}
	a, err := s.store.AgentByHandle(ctx, in.Handle)
	if err != nil {
		return InputsView{}, translate(err, conversationMessages)
	}
	out := InputsView{Epoch: in.Epoch, Handle: a.Handle}
	if a.Kind != task.KindSession || a.Originator == "" {
		for _, k := range in.Keys {
			out.Keys = append(out.Keys, KeyedInput{Key: k})
		}
		return out, nil
	}
	now := time.Now()
	rows, more, err := s.openInputs(ctx, a.Originator, a.Handle, now)
	if err != nil {
		return InputsView{}, translate(err, conversationMessages)
	}
	c := &custody{rows: rows, more: more, files: map[string]sentFiles{}}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if err := s.sentFiles(ctx, c.files, ids...); err != nil {
		return InputsView{}, translate(err, conversationMessages)
	}
	out.Inputs, out.InputsCut = c.views(convInputText)
	keyed, err := s.store.InputsByKey(ctx, a.Originator, a.Handle, in.Keys, now)
	if err != nil {
		return InputsView{}, translate(err, conversationMessages)
	}
	for _, k := range keyed {
		e := KeyedInput{Key: k.Key, Recorded: k.Recorded, Open: k.Open}
		if k.Recorded {
			now, err := s.inputNow(ctx, k.Input)
			if err != nil {
				return InputsView{}, translate(err, conversationMessages)
			}
			v := inputView(now)
			v.sentFiles = c.files[k.Input.ID]
			v.Text, v.Cut = "", len(v.Text)
			e.Input = &v
		}
		out.Keys = append(out.Keys, e)
	}
	return out, nil
}
