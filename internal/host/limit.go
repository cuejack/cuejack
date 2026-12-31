package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/zone"
)

// observe notes, at at, what a turn's update proves. A thought, a new tool
// call, a plan or a message with a messageId comes only from a model
// response; a tool call's update carries the tool's result, not the model's.
// A message without a messageId proves nothing: an adapter may stream its own
// errors so (harness.ErrorStreamer), and some model text too. Every update
// goes to the turn's limit reader (harness.TurnLimits), which may keep a
// limit event and name a window.
func (c *compactor) observe(u acp.Update, at time.Time) {
	switch u.Kind {
	case "agent_thought_chunk", "tool_call", "plan":
		c.modelAt = at
		c.diag.Reset()
		c.diagLong = false
	case "agent_message_chunk":
		if u.MessageID() != "" {
			c.modelAt = at
			c.diag.Reset()
			c.diagLong = false
			return
		}
		c.plainAt = at
		text, _ := u.Text()
		if !c.diagLong && c.diag.Len()+len(text) <= lastLimit {
			c.diag.WriteString(text)
		} else {
			c.diag.Reset()
			c.diagLong = true
		}
	}
	if tl := c.turnLimits(); tl != nil {
		if window, raw := tl.Update(u.Kind, u.Raw); window != "" {
			c.keepRateLimit(window, raw, at)
		}
	}
}

// turnLimits is the current turn's limit reader, made at its first use;
// nil when the session's plugin reads no limits.
func (c *compactor) turnLimits() harness.TurnLimits {
	if c.limits == nil && c.reader != nil {
		c.limits = c.reader.TurnLimits()
	}
	return c.limits
}

// Bounds of the rate limits a turn journals for usage.
const (
	maxRateLimits    = 8
	maxRateLimitSize = 2048
)

// keepRateLimit keeps raw as the turn's latest rate limit of its window
// typ, for the usage table: the turn's end journals the last one of each
// (rateLimitsOf).
func (c *compactor) keepRateLimit(typ string, raw json.RawMessage, at time.Time) {
	if len(raw) > maxRateLimitSize {
		return
	}
	i := slices.IndexFunc(c.rateLimits, func(r typedRateLimit) bool { return r.typ == typ })
	switch {
	case i >= 0:
		c.rateLimits[i].raw = raw
	case len(c.rateLimits) < maxRateLimits:
		c.rateLimits = append(c.rateLimits, typedRateLimit{typ, raw})
	default:
		return
	}
	c.rateLimitAt = at
}

// typedRateLimit is a rate limit event as the adapter sent it, under its
// window.
type typedRateLimit struct {
	typ string
	raw json.RawMessage
}

// rateLimitsOf is the last rate limit of each type turn's usage updates
// carried, as a JSON list in the order the types first came, with when
// the last arrived; nil when none.
func (c *compactor) rateLimitsOf(turn int) (json.RawMessage, time.Time) {
	if c.turn != turn || len(c.rateLimits) == 0 {
		return nil, time.Time{}
	}
	list := make([]json.RawMessage, len(c.rateLimits))
	for i, r := range c.rateLimits {
		list[i] = r.raw
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil, time.Time{}
	}
	return b, c.rateLimitAt
}

// reported notes the report of turn, at at: the model called the bridge.
// It returns the records that end the previous turn's accumulation when
// the report is the turn's first output.
func (c *compactor) reported(turn int, at time.Time) []activity {
	if turn < c.turn {
		return nil
	}
	out := c.begin(turn)
	c.modelAt = at
	return out
}

// respondedAt is when turn last got a model response, or zero: its last
// model output, or, when the session has no error streamer
// (errorStreamers), its last plain message when the turn ended
// without a harness error (a plain message is then the agent's). The time
// is the output's, never the turn end's.
func (c *compactor) respondedAt(turn int, streamers []harness.ErrorStreamer, harnessErr string) time.Time {
	if c.turn != turn {
		return time.Time{}
	}
	at := c.modelAt
	// An adapter that streams its own errors as plain messages: one never
	// proves a response (a missed response only keeps a limit).
	if len(streamers) == 0 && harnessErr == "" && c.plainAt.After(at) {
		at = c.plainAt
	}
	return at
}

// diagnostic is turn's last output when it is a message without a
// messageId (diag), or "".
func (c *compactor) diagnostic(turn int) string {
	if c.turn != turn || c.diagLong {
		return ""
	}
	return c.diag.String()
}

// limitOf classifies how turn ended into a Limit, or nil: the session's
// plugin reads the prompt's RPC error with the evidence of the turn's updates
// (harness.TurnLimits.Classify), never session/update text. A session whose
// plugin reads no limits, and a turn without an RPC error, has none. zone is
// the adapter's (zoneOf), and now anchors a time given without a date.
func (c *compactor) limitOf(turn int, rpc *acp.RPCError, now time.Time, zone *time.Location) *harness.Limit {
	if rpc == nil || c.reader == nil {
		return nil
	}
	tl := c.turnLimits()
	if c.turn != turn {
		tl = c.reader.TurnLimits()
	}
	return tl.Classify(rpc.Code, rpc.Message, rpc.Data, now, zone)
}

// limitReader is the provider's limit reader, or nil when its plugin
// reads none (a generic ACP agent has none).
func limitReader(plugins *harness.Registry, provider string) harness.LimitReader {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil
	}
	r, _ := h.(harness.LimitReader)
	return r
}

// errorStreamers are the plugins whose failure texts a session's plain
// messages may be: the provider's plugin when it is a streamer; for a generic
// profile (no provider), the plugin that recognizes the agent's declared
// identity (agent, the initialize answer's agentInfo) when it is a streamer;
// and for a generic profile whose agent no plugin recognizes (none declared,
// or a name no plugin knows), every registered streamer, each of which knows
// only its own texts. A provider or a recognized agent without a streamer has
// none.
func errorStreamers(plugins *harness.Registry, provider string, agent *acp.Implementation) []harness.ErrorStreamer {
	one := func(h harness.Hosted) []harness.ErrorStreamer {
		if s, ok := h.(harness.ErrorStreamer); ok {
			return []harness.ErrorStreamer{s}
		}
		return nil
	}
	if provider != "" {
		h, ok := plugins.Hosted(provider)
		if !ok {
			return nil
		}
		return one(h)
	}
	var all []harness.ErrorStreamer
	for _, name := range plugins.HostedNames() {
		h, _ := plugins.Hosted(name)
		if r, ok := h.(harness.AgentRecognizer); ok && agent != nil && r.RecognizesAgent(agent.Name) {
			return one(h)
		}
		all = append(all, one(h)...)
	}
	return all
}

// zoneOf is the time zone a process started with env formats local times in,
// when Cuejack can mirror it exactly; else nil, and the reset is unknown
// rather than read in a wrong zone. An adapter may read TZ with rules (and
// fallbacks to the OS zone) that differ from Go's (Rust's chrono::Local), so
// only forms both resolve the same are accepted:
//   - no TZ: the host's own local zone, only when the host has no TZ
//     either (both then use the OS zone);
//   - a zone database name (letters, digits, '_', '+', '-', in '/'-joined
//     parts), optionally after one ':', that loads, other than "Local"
//     (Go's name for its own local zone);
//   - an absolute path, optionally after one ':', to a TZif file that
//     loads.
//
// Anything else is nil: "Local", ":", an empty TZ, a POSIX rule such as
// "EST5EDT,M3.2.0,M11.1.0", a relative path, an unreadable file.
func zoneOf(env []string) *time.Location {
	tz, set := "", false
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TZ="); ok {
			tz, set = v, true // the last one wins, as getenv sees it
		}
	}
	if !set {
		if _, hostSet := os.LookupEnv("TZ"); hostSet {
			return nil
		}
		return time.Local
	}
	tz = zone.TZ(tz)
	switch {
	case filepath.IsAbs(tz):
		data, err := os.ReadFile(tz)
		if err != nil {
			return nil
		}
		loc, err := time.LoadLocationFromTZData(tz, data)
		if err != nil {
			return nil
		}
		return loc
	case tz == "Local" || !zoneName.MatchString(tz):
		return nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil
	}
	return loc
}

// homeOf is the home directory the provider's adapter uses with env, as its
// plugin resolves it (harness.HomeResolver); "" when it cannot say.
func homeOf(plugins *harness.Registry, provider string, env []string) string {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return ""
	}
	r, ok := h.(harness.HomeResolver)
	if !ok {
		return ""
	}
	return r.HomeOf(func(name string) string {
		v := ""
		for _, kv := range env {
			if val, ok := strings.CutPrefix(kv, name+"="); ok {
				v = val // the last one wins, as getenv sees it
			}
		}
		return v
	})
}

// zoneName is the form of a zone database name zoneOf accepts.
var zoneName = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)

// Account names the harness account a profile's sessions use: the
// value of the provider plugin's home variable (CODEX_HOME,
// CLAUDE_CONFIG_DIR) in the profile's adapter env, cleaned, or "" for the
// default (the daemon's environment). Two profiles with one home share
// their limits.
func (p Profile) Account(plugins *harness.Registry) string {
	h, ok := plugins.Hosted(p.Provider)
	if !ok {
		return ""
	}
	for _, kv := range h.HomeEnv("/") {
		name, _, _ := strings.Cut(kv, "=")
		if v := p.Adapter.Env[name]; v != "" {
			return filepath.Clean(v)
		}
	}
	return ""
}
