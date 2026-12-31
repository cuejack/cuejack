package antigravity

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

func TestCheck(t *testing.T) {
	p := Plugin{}
	for _, l := range []harness.Launch{
		{},
		{Path: "/opt/homebrew/bin/agy"},
		{Path: "/opt/homebrew/bin/agy", Config: map[string]any{GeminiDirKey: "/tmp/gemini"}},
	} {
		if got, err := p.Check(l, map[string]string{"A": "1"}); err != nil || !reflect.DeepEqual(got, l) {
			t.Errorf("Check(%+v) = %+v, %v", l, got, err)
		}
	}
	for name, l := range map[string]harness.Launch{
		"relative path":     {Path: "bin/agy"},
		"other key":         {Config: map[string]any{"model": "x"}},
		"relative dir":      {Config: map[string]any{GeminiDirKey: "gemini"}},
		"unclean dir":       {Config: map[string]any{GeminiDirKey: "/tmp/../gemini"}},
		"dir not a string":  {Config: map[string]any{GeminiDirKey: 1}},
		"empty dir string":  {Config: map[string]any{GeminiDirKey: ""}},
		"trailing slash in": {Config: map[string]any{GeminiDirKey: "/tmp/gemini/"}},
	} {
		if _, err := p.Check(l, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if env, err := p.LaunchEnv(t.TempDir(), harness.Launch{}, nil); err != nil || env != nil || p.LaunchEnvNames() != nil || p.HomeEnv("/h") != nil {
		t.Errorf("the plugin sets environment: %v %v", env, err)
	}
}

func TestAdapterArgs(t *testing.T) {
	p := Plugin{}
	dir := map[string]any{GeminiDirKey: "/tmp/g"}
	for _, c := range []struct {
		l    harness.Launch
		want []string
	}{
		{harness.Launch{}, []string{"acp"}},
		{harness.Launch{Mode: LaunchMode}, []string{"acp", SkipFlag}},
		{harness.Launch{Config: dir}, []string{"acp", "--gemini-dir", "/tmp/g"}},
		{harness.Launch{Config: dir, Mode: LaunchMode}, []string{"acp", "--gemini-dir", "/tmp/g", SkipFlag}},
		{harness.Launch{Mode: "auto"}, []string{"acp"}},
	} {
		if got := p.AdapterArgs(c.l); !slices.Equal(got, c.want) {
			t.Errorf("AdapterArgs(%+v) = %v, want %v", c.l, got, c.want)
		}
	}
	seed := p.Seed()
	if acp, ok := seed.LaunchMode(LaunchMode); !ok || acp != ACPMode || seed.CuejackDefaultMode != LaunchMode || seed.LimitedDefaultMode != "accept-edits" {
		t.Fatalf("seed: %+v", seed)
	}
	if a := p.Anchor(); a.Command != Command || a.CheckedWith != "1.5.12" {
		t.Errorf("anchor %+v", a)
	}
	if _, err := harness.NewRegistry(p); err != nil {
		t.Fatalf("the registry refuses the plugin: %v", err)
	}
	var lg harness.AdapterLogger = p
	if got := lg.LogArgs("/h/harness.log"); !slices.Equal(got, []string{"--log-file", "/h/harness.log"}) {
		t.Errorf("LogArgs = %v", got)
	}
}

func TestBridgeNames(t *testing.T) {
	p := Plugin{}
	if got := p.BridgeTools(harness.BridgeServer, []string{"task_done", "ask"}); !slices.Equal(got, []string{"mcp_cuejack_executor_task_done", "mcp_cuejack_executor_ask"}) {
		t.Fatalf("BridgeTools = %v", got)
	}
	if tool, ok := p.CuejackCall("mcp_cuejack_executor_task_done"); !ok || tool != "task_done" {
		t.Errorf("task_done: %q %v", tool, ok)
	}
	for _, name := range []string{"", "task_done", "mcp__cuejack_executor__task_done", "mcp_other_task_done", "mcp_cuejack_executor_Task", "mcp_cuejack_executor_"} {
		if tool, ok := p.CuejackCall(name); ok {
			t.Errorf("%q is a Cuejack call (%q)", name, tool)
		}
	}
}

func TestCredentials(t *testing.T) {
	got := Plugin{}.CredentialEnv()
	if !slices.Equal(got, []string{"GEMINI_API_KEY"}) {
		t.Fatalf("CredentialEnv = %v", got)
	}
}

func TestUsageDeclaration(t *testing.T) {
	want := harness.UsageDeclaration{Adapters: []string{AdapterName}, Projection: "antigravity-usage.1",
		Kinds: []string{"input", "output", "cache_read", "cache_write", "reasoning"}, Fallback: true,
		NotCounted: []string{harness.NotCountedChildThreads, harness.NotCountedAfterTurn, harness.NotCountedCacheWritePremium}}
	if got := (Plugin{}).UsageReports(); !reflect.DeepEqual(got, want) {
		t.Fatalf("declaration = %+v", got)
	}
	dir := filepath.Join("testdata", "usage")
	env := harness.TurnEnvelope{Adapter: AdapterName, Projection: "antigravity-usage.1", Model: "gemini-3.8-flash", AfterStart: harness.AfterLoad}
	u := Plugin{}.DecodeTurnUsage(env, usagetest.Keep(t, Plugin{}, dir, usagetest.Normal))
	m := u.Models
	if !u.Usable() || u.Caveat != "" || u.Partial != "" || len(m) != 1 || m[0].Model != "gemini-3.8-flash" || m[0].ModelFrom != harness.ModelFromTurnEnd ||
		m[0].Input != usagetest.Reported(3204) || m[0].CacheRead != usagetest.Reported(6821) || m[0].CacheWrite != usagetest.Reported(0) || m[0].Reasoning != usagetest.Reported(0) {
		t.Fatalf("normal: %+v", u)
	}
	if kept := usagetest.Keep(t, Plugin{}, dir, usagetest.NoUsage); len(kept) != 0 {
		t.Fatalf("no usage kept %v", kept)
	}
	if _, err := os.Stat(filepath.Join(dir, usagetest.Fallback)); err == nil {
		t.Fatal("a fallback fixture: the normal result is the fallback")
	}
}
