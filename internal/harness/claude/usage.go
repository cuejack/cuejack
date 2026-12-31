package claude

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Usage pushes: Claude Code tells Cuejack its rate-limit windows unasked. The
// Mod reports session.measure's rateLimits under its waiter (source "mod"); the
// host journals the Claude adapter's rate limit events of a turn (source
// "executor"). Both are sparse readings: Cuejack reads no credential and asks
// Claude Code for nothing.

// Sources of Claude readings.
const (
	sourceMod      = "mod"
	sourceExecutor = "executor"
)

// noUsage is why a Claude account has no reading yet.
const noUsage = "no Claude session with the Cuejack plugin and no Claude executor turn reported usage since the daemon started"

func (Plugin) NoUsage() string { return noUsage }

// modUsage is the Mod's usage report: the config dir integrate installed
// into (an absolute path, "" from a config.js written before it), and
// session.measure's rateLimits as the Mod API gives them.
type modUsage struct {
	ConfigDir  string `json:"configDir"`
	RateLimits []struct {
		Kind        string   `json:"kind"`
		PercentUsed *float64 `json:"percentUsed"`
		ResetsAt    string   `json:"resetsAt"`
	} `json:"rateLimits"`
}

// SessionUsage reads a Mod's report: its account is the config dir, "" when
// that is the default one; a window needs its kind and used percent.
func (Plugin) SessionUsage(raw json.RawMessage) (string, harness.Usage, bool, error) {
	var r modUsage
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", harness.Usage{}, false, err
	}
	account := ""
	if r.ConfigDir != "" {
		if !filepath.IsAbs(r.ConfigDir) || filepath.Clean(r.ConfigDir) != r.ConfigDir {
			return "", harness.Usage{}, false, errInvalidConfigDir
		}
		account = accountOf(r.ConfigDir)
	}
	u := harness.Usage{Source: sourceMod}
	for _, l := range r.RateLimits {
		if l.PercentUsed == nil {
			continue
		}
		resets := ""
		if at, err := time.Parse(time.RFC3339Nano, l.ResetsAt); err == nil {
			resets = at.UTC().Format(time.RFC3339)
		}
		if w, ok := window(l.Kind, *l.PercentUsed, resets); ok {
			u.Windows = append(u.Windows, w)
		}
	}
	return account, u, len(u.Windows) > 0, nil
}

var _ harness.HomeResolver = Plugin{}

// HomeOf is the config dir Claude Code uses in an environment:
// CLAUDE_CONFIG_DIR, else $HOME/.claude, as the Mod's configDir names it.
func (Plugin) HomeOf(getenv func(string) string) string { return configDirOf(getenv) }

var errInvalidConfigDir = errors.New("the configDir must be a clean absolute path")

// rateLimit is the Claude Agent SDK's rate limit info as the host journals
// it: utilization is a fraction (Claude Code 2.1.295 builds it from the
// anthropic-ratelimit-unified-<window>-utilization header and shows
// Math.round(utilization*100)), resetsAt epoch seconds. An event with
// status allowed carries neither type nor utilization.
type rateLimit struct {
	RateLimitType string   `json:"rateLimitType"`
	Utilization   *float64 `json:"utilization"`
	ResetsAt      float64  `json:"resetsAt"`
}

// ExecutorUsage reads the rate limits a host journaled for a turn: a list
// of the SDK's rate limit infos, the last of each type. A window needs its
// type and utilization.
func (Plugin) ExecutorUsage(raw json.RawMessage) (harness.Usage, bool) {
	var list []rateLimit
	if json.Unmarshal(raw, &list) != nil {
		return harness.Usage{}, false
	}
	u := harness.Usage{Source: sourceExecutor}
	for _, l := range list {
		if l.Utilization == nil {
			continue
		}
		resets := ""
		if l.ResetsAt > 0 && l.ResetsAt < 1e11 {
			resets = time.Unix(int64(l.ResetsAt), 0).UTC().Format(time.RFC3339)
		}
		if w, ok := window(l.RateLimitType, *l.Utilization*100, resets); ok {
			u.Windows = append(u.Windows, w)
		}
	}
	return u, len(u.Windows) > 0
}

// windows are the lengths and labels of the windows Claude names (plan
// section 3); another kind keeps its id as its label and has no length.
var windows = map[string]struct {
	minutes int
	label   string
}{
	"five_hour":        {300, "5h"},
	"seven_day":        {10080, "week"},
	"seven_day_opus":   {10080, "opus (week)"},
	"seven_day_sonnet": {10080, "sonnet (week)"},
}

// UsageLongestWindow is the week: Claude's resets fall on whole hours, so
// two accounts' 5 h windows can match; only the week's anchor proves one
// account.
func (Plugin) UsageLongestWindow() int { return windows["seven_day"].minutes }

// window is the usage window of kind at percent used, which may pass 100
// (a spend limit). A kind that is empty, too long or not a plain name, or a
// percent that is not a number from 0, gives none.
func window(kind string, percent float64, resetsAt string) (harness.UsageWindow, bool) {
	if kind == "" || len(kind) > 64 || strings.Trim(kind, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
		return harness.UsageWindow{}, false
	}
	if math.IsNaN(percent) || percent < 0 || percent > 1e6 {
		return harness.UsageWindow{}, false
	}
	// Unused only for an exact 0: 0.4 % rounds to 0.
	w := harness.UsageWindow{ID: kind, Label: kind, UsedPercent: int(math.Round(percent)), ResetsAt: resetsAt, Unused: percent == 0}
	if k, ok := windows[kind]; ok {
		w.WindowMinutes, w.Label = k.minutes, k.label
	}
	return w, true
}

// defaultConfigDir is the CLAUDE_CONFIG_DIR of the daemon's environment,
// else $HOME/.claude, which is what Claude Code itself would use there; ""
// when neither is a clean absolute path.
func defaultConfigDir() string { return configDirOf(os.Getenv) }

// accountOf is a config dir's account: "" for the default one (the
// limits.md account rule).
func accountOf(dir string) string {
	if dir == defaultConfigDir() {
		return ""
	}
	return dir
}
