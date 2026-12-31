package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// integrate mcp prints, for each client, valid JSON that runs this binary
// in join mode with the state directory; it writes nothing.
func TestIntegrateMCPPrints(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, _, err := run(dir, "integrate", "mcp"); err == nil || !strings.Contains(err.Error(), "--print") {
		t.Fatal(err)
	}
	if _, _, err := run(dir, "integrate", "mcp", "--print", "--client", "zed"); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	self, _ = filepath.EvalSymlinks(self)
	all, _, err := run(dir, "integrate", "mcp", "--print")
	if err != nil || !strings.HasPrefix(all, mcp.ClientNote(harnesses)+"\n") {
		t.Fatal(all, err)
	}
	for _, name := range mcp.ClientNames(harnesses) {
		out, stderr, err := run(dir, "integrate", "mcp", "--print", "--client", name)
		if err != nil || !strings.Contains(stderr, mcp.ClientNote(harnesses)) || !strings.Contains(all, out) {
			t.Fatal(name, out, stderr, err)
		}
		server := printedServer(t, name, out)
		want := []string{"--state-dir", dir, "mcp", "--originator"}
		if server.Command != self || !filepath.IsAbs(server.Command) || strings.Join(server.Args, " ") != strings.Join(want, " ") {
			t.Fatalf("%s: %+v", name, server)
		}
	}
	// Named here: the list above is what the code gives.
	out, stderr, err := run(dir, "integrate", "mcp", "--print", "--client", "antigravity")
	if err != nil || !strings.Contains(stderr, "paste into a terminal and run it.") {
		t.Fatal(stderr, err)
	}
	if s, want := printedServer(t, "antigravity", out), []string{"--state-dir", dir, "mcp", "--originator"}; s.Command != self || !slices.Equal(s.Args, want) {
		t.Fatalf("%q", out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("integrate mcp wrote %v", entries)
	}
	// The default state directory is left out.
	for _, c := range mcp.ClientConfigs(harnesses, self, "") {
		if s := printedServer(t, c.Client, c.Text); strings.Join(s.Args, " ") != "mcp --originator" {
			t.Fatal(s)
		}
	}
}

type printedEntry struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// printedServer decodes one client's configuration in that client's form.
func printedServer(t *testing.T, client, text string) printedEntry {
	t.Helper()
	if client == "antigravity" { // agy's own command, not a file
		words, err := exec.Command("/bin/sh", "-c", "for w in "+strings.TrimSpace(text)+`; do printf '%s\n' "$w"; done`).Output()
		add, server, ok := strings.Cut(string(words), "\n--\n")
		if err != nil || !ok || add != "agy\nmcp\nadd\ncuejack" {
			t.Fatalf("%s: %v\n%s", client, err, text)
		}
		args := strings.Split(strings.TrimSpace(server), "\n")
		return printedEntry{Command: args[0], Args: args[1:]}
	}
	var doc map[string]map[string]printedEntry
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("%s: not JSON: %v\n%s", client, err, text)
	}
	key := "mcpServers"
	if client == "vscode" {
		key = "servers"
	}
	server, ok := doc[key]["cuejack"]
	if !ok || len(doc) != 1 {
		t.Fatalf("%s: %s", client, text)
	}
	if (server.Type == "stdio") != (client != "windsurf" && client != "generic") {
		t.Fatalf("%s: type %q", client, server.Type)
	}
	return server
}

// A client run from the printed configuration joins, delegates, waits for a
// notice with waitSeconds and leaves, against a test daemon.
func TestPrintedMCPConfigRunsAJoinModeClient(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	profile := host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
		Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return local.ServeWithOptions(ctx, dir, ready, local.Options{Config: host.ProfilesConfig(harnesses, []host.Profile{profile}),
			MCP: func(svc *service.Service) local.MCPRelay {
				return mcp.NewRelayed(mcp.AgentService(svc), nil, "test", io.Discard)
			}})
	})
	defer stop()
	work := filepath.Join(dir, "work")
	os.Mkdir(work, 0o700)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", work, "-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	out, _, err := run(dir, "integrate", "mcp", "--print", "--client", "cursor")
	if err != nil {
		t.Fatal(err)
	}
	server := printedServer(t, "cursor", out)
	desk, other := printedClient(t, server), printedClient(t, server)
	h := tool(t, desk, "join", map[string]any{"name": "desk", "cwd": work})["handle"].(string)
	o := tool(t, other, "join", map[string]any{"name": "other", "cwd": work})["handle"].(string)
	if d := tool(t, desk, "delegate", map[string]any{"handle": h, "profile": "fake", "cwd": work, "brief": "look around"}); d["taskId"] == nil {
		t.Fatal(d)
	}
	polled := make(chan map[string]any, 1)
	go func() { polled <- tool(t, desk, "notices", map[string]any{"handle": h, "waitSeconds": 20}) }()
	time.Sleep(300 * time.Millisecond)
	tool(t, other, "send", map[string]any{"handle": o, "to": h, "text": "hello desk"})
	select {
	case got := <-polled:
		if !strings.Contains(mustJSON(got), "hello desk") {
			t.Fatal(got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("notices did not return")
	}
	for _, c := range []struct {
		p *acp.Peer
		h string
	}{{desk, h}, {other, o}} {
		if left := tool(t, c.p, "leave", map[string]any{"handle": c.h}); left["state"] == nil {
			t.Fatal(left)
		}
	}
}

// printedClient runs the printed command (the test binary in its cli role,
// with the printed arguments) as an MCP client would, over stdio.
func printedClient(t *testing.T, server printedEntry) *acp.Peer {
	t.Helper()
	args, _ := json.Marshal(server.Args)
	cmd := exec.Command(server.Command)
	cmd.Env = append(os.Environ(), roleEnv+"=cli", "CUEJACK_CLI_TEST_ARGS="+string(args))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); cmd.Wait() })
	p := acp.NewPeer(stdout, stdin, func(acp.Frame) error { return nil })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out map[string]any
	if err := p.Call(ctx, "initialize", map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]string{"name": "Cursor", "version": "1"}, "capabilities": map[string]any{}}, &out); err != nil {
		t.Fatal(err)
	}
	return p
}

func tool(t *testing.T, p *acp.Peer, name string, args map[string]any) map[string]any {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out struct {
		IsError    bool           `json:"isError"`
		Structured map[string]any `json:"structuredContent"`
		Content    []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := p.Call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &out); err != nil {
		t.Error(name, err)
		return nil
	}
	if out.IsError {
		t.Errorf("%s: %s", name, out.Content[0].Text)
		return nil
	}
	return out.Structured
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
