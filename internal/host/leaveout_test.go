package host_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
)

func (e *env) promptLeaving(attempt, nonce, text string, l *harness.LeaveOut) {
	e.t.Helper()
	var v host.TurnView
	if err := e.call(host.MethodPrompt, host.PromptParams{Control: ctl("task-1", attempt), Nonce: nonce, Text: text, LeaveOut: l}, &v); err != nil {
		e.t.Fatalf("prompt: %v\n%s", err, e.dump())
	}
}

// optionsLog is the fake agent's record of each session setup's
// `_meta.claudeCode.options`, one "METHOD JSON" line each.
func (e *env) optionsLog() []string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "options.log"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// sentWith reports the prompt with nonce as the fake agent received it.
func (e *env) sentWith(nonce string) string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "Receipt nonce: "+nonce) {
			return line
		}
	}
	return ""
}

func TestLeaveOutAtEachAdapterStart(t *testing.T) {
	t.Parallel()
	for _, resume := range []string{"1", ""} {
		t.Run("resume="+resume, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, claudeSpec)
			e.start("FAKE_ACP_RESUME=" + resume)
			first := &harness.LeaveOut{Plugins: []string{"discord@market"}, MCPServers: []string{"playwright"}}
			e.promptLeaving("att-1", "nonce-lo-1", "hello", first)
			e.phase(host.PhaseEnded)
			const line1 = "Not loaded in this session: plugin discord@market, MCP server playwright (owner setting)."
			if got := e.sentWith("nonce-lo-1"); !strings.Contains(got, line1) {
				t.Fatalf("first prompt %q", got)
			}
			// A running adapter keeps its list; the agent was told once.
			e.promptLeaving("att-2", "nonce-lo-2", "more", &harness.LeaveOut{MCPServers: []string{"other"}})
			e.phase(host.PhaseEnded)
			if got := e.sentWith("nonce-lo-2"); got == "" || strings.Contains(got, "Not loaded") {
				t.Fatalf("second prompt to the same adapter %q", got)
			}
			e.mustSleep()
			// The pre-wake brings the newest list; the next prompt is the
			// new adapter's first and names it.
			var r host.WakeResult
			if err := e.call(host.MethodWake, host.WakeParams{Incarnation: "inc_test", Signal: host.PrewakeRead, LeaveOut: &harness.LeaveOut{MCPServers: []string{"other"}}}, &r); err != nil || !r.Awake {
				t.Fatalf("wake %+v %v\n%s", r, err, e.dump())
			}
			e.promptLeaving("att-3", "nonce-lo-3", "again", nil)
			e.phase(host.PhaseEnded)
			if got := e.sentWith("nonce-lo-3"); !strings.Contains(got, "Not loaded in this session: MCP server other (owner setting).") {
				t.Fatalf("prompt after the wake %q", got)
			}
			wake := "session/load"
			if resume == "1" {
				wake = "session/resume"
			}
			want := []string{
				`session/new {"askWhenAutoModeCannotCheck":false,"settings":{"deniedMcpServers":[{"serverName":"playwright"}],"enabledPlugins":{"discord@market":false},"remoteControlAtStartup":false}}`,
				wake + ` {"askWhenAutoModeCannotCheck":false,"settings":{"deniedMcpServers":[{"serverName":"other"}],"remoteControlAtStartup":false}}`,
			}
			if got := e.optionsLog(); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("options.log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			lo, _ := e.last(host.RecSessionLoaded)["leaveOut"].(map[string]any)
			if servers, _ := lo["mcpServers"].([]any); len(servers) != 1 || servers[0] != "other" {
				t.Fatalf("session_loaded leaveOut %v", lo)
			}
		})
	}
}

// The host starts its adapter with no list sent: a new host after the old one
// died.
func TestLeaveOutFromTheJournal(t *testing.T) {
	t.Parallel()
	e := newEnv(t, claudeSpec)
	e.start("FAKE_ACP_RESUME=1")
	e.promptLeaving("att-1", "nonce-lj-1", "hello", &harness.LeaveOut{MCPServers: []string{"playwright"}})
	e.phase(host.PhaseEnded)
	e.mustSleep()
	e.killHost()
	e.start("FAKE_ACP_RESUME=1")
	e.promptLeaving("att-2", "nonce-lj-2", "again", nil)
	e.phase(host.PhaseEnded)
	if got := e.sentWith("nonce-lj-2"); !strings.Contains(got, "MCP server playwright (owner setting).") {
		t.Fatalf("prompt from the journaled list %q", got)
	}
	e.mustSleep()
	e.promptLeaving("att-3", "nonce-lj-3", "last", &harness.LeaveOut{})
	e.phase(host.PhaseEnded)
	if got := e.sentWith("nonce-lj-3"); strings.Contains(got, "Not loaded") {
		t.Fatalf("an empty list still named %q", got)
	}
	got := e.optionsLog()
	if len(got) != 3 || !strings.Contains(got[1], "playwright") || got[2] != `session/resume {"askWhenAutoModeCannotCheck":false,"settings":{"remoteControlAtStartup":false}}` {
		t.Fatalf("options.log %q", got)
	}
}

func TestLeaveOutIgnoredWithoutTheCapability(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.promptLeaving("att-1", "nonce-lg-1", "hello", &harness.LeaveOut{MCPServers: []string{"playwright"}})
	e.phase(host.PhaseEnded)
	if got := e.sentWith("nonce-lg-1"); strings.Contains(got, "Not loaded") {
		t.Fatalf("a generic agent was told %q", got)
	}
	if got := e.optionsLog(); len(got) != 1 || got[0] != "session/new null" {
		t.Fatalf("options.log %q", got)
	}
	if _, ok := e.last(host.RecSessionCreated)["leaveOut"]; ok {
		t.Fatal("a generic agent's session record has a leave-out list")
	}
}

// codex is stubbed (/bin/echo). (A relative CODEX_HOME is refused in a
// profile already.)
func TestCodexLeaveOutReachesTheWrapper(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, work string) string // the CODEX_HOME value
	}{
		{"config replaced", func(t *testing.T, _ string) string {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp_servers.ghost]\ncommand = \"g\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return home
		}},
		{"fifo config", func(t *testing.T, _ string) string {
			home := t.TempDir()
			if err := syscall.Mkfifo(filepath.Join(home, "config.toml"), 0o600); err != nil {
				t.Fatal(err)
			}
			return home
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var home string
			e := newEnv(t, func(s *host.Spec) {
				s.Profile.Provider, s.Profile.Path = "codex", "/bin/echo"
				home = c.setup(t, s.Cwd)
				s.Profile.Adapter.Env["CODEX_HOME"] = home
			})
			e.start()
			e.promptLeaving("att-1", "nonce-lc-1", "hello", &harness.LeaveOut{Plugins: []string{"gmail@openai-curated"}, MCPServers: []string{"playwright", "ghost"}})
			e.phase(host.PhaseEnded)
			// A config changed after the start changes nothing either.
			if c.name == "config replaced" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"x\"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			b, err := os.ReadFile(filepath.Join(e.agent, "codex_path"))
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(strings.TrimSpace(string(b)), "app-server")
			cmd.Dir = e.spec.Cwd
			out, err := cmd.Output()
			if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), `-c plugins.gmail@openai-curated.enabled=false app-server`) ||
				strings.Contains(string(out), "mcp_servers.ghost") || strings.Contains(string(out), "mcp_servers.playwright") {
				t.Fatalf("wrapper ran %q, %v", out, err)
			}
			if got := e.sentWith("nonce-lc-1"); !strings.Contains(got, "Not loaded in this session: plugin gmail@openai-curated (owner setting).") || strings.Contains(got, "ghost") {
				t.Fatalf("prompt %q", got)
			}
			lo, _ := e.last(host.RecSessionCreated)["leftOut"].(map[string]any)
			na, _ := lo["notApplied"].([]any)
			if len(na) != 2 {
				t.Fatalf("session_created leftOut %v", lo)
			}
			for i, name := range []string{"ghost", "playwright"} {
				if m := na[i].(map[string]any); m["name"] != name || m["kind"] != harness.EntryMCPServer || m["reason"] != harness.CannotLeaveOut {
					t.Fatalf("session_created leftOut %v", lo)
				}
			}
		})
	}
}
