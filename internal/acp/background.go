package acp

import (
	"encoding/json"
	"slices"
	"time"
)

// The session's background work as ACP shows it. The ACP v2
// Background Work RFD gives a tool call that is still unfinished after
// the turn ends this meaning; on v1 the same items come from the tool
// calls still pending or in_progress when the prompt response ends the
// turn. Background is the one source: a v2 `background` list can fill it
// later without a change to the rule that reads it.

// BackgroundItem is one item of the session's background work.
type BackgroundItem struct {
	// ID is the tool call id; Title and Kind are the tool call's.
	ID, Title, Kind string
	// Since is when the tool call was first seen.
	Since time.Time
	// Ended: its final status came after the turn that left it open
	// ended; the session has not had a turn end since.
	Ended bool
}

// Tool call statuses of ACP v1, and cancelled of the v2 RFD.
const (
	toolPending    = "pending"
	toolInProgress = "in_progress"
	toolCompleted  = "completed"
	toolFailed     = "failed"
	toolCancelled  = "cancelled"
)

// endedMemory bounds the ended tool call ids kept, so a late update of
// an ended call does not start it again; the oldest go first.
const endedMemory = 256

type openCall struct {
	title, kind string
	since       time.Time
}

// OpenCalls derives Background from ACP v1 frames of one adapter process.
// Not safe for concurrent use: the host calls it under its lock.
type OpenCalls struct {
	limit int
	open  map[string]*openCall
	order []string
	ended map[string]bool
	gone  []string // ended ids, oldest first
	items []BackgroundItem
	cut   int
}

// NewOpenCalls reads one adapter process and keeps at most limit open
// calls (at least 1). A call the bound drops is cut: its end is unknown.
func NewOpenCalls(limit int) *OpenCalls {
	return &OpenCalls{limit: max(limit, 1), open: map[string]*openCall{}, ended: map[string]bool{}}
}

// Background is the session's background items, oldest first.
func (o *OpenCalls) Background() []BackgroundItem { return slices.Clone(o.items) }

// Cut is the number of open calls the bound dropped. Their end is
// unknown, so the session's background work is never known to be none
// while it is not zero; it stays for the life of the adapter process.
func (o *OpenCalls) Cut() int { return o.cut }

// Notify folds one notification, only by valid ACP v1 transitions: a
// tool_call creates a call (pending when it has no status); a
// tool_call_update changes a known open call. A final status (completed,
// failed, cancelled) ends it and ends its item; pending, in_progress or
// no status keep it open; any other status is unknown and changes
// nothing. An update of an unknown or ended id changes nothing, and an
// ended id never opens again. It reports whether Background or Cut
// changed.
func (o *OpenCalls) Notify(method string, params json.RawMessage, now time.Time) bool {
	if method != MethodSessionUpdate {
		return false
	}
	u, err := parseUpdate(params)
	if err != nil {
		return false
	}
	ref, ok := u.ToolCall()
	if !ok || o.ended[ref.ToolCallID] {
		return false
	}
	id, status := ref.ToolCallID, ref.Status
	c := o.open[id]
	if c == nil && u.Kind != "tool_call" {
		return false // an update of a call never created
	}
	if c == nil && status == "" {
		status = toolPending // ACP: a tool call without a status is pending
	}
	switch status {
	case "", toolPending, toolInProgress:
		if c != nil {
			c.update(ref)
			return false
		}
		c = &openCall{since: now.UTC()}
		c.update(ref)
		o.open[id] = c
		o.order = append(o.order, id)
		if len(o.order) > o.limit {
			return o.drop(o.order[0])
		}
		return false
	case toolCompleted, toolFailed, toolCancelled:
		o.end(id)
		for i := range o.items {
			if o.items[i].ID == id && !o.items[i].Ended {
				o.items[i].Ended = true
				return true
			}
		}
	}
	return false
}

func (c *openCall) update(ref ToolCallRef) {
	if ref.Title != "" {
		c.title = ref.Title
	}
	if ref.Kind != "" {
		c.kind = ref.Kind
	}
}

// end closes call id and remembers that it ended.
func (o *OpenCalls) end(id string) {
	if o.open[id] != nil {
		delete(o.open, id)
		o.order = slices.DeleteFunc(o.order, func(x string) bool { return x == id })
	}
	o.ended[id] = true
	o.gone = append(o.gone, id)
	if len(o.gone) > endedMemory {
		delete(o.ended, o.gone[0])
		o.gone = o.gone[1:]
	}
}

// drop cuts open call id at the bound: it leaves the calls and, while it
// runs, the items; the cut counts it.
func (o *OpenCalls) drop(id string) bool {
	delete(o.open, id)
	o.order = slices.DeleteFunc(o.order, func(x string) bool { return x == id })
	o.items = slices.DeleteFunc(o.items, func(it BackgroundItem) bool { return it.ID == id && !it.Ended })
	if len(o.items) == 0 {
		o.items = nil
	}
	o.cut++
	return true
}

// TurnEnded is the prompt response: the calls open now are the
// background items, ended ones leave. It reports whether Background
// changed.
func (o *OpenCalls) TurnEnded() bool {
	items := make([]BackgroundItem, 0, len(o.order))
	for _, id := range o.order {
		c := o.open[id]
		items = append(items, BackgroundItem{ID: id, Title: c.title, Kind: c.kind, Since: c.since})
	}
	if len(items) == 0 {
		items = nil
	}
	if slices.Equal(items, o.items) {
		return false
	}
	o.items = items
	return true
}
