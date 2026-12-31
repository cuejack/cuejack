package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

func TestProfileCommandsThroughTheDaemon(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-prof-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	freshPath(t, filepath.Join(dir, "tasks.db"))
	path := filepath.Join(dir, "profiles.json")
	// The adapter is not executable, so the daemon's discovery never
	// starts it; writes and listings do not need it.
	owner := `{"providers": {"claude": {"path": "/bin/sh", "adapter": {"command": ["/nonexistent/claude-agent-acp"]}, "models": ["m1", "m2"]}},
 "profiles": [{"name": "review", "purpose": "the owner's", "provider": "claude"}]}`
	if err := os.WriteFile(path, []byte(owner), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, []string{"--state-dir", dir, "daemon", "serve"}, io.Discard, io.Discard, "test-version")
	}()
	t.Cleanup(func() { cancel(); <-done })
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	digest := func() string {
		h, err := c.Health(ctx)
		if err != nil {
			return ""
		}
		return h["profilesDigest"]
	}
	for deadline := time.Now().Add(90 * time.Second); digest() == ""; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the daemon did not start")
		}
	}
	same := func(what string) {
		t.Helper()
		if want, _ := host.ReadProfilesDigest(path); digest() != want {
			t.Fatalf("%s: the daemon reports %s, the file is %s", what, digest(), want)
		}
	}

	out, _, err := run(dir, "profile", "create", "mine", "--purpose", "work", "--provider", "claude", "--model", "m2", "--keep-session")
	if err != nil || !strings.Contains(out, "profile mine created") || !strings.Contains(out, "the daemon runs with it now") {
		t.Fatalf("create: %v\n%s", err, out)
	}
	same("after the create")
	if _, _, err := run(dir, "profile", "create", "x", "--originator", "orig", "--purpose", "p"); err == nil ||
		!strings.Contains(err.Error(), "flag provided but not defined: -originator") {
		t.Fatalf("profile create took --originator: %v", err)
	}
	if _, _, err := run(dir, "provider", "set", "claude", "--models", "m1"); err == nil || !strings.Contains(err.Error(), "do not load") {
		// m2 is the profile's model: the narrowing does not load.
		t.Fatalf("a narrowing that breaks a profile: %v", err)
	}
	if out, _, err := run(dir, "profile", "edit", "review", "--model", "m2", "--adapter", "/nonexistent/acp", "--env", "A=1"); err != nil || !strings.Contains(out, "profile review changed") {
		t.Fatalf("edit: %v\n%s", err, out)
	}
	same("after the edit")

	// A generic profile's autoAllow.
	autoAllow := func() []string {
		t.Helper()
		cfg, err := host.LoadConfig(harnesses, path)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range cfg.Profiles {
			if p.Name == "door" {
				return p.AutoAllow
			}
		}
		t.Fatal("no profile door")
		return nil
	}
	if out, _, err := run(dir, "profile", "create", "door", "--purpose", "a generic agent", "--adapter", "/nonexistent/agent",
		"--auto-allow", "mcp_cuejack_executor_task_done", "--auto-allow", "mcp_cuejack_executor_send"); err != nil || !strings.Contains(out, "profile door created") {
		t.Fatalf("create with --auto-allow: %v\n%s", err, out)
	}
	if got := strings.Join(autoAllow(), ","); got != "mcp_cuejack_executor_task_done,mcp_cuejack_executor_send" {
		t.Fatalf("autoAllow = %s", got)
	}
	if out, _, err := run(dir, "profile", "list"); err != nil || !strings.Contains(out, "door allows without asking: mcp_cuejack_executor_task_done, mcp_cuejack_executor_send") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if _, _, err := run(dir, "profile", "edit", "door", "--auto-allow", "mcp_cuejack_executor_*"); err == nil || !strings.Contains(err.Error(), "there is no pattern") {
		t.Fatalf("a pattern: %v", err)
	}
	if _, _, err := run(dir, "profile", "edit", "door", "--auto-allow", "mcp_cuejack_executor_task_done"); err != nil || strings.Join(autoAllow(), ",") != "mcp_cuejack_executor_task_done" {
		t.Fatalf("edit replaces the list: %v %v", err, autoAllow())
	}
	if _, _, err := run(dir, "profile", "edit", "door", "--unset", "autoAllow"); err != nil || len(autoAllow()) != 0 {
		t.Fatalf("unset: %v %v", err, autoAllow())
	}

	// A hand edit on disk is loaded without a restart.
	b, _ := os.ReadFile(path)
	hand := strings.Replace(string(b), `"purpose": "the owner's"`, `"purpose": "edited by hand"`, 1)
	if err := os.WriteFile(path, []byte(hand), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(dir, "profile", "list")
	if err != nil || !strings.Contains(out, "edited by hand") || !lineWith(out, "mine", "claude") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	same("after the hand edit")
	if out, _, err := run(dir, "profile", "remove", "mine"); err != nil || !strings.Contains(out, "profile mine removed") {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if out, _, err := run(dir, "provider", "list"); err != nil || strings.Contains(out, "mine") {
		t.Fatalf("the removed profile is listed: %v\n%s", err, out)
	}
}

// lineWith reports whether a line of out starts with first and has want.
func lineWith(out, first, want string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, first+" ") && strings.Contains(l, want) {
			return true
		}
	}
	return false
}
