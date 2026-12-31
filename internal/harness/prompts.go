package harness

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"
)

// Session prompts. An attached
// session asks its user for a permission or asks a question in its
// terminal; the owner may answer it from a paired device while the
// terminal stays able to answer, and the first answer wins. The core keeps
// open prompts in memory per session and knows only these neutral types.
// A prompt reaches it in one of two ways:
//
//   - PromptHook: the session's own hook runs a cuejack command, which
//     opens the prompt over the agent socket (PromptLink) and waits for
//     the owner's choice.
//   - Prompter: the plugin in the daemon reads a waiting session's
//     prompts from its harness, reports them to a PromptSink and answers
//     them itself.

// Prompt kinds.
const (
	PermissionPrompt = "permission"
	QuestionPrompt   = "question"
)

// Option kinds of a permission prompt, the ACP permission option kinds.
const (
	OptionAllowOnce   = "allow_once"
	OptionAllowAlways = "allow_always"
	OptionRejectOnce  = "reject_once"
)

// Form actions of a question prompt: the native form's own buttons. Only
// submit takes answers.
const (
	ActionSubmit  = "submit"
	ActionDecline = "decline"
	ActionCancel  = "cancel"
)

// InTerminal is the note of a prompt the owner cannot answer from a
// device.
const InTerminal = "Answer it in the terminal."

// WhereItRuns is InTerminal for a session whose place Cuejack has no
// evidence of: a Codex thread can move between its CLI and its app.
const WhereItRuns = "Answer it where the session runs."

// Prompt is one open prompt of a session, as the owner sees it. The plugin
// gives exactly the choices its native prompt offers, no more: a prompt it
// cannot answer has no options and no questions, and Note says why.
type Prompt struct {
	// ID is unique among the session's open prompts; the opener gives it.
	ID   string `json:"promptId"`
	Kind string `json:"kind"`
	// Title is the tool and its summary, or the first question.
	Title string `json:"title"`
	// Detail is the tool call's input on one line, when it says more.
	Detail string `json:"detail,omitempty"`
	// Options are a permission prompt's choices.
	Options []PromptOption `json:"options,omitempty"`
	// Questions are a question prompt's questions, in order.
	Questions []PromptQuestion `json:"questions,omitempty"`
	// Actions are a question prompt's form-level actions, when the native
	// form lists them (submit, decline, cancel: id, label, kind); none
	// means the answers are submitted as they are.
	Actions []PromptOption `json:"actions,omitempty"`
	// Note is set when no device may answer (InTerminal, or why).
	Note    string    `json:"note,omitempty"`
	Created time.Time `json:"createdAt"`
}

// PromptOption is one choice of a permission prompt.
type PromptOption struct {
	ID    string `json:"optionId"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

// PromptQuestion is one question: its labels, whether several may be
// picked, whether free text may answer it (the native "Other"), whether it
// may be left unanswered, and whether the native prompt masks the typed
// text (secret), so a device masks it too.
type PromptQuestion struct {
	Text     string        `json:"text"`
	Header   string        `json:"header,omitempty"`
	Options  []PromptLabel `json:"options"`
	Multi    bool          `json:"multiSelect,omitempty"`
	Other    bool          `json:"other,omitempty"`
	Optional bool          `json:"optional,omitempty"`
	Secret   bool          `json:"secret,omitempty"`
}

// PromptLabel is one listed answer of a question.
type PromptLabel struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// PromptChoice is the owner's answer: a permission option, or one answer
// per question in order, with the form action when the prompt has
// actions (a decline or cancel has no answers).
type PromptChoice struct {
	Option  string         `json:"option,omitempty"`
	Action  string         `json:"action,omitempty"`
	Answers []PromptAnswer `json:"answers,omitempty"`
}

// PromptAnswer answers one question: listed labels, or free text; an
// optional question's may be empty.
type PromptAnswer struct {
	Labels []string `json:"labels,omitempty"`
	Text   string   `json:"text,omitempty"`
}

// Answerable reports whether a device may answer the prompt.
func (p Prompt) Answerable() bool {
	return p.Note == "" && (len(p.Options) > 0 || len(p.Questions) > 0 || len(p.Actions) > 0)
}

// ErrBadChoice: the choice is not one the prompt offers.
var ErrBadChoice = errors.New("the choice is not one the prompt offers")

// ErrSettled: the prompt was answered or closed before the choice came;
// the first answer won.
var ErrSettled = errors.New("the prompt was already settled")

// CheckChoice reports whether c is one of p's own choices. A harness may
// accept more (Claude Code checks no label); Cuejack sends only what the
// native prompt offers.
func CheckChoice(p Prompt, c PromptChoice) error {
	if !p.Answerable() {
		return ErrBadChoice
	}
	switch p.Kind {
	case PermissionPrompt:
		if len(c.Answers) > 0 || c.Action != "" || !slices.ContainsFunc(p.Options, func(o PromptOption) bool { return o.ID == c.Option }) {
			return ErrBadChoice
		}
		return nil
	case QuestionPrompt:
		if c.Option != "" {
			return ErrBadChoice
		}
		if len(p.Actions) > 0 || c.Action != "" {
			i := slices.IndexFunc(p.Actions, func(o PromptOption) bool { return o.ID == c.Action })
			if i < 0 {
				return ErrBadChoice
			}
			if p.Actions[i].Kind != ActionSubmit {
				if len(c.Answers) > 0 {
					return ErrBadChoice
				}
				return nil
			}
		}
		if len(c.Answers) != len(p.Questions) {
			return ErrBadChoice
		}
		for i, q := range p.Questions {
			a := c.Answers[i]
			switch {
			case a.Text != "" && len(a.Labels) > 0:
				return ErrBadChoice
			case a.Text == "" && len(a.Labels) == 0 && !q.Optional:
				return ErrBadChoice
			case a.Text != "" && !q.Other:
				return ErrBadChoice
			case len(a.Labels) > 1 && !q.Multi:
				return ErrBadChoice
			}
			for j, l := range a.Labels {
				if slices.Contains(a.Labels[:j], l) || !slices.ContainsFunc(q.Options, func(o PromptLabel) bool { return o.Label == l }) {
					return ErrBadChoice
				}
			}
		}
		return nil
	}
	return ErrBadChoice
}

// A PromptHook is an attached plugin whose sessions' own hooks open their
// prompts. The plugin alone knows the hook's format. RunPromptHook writes
// a decision only for a choice the link gave; on any failure it writes
// nothing, so the native dialog stays.
type PromptHook interface {
	Attached
	RunPromptHook(ctx context.Context, hook HookIO, link PromptLink) error
}

// HookIO is what a hook command gets from its harness: its input, its
// output and its environment.
type HookIO struct {
	In     io.Reader
	Out    io.Writer
	Getenv func(string) string
	// StateDir is Cuejack's state directory, where integrate installed the
	// plugin's files.
	StateDir string
}

// PromptLink is a hook's connection to the daemon (the agent socket).
type PromptLink interface {
	// Open registers p for the hook's own session key and returns the
	// role the session serves, which Wait and Close name. The daemon keeps
	// the prompt while the hook waits on it (Wait) and drops it soon after
	// the hook stops waiting.
	Open(ctx context.Context, session string, p Prompt) (originator string, err error)
	// Wait waits up to wait for the owner's choice. ok false with a nil
	// error means no choice came yet. Once a choice came, every Wait
	// returns the same choice until Close, so a lost answer is not lost.
	Wait(ctx context.Context, originator, id string, wait time.Duration) (c PromptChoice, ok bool, err error)
	// Close ends the prompt with what the hook did: HookEmitted,
	// HookSettled or HookReleased.
	Close(ctx context.Context, originator, id, outcome string) error
}

// What a hook did with its prompt (PromptLink.Close): emitted the
// decision for the choice Wait gave; settled, on the harness's own
// evidence that the prompt was answered without it; released, no output
// and no such evidence (a lost connection, a stop, a timeout).
const (
	HookEmitted  = "emitted"
	HookSettled  = "settled"
	HookReleased = "released"
)

// A Prompter is an attached plugin that reads and answers its sessions'
// prompts in the daemon. The watch reports each prompt that opens or
// closes to sink and returns when none is pending or ctx ends.
type Prompter interface {
	Attached
	WatchPrompts(ctx context.Context, t Target, sink PromptSink) error
	// Answer gives the owner's choice, which CheckChoice accepted, to the
	// open prompt p. nil means the harness took it; ErrSettled that
	// another answer came first; any other error leaves it unknown.
	Answer(ctx context.Context, t Target, p Prompt, c PromptChoice) error
}

// PromptSink takes one session's prompts from a Prompter's watch.
type PromptSink interface {
	// Open adds or replaces the prompt with p's ID.
	Open(p Prompt)
	// Close removes it.
	Close(id string)
}
