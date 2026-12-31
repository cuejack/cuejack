package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Limit states.
const (
	// LimitActive: no model response on its key since it was seen, and its
	// reset time (a usage limit's) has not passed, or a usage limit's
	// without one UnknownReset has not, or a short limit's ShortLimit has
	// not.
	LimitActive = "active"
	// LimitMayBeLifted: its time passed, but no turn has proved it gone.
	LimitMayBeLifted = "may-be-lifted"
	// LimitCleared: a later turn on the same provider, account and model
	// got a model response.
	LimitCleared = "cleared"
)

// ShortLimit is how long a rate or capacity limit, which the harness gives
// no reset time for and which ends on its own, counts as active.
const ShortLimit = 10 * time.Minute

// UnknownReset is how long a usage limit without a reset time counts as
// active: the longest window that Claude (five_hour, seven_day, the
// per-model weekly windows) and Codex (5 h and weekly) have, so the limit's
// own window has reset by then whichever it was.
const UnknownReset = 7 * 24 * time.Hour

// UsageUntil is the end of a usage limit's activity, the one rule for its
// state, the cards' document and the screens: its reset time when the
// harness gave one, else UnknownReset after it was seen, to the whole
// second (the document's RFC 3339 form). ok is false when neither time
// parses.
func UsageUntil(resetsAt, seenAt string) (until time.Time, ok bool) {
	if at, err := time.Parse(time.RFC3339, resetsAt); err == nil {
		return at, true
	}
	seen, err := time.Parse(time.RFC3339Nano, seenAt)
	if err != nil {
		return time.Time{}, false
	}
	return seen.Add(UnknownReset).Truncate(time.Second).UTC(), true
}

// LimitView is a usage, rate or capacity limit a harness reported when it
// ended a turn. Account is the harness home the provider's
// profile names ("" for the default); Model the model in effect then ("":
// unknown). Scope account applies to every model of the account.
type LimitView struct {
	Provider  string `json:"provider,omitempty"`
	Account   string `json:"account,omitempty"`
	Model     string `json:"model,omitempty"`
	Kind      string `json:"kind"`
	Scope     string `json:"scope"`
	Name      string `json:"name,omitempty"`
	State     string `json:"state"`
	ResetsAt  string `json:"resetsAt,omitempty"`
	SeenAt    string `json:"seenAt"`
	Source    string `json:"source"`
	Detail    string `json:"detail,omitempty"`
	AttemptID string `json:"attemptId,omitempty"`
	ClearedAt string `json:"clearedAt,omitempty"`
	ClearedBy string `json:"clearedBy,omitempty"`
	// ClearedBySession is the joined session whose model response cleared
	// the limit, when no executor's did.
	ClearedBySession string `json:"clearedBySession,omitempty"`
}

// limitState is l's state at now.
func limitState(l task.ProviderLimit, now time.Time) string {
	if l.ClearedAt != "" {
		return LimitCleared
	}
	if l.Kind == task.LimitUsage {
		if until, ok := UsageUntil(l.ResetsAt, l.SeenAt); ok && !now.Before(until) {
			return LimitMayBeLifted
		}
		return LimitActive
	}
	if seen, err := time.Parse(time.RFC3339Nano, l.SeenAt); err == nil && now.Sub(seen) >= ShortLimit {
		return LimitMayBeLifted
	}
	return LimitActive
}

func wireLimit(l task.ProviderLimit, now time.Time) LimitView {
	return LimitView{Provider: l.Provider, Account: l.Account, Model: l.Model, Kind: l.Kind, Scope: l.Scope, Name: l.Name,
		State: limitState(l, now), ResetsAt: l.ResetsAt, SeenAt: l.SeenAt, Source: l.Source, Detail: l.Detail, AttemptID: l.AttemptID,
		ClearedAt: l.ClearedAt, ClearedBy: l.ClearedBy, ClearedBySession: l.ClearedBySession}
}

// providerLimits are a provider's limits not cleared, for the providers
// listing: without the provider name, the attempt or the clearing.
func (s *Service) providerLimits(ctx context.Context, provider string) ([]LimitView, error) {
	list, err := s.store.Limits(ctx, provider)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var out []LimitView
	for _, l := range list {
		if l.ClearedAt != "" {
			continue
		}
		v := wireLimit(l, now)
		v.Provider, v.AttemptID = "", ""
		out = append(out, v)
	}
	return out, nil
}

// limitWarning is the warning a delegate answers with when the new task's
// session runs on a provider, account and model with an active limit: the
// newest such limit, in short words with its time. The task is accepted all
// the same: Cuejack never refuses or moves work on a limit, which the owner
// may have lifted early. A read failure warns of nothing.
func (s *Service) limitWarning(ctx context.Context, contextID string) string {
	c, err := s.store.Context(ctx, contextID)
	if err != nil {
		return ""
	}
	p, ok := s.contextProfile(c)
	if !ok || p.Provider == "" {
		return ""
	}
	model := c.AdjustEffective["model"]
	if model == "" {
		model = p.Model
	}
	if model == "" {
		if rec, err := s.store.Catalog(ctx, p.Provider); err == nil && rec.Catalog != nil {
			var cat harness.Catalog
			if json.Unmarshal(rec.Catalog, &cat) == nil {
				model = cat.DefaultModel
			}
		}
	}
	model = s.plugins.LimitModel(p.Provider, model)
	list, err := s.store.Limits(ctx, p.Provider)
	if err != nil {
		return ""
	}
	now, account := time.Now(), p.Account(s.plugins)
	for _, l := range list {
		if l.Account != account || limitState(l, now) != LimitActive {
			continue
		}
		if l.Scope == task.ScopeModel && (model == "" || l.Model != model) {
			continue
		}
		return limitText(l)
	}
	return ""
}

// limitText says a limit in plain words, with its time.
func limitText(l task.ProviderLimit) string {
	seen := l.SeenAt
	if t, err := time.Parse(time.RFC3339Nano, l.SeenAt); err == nil {
		seen = t.UTC().Format(time.RFC3339)
	}
	what := l.Provider
	if l.Scope == task.ScopeModel && l.Model != "" {
		what += " model " + l.Model
	}
	switch l.Kind {
	case task.LimitUsage:
		if l.ResetsAt != "" {
			return what + " reported a usage limit at " + seen + ". It resets at " + l.ResetsAt + ". The task can fail before then."
		}
		return what + " reported a usage limit at " + seen + ". The reset time is not known. The task can fail."
	case task.LimitRate:
		return what + " reported a rate limit at " + seen + ". The task can fail. This usually clears in minutes."
	default:
		return what + " was at capacity at " + seen + ". The task can fail. This usually clears in minutes."
	}
}

// RekeyLimits keeps every hosted provider's limit rows under their
// plugin's model key, once when the daemon starts: rows a
// build before the key stored under another name of a model (a resolved
// id) are merged by the evidence order.
func (s *Service) RekeyLimits(ctx context.Context) error {
	for _, provider := range s.plugins.HostedNames() {
		if err := s.store.RekeyLimits(ctx, provider, func(model string) string { return s.plugins.LimitModel(provider, model) }); err != nil {
			return err
		}
	}
	return nil
}
