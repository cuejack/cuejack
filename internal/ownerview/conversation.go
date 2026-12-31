package ownerview

import (
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Cuejack's own items of a conversation with their cards: what each shows is
// decided here, by the same cardOf as a task's card everywhere else.

// FaceMessage is the card of words from another agent.
const FaceMessage = "message"

// Cards draws the cards of the conversations' items (service.SetCards).
type Cards struct{ Plugins *harness.Registry }

// Delegation is the card of a delegated task, its page's: a result stays its
// card while a request of the task still waits.
func (c Cards) Delegation(t service.TaskDetail) any { return PageOf(c.Plugins, t).Card }

// Notice is a notice's card and the word beside it.
func (c Cards) Notice(n service.ConversationNotice, item service.DigestItem) (any, string) {
	if card, word := noticeCard(c.Plugins, n, item); card != nil {
		return card, word
	}
	return nil, ""
}

// noticeCard is a notice's card and word, of what the notice itself says and
// never of what its task did later; nil for a kind, an outcome or a verdict
// that has no card.
func noticeCard(plugins *harness.Registry, n service.ConversationNotice, item service.DigestItem) (*TaskCard, string) {
	// The profile's initial stands in for a logo, as on the task's own card.
	f := cardFacts{harness: item.Harness, name: item.Notice.Profile, finalizer: item.Finalizer}
	card := func(word string) (*TaskCard, string) {
		c := cardOf(plugins, f)
		return &c, word
	}
	said := func(face, state, word, label string) (*TaskCard, string) {
		return &TaskCard{Face: face, State: state, Urgency: int(lookEnded), Label: label}, word
	}
	switch n.Kind {
	case task.NoticeResult, task.NoticeUpdate:
		outcome, verdict := item.Notice.Outcome, item.Notice.Verdict
		if outcome != "succeeded" && outcome != "failed" || verdict != VerdictNone && verdict != VerdictGo && verdict != VerdictNogo {
			return nil, ""
		}
		f.state, f.reported, f.verdict = task.Completed, true, verdict
		if outcome == "failed" {
			f.state = task.Failed
		}
		switch l := resultLook(verdict, outcome == "failed"); l {
		case lookOK:
			return card("Done")
		default:
			return card(looks[l].result)
		}
	case task.NoticeIdle:
		f.state, f.reason = task.InputRequired, task.ReasonNoReport
		return card("No report")
	case task.NoticeCanceled:
		f.state = task.Canceled
		return card("Canceled")
	case task.NoticeMessage:
		if m := item.Notice.Message; m != nil && m.Metadata.Schedule != nil {
			return said(FaceMessage, CardRest, "Timer", "message from a schedule")
		}
		return said(FaceMessage, CardRest, "Message", "message")
	case task.NoticeUndeliverable, task.NoticeDropped:
		if item.Notice.MessageEnd == task.MessageNotDelivered {
			return said(FaceMessage, CardRest, "Not delivered", "message, not delivered")
		}
		return said(FaceMessage, CardRest, "Not acknowledged", "message, not acknowledged")
	case task.NoticeAssigned:
		return said(FaceMessage, CardRest, "Task", "task for this agent")
	case task.NoticeApproval, task.NoticeQuestion, task.NoticeUncertain:
	default:
		return nil, ""
	}
	r := n.Request
	if r == nil {
		return nil, ""
	}
	settled, open := FaceAsk, "Needs an approval"
	f.state, f.reason, f.wait = task.InputRequired, task.ReasonApproval, r.Wait
	switch n.Kind {
	case task.NoticeQuestion:
		f.reason, settled, open = task.ReasonQuestion, FaceQuery, "Asks a question"
	case task.NoticeUncertain:
		f.reason, settled, open = task.ReasonOwnerResolution, FaceResting, "Not certain"
		if r.Wait == service.WaitUnknown {
			return nil, ""
		}
	}
	switch {
	case r.Wait == "":
		word := settledWord(*r)
		if word == "" {
			return nil, ""
		}
		return said(settled, CardEnded, word, word)
	case n.Kind == task.NoticeUncertain:
		return card(open)
	case r.Wait == service.WaitOwner:
		return card("Needs you")
	case r.Wait == service.WaitCaller:
		return card("Asks this agent")
	}
	return card(open)
}

// The words of a request that waits no more: its recorded answer, given or
// only chosen so far, else how it ended.
var (
	answerWords = map[string]string{service.RequestAllowedOnce: "Allowed once", service.RequestAllowedAlways: "Always allowed", service.RequestRejected: "Rejected",
		service.RequestAnswered: "Answered", service.RequestDeclined: "Declined", service.RequestChosen: "Answered"}
	endWords = map[string]string{service.EndAnswered: "Answered", service.EndCompleted: "Completed elsewhere", service.EndCanceled: "Canceled", service.EndWithdrawn: "Withdrawn",
		service.EndLost: "Lost", service.EndClosed: "Session closed", service.EndRefused: "Refused", service.EndResolved: "Resolved"}
)

func settledWord(r service.DigestRequest) string {
	word := answerWords[r.Choice]
	switch {
	case r.Choice == "":
		return endWords[r.End]
	case word != "" && r.By == "owner":
		return word + " by you"
	}
	return word
}
