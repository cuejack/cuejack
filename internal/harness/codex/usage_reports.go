package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.UsageHook = Plugin{}

// Token usage of a joined Codex session: the PostModelRequest hook gives one
// delta per model request, for the root thread and for a spawned agent's
// thread (agent_id set; session_id stays the root's). The hook command
// forwards an item of the event's own fields, renamed nowhere; this file's
// projection keeps them and its decoder maps them into the neutral item.

// ReportProjectionID is the projection and decoder id of the hook's items.
const ReportProjectionID = "codex-hook.1"

// HookIntegration names the integration that forwards the items.
const HookIntegration = "cuejack-codex-hook"

// Paths of a forwarded item. The counts keep Codex's TokenUsage names.
const (
	hookNonce      = "nonce"
	hookTurn       = "turn_id"
	hookAgent      = "agent_id"
	hookModel      = "model"
	hookAt         = "at"
	hookInput      = "token_usage.input_tokens"
	hookCached     = "token_usage.cached_input_tokens"
	hookCacheWrite = "token_usage.cache_write_input_tokens"
	hookOutput     = "token_usage.output_tokens"
	hookReasoning  = "token_usage.reasoning_output_tokens"
)

func (Plugin) ReportProjection() harness.UsageProjection {
	p := harness.UsageProjection{ID: ReportProjectionID}
	for _, path := range []string{hookNonce, hookTurn, hookAgent, hookModel, hookAt} {
		p.Paths = append(p.Paths, harness.UsagePath{Path: path, Type: harness.SlotString})
	}
	for _, path := range []string{hookInput, hookCached, hookCacheWrite, hookOutput, hookReasoning} {
		p.Paths = append(p.Paths, harness.UsagePath{Path: path, Type: harness.SlotNumber})
	}
	return p
}

// ReportDeclares: every kind, per model; the thread-name side thread reaches
// no hook, so side calls are not counted; a compaction's request adds to
// Codex's thread total but runs no PostModelRequest hook (the hooks run only
// from the sampling loop of a turn: refs codex-rs core/src/session/turn.rs,
// run_model_request_hooks; core/src/compact.rs, update_token_usage_info), so
// compactions are not counted; the total is as observed (a handler run is an
// observation, not a request).
func (Plugin) ReportDeclares() harness.UsageDeclaration {
	return harness.UsageDeclaration{
		Projection: ReportProjectionID,
		Kinds:      harness.TokenKinds[:],
		PerModel:   true,
		NotCounted: []string{harness.NotCountedSideCalls, harness.NotCountedCompactions},
		AsObserved: true,
	}
}

// DecodeUsageReport reads one forwarded item. Codex's input_tokens includes
// both cache counts, so the neutral input is input_tokens -
// cached_input_tokens - cache_write_input_tokens. A count is reported only
// when it is a whole number, 0 or more. When the cache counts present sum to
// more than input_tokens, input and both caches are unreadable; when
// reasoning is more than output, both are unreadable. The key is the handler
// run's nonce: an item names an observation, not a request (the hook has no
// request id).
func (Plugin) DecodeUsageReport(env harness.ReportEnvelope, kept []harness.UsageValue) (harness.UsageItem, bool) {
	text, numbers := map[string]string{}, map[string]*json.Number{}
	for _, v := range kept {
		switch {
		case v.String != nil:
			text[v.Path] = *v.String
		case v.Number != nil:
			numbers[v.Path] = v.Number
		}
	}
	item := harness.UsageItem{Key: text[hookNonce], Agent: text[hookAgent], Turn: text[hookTurn]}
	if item.Key == "" {
		return harness.UsageItem{}, false
	}
	if env.Projection != ReportProjectionID {
		item.Usage.Reason = harness.ReasonUnknownProjection
		return item, true
	}
	if at, err := time.Parse(time.RFC3339Nano, text[hookAt]); err == nil {
		item.At = at
	}
	count := func(path string) (int64, bool) {
		n := numbers[path]
		if n == nil {
			return 0, false
		}
		v, err := strconv.ParseInt(n.String(), 10, 64)
		return v, err == nil && v >= 0
	}
	in, inOK := count(hookInput)
	cr, crOK := count(hookCached)
	cw, cwOK := count(hookCacheWrite)
	out, outOK := count(hookOutput)
	rs, rsOK := count(hookReasoning)
	// The cache relation is checked without a sum: each cache present is
	// compared with what is left of the raw input, and only then taken
	// from it, so no step can overflow (all values are 0 or more). left is
	// the neutral input when all three counts are readable.
	left := in
	if inOK {
		for _, c := range []struct {
			v  int64
			ok bool
		}{{cr, crOK}, {cw, cwOK}} {
			if !c.ok {
				continue
			}
			if c.v > left {
				inOK, crOK, cwOK = false, false, false
				break
			}
			left -= c.v
		}
	}
	// A comparison only: reasoning is part of output, never added to it.
	if outOK && rsOK && rs > out {
		outOK, rsOK = false, false
	}
	m := harness.ModelUsage{Model: text[hookModel], ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn}
	if m.Model == "" {
		m.ModelFrom = harness.ModelFromUnknown
	}
	if item.Agent != "" {
		m.Use = harness.UseSubagent
	}
	set := func(c *harness.TokenCount, v int64, ok bool) {
		*c = harness.TokenCount{State: harness.TokensUnreadable}
		if ok {
			*c = harness.TokenCount{State: harness.TokensReported, Value: v}
		}
	}
	set(&m.Input, left, inOK && crOK && cwOK)
	set(&m.CacheRead, cr, crOK)
	set(&m.CacheWrite, cw, cwOK)
	set(&m.Output, out, outOK)
	set(&m.Reasoning, rs, rsOK)
	item.Usage = harness.TurnUsage{Decoder: ReportProjectionID, Source: harness.SourceUsage, Models: []harness.ModelUsage{m}}
	return item, true
}

// maxSessionID bounds the root thread id a handler takes.
const maxSessionID = 128

// hookEvent is the allowlist of a PostModelRequest event: only these
// fields are read; cwd, transcript_path, status and error are not.
type hookEvent struct {
	Event   string          `json:"hook_event_name"`
	Session string          `json:"session_id"`
	Turn    string          `json:"turn_id"`
	Agent   string          `json:"agent_id"`
	Model   string          `json:"model"`
	Usage   json.RawMessage `json:"token_usage"`
}

// hookCounts are the counts forwarded, each a JSON number as Codex wrote it,
// or left out when it is absent or not a number. total_tokens is not
// forwarded: it is input_tokens plus output_tokens (the caches are details of
// input, reasoning a detail of output), and no kind is computed from it, so a
// total that contradicts the counts is not seen (a stated limit).
type hookCounts struct {
	Input      json.RawMessage `json:"input_tokens,omitempty"`
	Cached     json.RawMessage `json:"cached_input_tokens,omitempty"`
	CacheWrite json.RawMessage `json:"cache_write_input_tokens,omitempty"`
	Output     json.RawMessage `json:"output_tokens,omitempty"`
	Reasoning  json.RawMessage `json:"reasoning_output_tokens,omitempty"`
}

// hookItem is the forwarded item: the projection's paths, nothing else.
type hookItem struct {
	Nonce  string     `json:"nonce"`
	Turn   string     `json:"turn_id,omitempty"`
	Agent  string     `json:"agent_id,omitempty"`
	Model  string     `json:"model,omitempty"`
	At     string     `json:"at"`
	Counts hookCounts `json:"token_usage"`
}

var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// ReadUsageHook reads one PostModelRequest event: input is what the handler
// read, at most harness.MaxHookInput bytes, and over says that stdin held more.
// The report's session is the root thread's. ok is false when there is nothing
// to publish: another event, no readable root thread id, a malformed event or a
// null token_usage (no usage observed: absent, not an item). An event over the
// bound, or an item over harness.MaxReportItemBytes as the wire encodes it, is
// a cut: the report holds no item and counts one cut. nonce names this handler
// run; at is when it ran.
func (Plugin) ReadUsageHook(input []byte, over bool, nonce string, at time.Time) (harness.HookReport, bool) {
	if over {
		id, ok := prefixSession(input)
		if !ok {
			return harness.HookReport{}, false
		}
		return harness.HookReport{Session: Name + ":" + id, Integration: HookIntegration, Cut: true}, true
	}
	var ev hookEvent
	if json.Unmarshal(input, &ev) != nil || ev.Event != TokenHookEvent || !validSessionID(ev.Session) {
		return harness.HookReport{}, false
	}
	r := harness.HookReport{Session: Name + ":" + ev.Session, Integration: HookIntegration}
	usage := bytes.TrimSpace(ev.Usage)
	if len(usage) == 0 || string(usage) == "null" {
		return harness.HookReport{}, false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(usage, &raw) != nil {
		return harness.HookReport{}, false
	}
	number := func(name string) json.RawMessage {
		if v := bytes.TrimSpace(raw[name]); jsonNumber.Match(v) {
			return v
		}
		return nil
	}
	item := hookItem{Nonce: nonce, Turn: ev.Turn, Agent: ev.Agent, Model: ev.Model, At: at.UTC().Format(time.RFC3339Nano),
		Counts: hookCounts{Input: number("input_tokens"), Cached: number("cached_input_tokens"),
			CacheWrite: number("cache_write_input_tokens"), Output: number("output_tokens"), Reasoning: number("reasoning_output_tokens")}}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(item); err != nil {
		return harness.HookReport{}, false
	}
	if encoded := bytes.TrimSuffix(b.Bytes(), []byte("\n")); len(encoded) <= harness.MaxReportItemBytes {
		r.Item = encoded
	} else {
		r.Cut = true
	}
	return r, true
}

// validSessionID is a root thread id a session key can hold: 1 to
// maxSessionID bytes of UTF-8 without control characters.
func validSessionID(id string) bool {
	if id == "" || len(id) > maxSessionID || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// prefixSession reads the top-level session_id of an event cut at the
// bound: the members before it are skipped token by token, and the read
// stops at the first error (the cut).
func prefixSession(input []byte) (string, bool) {
	d := json.NewDecoder(bytes.NewReader(input))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return "", false
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return "", false
		}
		key, _ := t.(string)
		if key != "session_id" {
			var skip json.RawMessage
			if d.Decode(&skip) != nil {
				return "", false
			}
			continue
		}
		var id string
		if d.Decode(&id) != nil || !validSessionID(id) {
			return "", false
		}
		return id, true
	}
	return "", false
}

// Version is a Codex CLI release, major.minor.patch.
type Version [3]int

// TokenHookMin is the first Codex release known to have the PostModelRequest
// hook: 0.167.1 has it and 0.163.0 has not (the event's name in each binary);
// releases between are not verified, so they get no token hook.
var TokenHookMin = Version{0, 167, 1}

var codexVersion = regexp.MustCompile(`(?:^|\s)(\d+)\.(\d+)\.(\d+)(?:\s|$|[-+])`)

// ParseVersion reads `codex --version` output, such as "codex-cli 0.167.1".
func ParseVersion(out string) (Version, error) {
	m := codexVersion.FindStringSubmatch(string(bytes.TrimSpace([]byte(out))))
	if m == nil {
		return Version{}, fmt.Errorf("unrecognized codex --version output %q", out)
	}
	var v Version
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, nil
}

// Less reports whether v is an earlier release than o.
func (v Version) Less(o Version) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] < o[i]
		}
	}
	return false
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }
