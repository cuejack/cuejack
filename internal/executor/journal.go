package executor

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// observe converts one host journal record into what the ledger imports. The
// journal's JSON field names are the host's durable on-disk contract. A
// record's timeline line and transcript entry are the host's own
// (host.TimelineLine, host.TranscriptEntry). Records the ledger has no use
// for return ok false.
func observe(plugins *harness.Registry, r host.Record) (o task.Observation, ok bool, err error) {
	o = task.Observation{Seq: r.Seq, Turn: r.Turn, At: r.At}
	var hasLine bool
	if o.Line, hasLine, err = host.TimelineLine(r); err != nil {
		return o, false, err
	}
	if hasLine {
		e, _, err := host.TranscriptEntry(r)
		if err != nil {
			return o, false, err
		}
		if o.Entry, err = host.EncodeEntry(e); err != nil {
			return o, false, err
		}
	}
	decode := func(v any) error {
		if err := json.Unmarshal(r.Data, v); err != nil {
			return fmt.Errorf("journal seq %d (%s): %w", r.Seq, r.Type, err)
		}
		return nil
	}
	var ids struct {
		TaskID     string `json:"taskId"`
		AttemptID  string `json:"attemptId"`
		ApprovalID string `json:"approvalId"`
		QuestionID string `json:"questionId"`
	}
	switch r.Type {
	case host.RecPromptIntent, host.RecPromptCancelled, host.RecIdle, host.RecApprovalRequested, host.RecApprovalDecided,
		host.RecApprovalWithdrawn, host.RecApprovalLost, host.RecSettingsAdjusted:
		if err := decode(&ids); err != nil {
			return o, false, err
		}
	}
	switch r.Type {
	case host.RecPromptIntent:
		o.Kind, o.AttemptID = task.ObsPrompt, ids.AttemptID
	case host.RecPromptCancelled:
		o.Kind, o.AttemptID = task.ObsPromptCancelled, ids.AttemptID
	case host.RecActivity:
		if o.Plan, err = host.ActivityPlan(r); err != nil {
			return o, false, err
		}
		var v struct {
			Kind  string          `json:"kind"`
			Title *string         `json:"title"`
			Raw   json.RawMessage `json:"raw"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		if v.Kind == "session_info_update" {
			if v.Title == nil && len(v.Raw) > 0 { // journals written before the title field
				var title struct {
					Title *string `json:"title"`
				}
				if err := json.Unmarshal(v.Raw, &title); err != nil {
					return o, false, err
				}
				v.Title = title.Title
			}
			if v.Title == nil {
				return o, false, nil
			}
			o.Kind, o.AutoName = task.ObsName, v.Title
			return o, true, nil
		}
		if !hasLine {
			return o, false, nil
		}
		o.Kind = task.ObsActivity
		if o.Plan != nil {
			o.Kind = task.ObsNote
		}
	case host.RecSettingsAdjusted, host.RecSettingsApplied:
		// The adapter's answers carry what it now offers (a model change
		// changes the thought levels), which adjust checks against.
		var v struct {
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		if len(v.ConfigOptions) > 0 {
			o.Config = map[string]json.RawMessage{"configOptions": v.ConfigOptions}
		}
		if r.Type == host.RecSettingsApplied {
			// A setup's settings: the first one becomes the context's
			// launch (requested vs effective), from the host's report only.
			var l struct {
				Before     map[string]string            `json:"before"`
				Applied    map[string]string            `json:"applied"`
				Targets    map[string]string            `json:"targets"`
				Cleared    map[string]string            `json:"cleared"`
				Origins    map[string]task.TargetOrigin `json:"origins"`
				Unverified []string                     `json:"unverified"`
				Unmet      []string                     `json:"unmet"`
				Error      string                       `json:"error"`
			}
			if err := decode(&l); err != nil {
				return o, false, err
			}
			o.Kind = task.ObsConfig
			o.Launch = &task.ObservedLaunch{Before: l.Before, Applied: l.Applied, Targets: l.Targets, Cleared: l.Cleared, Unverified: l.Unverified,
				Unmet: l.Unmet, Error: l.Error}
			if l.Error == "" {
				o.Settings = &task.ObservedSettings{Effective: l.Applied, Unverified: l.Unverified, ModelName: modelName(v.ConfigOptions, l.Applied),
					Origins: heldOrigins(l.Targets, l.Origins, l.Applied), OriginsStated: true}
			}
			break
		}
		// A next-turn adjustment leaves what the adapter reports in effect,
		// also after a failure; only a success applies its revision.
		var adj struct {
			Revision   int64                        `json:"revision"`
			Effective  map[string]string            `json:"effective"`
			Unverified []string                     `json:"unverified"`
			Cleared    map[string]string            `json:"cleared"`
			Targets    map[string]string            `json:"targets"`
			Origins    map[string]task.TargetOrigin `json:"origins"`
			Before     map[string]string            `json:"before"`
			Requested  map[string]string            `json:"requested"`
			Error      string                       `json:"error"`
		}
		if err := decode(&adj); err != nil {
			return o, false, err
		}
		if adj.Effective != nil {
			o.Settings = &task.ObservedSettings{Effective: adj.Effective, Unverified: adj.Unverified, ModelName: modelName(v.ConfigOptions, adj.Effective)}
			if adj.Error == "" {
				// The cleared speed is durable here, before the turn's
				// prompt intent records the revision's override.
				o.Settings.Revision, o.Settings.Cleared = adj.Revision, adj.Cleared
				o.Settings.Before, o.Settings.Requested = adj.Before, adj.Requested
				o.Settings.Origins, o.Settings.OriginsStated = heldOrigins(adj.Targets, adj.Origins, adj.Effective), true
			}
		}
		o.Kind, o.AttemptID = task.ObsNote, ids.AttemptID
	case host.RecSettingsChanged:
		var v struct {
			Changed       map[string]string `json:"changed"`
			Settings      map[string]string `json:"settings"`
			Unverified    []string          `json:"unverified"`
			ConfigOptions json.RawMessage   `json:"configOptions"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		// On the timeline of the turn it came in, if any.
		o.Kind = task.ObsNote
		if r.Turn == 0 {
			o.Kind = task.ObsConfig
		}
		if len(v.ConfigOptions) > 0 {
			o.Config = map[string]json.RawMessage{"configOptions": v.ConfigOptions}
		}
		o.Settings = &task.ObservedSettings{Effective: v.Settings, Unverified: v.Unverified, ByHarness: slices.Sorted(maps.Keys(v.Changed)),
			ModelName: modelName(v.ConfigOptions, v.Settings)}
	case host.RecSessionCreated, host.RecSessionLoaded:
		var v map[string]json.RawMessage
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.Line, o.HarnessSession = task.ObsConfig, "", true
		o.Config = map[string]json.RawMessage{"configOptions": v["configOptions"], "modes": v["modes"]}
		// What this adapter start applied of the owner's leave-out list. A
		// record from before it keeps the last one.
		if lo := v["leftOut"]; len(lo) > 0 {
			var typed harness.LeftOut
			if err := json.Unmarshal(lo, &typed); err != nil {
				return o, false, err
			}
			o.Config["leftOut"], _ = json.Marshal(typed)
		}
	case host.RecApprovalRequested:
		var v struct {
			ToolCall json.RawMessage `json:"toolCall"`
			Options  json.RawMessage `json:"options"`
			Request  json.RawMessage `json:"request"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind = task.ObsApproval
		o.Approval = &task.ObservedApproval{HostID: ids.ApprovalID, ToolCall: v.ToolCall, Options: v.Options, Request: v.Request}
	case host.RecApprovalDecided:
		var v struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
			By       string `json:"by"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind = task.ObsApprovalDecided
		o.Approval = &task.ObservedApproval{HostID: ids.ApprovalID, Outcome: v.Outcome, OptionID: v.OptionID, By: v.By}
	case host.RecApprovalWithdrawn, host.RecApprovalLost:
		o.Kind = map[string]string{host.RecApprovalWithdrawn: task.ObsApprovalWithdrawn, host.RecApprovalLost: task.ObsApprovalLost}[r.Type]
		o.Approval = &task.ObservedApproval{HostID: ids.ApprovalID}
	case host.RecQuestionRequested, host.RecQuestionRefused, host.RecQuestionAnswered, host.RecQuestionWithdrawn, host.RecQuestionCompleted,
		host.RecQuestionLost:
		var v struct {
			QuestionID  string          `json:"questionId"`
			Mode        string          `json:"mode"`
			Message     string          `json:"message"`
			URL         string          `json:"url"`
			Secret      []string        `json:"secret"`
			OutsideTurn bool            `json:"outsideTurn"`
			Request     json.RawMessage `json:"request"`
			Reason      string          `json:"reason"`
			Action      string          `json:"action"`
			By          string          `json:"by"`
			AfterMillis int64           `json:"afterMillis"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind = map[string]string{host.RecQuestionRequested: task.ObsQuestion, host.RecQuestionRefused: task.ObsQuestionRefused,
			host.RecQuestionAnswered: task.ObsQuestionAnswered, host.RecQuestionWithdrawn: task.ObsQuestionWithdrawn,
			host.RecQuestionCompleted: task.ObsQuestionCompleted, host.RecQuestionLost: task.ObsQuestionLost}[r.Type]
		o.Question = &task.ObservedQuestion{HostID: v.QuestionID, Mode: v.Mode, Message: v.Message, URL: v.URL, Request: v.Request, Secret: v.Secret,
			OutsideTurn: v.OutsideTurn, Action: v.Action, By: v.By, Reason: v.Reason, AfterMillis: v.AfterMillis}
		if r.Type == host.RecQuestionRefused {
			o.Question.Refusal = v.Reason
		} else if r.Type == host.RecQuestionRequested {
			o.Question.Summary = questionSummary(v.Mode, v.Message, v.Request)
		}
	case host.RecCancelRequested:
		o.Kind = task.ObsCancel
	case host.RecTurnEnd:
		var v struct {
			StopReason  string         `json:"stopReason"`
			Error       string         `json:"error"`
			Limit       *harness.Limit `json:"limit"`
			RespondedAt string         `json:"respondedAt"`
			Provider    string         `json:"provider"`
			Account     string         `json:"account"`
			Model       string         `json:"model"`
			Home        string         `json:"home"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.StopReason, o.Error = task.ObsTurnEnd, v.StopReason, v.Error
		if o.Usage, err = tokenUsage(plugins, r.Data); err != nil {
			return o, false, fmt.Errorf("journal seq %d (%s): %w", r.Seq, r.Type, err)
		}
		if v.Provider != "" && (v.Limit != nil || v.RespondedAt != "") {
			model := plugins.LimitModel(v.Provider, v.Model)
			l := task.ObservedLimit{Provider: v.Provider, Account: v.Account, Model: model, Home: v.Home, RespondedAt: v.RespondedAt}
			if v.Limit != nil {
				l.Kind, l.Scope, l.Name, l.ResetsAt, l.Source, l.Detail = v.Limit.Kind, v.Limit.Scope, v.Limit.Name, v.Limit.ResetsAt, v.Limit.Source, v.Limit.Detail
				l.ObservedAt = v.Limit.ObservedAt
			}
			o.Limit = &l
		}
	case host.RecStopEvidence:
		o.Kind = task.ObsStopEvidence
	case host.RecIdle:
		var v struct {
			Background        []json.RawMessage `json:"background"`
			BackgroundUnknown string            `json:"backgroundUnknown"`
			HarnessError      string            `json:"harnessError"`
			Refused           bool              `json:"refused"`
			ToolsFailed       int               `json:"toolsFailed"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.AttemptID, o.Background, o.HarnessError = task.ObsIdle, ids.AttemptID, len(v.Background), v.HarnessError
		o.ToolsFailed, o.Refused = v.ToolsFailed, v.Refused
		o.BackgroundUnknown = v.BackgroundUnknown != ""
	case host.RecReport:
		var v struct {
			AttemptID string      `json:"attemptId"`
			Late      bool        `json:"late"`
			Report    host.Report `json:"report"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		rep := v.Report
		o.Kind, o.AttemptID = task.ObsReport, v.AttemptID
		o.Report = &task.ObservedReport{Outcome: rep.Outcome, Summary: rep.Summary, Branch: rep.Branch, Commits: rep.Commits,
			Checks: rep.Checks, Questions: rep.Questions, Late: v.Late, Outputs: rep.Typed, Files: spooledFiles(rep.Files)}
	case host.RecReportProcesses:
		var v struct {
			AttemptID  string            `json:"attemptId"`
			Background []json.RawMessage `json:"background"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.AttemptID, o.Background = task.ObsReportProcesses, v.AttemptID, len(v.Background)
	case host.RecWakes:
		// The whole state of the session's own background work
		// (host-wakes.md); the ledger decides what it means.
		var v task.ObservedWakes
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.Wakes = task.ObsWakes, &v
	case host.RecSend:
		var v struct {
			AttemptID string          `json:"attemptId"`
			Ask       bool            `json:"ask,omitempty"`
			SendID    string          `json:"sendId"`
			To        string          `json:"to"`
			Text      string          `json:"text"`
			Files     []files.Spooled `json:"files"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.AttemptID = task.ObsSend, v.AttemptID
		o.Send = &task.ObservedSend{Ask: v.Ask, SendID: v.SendID, To: v.To, Text: v.Text, Files: spooledFiles(v.Files)}
	case host.RecSteerResult:
		var v struct {
			AttemptID string `json:"attemptId"`
			MessageID string `json:"messageId"`
			Outcome   string `json:"outcome"`
			Reason    string `json:"reason"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.AttemptID = task.ObsSteer, v.AttemptID
		o.Steer = &task.ObservedSteer{MessageID: v.MessageID, Outcome: v.Outcome, Reason: v.Reason}
	case host.RecFollowUpShown:
		var v struct {
			AttemptID  string   `json:"attemptId"`
			MessageIDs []string `json:"messageIds"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.AttemptID, o.FollowUps = task.ObsFollowUpShown, v.AttemptID, v.MessageIDs
	case host.RecSteerIntent, host.RecSteerOverdue, host.RecFollowUpHeld:
		var v struct {
			AttemptID string `json:"attemptId"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.AttemptID = task.ObsNote, v.AttemptID
	case host.RecRecovery:
		var v struct {
			Verdict string `json:"verdict"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.Verdict = task.ObsRecovery, v.Verdict
	case host.RecResolved:
		var v struct {
			Basis string `json:"basis"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		o.Kind, o.Basis = task.ObsResolved, v.Basis
	case host.RecClosed:
		o.Kind = task.ObsClosed
	case host.RecSleepStoppedWork:
		o.Kind = task.ObsSleepStopped
	case host.RecSessionDeleted, host.RecSessionKept:
		var v host.SessionCleanup
		if err := decode(&v); err != nil {
			return o, false, err
		}
		// The state comes from the record's type and typed reason; the
		// detail is display text.
		o.Kind, o.Cleanup, o.Error, o.AutoTry, o.HarnessSession = task.ObsCleanup, task.CleanupKept, v.Reason, v.AutoTry(), v.SessionID != ""
		switch {
		case r.Type == host.RecSessionDeleted:
			o.Cleanup, o.Error = task.CleanupDeleted, v.Note
		case v.Waits():
			o.Cleanup = task.CleanupPending
		}
		if v.Error != "" {
			o.Error += ": " + v.Error
		}
	case host.RecAdapterReady:
		var v struct {
			Capabilities json.RawMessage `json:"capabilities"`
		}
		if err := decode(&v); err != nil {
			return o, false, err
		}
		if len(v.Capabilities) == 0 {
			return o, false, nil
		}
		o.Kind, o.Capabilities = task.ObsCapabilities, v.Capabilities
	default:
		return o, false, nil
	}
	return o, true, nil
}

// modelName is the display name the session's own config options (a
// record's configOptions) gave the model in effect when the host reported
// it, such as "Opus 5.5" for the alias "opus": what the alias meant then,
// which a later adapter may change. "" when the record lists no options or
// the model option does not name the value.
func modelName(configOptions json.RawMessage, effective map[string]string) string {
	model := effective["model"]
	if model == "" || len(configOptions) == 0 {
		return ""
	}
	var options []acp.ConfigOption
	if json.Unmarshal(configOptions, &options) != nil {
		return ""
	}
	for _, opt := range options {
		if opt.Category == "model" {
			return opt.ChoiceName(model)
		}
	}
	return ""
}

// turnUsage is the rate limits a turn's end journaled for the usage table.
type turnUsage struct {
	provider, account string
	limits            json.RawMessage
	at                time.Time
}

// usageOf reads the rate limits of a turn_end record, if it has any with
// its provider and a time.
func usageOf(r host.Record) (turnUsage, bool) {
	if r.Type != host.RecTurnEnd {
		return turnUsage{}, false
	}
	var v struct {
		RateLimits   json.RawMessage `json:"rateLimits"`
		RateLimitsAt string          `json:"rateLimitsAt"`
		Provider     string          `json:"provider"`
		Account      string          `json:"account"`
	}
	if json.Unmarshal(r.Data, &v) != nil || v.Provider == "" || len(v.RateLimits) == 0 {
		return turnUsage{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, v.RateLimitsAt)
	if err != nil {
		return turnUsage{}, false
	}
	return turnUsage{v.Provider, v.Account, v.RateLimits, at}, true
}

// heldOrigins are the origins of the targets a settings record leaves in
// effect.
func heldOrigins(targets map[string]string, origins map[string]task.TargetOrigin, effective map[string]string) map[string]task.TargetOrigin {
	out := map[string]task.TargetOrigin{}
	for k, v := range targets {
		if effective[k] == v {
			out[k] = origins[k]
		}
	}
	return out
}
