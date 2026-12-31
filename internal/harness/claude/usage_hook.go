package claude

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.UsageHook = Plugin{}

// The Mod's hand-over. The Mod sends nothing itself: at a turn's end, a subagent's end
// and a compaction it runs the hook command with one JSON document on stdin,
// and the command publishes one spool entry. The document is one of
//
//	{"waiter", "session", "harnessVersion", "configDir"?, "item": {the forwarded item}}
//	{"waiter", "session", "harnessVersion", "loss": "cut"}
//	{"loss": "any"}
//
// session is the native session id of the session the work started in,
// waiter the load that captured it. ReadUsageHook reads only these fields
// and, of the item, only the fields the projection keeps: it builds the
// published item again from them, so nothing else of stdin reaches the
// spool.

// HookIntegration names the integration that forwards the items.
const HookIntegration = "cuejack-claude-mod"

// Losses a document can state.
const (
	hookLossCut = "cut" // an observation of the session that the Mod could not keep
	hookLossAny = "any" // an observation whose session the Mod cannot name
)

// maxHomeBytes bounds the config dir a document states; a longer one is
// left out (the turns then have no account).
const maxHomeBytes = 1024

// maxHookID bounds a session id, a waiter and a harness version on stdin.
const maxHookID = 128

type hookDocument struct {
	Waiter         string          `json:"waiter"`
	Session        string          `json:"session"`
	HarnessVersion string          `json:"harnessVersion"`
	ConfigDir      string          `json:"configDir"`
	Loss           string          `json:"loss"`
	Item           json.RawMessage `json:"item"`
}

// hookCounts are the four counts as JSON numbers, kept as written.
type hookCounts struct {
	Input      json.RawMessage `json:"input_tokens,omitempty"`
	Output     json.RawMessage `json:"output_tokens,omitempty"`
	CacheRead  json.RawMessage `json:"cache_read_input_tokens,omitempty"`
	CacheWrite json.RawMessage `json:"cache_creation_input_tokens,omitempty"`
}

type hookUsage struct {
	hookCounts
	Model string `json:"model,omitempty"`
}

type hookModel struct {
	Model string `json:"model,omitempty"`
	hookCounts
}

// hookItem is the item, read and written: the projection's fields only.
type hookItem struct {
	Event   string      `json:"event"`
	Turn    string      `json:"turnId,omitempty"`
	Agent   string      `json:"agentId,omitempty"`
	ID      string      `json:"id,omitempty"`
	At      string      `json:"at,omitempty"`
	Usage   *hookUsage  `json:"usage,omitempty"`
	Models  []hookModel `json:"models,omitempty"`
	Partial string      `json:"partial,omitempty"`
	Capture string      `json:"capture,omitempty"`
}

var hookNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// ReadUsageHook reads one document of the Mod. ok is false for an empty stdin
// only: nothing was observed. nonce and at are not used: a turn's key is the
// turn, and the item carries the Mod's time.
func (Plugin) ReadUsageHook(input []byte, over bool, nonce string, at time.Time) (harness.HookReport, bool) {
	if len(bytes.TrimSpace(input)) == 0 && !over {
		return harness.HookReport{}, false
	}
	lost := harness.HookReport{Integration: HookIntegration, LostAny: true}
	var doc hookDocument
	if over || json.Unmarshal(input, &doc) != nil || doc.Loss == hookLossAny {
		return lost, true
	}
	if !hookID(doc.Session) || !hookID(doc.Waiter) || (doc.HarnessVersion != "" && !hookID(doc.HarnessVersion)) {
		return lost, true
	}
	r := harness.HookReport{Session: Name + ":" + doc.Session, Integration: HookIntegration, Waiter: doc.Waiter, HarnessVersion: doc.HarnessVersion}
	if filepath.IsAbs(doc.ConfigDir) {
		// Cleaned as the host's HomeOf cleans it.
		if dir := filepath.Clean(doc.ConfigDir); len(dir) <= maxHomeBytes {
			r.Home = dir
		}
	}
	cut := r
	cut.Cut = true
	var in hookItem
	if doc.Loss != "" || len(doc.Item) == 0 || json.Unmarshal(doc.Item, &in) != nil {
		return cut, true
	}
	out := hookItem{Event: in.Event, Agent: in.Agent, At: in.At}
	switch {
	case in.Event == eventTurn && hookID(in.Turn):
		out.Turn = in.Turn
	case in.Event == eventCompact && hookID(in.ID):
		out.ID = in.ID
	default:
		return cut, true
	}
	if (in.Agent != "" && !hookID(in.Agent)) || len(in.At) > maxHookID || in.Usage == nil {
		return cut, true
	}
	out.Usage = &hookUsage{hookCounts: in.Usage.hookCounts.numbers(), Model: hookModelName(in.Usage.Model)}
	if in.Event == eventTurn && len(in.Models) > 0 && len(in.Models) <= maxModels {
		for _, m := range in.Models {
			out.Models = append(out.Models, hookModel{Model: hookModelName(m.Model), hookCounts: m.hookCounts.numbers()})
		}
	}
	if in.Event == eventTurn && in.Partial == harness.PartialNestedCalls {
		out.Partial = in.Partial
	}
	if in.Event == eventTurn && in.Capture == captureChecked {
		out.Capture = in.Capture
	}
	encoded, ok := encodeHookItem(out)
	if ok && len(encoded) > harness.MaxReportItemBytes && out.Models != nil {
		// The sums are optional evidence: without them the turn is one
		// row with the model unknown, never a cut.
		out.Models = nil
		encoded, ok = encodeHookItem(out)
	}
	if !ok || len(encoded) > harness.MaxReportItemBytes {
		return cut, true
	}
	r.Item = encoded
	return r, true
}

func encodeHookItem(item hookItem) ([]byte, bool) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(item); err != nil {
		return nil, false
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), true
}

// numbers keeps the counts that are JSON numbers.
func (c hookCounts) numbers() hookCounts {
	keep := func(v json.RawMessage) json.RawMessage {
		if v = bytes.TrimSpace(v); hookNumber.Match(v) {
			return v
		}
		return nil
	}
	return hookCounts{Input: keep(c.Input), Output: keep(c.Output), CacheRead: keep(c.CacheRead), CacheWrite: keep(c.CacheWrite)}
}

// hookModelName is a model name the projection keeps, else "".
func hookModelName(name string) string {
	if len(name) > harness.MaxUsageString || !printable(name) {
		return ""
	}
	return name
}

// hookID is an id a key can hold: 1 to maxHookID bytes of UTF-8 without
// control characters.
func hookID(id string) bool { return id != "" && len(id) <= maxHookID && printable(id) }

func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
