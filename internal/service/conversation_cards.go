package service

import (
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

// The typed form of Cuejack's own items in a conversation: the notices of a
// digest it delivered, from the one digest read (digestItems), and the calls
// that other agents see, each with its card (CardDrawer). A reader reads
// nothing out of a line. The card is there before anything is measured, so the
// bounds of a digest and of a page are of what is sent.

// CardDrawer gives the cards of a conversation's items (ownerview.Cards): the
// value as it is sent, nil for no card.
type CardDrawer interface {
	Delegation(TaskDetail) any
	Notice(ConversationNotice, DigestItem) (card any, word string)
}

// SetCards sets who draws the conversations' cards; without it they have none.
func (s *Service) SetCards(d CardDrawer) { s.cards = d }

// convCallTextBytes is how much of a text that a call sent goes with it.
const convCallTextBytes = 600

// ConversationNotices are the notices of one digest, oldest first, within
// DigestViewBytes as every digest read. Omitted counts those that are not
// shown: the oldest beyond the bound, and those that the ledger deleted with
// their table. A field that is not marked optional is always sent.
type ConversationNotices struct {
	DigestID string               `json:"digestId"`
	Items    []ConversationNotice `json:"items"`
	Omitted  int                  `json:"omitted"`
}

// ConversationNotice is one notice: who it is about or from, what it says
// and, for a report, its figures. Line says it in one plain sentence, for a
// reader that does not know its kind and for a notice that the ledger cannot
// give back, which has nothing else.
type ConversationNotice struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Line    string `json:"line"`
	TaskID  string `json:"taskId,omitempty"`
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"`
	Title   string `json:"title"`
	// Text is a message's whole text, bounded as a user item's, else the summary
	// as the digest gave it. Cut counts the bytes left out of a message.
	Text string `json:"text"`
	Cut  int    `json:"cut"`
	At   string `json:"at,omitempty"`
	// Findings counts a review's findings by severity, the gravest first.
	Findings []SeverityCount `json:"findings"`
	Commits  int             `json:"commits"`
	// Seconds is the time from the task to its report.
	Seconds int64 `json:"seconds"`
	// RequestID is the approval, the question or, for uncertain work, the task
	// that the owner or the caller answers; Request says how it stands.
	RequestID string         `json:"requestId,omitempty"`
	Request   *DigestRequest `json:"request,omitempty"`
	// Card is the notice's, Word how it stands; without a card Line is all there
	// is to show.
	Card any    `json:"card,omitempty"`
	Word string `json:"word"`
}

// SeverityCount is how many findings have one severity.
type SeverityCount struct {
	Severity string `json:"severity"`
	Count    int    `json:"count"`
}

// ConversationCall is a call that gives another agent work or words: Do is the
// Cuejack tool (delegate, send or message), Name the agent, Text the start of
// what was said. TaskID and Card are a delegation's, on this machine only.
type ConversationCall struct {
	Do     string `json:"do"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	TaskID string `json:"taskId,omitempty"`
	Text   string `json:"text"`
	Card   any    `json:"card,omitempty"`
}

// digest reads the notices of digest id of the session's originator; ok is
// false for another originator's digest and one with nothing to show.
func (e *events) digest(id string) (_ *ConversationNotices, ok bool, _ error) {
	d, entries, err := e.s.store.DigestEntries(e.ctx, id)
	if err != nil {
		return nil, false, err
	}
	if d.Originator != e.originator || len(entries) == 0 {
		return nil, false, nil
	}
	out := &ConversationNotices{DigestID: d.ID, Omitted: d.Removed}
	for i, item := range e.s.digestItems(e.ctx, entries) {
		out.Items = append(out.Items, e.conversationNotice(entries[i], item))
	}
	fitNotices(out)
	return out, true, nil
}

// fitNotices makes out fit DigestViewBytes as EncodeJSON writes it: the oldest
// notices go first. A digest's text had the same bound, so few reach it.
func fitNotices(out *ConversationNotices) {
	for itemSize(out) > DigestViewBytes && len(out.Items) > 1 {
		out.Items = out.Items[1:]
		out.Omitted++
	}
	// One notice alone can be over: its text gives way.
	for n := &out.Items[0]; itemSize(out) > DigestViewBytes && n.Text != ""; {
		kept := host.Clip(n.Text, len(n.Text)/2)
		n.Cut += len(n.Text) - len(kept)
		n.Text = kept
	}
}

// conversationNotice is entry with its digest item as a conversation has it.
func (e *events) conversationNotice(entry task.DigestEntry, item DigestItem) ConversationNotice {
	if entry.Notice == nil || item.Evidence == EvidenceUnreadable {
		return ConversationNotice{ID: entry.NoticeID, Line: "A Cuejack notice that cannot be read", Findings: []SeverityCount{}}
	}
	n, w := *entry.Notice, item.Notice
	out := ConversationNotice{ID: n.ID, Kind: n.Kind, Line: host.OneLine(noticeEvent(n, e.taskName), convSummaryLimit), TaskID: n.LocalTaskID, Machine: label(n.Machine), At: n.CreatedAt, Findings: []SeverityCount{}}
	if item.Evidence != EvidenceVisible {
		return out
	}
	out.Name, out.Request = label(w.Executor), item.Request
	text := firstOf(delivery.Summary(n.Summary), n.Detail)
	if !n.Partial { // a report in parts may lack some
		out.Findings = severities(n.Findings)
	}
	if t := item.Task; t != nil {
		out.Name, out.Title = firstOf(out.Name, label(t.Executor)), host.OneLine(t.Title, convSummaryLimit)
		if r := t.Report; r != nil {
			out.Commits, out.Seconds = r.CommitCount, secondsBetween(t.CreatedAt, r.CreatedAt)
		}
	}
	switch n.Kind {
	case task.NoticeMessage, task.NoticeUndeliverable:
		if m := n.Message; m != nil {
			who := string(shown(m.FromName, m.From))
			if n.Kind == task.NoticeUndeliverable {
				who = string(shown(m.ToName, m.To))
			}
			out.Name = label(who)
			text, out.Cut = joinText("", 0, strings.TrimSpace(m.Body), 0, convTextLimit)
		}
	case task.NoticeDropped:
		out.Title = "" // the task is not what was not delivered
		if n.Text != "" {
			text, out.Cut = joinText("", 0, strings.TrimSpace(n.Text), 0, convTextLimit)
		}
	case task.NoticeAssigned:
		out.Name, text = label(string(shown(n.FromName, n.From))), n.Text
	case task.NoticeApproval:
		out.RequestID = n.ApprovalID
	case task.NoticeQuestion:
		out.RequestID = n.QuestionID
	case task.NoticeUncertain:
		out.RequestID = n.LocalTaskID
	}
	out.Name = firstOf(out.Name, label(n.Profile))
	out.Text = strings.TrimSpace(text)
	if e.s.cards != nil {
		out.Card, out.Word = e.s.cards.Notice(out, item)
	}
	return out
}

// severities counts findings by severity, the gravest first (P1 before P2).
func severities(findings []outputs.Finding) []SeverityCount {
	out := []SeverityCount{}
	for _, f := range findings {
		severity := f.Severity
		i, ok := slices.BinarySearchFunc(out, severity, func(c SeverityCount, s string) int { return strings.Compare(c.Severity, s) })
		if !ok {
			out = slices.Insert(out, i, SeverityCount{Severity: severity})
		}
		out[i].Count++
	}
	return out
}

func secondsBetween(from, to string) int64 {
	a, err := time.Parse(time.RFC3339Nano, from)
	b, err2 := time.Parse(time.RFC3339Nano, to)
	if err != nil || err2 != nil || b.Before(a) {
		return 0
	}
	return int64(b.Sub(a) / time.Second)
}
