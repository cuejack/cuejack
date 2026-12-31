package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestConfigDirIsWrittenAndRead(t *testing.T) {
	ctx := context.Background()
	f, s := newFake(), setup(t)
	if _, ok := InstalledConfigDir(s.StateDir); ok {
		t.Fatal("a config dir before any install")
	}
	s.ConfigDir = filepath.Join(t.TempDir(), "work")
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	config, _ := os.ReadFile(filepath.Join(Dir(s.StateDir), "plugin", "hooks", "config.js"))
	if !strings.Contains(string(config), `export const configDir = "`+s.ConfigDir+`"`+"\n") {
		t.Fatalf("config.js = %s", config)
	}
	if dir, ok := InstalledConfigDir(s.StateDir); !ok || dir != s.ConfigDir {
		t.Fatalf("installed config dir = %q %v", dir, ok)
	}
	if st, err := Inspect(ctx, f.run, s); err != nil || !st.Current {
		t.Fatalf("status = %+v %v", st, err)
	}
	other := s
	other.ConfigDir = filepath.Join(t.TempDir(), "other")
	if st, _ := Inspect(ctx, f.run, other); st.Current {
		t.Fatal("another config dir reads current")
	}
	bad := s
	bad.ConfigDir = "cfg"
	if _, err := Install(ctx, f.run, bad); err == nil {
		t.Fatal("a relative config dir was accepted")
	}
}

func windowsOf(u harness.Usage) map[string]harness.UsageWindow {
	out := map[string]harness.UsageWindow{}
	for _, w := range u.Windows {
		out[w.ID] = w
	}
	return out
}

func TestSessionUsage(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/cfg/default")
	raw := json.RawMessage(`{"configDir":"/cfg/work","rateLimits":[
		{"kind":"five_hour","percentUsed":23.5,"resetsAt":"2099-01-01T05:00:00.000+02:00"},
		{"kind":"seven_day","percentUsed":7},
		{"kind":"seven_day_opus","percentUsed":3.4,"resetsAt":"soon"},
		{"kind":"spend_limit","percentUsed":104.2},
		{"kind":"new_window","percentUsed":1},
		{"kind":"Bad Kind","percentUsed":1},
		{"kind":"five_hour_extra"},
		{"kind":"neg","percentUsed":-1}]}`)
	account, u, ok, err := Plugin{}.SessionUsage(raw)
	if err != nil || !ok || account != "/cfg/work" || u.Source != "mod" || !u.ObservedAt.IsZero() || len(u.Windows) != 5 {
		t.Fatalf("usage = %q %+v %v %v", account, u, ok, err)
	}
	w := windowsOf(u)
	for id, want := range map[string]harness.UsageWindow{
		"five_hour":      {ID: "five_hour", Label: "5h", WindowMinutes: 300, UsedPercent: 24, ResetsAt: "2099-01-01T03:00:00Z"},
		"seven_day":      {ID: "seven_day", Label: "week", WindowMinutes: 10080, UsedPercent: 7},
		"seven_day_opus": {ID: "seven_day_opus", Label: "opus (week)", WindowMinutes: 10080, UsedPercent: 3},
		"spend_limit":    {ID: "spend_limit", Label: "spend_limit", UsedPercent: 104},
		"new_window":     {ID: "new_window", Label: "new_window", UsedPercent: 1},
	} {
		if w[id] != want {
			t.Errorf("%s = %+v, want %+v", id, w[id], want)
		}
	}
	if account, _, _, err := (Plugin{}).SessionUsage(json.RawMessage(`{"configDir":"/cfg/default","rateLimits":[]}`)); err != nil || account != "" {
		t.Fatalf("the default config dir = %q %v", account, err)
	}
	if account, _, ok, err := (Plugin{}).SessionUsage(json.RawMessage(`{"rateLimits":[]}`)); err != nil || account != "" || ok {
		t.Fatalf("no config dir (an older config.js) = %q %v %v", account, ok, err)
	}
	for _, bad := range []string{`{"configDir":"cfg"}`, `{"configDir":"/cfg/../x"}`, `[]`} {
		if _, _, _, err := (Plugin{}).SessionUsage(json.RawMessage(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestExecutorUsage(t *testing.T) {
	u, ok := Plugin{}.ExecutorUsage(json.RawMessage(`[
		{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.915,"resetsAt":4070912400},
		{"status":"rejected","rateLimitType":"seven_day","resetsAt":4070912400},
		{"status":"allowed"},
		{"status":"allowed_warning","rateLimitType":"overage","utilization":1.2}]`))
	if !ok || u.Source != "executor" || len(u.Windows) != 2 {
		t.Fatalf("usage = %+v %v", u, ok)
	}
	w := windowsOf(u)
	if w["five_hour"] != (harness.UsageWindow{ID: "five_hour", Label: "5h", WindowMinutes: 300, UsedPercent: 92, ResetsAt: "2099-01-01T01:00:00Z"}) ||
		w["overage"].UsedPercent != 120 {
		t.Fatalf("windows = %+v", w)
	}
	for _, none := range []string{`[{"status":"allowed"}]`, `[]`, `{}`, `null`} {
		if _, ok := (Plugin{}).ExecutorUsage(json.RawMessage(none)); ok {
			t.Errorf("%s gave a reading", none)
		}
	}
}

// Claude's 5 h resets fall on whole hours, so only the week proves one
// account across two Macs: the plugin declares it as its longest window.
func TestClaudeDeclaresTheWeekAsItsLongestWindow(t *testing.T) {
	reg, err := harness.NewRegistry(Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.UsageLongestWindow("claude"); got != 10080 {
		t.Fatalf("longest window = %d, want 10080", got)
	}
	if got := reg.UsageLongestWindow("codex"); got != 0 {
		t.Fatalf("an unknown plugin's longest window = %d, want 0", got)
	}
}
