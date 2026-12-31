package claude

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// The Claude adapter's limits: its prompt's RPC error (errorKind, the SDK's
// usage limit texts, and since 0.107.0 the turn's latest rate limit event) and
// the rate limit events its usage updates carry.

// TurnLimits reads a turn's limit evidence.
func (Plugin) TurnLimits() harness.TurnLimits { return &turnLimits{} }

// turnLimits holds the rate limit event the turn's usage updates carried
// last.
type turnLimits struct {
	event *rateLimitInfo
}

// rateLimitInfo is the part of the Claude Agent SDK's rate_limit_info that
// the Claude adapter forwards in a usage_update's _meta["_claude/rateLimit"]
// (claude-agent-acp 0.90.0, acp-agent.js rate_limit_event), and since
// 0.107.0 also in the rateLimit member of a rate_limit failure's RPC error
// data (result-end.js turnErrorData). A member is nil when the event does
// not have it: absent or null (partial evidence keeps what it saw).
type rateLimitInfo struct {
	Status        *string  `json:"status"`
	ResetsAt      *float64 `json:"resetsAt"`
	RateLimitType *string  `json:"rateLimitType"`
}

// decodeRateLimit is the one reader of the Claude adapter's rate limit
// info, wherever it comes: the members the event has, or nil when raw is
// absent, null, not an object or has a member of a wrong non-null type.
// Unknown members are ignored.
func decodeRateLimit(raw json.RawMessage) *rateLimitInfo {
	var info *rateLimitInfo
	if json.Unmarshal(raw, &info) != nil {
		return nil
	}
	return info
}

// rejected reports whether the event has the status "rejected".
func (r *rateLimitInfo) rejected() bool {
	return r != nil && r.Status != nil && *r.Status == "rejected"
}

// Update reads a usage update's rate limit event: one with a status is the
// turn's latest event; one without is no event and keeps the last. Either
// is returned under its window, as sent, for the usage table.
func (t *turnLimits) Update(kind string, update json.RawMessage) (string, json.RawMessage) {
	if kind != "usage_update" {
		return "", nil
	}
	var v struct {
		Meta struct {
			RateLimit json.RawMessage `json:"_claude/rateLimit"`
		} `json:"_meta"`
	}
	if json.Unmarshal(update, &v) != nil {
		return "", nil
	}
	info := decodeRateLimit(v.Meta.RateLimit)
	if info == nil {
		return "", nil
	}
	if info.Status != nil {
		t.event = info
	}
	if info.RateLimitType == nil {
		return "", nil
	}
	return *info.RateLimitType, v.Meta.RateLimit
}

// Classify reads the prompt's RPC error: its errorKind (rate_limit,
// overloaded, billing_error), a rate_limit whose message starts as one of
// the SDK's usage limit texts being a usage limit, and such a message
// without an errorKind too; a rejected rate limit event in the turn makes
// a rate or usage error a usage limit and gives its reset time and window.
// The event is the error data's rateLimit (the adapter's latest event of
// the turn, so never older than the usage updates' one, and the only one
// of a turn refused before its first usage update) over the last one the
// usage updates carried, member by member (latestRateLimit).
func (t *turnLimits) Classify(_ int, message string, data json.RawMessage, _ time.Time, _ *time.Location) *harness.Limit {
	var d struct {
		ErrorKind string          `json:"errorKind"`
		RateLimit json.RawMessage `json:"rateLimit"`
	}
	_ = json.Unmarshal(data, &d)
	rl := latestRateLimit(decodeRateLimit(d.RateLimit), t.event)
	var l *harness.Limit
	switch {
	case d.ErrorKind != "":
		l = limitOfKind(d.ErrorKind, message)
	case usageText(message):
		// The Claude adapter sends no errorKind for a usage limit message
		// that carries no API error (acp-agent.js
		// lastAssistantWasUsageLimit); its text is the SDK's, in the RPC
		// error, not the agent's.
		l = &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "text"}
	}
	if l != nil && l.Kind != harness.LimitCapacity && rl.rejected() {
		l.Kind, l.Source = harness.LimitUsage, "rateLimitEvent"
		if rl.ResetsAt != nil && *rl.ResetsAt > 0 {
			l.ResetsAt = time.Unix(int64(*rl.ResetsAt), 0).UTC().Format(time.RFC3339)
		}
		if w := rl.RateLimitType; w != nil && *w != "" {
			l.Name = *w
			if *w == "seven_day_opus" || *w == "seven_day_sonnet" {
				l.Scope = harness.ScopeModel
			}
		}
	}
	return l
}

// latestRateLimit is the turn's rate limit event from the error's event e (the
// adapter's latest of the turn) and the one the turn's usage updates carried
// last, o. An e without a status is no event: o stands. Else e gives each
// member it has, and a window or reset it lacks comes from o only when o is the
// same refusal (sameRefusal); when a member differs e stands alone, so a limit
// never shows another window's reset.
func latestRateLimit(e, o *rateLimitInfo) *rateLimitInfo {
	if e == nil || e.Status == nil {
		return o
	}
	if !sameRefusal(e, o) {
		return e
	}
	m := *e
	if m.ResetsAt == nil {
		m.ResetsAt = o.ResetsAt
	}
	if m.RateLimitType == nil {
		m.RateLimitType = o.RateLimitType
	}
	return &m
}

// sameRefusal reports whether e, the turn's latest event, is o with
// fewer members: the same status, and no member present in both that
// differs. Nothing else need be present in both.
func sameRefusal(e, o *rateLimitInfo) bool {
	if o == nil || o.Status == nil || *e.Status != *o.Status {
		return false
	}
	if e.RateLimitType != nil && o.RateLimitType != nil && *e.RateLimitType != *o.RateLimitType {
		return false
	}
	return e.ResetsAt == nil || o.ResetsAt == nil || *e.ResetsAt == *o.ResetsAt
}

// usageTexts are the starts of the Claude Agent SDK's usage limit
// messages, verbatim (USAGE_LIMIT_ERROR_PREFIXES, SDK 0.3.296 sdk.d.ts),
// which the Claude adapter puts in its RPC error after "Internal error: ".
var usageTexts = []string{"You've hit your", "You've reached your", "You're out of usage credits",
	"Your org is out of usage · add funds to continue", "Your org is out of usage · contact your admin",
	"Your seat type doesn't include usage credits", "Your seat type doesn't include usage",
	"Your usage allocation has been disabled by your admin", "Your group's usage limit is set to $0", "Fable 5 requires usage credits",
	"You're out of extra usage", "Your seat type doesn't include extra usage"}

// usageText reports whether an RPC error message of the Claude adapter
// starts as one of the SDK's usage limit texts.
func usageText(message string) bool {
	text := strings.TrimSpace(strings.TrimPrefix(message, "Internal error:"))
	text = strings.ReplaceAll(text, "’", "'")
	for _, p := range usageTexts {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// limitOfKind maps the Claude adapter's errorKind (the SDK's
// SDKAssistantMessageError) and RPC message to a Limit, or nil.
func limitOfKind(kind, message string) *harness.Limit {
	switch kind {
	case "rate_limit":
		if usageText(message) {
			return &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "errorKind"}
		}
		return &harness.Limit{Kind: harness.LimitRate, Scope: harness.ScopeAccount, Source: "errorKind"}
	case "billing_error":
		return &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "errorKind"}
	case "overloaded":
		return &harness.Limit{Kind: harness.LimitCapacity, Scope: harness.ScopeModel, Source: "errorKind"}
	}
	return nil
}

// RecognizesAgent knows the Claude adapter by the name its initialize answer
// declares (agentInfo.name; recorded in seedtest/testdata/providers.json).
func (Plugin) RecognizesAgent(name string) bool {
	return name == "@agentclientprotocol/claude-agent-acp"
}
