// Package attention selects what waits for the owner and that no agent
// can settle. It is the one selection for the menu bar's needs
// and notifications and for the pushes to the owner's phones, so the two
// cannot disagree about what needs the owner.
package attention

import (
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Kinds of a need.
const (
	// Approval: an approval only the owner can decide.
	Approval = "approval"
	// Question: a question only the owner can answer.
	Question = "question"
	// Resolve: a task whose work is uncertain (owner resolution).
	Resolve = "resolve"
	// Prompt: an open prompt of a session the user started.
	Prompt = "prompt"
	// Connection: an agent outside the Mac asks to use Cuejack.
	Connection = "connection"
)

// Need is one item that waits for the owner. ID is the item's own
// identity within its kind: the approval, question or task id, the
// prompt id (unique with Originator's handle) or the connection code.
type Need struct {
	Kind string
	ID   string
	// TaskID is the task of an approval, a question or a resolution.
	TaskID string
	// Handle is the agent it comes from: the executor of a task, the
	// session of a prompt; "" when the status names none, and for a
	// connection.
	Handle string
	// Since is when it began to wait, as the status says (RFC 3339); ""
	// when the status gives no time.
	Since string
	// Approval, Question, Prompt and Connection are the status record of
	// the kind; Task is a resolution's task.
	Approval   *service.StatusApproval
	Question   *service.StatusQuestion
	Task       *service.StatusTask
	Prompt     *harness.Prompt
	Connection *service.Connection
}

// Needs lists what waits for the owner in snapshot s, in the status's
// order within each kind.
func Needs(s service.Status) []Need {
	var out []Need
	// A live originator answers a request with both one-time choices
	// within service.AgentWindow; the owner is alerted when no agent can
	// decide it (escalated, also for a persistent choice the agent leaves
	// to the owner, or without both one-time choices) or its agent cannot
	// answer it now (lost, delivery held, window ended); a question in URL
	// mode or escalated; a placed task whose turn has no known end, also
	// after its report.
	for _, n := range s.OwnerNeeds() {
		switch {
		case n.Approval != nil:
			a := n.Approval
			out = append(out, Need{Kind: Approval, ID: a.ID, TaskID: a.TaskID, Handle: a.Agent, Since: a.CreatedAt, Approval: a})
		case n.Question != nil:
			q := n.Question
			out = append(out, Need{Kind: Question, ID: q.ID, TaskID: q.TaskID, Handle: q.Agent, Since: q.CreatedAt, Question: q})
		default:
			t := n.Task
			out = append(out, Need{Kind: Resolve, ID: t.TaskID, TaskID: t.TaskID, Handle: n.Handle, Since: t.UpdatedAt, Task: t})
		}
	}
	for _, r := range s.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				for pi, p := range a.Prompts {
					n := Need{Kind: Prompt, ID: p.ID, Handle: a.Handle, Prompt: &a.Prompts[pi]}
					if !p.Created.IsZero() {
						n.Since = task.Stamp(p.Created)
					}
					out = append(out, n)
				}
			}
		}
	}
	for i, c := range s.Connections {
		out = append(out, Need{Kind: Connection, ID: c.Code, Since: c.CreatedAt, Connection: &s.Connections[i]})
	}
	return out
}

// Alerts reports whether n is told by a notification or a push. A task that
// reported and whose turn has no known end is not: its result was told, and
// the need shows wherever needs show.
func (n Need) Alerts() bool { return n.Kind != Resolve || !task.Terminal(n.Task.State) }

// The faces of a need's gold card (menubar's card table): a yes or no, a
// question, a task whose work is uncertain.
const (
	FaceApproval  = "approval"
	FaceQuestion  = "question"
	FaceUncertain = "uncertain"
)

// Face is the face of the card that stands beside n on every end.
func (n Need) Face() string {
	switch {
	case n.Kind == Question, n.Kind == Prompt && n.Prompt.Kind == harness.QuestionPrompt:
		return FaceQuestion
	case n.Kind == Resolve:
		return FaceUncertain
	}
	return FaceApproval
}
