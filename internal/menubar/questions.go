package menubar

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/service"
)

// Bounds of what a model carries to the page: one form, and all cards as
// they are encoded. A form past a bound is answered with the CLI.
const (
	maxForm  = 64 << 10
	maxCards = 512 << 10
	// maxEnded is how many ended questions are kept.
	maxEnded = 32
)

// The state of a form question here, one at a time.
const (
	QuestionLoading     = "loading" // its form is not read yet
	QuestionUnread      = "unread"  // its form, or whether it still waits, could not be read
	QuestionOpen        = "open"
	QuestionSending     = "sending"
	QuestionUnconfirmed = "unconfirmed" // no reply says whether the answer was recorded
	QuestionSent        = "sent"        // recorded; until a list no longer has the question
	QuestionEnded       = "ended"       // without an answer from here
)

// QuestionCard is a form question that the menu bar shows: each one that
// needs the owner, and one its caller decides when the owner opened it. It
// never carries what is typed here, nor a secret value.
type QuestionCard struct {
	ID      string `json:"id"`
	TaskID  string `json:"taskId"`
	Message string `json:"message"`
	Owner   bool   `json:"owner,omitempty"`
	State   string `json:"state"`
	// Controls are the form. A read form without them cannot be answered
	// here; Commands answer it.
	Controls []acp.Control `json:"controls,omitzero"`
	Commands []string      `json:"commands,omitempty"`
	// Declined: the answer that is sending, sent or not confirmed is a decline.
	Declined bool `json:"declined,omitempty"`
	// Refused is why the last answer was refused. Outcomes counts the answers
	// that did not land, so the page shows each result once.
	Refused  *Refusal `json:"refused,omitempty"`
	Outcomes int      `json:"outcomes,omitempty"`
	// Words say how the question ended, "" when that is not known.
	Words string `json:"words,omitempty"`
	// Answered is the answer recorded elsewhere, in words.
	Answered []acp.Answered `json:"answered,omitempty"`

	summary string // the message as the status has it: short
	read    bool   // the form was read
	unsure  bool   // an answer is not confirmed
}

// Refusal is a refused answer: at the control At, or as a whole.
type Refusal struct {
	At      *int   `json:"at,omitempty"`
	Message string `json:"message"`
}

func (c *Controller) question(id string) *QuestionCard {
	if i := slices.IndexFunc(c.questions, func(q *QuestionCard) bool { return q.ID == id }); i >= 0 {
		return c.questions[i]
	}
	return nil
}

func (c *Controller) dropQuestion(id string) {
	c.questions = slices.DeleteFunc(c.questions, func(q *QuestionCard) bool { return q.ID == id })
}

// showQuestions puts the questions in m as they are now: each short, and
// whole while all of them fit.
func (c *Controller) showQuestions(m *Model) {
	m.Questions = nil
	size := func(q QuestionCard) int { b, _ := json.Marshal(q); return len(b) + 1 }
	total := 0
	for _, q := range c.questions {
		short := *q
		short.Message, short.Controls, short.Answered = q.summary, nil, nil
		short.commands()
		m.Questions = append(m.Questions, short)
		total += size(short)
	}
	for i, q := range c.questions {
		whole := *q
		whole.commands()
		if more := size(whole) - size(m.Questions[i]); total+more <= maxCards {
			m.Questions[i] = whole
			total += more
		}
	}
}

// commands gives a card without its form the commands that answer it.
func (q *QuestionCard) commands() {
	if q.read && q.Controls == nil && q.State != QuestionEnded {
		q.Commands = AnswerCommands(q.ID)
	}
}

func newQuestion(s service.StatusQuestion) *QuestionCard {
	return &QuestionCard{ID: s.ID, TaskID: s.TaskID, Message: s.Summary, summary: s.Summary, Owner: s.NeedsOwner(), State: QuestionLoading}
}

// AnswerCommands read and answer a question's form in the terminal.
func AnswerCommands(id string) []string {
	return []string{"cuejack question show " + id, "cuejack question answer --question " + id + " --reason Owner --field NAME=VALUE"}
}

// openQuestion opens the card of a question its caller decides, or closes
// the card of one, or of one that ended.
func (c *Controller) openQuestion(id string, open bool) error {
	q := c.question(id)
	defer func() { c.showQuestions(&c.Model) }()
	if !open {
		if q != nil && (!q.Owner || q.State == QuestionEnded) {
			c.dropQuestion(id)
		}
		return nil
	}
	c.selectedTask, c.Model.Detail, c.Model.Kept = "", nil, nil
	if q != nil {
		return nil
	}
	for _, s := range c.Model.Status.Questions {
		if s.ID == id && s.Mode == "form" {
			c.questions = append(c.questions, newQuestion(s))
			return nil
		}
	}
	return errors.New("the question no longer waits")
}

// answerQuestion sends an answer or a decline as the owner. The reason is
// fixed, so a repeat after a lost reply is the same write. A question with a
// recorded answer takes no other.
func (c *Controller) answerQuestion(ctx context.Context, a Action, decline bool) error {
	q := c.question(a.ID)
	if q == nil || q.State != QuestionOpen && q.State != QuestionUnconfirmed {
		return errors.New("the question takes no answer now")
	}
	q.State, q.Declined, q.Refused = QuestionSending, decline, nil
	c.showQuestions(&c.Model)
	if c.show != nil {
		c.show()
	}
	defer func() { c.showQuestions(&c.Model) }()
	in := service.AnswerRequest{Inputs: a.Inputs, Decline: decline, Reason: "Owner decision in Cuejack menu bar"}
	got, err := c.Client.Answer(ctx, a.ID, in)
	if err == nil && got.DeviceID == "" && got.Reason == in.Reason {
		q.State = QuestionSent
		c.Model.needOver(attention.Question, q.ID)
		return nil
	}
	q.Outcomes++
	if err == nil { // the record is another's, from before this one
		c.endQuestion(q, got)
		c.Model.needOver(attention.Question, q.ID)
		return nil
	}
	q.State, q.unsure = QuestionUnconfirmed, true
	var refused *service.Error
	if errors.As(err, &refused) {
		switch refused.Code {
		case service.InvalidArgument, service.Conflict, service.NotFound, service.PermissionDenied:
			q.State, q.unsure, q.Refused = QuestionOpen, false, &Refusal{Message: refused.Message}
			if f := refused.Field; f != nil {
				q.Refused = &Refusal{At: &f.Position, Message: f.Problem}
			}
		}
	}
	return nil
}

// readQuestions brings the questions to the list of a status just read: a
// new one gets its form, and one that left the list says how it ended. A
// question read as ended wins over the list, which can be older: it leaves
// the list, before anything is shaped from it.
func (c *Controller) readQuestions(parent context.Context, skip *pollSkip, s *service.Status) {
	ctx, cancel := context.WithTimeout(parent, partTimeout)
	defer cancel()
	listed := map[string]bool{}
	for _, sq := range s.Questions {
		if sq.Mode != "form" {
			continue
		}
		listed[sq.ID] = true
		q := c.question(sq.ID)
		if q == nil {
			if !sq.NeedsOwner() {
				continue
			}
			q = newQuestion(sq)
			c.questions = append(c.questions, q)
		}
		q.Owner = sq.NeedsOwner()
		if (q.State == QuestionLoading || q.State == QuestionUnread) && !skip.now() {
			c.readQuestion(ctx, q)
		}
	}
	for _, q := range slices.Clone(c.questions) {
		switch {
		case listed[q.ID] || q.State == QuestionEnded:
		case q.State == QuestionSent || !q.read:
			c.dropQuestion(q.ID)
		case !skip.now():
			c.readQuestion(ctx, q)
		}
	}
	c.settle(s)
	// The oldest ends go first. A question that waits is never dropped.
	ended := func(q *QuestionCard) bool { return q.State == QuestionEnded && !listed[q.ID] }
	for n := len(slices.DeleteFunc(slices.Clone(c.questions), func(q *QuestionCard) bool { return !ended(q) })); n > maxEnded; n-- {
		i := slices.IndexFunc(c.questions, ended)
		c.questions = slices.Delete(c.questions, i, i+1)
	}
}

// readQuestion reads whether q waits, with its form the first time, or how
// it ended. What cannot be read is no end.
func (c *Controller) readQuestion(ctx context.Context, q *QuestionCard) {
	got, err := c.Client.Question(ctx, "", q.ID)
	switch {
	case err != nil && service.CodeOf(err) != service.NotFound:
		q.State = QuestionUnread
		return
	case err == nil && got.State == "pending" && got.Action == "":
		q.State = QuestionOpen
		if q.unsure {
			q.State = QuestionUnconfirmed
		}
		if !q.read {
			q.read = true
			if b, err := json.Marshal([]any{got.Message, got.Controls}); err == nil && len(b) <= maxForm {
				q.Message, q.Controls = got.Message, got.Controls
			}
		}
		return
	}
	c.endQuestion(q, got)
}

// endQuestion ends q, as its record says, without an answer from here; the
// newest end is the last.
func (c *Controller) endQuestion(q *QuestionCard, record service.Question) {
	q.Words, q.Answered = endedWords(record, c.Model.Devices), record.Answered
	q.State, q.Message, q.Controls, q.Refused = QuestionEnded, q.summary, nil, nil
	c.dropQuestion(q.ID)
	c.questions = append(c.questions, q)
}

// settle takes the questions that are answered or ended here out of s, with
// what s, which is older, says that their tasks wait for.
func (c *Controller) settle(s *service.Status) {
	over := map[string]bool{}
	s.Questions = slices.DeleteFunc(slices.Clone(s.Questions), func(sq service.StatusQuestion) bool {
		q := c.question(sq.ID)
		if q == nil || q.State != QuestionSent && q.State != QuestionEnded {
			return false
		}
		over[sq.TaskID] = true
		return true
	})
	if len(over) == 0 {
		return
	}
	var workspaces []*service.StatusWorkspace
	for i := range s.Repositories {
		for j := range s.Repositories[i].Workspaces {
			workspaces = append(workspaces, &s.Repositories[i].Workspaces[j])
		}
	}
	waits := s.TaskWaits()
	for _, w := range workspaces {
		for i := range w.Swarms {
			sw := &w.Swarms[i]
			for j := range sw.Members {
				m := &sw.Members[j]
				if !over[m.TaskID] {
					continue
				}
				now := waits[m.TaskID]
				if m.Wait == service.WaitOwner && now.For != service.WaitOwner {
					sw.Needs--
				}
				m.Wait, m.Reason = now.For, cmp.Or(now.Reason, m.Reason)
			}
		}
	}
}

// endedWords say how a question ended without this page's answer.
func endedWords(q service.Question, paired []DevicePresentation) string {

	did := "Answered"
	if q.Action == "decline" {
		did = "Declined"
	}
	switch {
	case q.Action == "cancel" || q.Outcome == "cancel":
		return "The task was canceled."
	case q.Action != "" && q.AnsweredBy == "agent":
		return did + " by its caller."
	case q.Action != "" && q.DeviceID != "":
		for _, d := range paired {
			if d.ID == q.DeviceID {
				return did + " on " + d.Name + "."
			}
		}
		return did + " on a paired device."
	case q.Action != "":
		return did + " on this Mac."
	case q.State == "withdrawn":
		return "The agent withdrew the question."
	case q.State == "completed":
		return "The agent completed the question."
	case q.State == "lost":
		return "The session closed. It can no longer get an answer."
	}
	return ""
}
