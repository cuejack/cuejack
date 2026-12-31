package harness

import (
	"context"
	"encoding/json"
	"time"
)

// A Conversation reads a session's own conversation for the owner page
// (docs/modules/rc-conversation.md): what the session's terminal shows, as
// neutral items. It is optional per attached plugin. Every read happens in the
// call, under its context, so a session no device has open is never read; a
// plugin may keep a reader process that ends when it is idle. Cursors are the
// plugin's own and opaque to the core.
type Conversation interface {
	Attached
	// Tail reads the newest items, at most q.Limit.
	Tail(ctx context.Context, t Target, q ConversationQuery) (ConversationPage, error)
	// Before reads the items before q.Cursor, at most q.Limit.
	Before(ctx context.Context, t Target, q ConversationQuery) (ConversationPage, error)
	// After reads once what was added or changed after the live cursor
	// q.Cursor, without waiting; the core waits between reads (Poll). More
	// than q.Limit changes, a gap or a new source (another file, a
	// truncation) give a fresh tail with Reset.
	After(ctx context.Context, t Target, q ConversationQuery) (ConversationPage, error)
	// Item reads a tool item's input and output; ok is false when it has
	// none or it is gone.
	Item(ctx context.Context, t Target, q ConversationQuery, id string) (ConversationTool, bool, error)
}

// ConversationQuery is one conversation read.
type ConversationQuery struct {
	Cursor string
	Limit  int
	// StateDir is Cuejack's state directory, where integrate installed the
	// plugin's files.
	StateDir string
}

// ConversationPage is one read, oldest item first.
type ConversationPage struct {
	// Unavailable says why the session has no conversation here; nothing
	// else is set then.
	Unavailable string
	Items       []ConversationItem
	// Before is the cursor of the next older page, empty when nothing is
	// older; After the cursor of the next live read.
	Before string
	After  string
	// Reset: an After read that gives a fresh tail.
	Reset bool
	// Turn is the session's current or last turn, nil when unknown.
	Turn *Turn
	// WaitingOnUser: the session waits on its user (a dialog or a question
	// in its terminal).
	WaitingOnUser bool
	// Poll is how soon the next live read is due.
	Poll time.Duration
	// Queue is set for a session out of Cuejack's reach: the owner's input
	// waits in the harness's own queue, and there is no stop.
	Queue *InputQueue
}

// InputQueue is what a session out of Cuejack's reach says to the owner,
// in the plugin's short words: Note for the page, Pending and Detail for a
// message that waits in the harness's queue.
type InputQueue struct {
	Note    string `json:"note"`
	Pending string `json:"pending"`
	Detail  string `json:"detail,omitempty"`
}

// Turn is a session's current or last turn.
type Turn struct {
	ID      string `json:"id"`
	Running bool   `json:"running"`
}

// ConversationItem is one entry of a session's view: user, agent,
// thinking, tool or note. The plugin bounds nothing but what it must to
// read; the core bounds the text. Order sorts items within a source.
type ConversationItem struct {
	ID    string
	Order int64
	Kind  string
	At    string
	Text  string
	// Cut counts bytes the source left out.
	Cut  int
	Tool *ConversationTool
	// Input says that a user item is an owner input: set only on the harness's
	// own record that Cuejack submitted it, never on its text alone. It carries
	// the device and, when the record or the marker line of such a row names
	// it, the input's id; Text is then the owner's text without the marker
	// line. A pasted or typed copy of the line stays in Text, untouched, and
	// Input stays nil.
	Input *OwnerInputMark
	// Digest is the id of the notice digest Cuejack delivered as this user
	// item, set only on the harness's own record of who submitted it,
	// never on its text alone.
	Digest string
	// Notice is a short line for a notification the harness itself
	// submitted as this user item (a background task ended, a message
	// from another session), set only on the harness's own record of
	// who submitted it, never on its text alone.
	Notice string
	// Images are the images the item carries, in their order: a user's attached
	// images, a tool result's, a generated image. Text never names them then.
	Images []ConversationImage
}

// ConversationImage is one image of an item. Ref is the plugin's own and
// opaque to the core: only the plugin's Image reads it. Width and Height
// are the image's own size in pixels, 0 when not known.
type ConversationImage struct {
	Ref    string
	Mime   string
	Width  int
	Height int
}

// ConversationTool is a tool call: name, a one-line summary, status (pending,
// in_progress, completed or failed), whether it has input or output and, for
// Item, the input and output with the bytes left out. Name is the name to
// show, which the plugin makes readable. Cuejack is the Cuejack tool the call
// is, by its actual tool name; such a call also carries its whole input in a
// page, and Result, for the core to describe it. The core never sends an input,
// an output or a Result in a page.
type ConversationTool struct {
	Name    string
	Cuejack string
	// Step is what the call does, by its actual tool name (StepKinder).
	Step ToolStep
	// Edit is what an edit call changed; nil when the harness's record does
	// not tell it.
	Edit *Edit
	// Result is a Cuejack call's result in a page: the tool's JSON text as
	// the harness recorded it, "" when it has none, failed or is over
	// CuejackResultLimit (CuejackResult).
	Result string
	// Questions are set on a call that asks the user questions in the terminal,
	// found by its actual tool name, never by its text: the questions and the
	// answers given, none while it waits or when it was not answered.
	// AnsweredAt is when the harness recorded the answers (RFC 3339), empty
	// without one.
	Questions  []ConversationQuestion
	AnsweredAt string
	Summary    string
	Status     string
	Error      bool
	HasInput   bool
	HasOutput  bool
	Input      string
	InputCut   int
	// Args is an opened call's input as JSON, where the harness has one: the core
	// shows its command as text (host.CommandInput), and Input for any other.
	Args      json.RawMessage
	Output    string
	OutputCut int
}

// Changed is the edit of a call that completed without an error.
func (t *ConversationTool) Changed() *Edit {
	if t.Status != "completed" || t.Error {
		return nil
	}
	return t.Edit
}

// ConversationImages is optional for a Conversation plugin: it reads the bytes
// of an image that one of the session's own items carries.
type ConversationImages interface {
	Conversation
	// Image reads the image ref names, at most MaxImageBytes; ok is false
	// when the ref names none of the session's images or it is gone.
	Image(ctx context.Context, t Target, q ConversationQuery, ref string) (ImageData, bool, error)
}

// MaxImageBytes bounds the image bytes a plugin reads for one image.
const MaxImageBytes = 32 << 20

// ImageData is an image's bytes as the source keeps them, with the media
// type the source gives.
type ImageData struct {
	Mime string
	Data []byte
}

// ConversationQuestion is one question of a question call and its answer
// as the harness recorded it, empty when it has none.
type ConversationQuestion struct {
	Text   string
	Answer string
}

// CuejackCalls is optional for a hosted plugin whose adapter stores the tool's
// own name on its tool lines: it finds the calls of the executor bridge's tools
// by that name. A title or kind never makes a call one: an adapter that sends
// no name gives only ordinary steps. An attached session's items say it
// themselves (ConversationTool.Cuejack).
type CuejackCalls interface {
	Hosted
	// CuejackCall returns the bridge tool (e.g. "task_done") a hosted tool
	// line calls, given the adapter's tool name ("" when it sent none).
	CuejackCall(name string) (tool string, ok bool)
}

// CuejackResultLimit bounds a Cuejack call's result in a page, in bytes.
const CuejackResultLimit = 16 << 10

// CuejackResult is a Cuejack call's result text as a page carries it:
// whole, or "" when over CuejackResultLimit.
func CuejackResult(text string) string {
	if len(text) > CuejackResultLimit {
		return ""
	}
	return text
}
