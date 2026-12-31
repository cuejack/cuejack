package service

import (
	"cmp"
	"context"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

// MaxNoticeWait bounds one waiting notices read.
const MaxNoticeWait = time.Minute

var noticeMessages = messages{
	invalid:  "notices need an originator and at most 1000 ids to acknowledge",
	notFound: "a notice id does not belong to this originator",
}

// Notices acknowledges the previous batch (ack), then returns every pending
// notice of the originator as one digest, optionally waiting up to a minute for
// the first. The returned batch is never acknowledged by this read. SQLite is
// authoritative: re-reading catches every producer without a wake-up that
// could be lost. Each re-read is a ledger transaction, so a joined caller's
// binding (WithJoined) is checked again every time.
func (s *Service) Notices(ctx context.Context, role Role, in NoticesRequest) (Notices, error) {
	if err := require(role, Agent, "reading notices"); err != nil {
		return Notices{}, err
	}
	if in.Originator == "" {
		return Notices{}, fail(InvalidArgument, "originator is required")
	}
	if in.Wait < 0 || in.Wait > MaxNoticeWait {
		return Notices{}, fail(InvalidArgument, "wait must be between 0s and 1m")
	}
	ack := task.Refs(in.Ack)
	tools := delivery.ToolsFor(s.plugins, in.Originator)
	list, err := task.Await(ctx, s.store, reads(in.Wait), func(*task.Look) ([]task.Notice, bool, error) {
		list, err := s.store.ReadNotices(ctx, in.Originator, ack, task.ReadOptions{Fit: tools.Fit, Delivered: true})
		if err == nil && (ack != nil || len(list) > 0) {
			// Acked or read notices are delivered: a queued wake for them would
			// start a turn with nothing to hand.
			s.withdrawIfSettled(ctx, in.Originator)
		}
		ack = nil // acknowledged once, in the first read
		return list, len(list) > 0, err
	})
	if err != nil {
		return Notices{}, translate(err, noticeMessages)
	}
	out := Notices{Notices: make([]Notice, 0, len(list)), Tools: tools}
	for _, n := range list {
		out.Notices = append(out.Notices, wireNotice(n, true))
	}
	return out, nil
}

// Ack acknowledges receipt of notices. It is separate from accepting a result.
func (s *Service) Ack(ctx context.Context, role Role, in AckRequest) (map[string]int, error) {
	if err := require(role, Agent, "acknowledging notices"); err != nil {
		return nil, err
	}
	refs := task.Refs(in.IDs)
	for _, r := range in.Refs {
		refs = append(refs, task.NoticeRef{ID: r.ID, RouteVersion: r.RouteVersion, TurnID: r.TurnID, TurnRunning: r.TurnRunning})
	}
	if err := s.store.Ack(ctx, in.Originator, refs); err != nil {
		return nil, translate(err, messages{invalid: "ack needs an originator and 1 to 1000 notice ids", notFound: noticeMessages.notFound,
			conflict: "a notice's routing changed since it was read (its task was claimed); nothing was acknowledged. Read notices again"})
	}
	s.withdrawIfSettled(ctx, in.Originator)
	return map[string]int{"acknowledged": len(refs)}, nil
}

// ReportRead records that originator's own session read the report r of a
// task (task.Store.ReportRead), and withdraws the wake that only its notice
// needed, as Notices does.
func (s *Service) ReportRead(ctx context.Context, role Role, originator, taskID string, r Report) error {
	if err := require(role, Agent, "recording a read report"); err != nil {
		return err
	}
	// r.attempt is there when the agent's view hides a swarm member's attempt.
	if err := s.store.ReportRead(ctx, originator, taskID, cmp.Or(r.attempt, r.AttemptID)); err != nil {
		return translate(err, noticeMessages)
	}
	s.withdrawIfSettled(ctx, originator)
	return nil
}

// wireNotice is a notice's wire view. body includes a peer message's text;
// a poll leaves it out, since its digest text carries it.
func wireNotice(n task.Notice, body bool) Notice {
	out := Notice{ID: n.ID, Kind: n.Kind, Payload: n.Payload(), TaskID: n.TaskID, ContextID: n.ContextID, AttemptID: n.AttemptID,
		ApprovalID: n.ApprovalID, QuestionID: n.QuestionID, State: n.State, Reason: n.Reason, Outcome: n.Outcome, MessageEnd: n.MessageEnd(), CarriesReport: n.CarriesReport, Verdict: n.Verdict, Head: n.Head, HeadUnverified: n.HeadUnverified, Summary: n.Summary, Detail: n.Detail,
		RouteVersion: n.RouteVersion, CreatedAt: n.CreatedAt}
	if n.Machine == "" {
		// Another machine's request is answered there.
		out.Options = delivery.OneTimeOptions(n.Options)
		if n.Detail == "" {
			out.Form = delivery.FormFields(n.Form)
		}
	}
	if n.Message != nil {
		out.Message = wirePeerMessage(n.Kind, *n.Message, body, n.Files, !n.Sent)
	}
	out.From, out.Machine = n.From, n.Machine
	if n.From != "" {
		out.FromName = shown(n.FromName, n.From)
	}
	if n.Executor != "" {
		out.Executor, out.Profile = task.Nickname(n.Executor), n.Profile
	}
	out.ScheduleID, out.ScheduleName = n.ScheduleID, n.ScheduleName
	if body {
		if n.Kind != task.NoticeDropped { // its detail has the text, bounded
			out.Text = n.Text
		}
		out.Findings, out.InTask = delivery.FindingLines(n.Findings), delivery.InTask(n.ReportParts)
	}
	if n.Message == nil {
		out.Files = wireFileList(n.Files, !n.Sent)
	}
	return out
}
