package service

import (
	"context"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
)

// feedbackReports bounds one tool feedback read: at most 100 reports of at
// most MaxToolFeedback items each.
const feedbackReports = 100

// FeedbackList is the tool feedback executors reported, newest first; More
// when older reports were left out.
type FeedbackList struct {
	Reports []FeedbackReport `json:"reports"`
	More    bool             `json:"more,omitempty"`
}

// FeedbackReport is one report's tool feedback with its task, what ran it
// and when it was recorded. Model, Effort and Speed are the settings in
// effect for the attempt's turn, and AdapterVersion and HarnessVersion the
// versions then, as the ledger recorded them when the turn started ("":
// unknown); the executor does not report them.
type FeedbackReport struct {
	TaskID         string                 `json:"taskId"`
	Profile        string                 `json:"profile,omitempty"`
	Provider       string                 `json:"provider,omitempty"`
	Model          string                 `json:"model,omitempty"`
	Effort         string                 `json:"effort,omitempty"`
	Speed          string                 `json:"speed,omitempty"`
	AdapterVersion string                 `json:"adapterVersion,omitempty"`
	HarnessVersion string                 `json:"harnessVersion,omitempty"`
	RecordedAt     string                 `json:"recordedAt"`
	ToolFeedback   []outputs.ToolFeedback `json:"toolFeedback"`
}

// ToolFeedback lists the tool feedback of every report recorded on or
// after since (a UTC date, YYYY-MM-DD; "" for all). Owner only.
func (s *Service) ToolFeedback(ctx context.Context, role Role, since string) (FeedbackList, error) {
	if err := require(role, Owner, "listing tool feedback"); err != nil {
		return FeedbackList{}, err
	}
	if since != "" {
		if _, err := time.Parse(time.DateOnly, since); err != nil {
			return FeedbackList{}, fail(InvalidArgument, "since must be a date: YYYY-MM-DD")
		}
	}
	list, more, err := s.store.ToolFeedback(ctx, since, feedbackReports)
	if err != nil {
		return FeedbackList{}, translate(err, messages{})
	}
	out := FeedbackList{Reports: make([]FeedbackReport, 0, len(list)), More: more}
	for _, f := range list {
		out.Reports = append(out.Reports, FeedbackReport{TaskID: f.TaskID, Profile: f.Profile, Provider: f.Provider,
			Model: f.Effective["model"], Effort: f.Effective["thought_level"], Speed: f.Effective["speed"],
			AdapterVersion: f.Adapter, HarnessVersion: f.Harness, RecordedAt: f.CreatedAt,
			ToolFeedback: f.Feedback})
	}
	return out, nil
}
