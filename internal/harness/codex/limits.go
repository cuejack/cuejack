package codex

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// codex-acp's limits and failures. Its limits come only as the prompt's RPC
// error; its other failures it streams as the turn's agent message without
// a messageId.

// TurnLimits reads a turn's limit evidence: codex-acp sends none in its
// updates.
func (Plugin) TurnLimits() harness.TurnLimits { return turnLimits{} }

type turnLimits struct{}

func (turnLimits) Update(string, json.RawMessage) (string, json.RawMessage) { return "", nil }

// Classify reads the prompt's RPC error. codex-acp 2.14.0 fails a turn that
// Codex refused for the account's quota (usageLimitExceeded and the API
// key, project and organization spend limits) with ACP's Quota exceeded
// (-32003) and the readable Codex message (AccountQuota.ts,
// QuotaExceededError); its data, when the adapter knows the pool, is
// {poolId, meterId, resetsAt}. No other code is a limit: the adapter
// types no rate or capacity limit.
//
// Scope: a pool other than the shared plan (`codex`) and `credits` is the
// requested model's own (exceededData), so the limit is that model's, named
// by Codex's message when it names one, else by the pool's limit id. A
// message that names a model is that model's limit whatever the pool.
//
// Reset: the data's resetsAt when it is after now, the time the adapter
// answered (the adapter can attach a stored pool time that has passed);
// else the message's "try again at" time when it is after now, which Codex
// prints in its own local time: zone is the adapter's, and now, in that
// zone, anchors a time given without a date. Else the reset is unknown.
func (turnLimits) Classify(code int, message string, data json.RawMessage, now time.Time, zone *time.Location) *harness.Limit {
	if code != quotaExceeded {
		return nil
	}
	var d struct {
		PoolID   string `json:"poolId"`
		ResetsAt string `json:"resetsAt"`
	}
	_ = json.Unmarshal(data, &d)
	l := &harness.Limit{Kind: harness.LimitUsage, Scope: harness.ScopeAccount, Source: "quotaExceeded"}
	if at, err := time.Parse(time.RFC3339, d.ResetsAt); err == nil && at.After(now) {
		l.ResetsAt = at.UTC().Format(time.RFC3339)
	} else if zone != nil {
		if r := resetAt(message, now.In(zone)); r != "" {
			if at, err := time.Parse(time.RFC3339, r); err == nil && at.After(now) {
				l.ResetsAt = r
			}
		}
	}
	if m := limitFor.FindStringSubmatch(message); m != nil {
		l.Scope, l.Name = harness.ScopeModel, m[1]
	} else if id := modelLimitID(d.PoolID); id != "" {
		l.Scope, l.Name = harness.ScopeModel, id
	}
	return l
}

// modelLimitID is the model limit id of a quota pool id, or "" for the
// shared plan pool, the credits pool or no pool. codex-acp names a plan
// pool by its Codex limit id (rate_limits.rs: lowercase, the shared one
// "codex") and prefixes "limit:" to an id that is "credits" or starts so
// (AccountQuota.ts planPoolId); the credits pool is "credits".
func modelLimitID(pool string) string {
	switch pool {
	case "", "codex", "credits":
		return ""
	}
	return strings.TrimPrefix(pool, "limit:")
}

// quotaExceeded is ACP's Quota exceeded error code (acp.CodeQuotaExceeded;
// the harness layer is below the ACP package, docs/architecture-map.md).
const quotaExceeded = -32003

// internalError is JSON-RPC's Internal error (acp.CodeInternalError).
const internalError = -32603

// limitFor matches Codex's model-scoped usage limit text
// (codex-rs protocol/src/error.rs, UsageLimitReachedError): "You’ve hit
// your usage limit for {limit_name}. Switch to another model now, …".
var limitFor = regexp.MustCompile(`^You’ve hit your usage limit for (.+?)\. Switch to another model`)

// retryAt finds the reset time Codex appends to a usage limit text:
// " Try again at {t}." or " or try again at {t}." (error.rs retry_suffix).
var retryAt = regexp.MustCompile(`(?i)\btry again at ([^\n]+?)\.?\s*$`)

// ordinal is the day suffix Codex writes ("Oct 9th, 2026").
var ordinal = regexp.MustCompile(`\b(\d{1,2})(st|nd|rd|th),`)

// resetAt reads the reset time from a Codex usage limit message, as UTC
// RFC 3339, or "", in now's zone, which must be the zone Codex formatted
// it in (the adapter's). Codex formats it in local time: "3:05 PM" on the
// same day, else "Oct 9th, 2026 3:05 PM" (error.rs format_retry_timestamp).
func resetAt(message string, now time.Time) string {
	m := retryAt.FindStringSubmatch(strings.TrimSpace(message))
	if m == nil {
		return ""
	}
	text := ordinal.ReplaceAllString(strings.TrimSpace(m[1]), "$1,")
	loc := now.Location()
	var t time.Time
	if c, err := time.Parse("3:04 PM", text); err == nil {
		t = time.Date(now.Year(), now.Month(), now.Day(), c.Hour(), c.Minute(), 0, 0, time.UTC)
	} else if c, err := time.Parse("Jan 2, 2006 3:04 PM", text); err == nil {
		t = c
	} else {
		return ""
	}
	at, ok := localWall(t, loc)
	if !ok {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

// localWall is the one instant whose wall clock in loc is wall's (read
// from its fields, its zone ignored). It tries every UTC offset loc uses
// within two days of that wall clock, from the zone's real transitions: a
// wall clock that a change skips (no instant) or shows more than once
// (several instants, whatever the size of the change) has no single
// instant, and the reset stays unknown rather than wrong.
func localWall(wall time.Time, loc *time.Location) (time.Time, bool) {
	y, mo, d := wall.Date()
	h, mi := wall.Hour(), wall.Minute()
	naive := time.Date(y, mo, d, h, mi, 0, 0, time.UTC)
	offsets := map[int]bool{}
	end := naive.Add(48 * time.Hour)
	for at := naive.Add(-48 * time.Hour); at.Before(end); {
		_, off := at.In(loc).Zone()
		offsets[off] = true
		_, next := at.In(loc).ZoneBounds()
		if next.IsZero() || !next.After(at) {
			break
		}
		at = next
	}
	var found []time.Time
	for off := range offsets {
		t := naive.Add(-time.Duration(off) * time.Second).In(loc)
		ty, tmo, td := t.Date()
		if ty == y && tmo == mo && td == d && t.Hour() == h && t.Minute() == mi && !slices.ContainsFunc(found, t.Equal) {
			found = append(found, t)
		}
	}
	if len(found) != 1 {
		return time.Time{}, false
	}
	return found[0], true
}

// diagnostics are the messages Codex ends a turn with on its own side
// (codex-rs protocol/src/error.rs, CodexErrorDetails), which codex-acp
// streams as the turn's agent message when it cannot report the failure in
// a typed way (CodexEventHandler.createErrorEvent: the message and "\n\n").
// A message is one of them only as a whole.
var diagnostics = map[string]bool{
	"Selected model is at capacity. Please try a different model.":                true, // ServerOverloaded
	"Flex capacity unavailable.":                                                  true, // FlexUnavailable
	"Quota exceeded. Check your plan and billing details.":                        true, // QuotaExceeded
	"We’re currently experiencing high demand, which may cause temporary errors.": true, // InternalServerError
}

// diagnosticLine matches the first line of the Codex diagnostics that end
// in a detail (error.rs): RateLimitExceeded, Stream, a retry limit reached,
// an unexpected 5xx status (UnexpectedResponseError without a user
// message) and the usage limit texts (UsageLimitReachedError).
var diagnosticLine = regexp.MustCompile(`^(rate limit exceeded: |stream disconnected before completion: |exceeded retry limit, last status: |unexpected status 5\d\d\b|You’ve hit your usage limit)`)

// StreamedError reports whether message is exactly a Codex diagnostic or
// whose first line has one's fixed start. A refusal is none
// (Refusal decides it, from the typed error).
func (Plugin) StreamedError(message string) bool {
	first, _, _ := strings.Cut(message, "\n")
	return diagnostics[message] || diagnosticLine.MatchString(first)
}

// Refusal reads the provider's policy refusal of a turn. Since codex-acp
// 2.16.0 a v1 client without the AIR session failure extension gets a
// failed Codex turn as the prompt's error -32603 with data {message: "Codex
// turn failed.", codexErrorInfo} (CodexEventHandler.ts finishPromptTurn,
// #874). A refusal is codexErrorInfo cyberPolicy, which the adapter's own
// categories name policy_denied: the one field of that exact name, a
// string; a repeated field, or one in another case, is no refusal. The
// streamed text is not read: a warning streams in the same framing
// (createWarningEvent), so its source is not known.
func (Plugin) Refusal(code int, data json.RawMessage) bool {
	if code != internalError {
		return false
	}
	info, ok := onlyString(data, "codexErrorInfo")
	return ok && info == "cyberPolicy"
}

// onlyString is the string value of key in data, a JSON object and one
// document, when key is its only field of that name in any case, spelled
// exactly, and its value is a string.
func onlyString(data json.RawMessage, key string) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", false
	}
	value, n := "", 0
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return "", false
		}
		name, _ := t.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return "", false
		}
		if !strings.EqualFold(name, key) {
			continue
		}
		if name != key || len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
			return "", false
		}
		n++
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return "", false
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", false
	}
	return value, n == 1
}

// RecognizesAgent knows codex-acp by the name its initialize answer
// declares (agentInfo.name, codex-acp CodexAcpServer.ts; recorded in
// seedtest/testdata/providers.json).
func (Plugin) RecognizesAgent(name string) bool { return name == "@agentclientprotocol/codex-acp" }
