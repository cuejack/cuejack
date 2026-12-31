package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	claudecode "github.com/cuejack/cuejack/integrations/claude-code"
	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/skills"
)

// fakeClaude stands in for the claude plugin CLI: it keeps the marketplaces
// and plugins it was told about and records every command. It never runs a
// real binary.
type fakeClaude struct {
	version   string
	markets   map[string]string // name -> path
	plugins   map[string]bool   // id -> enabled (user scope)
	readFrom  string            // the Mod's folder when no marketplace names it (its companion's is beside it)
	commands  []string
	cache     string // the Mod's loaded copy when set; its companion's is cache + "-notices"
	keepCache bool
}

// folderOf is the marketplace folder of plugin id.
func folderOf(id string) string {
	for _, p := range marketPlugins {
		if p.ID == id {
			return p.Dir
		}
	}
	return ""
}

// cacheOf is the loaded copy of plugin id when the fake keeps copies.
func (f *fakeClaude) cacheOf(id string) string {
	if id == NoticesID {
		return f.cache + "-notices"
	}
	return f.cache
}

func newFake() *fakeClaude {
	return &fakeClaude{version: "2.1.290 (Claude Code)", markets: map[string]string{}, plugins: map[string]bool{}}
}

func (f *fakeClaude) run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	f.commands = append(f.commands, line)
	switch {
	case line == "--version":
		return []byte(f.version + "\n"), nil
	case line == "plugin marketplace list --json":
		out := []map[string]string{}
		for name, path := range f.markets {
			out = append(out, map[string]string{"name": name, "source": "directory", "path": path})
		}
		return json.Marshal(out)
	case line == "plugin list --json":
		out := []map[string]any{}
		for id, enabled := range f.plugins {
			from := f.readFrom
			if from != "" {
				from = filepath.Join(filepath.Dir(from), folderOf(id))
			}
			if m := f.markets[Marketplace]; m != "" {
				from = filepath.Join(m, folderOf(id))
			}
			if f.cache != "" {
				from = f.cacheOf(id)
			}
			out = append(out, map[string]any{"id": id, "scope": "user", "enabled": enabled, "readFromFolder": from})
		}
		return json.Marshal(out)
	case strings.HasPrefix(line, "plugin marketplace add "):
		f.markets[Marketplace] = args[3]
		return nil, nil
	case len(args) == 5 && args[0] == "plugin" && folderOf(args[2]) != "" && args[3] == "--scope" && args[4] == "user":
		id := args[2]
		switch args[1] {
		case "install":
			f.plugins[id] = true
			return nil, f.refresh(id)
		case "update":
			return nil, f.refresh(id)
		case "enable":
			f.plugins[id] = true
			return nil, nil
		case "uninstall":
			delete(f.plugins, id)
			return nil, nil
		}
	case line == "plugin marketplace remove "+Marketplace:
		delete(f.markets, Marketplace)
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected claude %s", line)
}

func (f *fakeClaude) refresh(id string) error {
	if f.cache == "" || f.keepCache {
		return nil
	}
	source := filepath.Join(f.markets[Marketplace], folderOf(id))
	return filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(f.cacheOf(id), rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0600)
	})
}

func setup(t *testing.T) Setup {
	root, err := os.MkdirTemp("/tmp", "cj-claude-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "home", ".claude"))
	state := filepath.Join(root, "state") // not created yet: integrate may run before the daemon
	return Setup{Command: "/opt/bin/cuejack", StateDir: state, AgentSocket: filepath.Join(state, "agent", "agent.sock")}
}

// The installed Mod's config lists the pre-approved tools; status reads them
// back, and installing without them rewrites the file (--no-preapprove).
func TestPreapprovalIsWrittenAndRead(t *testing.T) {
	ctx := context.Background()
	f, s := newFake(), setup(t)
	s.Preapprove = []string{"delegate", "notices", "ack"}
	s.Tools = []string{"delegate", "notices", "ack", "decide"}
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	config, _ := os.ReadFile(filepath.Join(Dir(s.StateDir), "plugin", "hooks", "config.js"))
	if !strings.Contains(string(config), `export const preapproved = ["delegate","notices","ack"]`+"\n") ||
		!strings.Contains(string(config), `export const originatorTools = ["delegate","notices","ack","decide"]`+"\n") ||
		strings.Contains(string(config), "export const command") {
		t.Fatalf("config.js = %s", config)
	}
	st, err := Inspect(ctx, f.run, s)
	if err != nil || !st.Current || strings.Join(st.Preapproved, ",") != "delegate,notices,ack" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	off := s
	off.Preapprove = nil
	if st, _ := Inspect(ctx, f.run, off); st.Current {
		t.Fatal("the file without pre-approval reads current")
	}
	// The payload's digest is in both plugins' versions: both refresh.
	if changes, err := Install(ctx, f.run, off); err != nil || len(changes) != 3 {
		t.Fatalf("turning it off = %v, %v", changes, err)
	}
	if st, err := Inspect(ctx, f.run, off); err != nil || !st.Current || len(st.Preapproved) != 0 {
		t.Fatalf("status off = %+v, %v", st, err)
	}
	bad := s
	bad.Preapprove = []string{"x\"y"}
	if _, err := Install(ctx, f.run, bad); err == nil {
		t.Fatal("a tool name that is not an identifier was accepted")
	}
	bad = s
	bad.Tools = []string{"x-y"}
	if _, err := Install(ctx, f.run, bad); err == nil {
		t.Fatal("an originator tool name that is not an identifier was accepted")
	}
}

// Install writes the marketplace under the state directory and drives only
// the claude plugin CLI, at user scope; a repeat changes nothing, and
// --remove undoes every step.
func TestInstallIsIdempotentAndRemoveUndoesIt(t *testing.T) {
	ctx := context.Background()
	f, s := newFake(), setup(t)
	changes, err := Install(ctx, f.run, s)
	if err != nil || len(changes) != 6 {
		t.Fatalf("install = %v, %v", changes, err)
	}
	dir := Dir(s.StateDir)
	if f.markets[Marketplace] != dir || !f.plugins[PluginID] || !f.plugins[NoticesID] {
		t.Fatalf("claude state = %+v %+v", f.markets, f.plugins)
	}
	for _, c := range f.commands {
		if strings.Contains(c, "settings") || (strings.HasPrefix(c, "plugin ") && strings.Contains(c, " add ") && !strings.HasSuffix(c, "--scope user")) {
			t.Fatalf("unexpected command %q", c)
		}
	}
	mcp, _ := os.ReadFile(filepath.Join(dir, "plugin", ".mcp.json"))
	var m struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
		} `json:"mcpServers"`
	}
	if json.Unmarshal(mcp, &m) != nil || m.MCPServers["cuejack"].Command != s.Command ||
		!slices.Equal(m.MCPServers["cuejack"].Args, []string{"--state-dir", s.StateDir, "mcp", "--client", "claude"}) {
		t.Fatalf(".mcp.json = %s", mcp)
	}
	config, _ := os.ReadFile(filepath.Join(dir, "plugin", "hooks", "config.js"))
	if !strings.Contains(string(config), `export const agentSocket = "`+s.AgentSocket+`"`) {
		t.Fatalf("config.js = %s", config)
	}
	// The PermissionRequest command hook beside the Mod.
	var hooks struct {
		Modules []string `json:"modules"`
		Hooks   map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type, Command string
				Timeout       int
			} `json:"hooks"`
		} `json:"hooks"`
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "plugin", "hooks", "hooks.json"))
	if err := json.Unmarshal(raw, &hooks); err != nil || !slices.Equal(hooks.Modules, []string{"./register.js"}) || len(hooks.Hooks) != 1 ||
		len(hooks.Hooks["PermissionRequest"]) != 1 || hooks.Hooks["PermissionRequest"][0].Matcher != "*" {
		t.Fatalf("hooks.json = %s", raw)
	}
	if h := hooks.Hooks["PermissionRequest"][0].Hooks; len(h) != 1 || h[0].Type != "command" || h[0].Timeout != HookTimeout ||
		h[0].Command != "'"+s.Command+"' --state-dir '"+s.StateDir+"' __prompt-hook --client claude" {
		t.Fatalf("hook = %+v", h)
	}
	if got := PromptHookCommand("/a b/it's", "/s"); got != `'/a b/it'\''s' --state-dir '/s' __prompt-hook --client claude` {
		t.Fatalf("quoted command = %s", got)
	}
	for _, name := range []string{"hooks/register.js", "hooks/logic.js", "hooks/view.js", "hooks/draw.jsx", "hooks/marks.js", "hooks/hooks.json", "types/index.d.ts",
		"assets/mark.png", "assets/mark-dark.png", "assets/mark-needs-you.png", "assets/mark-needs-you-dark.png"} {
		if _, err := os.Stat(filepath.Join(dir, "plugin", name)); err != nil {
			t.Fatal(err)
		}
	}
	// The state directory integrate created is private, as the daemon requires,
	// and only the marketplace directory was written under it.
	if info, err := os.Stat(s.StateDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("state directory: %v %v", info.Mode(), err)
	}
	entries, _ := os.ReadDir(s.StateDir)
	if len(entries) != 1 || entries[0].Name() != "integrations" {
		t.Fatalf("state directory holds %v", entries)
	}

	f.commands = nil
	if again, err := Install(ctx, f.run, s); err != nil || len(again) != 0 {
		t.Fatalf("repeat = %v, %v", again, err)
	}
	for _, c := range f.commands {
		if !strings.HasSuffix(c, "--json") && c != "--version" {
			t.Fatalf("a repeat ran %q", c)
		}
	}
	st, err := Inspect(ctx, f.run, s)
	if err != nil || !st.Supported || !st.Installed || !st.Enabled || !st.Current || st.MarketplacePath != dir || st.Skill != skill.Current {
		t.Fatalf("status = %+v, %v", st, err)
	}
	// The personal skill links to the shared copy; the plugin has no skill.
	shared, link, err := s.skillPaths()
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(link); err != nil || target != shared {
		t.Fatalf("link = %q %v", target, err)
	}
	skillPath := filepath.Join(shared, "SKILL.md")
	if b, _ := os.ReadFile(skillPath); string(b) != string(skill.Text) {
		t.Fatalf("SKILL.md = %q", b)
	}
	if err := os.WriteFile(skillPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err := Inspect(ctx, f.run, s); err != nil || !st.Current || st.Skill != skill.Outdated || st.SkillLink != skill.Outdated {
		t.Fatalf("outdated status = %+v, %v", st, err)
	}
	if changes, err := Install(ctx, f.run, s); err != nil || len(changes) != 1 {
		t.Fatalf("skill update = %v, %v", changes, err)
	}
	if b, _ := os.ReadFile(skillPath); string(b) != string(skill.Text) {
		t.Fatalf("SKILL.md after update = %q", b)
	}

	// A new binary rewrites the files only; a disabled plugin is enabled.
	s.Command = "/usr/local/bin/cuejack"
	f.plugins[PluginID] = false
	if changes, err := Install(ctx, f.run, s); err != nil || len(changes) != 4 || !strings.Contains(changes[2], "enabled "+PluginID) ||
		!strings.Contains(changes[3], "refreshed "+NoticesID) {
		t.Fatalf("update = %v, %v", changes, err)
	}
	// A disabled companion alone is enabled.
	f.plugins[NoticesID] = false
	if changes, err := Install(ctx, f.run, s); err != nil || len(changes) != 1 || changes[0] != "enabled "+NoticesID {
		t.Fatalf("companion enable = %v, %v", changes, err)
	}

	removed, err := UninstallAt(ctx, f.run, Setup{StateDir: s.StateDir})
	if err != nil || len(removed) != 6 || len(f.markets) != 0 || len(f.plugins) != 0 {
		t.Fatalf("remove = %v, %v (%+v %+v)", removed, err, f.markets, f.plugins)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("marketplace directory left: %v", err)
	}
	if again, err := UninstallAt(ctx, f.run, Setup{StateDir: s.StateDir}); err != nil || len(again) != 0 {
		t.Fatalf("repeat remove = %v, %v", again, err)
	}
}

// Integrate refuses a Claude Code without Mods and a cuejack-local
// marketplace of another state directory, changing nothing; remove leaves
// the other one alone.
func TestInstallRefusals(t *testing.T) {
	ctx := context.Background()
	f, s := newFake(), setup(t)
	f.version = "2.1.286 (Claude Code)"
	if _, err := Install(ctx, f.run, s); err == nil || !strings.Contains(err.Error(), "2.1.287 or later") {
		t.Fatalf("old version: %v", err)
	}
	f.version = "2.1.287 (Claude Code)"
	f.markets[Marketplace] = "/elsewhere/integrations/claude"
	if _, err := Install(ctx, f.run, s); err == nil || !strings.Contains(err.Error(), "/elsewhere") {
		t.Fatalf("foreign marketplace: %v", err)
	}
	if _, err := os.Stat(Dir(s.StateDir)); !os.IsNotExist(err) {
		t.Fatal("a refused install wrote files")
	}
	if removed, err := UninstallAt(ctx, f.run, Setup{StateDir: s.StateDir}); err == nil || !strings.Contains(err.Error(), "/elsewhere") ||
		len(removed) != 0 || f.markets[Marketplace] == "" {
		t.Fatalf("remove touched another state's marketplace: %v %v", removed, err)
	}
	long := Setup{Command: s.Command, StateDir: s.StateDir, AgentSocket: "/" + strings.Repeat("x", 120)}
	if _, err := Install(ctx, newFake().run, long); err == nil || !strings.Contains(err.Error(), "shorter --state-dir") {
		t.Fatalf("long socket: %v", err)
	}
	for in, want := range map[string]string{"2.1.290 (Claude Code)": "2.1.290", "10.0.1": "10.0.1"} {
		if v, err := ParseVersion(in); err != nil || v.String() != want {
			t.Fatalf("%q = %v, %v", in, v, err)
		}
	}
	if _, err := ParseVersion("claude"); err == nil {
		t.Fatal("parsed a non-version")
	}
}

// --remove from one state directory refuses, changing nothing, while the
// plugin is installed from another: the marketplace path and the
// folder the plugin is read from both name the owner.
func TestRemoveRefusesAnotherStatesInstall(t *testing.T) {
	ctx := context.Background()
	f, a, b := newFake(), setup(t), setup(t)
	if _, err := Install(ctx, f.run, a); err != nil {
		t.Fatal(err)
	}
	f.commands = nil
	removed, err := UninstallAt(ctx, f.run, Setup{StateDir: b.StateDir})
	if err == nil || !strings.Contains(err.Error(), Dir(a.StateDir)) || !strings.Contains(err.Error(), "nothing was changed") || len(removed) != 0 {
		t.Fatalf("remove from B = %v, %v", removed, err)
	}
	for _, c := range f.commands {
		if !strings.HasSuffix(c, "--json") {
			t.Fatalf("a refused remove ran %q", c)
		}
	}
	if !f.plugins[PluginID] || f.markets[Marketplace] != Dir(a.StateDir) {
		t.Fatalf("A's install was touched: %+v %+v", f.plugins, f.markets)
	}
	if _, err := os.Stat(Dir(a.StateDir)); err != nil {
		t.Fatal(err)
	}
	// With the marketplace gone, the plugin's folder still names its owner.
	delete(f.markets, Marketplace)
	f.readFrom = filepath.Join(Dir(a.StateDir), "plugin")
	if _, err := UninstallAt(ctx, f.run, Setup{StateDir: b.StateDir}); err == nil || !f.plugins[PluginID] {
		t.Fatalf("orphaned plugin of A removed from B: %v", err)
	}
	// A's own remove works.
	if removed, err := UninstallAt(ctx, f.run, Setup{StateDir: a.StateDir}); err != nil || len(removed) != 5 || f.plugins[PluginID] || f.plugins[NoticesID] {
		t.Fatalf("remove from A = %v, %v", removed, err)
	}
}

// Both harnesses keep the same physical skill until their final removal.
func TestClaudeSharedSkillRemovalOrders(t *testing.T) {
	for _, claudeFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(claudeFirst), func(t *testing.T) {
			f, s := newFake(), setup(t)
			ctx := context.Background()
			codexHome := os.Getenv("CODEX_HOME")
			if _, err := skills.Install(codex.SkillDir(codexHome), codex.ConfigPath(codexHome)); err != nil {
				t.Fatal(err)
			}
			if _, err := Install(ctx, f.run, s); err != nil {
				t.Fatal(err)
			}
			shared, link, err := s.skillPaths()
			if err != nil {
				t.Fatal(err)
			}
			if codex.SkillDir(codexHome) != shared {
				t.Fatal("two skill copies")
			}
			removeClaude := func() {
				t.Helper()
				if _, err := UninstallAt(ctx, f.run, Setup{StateDir: s.StateDir}); err != nil {
					t.Fatal(err)
				}
			}
			removeCodex := func() {
				t.Helper()
				if _, err := codex.UninstallSkill(codexHome); err != nil {
					t.Fatal(err)
				}
			}
			if claudeFirst {
				removeClaude()
			} else {
				removeCodex()
			}
			if state, err := skills.Inspect(shared); err != nil || state != skill.Current {
				t.Fatal(state, err)
			}
			if !claudeFirst {
				if target, err := os.Readlink(link); err != nil || target != shared {
					t.Fatal(target, err)
				}
			}
			if claudeFirst {
				removeCodex()
			} else {
				removeClaude()
			}
			if state, err := skills.Inspect(shared); err != nil || state != skill.Absent {
				t.Fatal(state, err)
			}
			if _, err := os.Lstat(link); !os.IsNotExist(err) {
				t.Fatalf("link left: %v", err)
			}
		})
	}
}

func TestClaudeForeignSkillAndLinkRefusal(t *testing.T) {
	for _, kind := range []string{"shared-directory", "shared-link", "link-directory", "link-file", "link-elsewhere"} {
		t.Run(kind, func(t *testing.T) {
			f, s := newFake(), setup(t)
			ctx := context.Background()
			shared, link, err := s.skillPaths()
			if err != nil {
				t.Fatal(err)
			}
			foreign := shared
			if strings.HasPrefix(kind, "link-") {
				foreign = link
			}
			if err := os.MkdirAll(filepath.Dir(foreign), 0o755); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "shared-link", "link-elsewhere":
				err = os.Symlink("/foreign/owner", foreign)
			case "link-file":
				err = os.WriteFile(foreign, []byte("owner"), 0o644)
			default:
				err = os.Mkdir(foreign, 0o755)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := Plan(ctx, f.run, s); err == nil || !strings.Contains(err.Error(), "foreign") {
				t.Fatal(err)
			}
			if changes, err := Install(ctx, f.run, s); err == nil || len(changes) != 0 {
				t.Fatal(changes, err)
			}
			if _, err := os.Lstat(foreign); err != nil {
				t.Fatal(err)
			}
			st, err := Inspect(ctx, f.run, s)
			if err != nil {
				t.Fatal(err)
			}
			if foreign == shared && st.Skill != skill.Foreign || foreign == link && st.SkillLink != skill.Foreign {
				t.Fatalf("status = %+v", st)
			}
		})
	}
}

func TestClaudeRemoveKeepsForeignLink(t *testing.T) {
	f, s := newFake(), setup(t)
	ctx := context.Background()
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	shared, link, err := s.skillPaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/owner/elsewhere", link); err != nil {
		t.Fatal(err)
	}
	changes, err := UninstallAt(ctx, f.run, Setup{StateDir: s.StateDir})
	if err != nil || !strings.Contains(strings.Join(changes, "\n"), "skill link: left") {
		t.Fatal(changes, err)
	}
	if got, err := os.Readlink(link); err != nil || got != "/owner/elsewhere" {
		t.Fatal(got, err)
	}
	if state, err := skills.Inspect(shared); err != nil || state != skill.Absent {
		t.Fatal(state, err)
	}
}

func TestClaudePinnedSkillRoots(t *testing.T) {
	f, s := newFake(), setup(t)
	ctx := context.Background()
	s.Home = t.TempDir()
	s.ConfigDir = filepath.Join(t.TempDir(), "config")
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	shared, link, err := s.skillPaths()
	if err != nil {
		t.Fatal(err)
	}
	if shared != filepath.Join(s.Home, ".agents/skills/cuejack") || link != filepath.Join(s.ConfigDir, "skills/cuejack") {
		t.Fatal(shared, link)
	}
	if InstalledSkillHome(s.StateDir) != s.Home {
		t.Fatal("skill HOME not stored")
	}
	if _, err := UninstallAt(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if state, err := skills.Inspect(shared); err != nil || state != skill.Absent {
		t.Fatal(state, err)
	}
}

func TestALinkedBinaryIsTheSameBinary(t *testing.T) {
	ctx := context.Background()
	f, s := newFake(), setup(t)
	bin := filepath.Join(filepath.Dir(s.StateDir), "bin")
	target, link, other := filepath.Join(bin, "app", "cuejack"), filepath.Join(bin, "cuejack"), filepath.Join(bin, "other")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{target, other} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	s.Command = link
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	mcpPath := filepath.Join(Dir(s.StateDir), "plugin", ".mcp.json")
	written, _ := os.ReadFile(mcpPath)
	daemon := s
	daemon.Command = target
	for name, setup := range map[string]Setup{"cli": s, "daemon": daemon} {
		if st, err := Inspect(ctx, f.run, setup); err != nil || !st.Current {
			t.Fatalf("%s: %+v, %v", name, st, err)
		}
	}
	if again, err := Install(ctx, f.run, daemon); err != nil || len(again) != 0 {
		t.Fatalf("repeat from the target = %v, %v", again, err)
	}
	if now, _ := os.ReadFile(mcpPath); !bytes.Equal(now, written) || !strings.Contains(string(now), link) {
		t.Fatalf(".mcp.json = %s", now)
	}
	// An update keeps the written command.
	daemon.Preapprove = []string{"tasks"}
	if changes, err := Install(ctx, f.run, daemon); err != nil || len(changes) == 0 {
		t.Fatalf("update from the target = %v, %v", changes, err)
	}
	if now, _ := os.ReadFile(mcpPath); !bytes.Equal(now, written) {
		t.Fatalf("the update rewrote the command: %s", now)
	}
	daemon.Command = other
	if st, err := Inspect(ctx, f.run, daemon); err != nil || st.Current {
		t.Fatalf("another binary: %+v, %v", st, err)
	}
}

// An update over a command inside a Homebrew keg writes the stable path, so the
// plugin outlives the keg.
func TestAnUpdateLeavesAKeg(t *testing.T) {
	prefix := t.TempDir()
	kegs, opt := filepath.Join(prefix, "Cellar", "cuejack"), filepath.Join(prefix, "opt")
	for _, version := range []string{"1", "2"} {
		if err := os.MkdirAll(filepath.Join(kegs, version), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(kegs, version, "cuejack"), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(kegs, "1"), opt); err != nil {
		t.Fatal(err)
	}
	f, s := newFake(), setup(t)
	s.Command = filepath.Join(kegs, "1", "cuejack")
	if _, err := Install(t.Context(), f.run, s); err != nil {
		t.Fatal(err)
	}
	s.Command = filepath.Join(opt, "cuejack")
	if changes, err := Install(t.Context(), f.run, s); err != nil || len(changes) == 0 {
		t.Fatal(changes, err)
	}
	if err := errors.Join(os.Remove(opt), os.Symlink(filepath.Join(kegs, "2"), opt), os.RemoveAll(filepath.Join(kegs, "1"))); err != nil {
		t.Fatal(err)
	}
	if c := installedCommand(s.StateDir); c != s.Command {
		t.Fatal(c)
	} else if _, err := os.Stat(c); err != nil {
		t.Fatal(err)
	}
}

// A directory marketplace and Claude's loaded cache are independent artifacts.
func TestLoadedCacheRefresh(t *testing.T) {
	ctx := t.Context()
	f, s := newFake(), setup(t)
	f.cache = filepath.Join(t.TempDir(), "cache")
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	loaded := filepath.Join(f.cache, "hooks/register.js")
	original, err := os.ReadFile(loaded)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(f.cache, ".claude-plugin/plugin.json")
	manifest, _ := os.ReadFile(manifestPath)
	if err := os.WriteFile(manifestPath, []byte(`{"name":"cuejack","version":"0.1.0"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loaded, []byte("old cached code"), 0600); err != nil {
		t.Fatal(err)
	}
	st, steps, err := Plan(ctx, f.run, s)
	if err != nil || !st.SourceCurrent || st.LoadedCurrent || st.Current || len(steps) != 1 || steps[0].Kind != "update" {
		t.Fatal(st, steps, err)
	}
	// A dry run must not touch the stale loaded files.
	if b, _ := os.ReadFile(loaded); string(b) != "old cached code" {
		t.Fatal("Plan wrote the cache")
	}
	f.keepCache = true
	if _, err := Install(ctx, f.run, s); err == nil || !strings.Contains(err.Error(), "loaded current: false") {
		t.Fatal("unverified CLI success", err)
	}
	if b, _ := os.ReadFile(loaded); string(b) != "old cached code" {
		t.Fatal("installer wrote the cache itself")
	}
	f.keepCache = false
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(loaded); !bytes.Equal(b, original) {
		t.Fatal("CLI update did not refresh cached payload")
	}
	// Generated configuration is versioned too, and an update changes cache bytes.
	s.Preapprove = []string{"tasks"}
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(manifestPath); bytes.Equal(b, manifest) {
		t.Fatal("changed payload retained its version")
	}
	if st, err := Inspect(ctx, f.run, s); err != nil || !st.SourceCurrent || !st.LoadedCurrent || !st.Current {
		t.Fatal(st, err)
	}
	f.commands = nil
	if changes, err := Install(ctx, f.run, s); err != nil || len(changes) != 0 {
		t.Fatal(changes, err)
	}
	for _, cmd := range f.commands {
		if strings.Contains(cmd, "plugin update") {
			t.Fatal("current payload was refreshed again")
		}
	}
}

func TestUnreadablePreapprovalIsUnknown(t *testing.T) {
	ctx := context.Background()
	f, s := newFake(), setup(t)
	s.Preapprove = []string{"delegate", "notices"}
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	st, err := Inspect(ctx, f.run, s)
	if err != nil || !st.Installed || st.PreapprovalUnknown != "" || strings.Join(st.Preapproved, ",") != "delegate,notices" {
		t.Fatalf("readable: %+v %v", st, err)
	}
	config := filepath.Join(st.ReadFrom, "hooks", "config.js")
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(config, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err = Inspect(ctx, f.run, s)
	if err != nil || !st.Installed || st.PreapprovalUnknown == "" || len(st.Preapproved) != 0 {
		t.Fatalf("unreadable: %+v %v", st, err)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("export const agentSocket = \"/s\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err = Inspect(ctx, f.run, s); err != nil || st.PreapprovalUnknown != "" || len(st.Preapproved) != 0 {
		t.Fatalf("older file: %+v %v", st, err)
	}
}

func TestConfigNamesTheUsageHook(t *testing.T) {
	ctx := context.Background()
	f, s := newFake(), setup(t)
	files, err := s.files()
	if err != nil {
		t.Fatal(err)
	}
	argv, _ := json.Marshal([]string{s.Command, "--state-dir", s.StateDir, harness.UsageHookCommand, "--client", Name})
	if line := "export const usageHook = " + string(argv) + "\n"; !strings.Contains(string(files["plugin/hooks/config.js"]), line) {
		t.Fatalf("config.js = %s", files["plugin/hooks/config.js"])
	}
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	st, err := Inspect(ctx, f.run, s)
	if err != nil || !slices.Equal(st.UsageHook, UsageHookArgv(s.Command, s.StateDir)) {
		t.Fatalf("status %+v %v", st.UsageHook, err)
	}
	config := filepath.Join(st.ReadFrom, "hooks", "config.js")
	if err := os.WriteFile(config, []byte("export const agentSocket = \"/s\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err = Inspect(ctx, f.run, s); err != nil || len(st.UsageHook) != 0 {
		t.Fatalf("an older plugin: %+v %v", st.UsageHook, err)
	}
}

// relativeImport is a static or dynamic import of a module by a relative path.
var relativeImport = regexp.MustCompile(`(?:\bfrom|\bimport\(?)\s*['"](\.\.?/[^'"]+)['"]`)

// The installed plugin, as Install writes it, holds every module its modules
// import by a relative path: Claude Code loads no Mod when one is missing.
func TestInstalledModImportsResolve(t *testing.T) {
	ctx, f, s := context.Background(), newFake(), setup(t)
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	// Each plugin loads from its own folder: an import stays inside it.
	for _, p := range marketPlugins {
		root := filepath.Join(Dir(s.StateDir), p.Dir)
		checked := 0
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || (filepath.Ext(path) != ".js" && filepath.Ext(path) != ".jsx") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range relativeImport.FindAllStringSubmatch(string(b), -1) {
				checked++
				target := filepath.Join(filepath.Dir(path), m[1])
				if _, err := os.Stat(target); err != nil || !strings.HasPrefix(target, root+string(filepath.Separator)) {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s: %s imports %s, which the installed plugin does not hold", p.ID, rel, m[1])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if checked == 0 {
			t.Fatalf("no relative import found in the installed %s", p.ID)
		}
	}
}

// The companion is part of the install: the marketplace lists it, its
// config names the agent socket, and a stale loaded copy of it alone makes
// the install not current and plans its refresh.
func TestNoticesCompanionIsInstalledAndChecked(t *testing.T) {
	ctx, f, s := context.Background(), newFake(), setup(t)
	f.cache = filepath.Join(t.TempDir(), "cache")
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	market, _ := os.ReadFile(filepath.Join(Dir(s.StateDir), ".claude-plugin", "marketplace.json"))
	if !strings.Contains(string(market), `"source": "./notices"`) || !strings.Contains(string(market), `"name": "cuejack-notices"`) {
		t.Fatalf("marketplace.json = %s", market)
	}
	config, _ := os.ReadFile(filepath.Join(f.cacheOf(NoticesID), "hooks", "config.js"))
	if !strings.Contains(string(config), `export const agentSocket = "`+s.AgentSocket+`"`) {
		t.Fatalf("companion config.js = %s", config)
	}
	if err := os.WriteFile(filepath.Join(f.cacheOf(NoticesID), "hooks", "register.js"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, steps, err := Plan(ctx, f.run, s)
	if err != nil || st.Current || !st.LoadedCurrent || st.Notices.LoadedCurrent || len(steps) != 1 || steps[0].Plugin != NoticesID || steps[0].Kind != "update" {
		t.Fatalf("stale companion: %+v %+v %v", st, steps, err)
	}
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	if st, err := Inspect(ctx, f.run, s); err != nil || !st.Current || !st.Notices.Enabled {
		t.Fatalf("after refresh: %+v %v", st, err)
	}
}

// The card modules have one source; Claude Code loads each plugin from its own
// folder, so both installed plugins have every one of them beside their own.
func TestBothPluginsHaveTheSharedCardModules(t *testing.T) {
	f, s := newFake(), setup(t)
	if _, err := Install(context.Background(), f.run, s); err != nil {
		t.Fatal(err)
	}
	shared, err := claudecode.Files.ReadDir("shared")
	if err != nil || len(shared) == 0 {
		t.Fatalf("shared modules: %v %v", shared, err)
	}
	for _, e := range shared {
		want, err := claudecode.Files.ReadFile("shared/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range marketPlugins {
			if _, err := claudecode.Files.ReadFile(p.Dir + "/hooks/" + e.Name()); err == nil {
				t.Errorf("%s has its own %s", p.Dir, e.Name())
			}
			got, err := os.ReadFile(filepath.Join(Dir(s.StateDir), p.Dir, "hooks", e.Name()))
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("installed %s/hooks/%s: %v", p.Dir, e.Name(), err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(Dir(s.StateDir), "shared")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the shared folder itself is installed: %v", err)
	}
}

// Status lists each installed plugin the owner disabled, the companion
// included, for the release to leave as it is.
func TestStatusListsDisabledPlugins(t *testing.T) {
	ctx, f, s := context.Background(), newFake(), setup(t)
	if _, err := Install(ctx, f.run, s); err != nil {
		t.Fatal(err)
	}
	f.plugins[NoticesID] = false
	st, err := Inspect(ctx, f.run, s)
	if err != nil || !st.Current || !st.Enabled || st.Notices.Enabled || !slices.Equal(st.Disabled, []string{NoticesID}) {
		t.Fatalf("status = %+v, %v", st, err)
	}
	f.plugins[PluginID] = false
	if st, err := Inspect(ctx, f.run, s); err != nil || !slices.Equal(st.Disabled, []string{PluginID, NoticesID}) {
		t.Fatalf("both disabled = %+v, %v", st.Disabled, err)
	}
}

// With no marketplace and no folder named, nothing shows that this state
// owns a plugin: remove refuses, names the missing evidence and runs no
// uninstall, for the Mod and its companion alike.
func TestRemoveNeedsEvidenceOfOwnership(t *testing.T) {
	ctx := context.Background()
	for _, id := range []string{PluginID, NoticesID} {
		f, s := newFake(), setup(t)
		f.plugins[id] = true
		_, err := UninstallAt(ctx, f.run, Setup{StateDir: s.StateDir})
		if err == nil || !strings.Contains(err.Error(), "names neither its folder nor a "+Marketplace+" marketplace") || !f.plugins[id] {
			t.Fatalf("%s: %v %+v", id, err, f.plugins)
		}
		for _, c := range f.commands {
			if strings.Contains(c, "uninstall") {
				t.Fatalf("%s: ran %q", id, c)
			}
		}
	}
}
