package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// fakeAgy is an agy that installs a plugin folder as the real one does.
const fakeAgy = "#!/bin/sh\nd=\"$HOME/.gemini/config/plugins\"\n" +
	"[ \"$1 $2\" = 'plugin install' ] && { mkdir -p \"$d\" && rm -rf \"$d/cuejack\" && cp -R \"$3\" \"$d/cuejack\"; exit; }\necho 1.6.4\n"

// setupFakes writes fake harness CLIs, node and npm into a directory and
// returns it with npm's call log. The fake npm's `ci` makes node_modules
// with adapters that run this test binary as the fake ACP agent.
func setupFakes(t *testing.T, codexVersion string) (dir, npmLog string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for k, d := range testenv.HomeDirs {
		t.Setenv(k, filepath.Join(home, d))
		if err := os.Mkdir(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dir = t.TempDir()
	npmLog = filepath.Join(dir, "npm-calls")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agent := "#!/bin/sh\n" + roleEnv + "=agent FAKE_ACP_STATE=" + t.TempDir() + " exec " + self + "\n"
	scripts := map[string]string{
		"claude": fakeClaudePluginScript(dir, "echo '2.1.358 (Claude Code)'", "[]", filepath.Join(dir, "claude-calls"), ""),
		"codex":  "#!/bin/sh\necho \"$*\" >> " + filepath.Join(dir, "codex-calls") + "\n[ \"$1\" = login ] && { echo 'Not logged in' >&2; exit 1; }\necho 'codex-cli " + codexVersion + "'\n",
		"agy":    fakeAgy,
		"node":   "#!/bin/sh\necho v26.0.0\n",
		"npm": "#!/bin/sh\necho \"$* in $PWD\" >> " + npmLog + "\n[ \"$1\" = --version ] && { echo 11.0.0; exit 0; }\n[ \"$1\" = ci ] || exit 2\n" +
			"printf '%s' \"${CJ_LOGIN_ONLY-unset}\" > " + filepath.Join(dir, "npm-env") + "\nmkdir -p node_modules/.bin\n" +
			"for a in claude-agent-acp codex-acp; do cat > node_modules/.bin/$a <<'EOF'\n" + agent + "EOF\nchmod 755 node_modules/.bin/$a; done\n",
	}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir, npmLog
}

// serviceDaemon makes the service run dir's daemon: a stub job and a
// daemon in this process. With reloads it is this build's daemon, which
// loads profiles.json again when it changes; without, it is an
// older build that reports the digest of the file as it was when it
// started. Each `launchctl kill` that succeeds restarts it, as launchd
// would.
func serviceDaemon(t *testing.T, dir string, reloads bool) {
	t.Helper()
	freshPath(t, filepath.Join(dir, "tasks.db"))
	if _, _, err := run(dir, "service", "install"); err != nil {
		t.Fatal(err)
	}
	// The setup read names the daemon's Codex home, as the real probe does.
	setup := service.SetupOptions{SaysSignedOut: func(_ context.Context, p host.Profile) bool { return p.Provider == codex.Name }, Integrations: []service.SetupProbe{{Harness: codex.Name, Name: "Codex",
		Read: func(context.Context) service.SetupIntegration {
			return service.SetupIntegration{Harness: codex.Name, Name: "Codex", State: "current", Home: os.Getenv("CODEX_HOME")}
		}}}}
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	start := func() (stop func()) {
		path := filepath.Join(dir, "profiles.json")
		digest, _ := host.ReadProfilesDigest(path)
		opts := local.Options{Environment: local.Environment{Profiles: digest}, Setup: setup, Harnesses: plugins}
		if reloads {
			profiles, err := host.OpenProfiles(plugins, path, true, nil)
			if err != nil {
				t.Errorf("the daemon does not start: %v", err)
				return func() {}
			}
			opts.Profiles = profiles
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		ready := testenv.NewReady()
		go func() {
			done <- local.ServeWithOptions(ctx, dir, ready, opts)
		}()
		ready.Wait(t, done)
		return func() { cancel(); <-done }
	}
	stop := start()
	quit, watched := make(chan struct{}), make(chan struct{})
	pid := filepath.Join(os.Getenv("STUB_STATE"), "pid")
	// The restart of systemd's install was the start above, no later kill.
	if err := os.WriteFile(pid, []byte("4242\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(watched)
		for {
			select {
			case <-quit:
				return
			case <-time.After(20 * time.Millisecond):
			}
			// A kill that succeeded sets the stub job's pid to 4343.
			if b, _ := os.ReadFile(pid); strings.TrimSpace(string(b)) == "4343" {
				stop()
				stop = start()
				_ = os.WriteFile(pid, []byte("4242\n"), 0o600)
			}
		}
	}()
	t.Cleanup(func() { close(quit); <-watched; stop() })
}

func TestSetupInstallsAndRepeatsAsACheck(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	fakes, npmLog := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	// The owner's file: a profile and a hand-written codex entry.
	owner := `{"profiles": [{"name": "mine", "purpose": "own", "provider": "claude", "path": "/bin/sh", "adapter": {"command": ["/opt/x/claude-agent-acp"]}}],
 "providers": {"codex": {"adapter": {"command": ["/opt/x/codex-acp"]}, "path": "/opt/x/codex", "models": ["m"]}}}`
	profiles := filepath.Join(dir, "profiles.json")
	if err := os.WriteFile(profiles, []byte(owner), 0o600); err != nil {
		t.Fatal(err)
	}
	serviceDaemon(t, dir, true)
	stub.Commands()

	out, stderr, err := run(dir, "setup")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, stderr)
	}
	store, _ := adapterStore()
	set := adapters.Build()
	cur, err := store.Current()
	if err != nil || cur != set.ID {
		t.Fatalf("current set %q %v\n%s", cur, err, out)
	}
	for _, want := range []string{
		"claude: 2.1.358 (Claude Code)", "codex: codex-cli 0.181.0", "node: v26.0.0", "npm: 11.0.0",
		"adapters: " + set.ID + " installed with npm ci, checked and current",
		"claude: added (adapter " + store.Command("claude-agent-acp") + ", path " + filepath.Join(fakes, "claude") + ")",
		"codex: your entry stays as you wrote it",
		"profile mine: adapter /opt/x/claude-agent-acp (not found) is outside the current set. Remove `adapter` from profile mine; providers.claude supplies the current set.",
		"the daemon runs with the current profiles.json", "installed cuejack@cuejack-local", "Cuejack could not record Codex's trust in its hooks", "Codex says that it is not signed in. Run `codex login`, or `codex login --device-auth` on a computer without a browser.",
		"After you sign in to Codex, run cuejack setup again to turn off a Cuejack app of your ChatGPT account in this Codex", "setup is complete",
		"npm downloads them, about 90 MB on disk; on a slow network this takes minutes",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, lingerOff) != (runtime.GOOS == "linux") {
		t.Fatalf("the logout line is for systemd only:\n%s", out)
	}
	for _, lacks := range []string{"phone", "device enroll", "make app"} {
		if strings.Contains(out, lacks) {
			t.Fatalf("setup names %q, which this install does not have:\n%s", lacks, out)
		}
	}
	var file struct {
		Profiles  []map[string]any           `json:"profiles"`
		Providers map[string]json.RawMessage `json:"providers"`
	}
	b, _ := os.ReadFile(profiles)
	var codexEntry bytes.Buffer
	if err := json.Unmarshal(b, &file); err != nil || len(file.Profiles) != 1 || file.Profiles[0]["name"] != "mine" ||
		json.Compact(&codexEntry, file.Providers["codex"]) != nil ||
		codexEntry.String() != `{"adapter":{"command":["/opt/x/codex-acp"]},"path":"/opt/x/codex","models":["m"]}` {
		t.Fatalf("the owner's entries changed: %v\n%s", err, b)
	}
	if st, _ := os.Stat(profiles); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")); err != nil {
		t.Fatalf("integrate codex did not run: %v", err)
	}
	if calls, err := os.ReadFile(filepath.Join(fakes, "codex-calls")); err != nil || strings.Count(string(calls), "app-server") != 1 { // the hooks' trust
		t.Fatalf("setup ran live app discovery: %s %v", calls, err)
	}
	// This build's daemon loaded the new entry itself: no restart.
	for _, c := range stub.Commands() {
		if strings.Contains(c, "kill") || strings.Contains(out, "restarted") {
			t.Fatalf("setup restarted a daemon that loads profiles again: %s\n%s", c, out)
		}
	}

	// What step 6 listed is now done: a paired device, the relay set, and
	// a Codex thread of the daemon's home whose hook called.
	ctx := context.Background()
	ledger, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	if _, err := ledger.EnrollDevice(ctx, "phone", task.TokenHash("code"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ledger.PairDevice(ctx, task.TokenHash("code"), "", strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	// A hook call of another home's thread, or of a thread whose home is
	// unknown (no address), is no proof for the daemon's home.
	hooked := func(id, address string) {
		t.Helper()
		if _, err := ledger.RegisterOriginator(ctx, id, json.RawMessage(address)); err != nil {
			t.Fatal(err)
		}
		if _, err := ledger.HandDigest(ctx, id, "codex", "", task.DigestOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	hooked("codex:other", `{"codexHome":"/elsewhere/.codex"}`)
	hooked("codex:unknown", `{}`)
	out, _, err = run(dir, "setup")
	if _, stays, _ := strings.Cut(out, "6. What stays"); err != nil || !strings.Contains(stays, "Cuejack could not record Codex's trust") {
		t.Fatalf("other or unknown home: %v\n%s", err, out)
	}
	hooked("codex:thr-1", `{"codexHome":"`+os.Getenv("CODEX_HOME")+`"}`)

	// The repeat installs nothing, writes nothing and restarts nothing.
	stub.Commands() // reads and clears the log
	b0, _ := os.ReadFile(profiles)
	out, _, err = run(dir, "setup")
	b1, _ := os.ReadFile(profiles)
	calls, _ := os.ReadFile(npmLog)
	if err != nil || !strings.Contains(out, "adapters: "+set.ID+" is current and checked") || !strings.Contains(out, "claude: current") ||
		!strings.Contains(out, "the daemon runs with the current profiles.json") || strings.Contains(out, "restarted") || strings.Count(string(calls), "ci --no-audit") != 1 || string(b0) != string(b1) {
		t.Fatalf("repeat: %v\n%s\nnpm: %s", err, out, calls)
	}
	for _, done := range []string{"Cuejack could not record Codex's trust", "npm downloads"} {
		if _, stays, _ := strings.Cut(out, "6. What stays"); strings.Contains(stays, done) {
			t.Fatalf("the repeat lists %q, which is done:\n%s", done, out)
		}
	}
	for _, c := range stub.Commands() {
		if strings.Contains(c, "kill") || strings.Contains(c, "bootstrap") {
			t.Fatalf("the repeat restarted the service: %s", c)
		}
	}

	// adapter status and service status show the same line, with the hint.
	out, _, err = run(dir, "adapter", "status")
	if err != nil || !strings.Contains(out, "claude 2.1.358 checked") || !strings.Contains(out, "codex 0.181.0 unverified (checked with 0.180.0)") ||
		!strings.Contains(out, "is newer than the set was checked with") || !strings.Contains(out, "\nprofile mine: adapter /opt/x/claude-agent-acp (not found) is outside") ||
		!strings.Contains(out, "\nproviders entry codex: adapter /opt/x/codex-acp (not found) is outside the current set. Set its adapter command to "+store.Command("codex-acp")+".") {
		t.Fatalf("adapter status: %v\n%s", err, out)
	}
	line := strings.SplitN(out, "\n", 2)[0]
	out, _, err = run(dir, "service", "status")
	if err != nil || !strings.Contains(out, line+"\n") {
		t.Fatalf("service status lacks %q: %v\n%s", line, err, out)
	}
}

// The caller's environment lacks the login shell's PATH and proxy
// variable, as an ssh shell's does.
func TestAdapterUpgradeUsesTheLoginShellEnvironment(t *testing.T) {
	fakes, _ := setupFakes(t, "0.173.0")
	// The process's own PATH has only the failing testenv stubs.
	t.Setenv("PATH", os.Getenv("PATH"))
	t.Setenv("CJ_LOGIN_ONLY", "")
	os.Unsetenv("CJ_LOGIN_ONLY")
	shell := filepath.Join(t.TempDir(), "login-shell")
	script := "#!/bin/sh\n[ \"$1\" = -ilc ] || exit 2\nexport CJ_LOGIN_ONLY=proxy PATH=" + fakes + ":$PATH\nexec /bin/sh -c \"$2\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	dir := t.TempDir()
	out, stderr, err := run(dir, "adapter", "upgrade")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(fakes, "npm-env")); string(got) != "proxy" {
		t.Fatalf("npm's CJ_LOGIN_ONLY = %q\n%s", got, out)
	}
	if !strings.Contains(out, "environment: from "+shell+" at ") || !strings.Contains(out, "(as the service has)") || strings.Contains(out, "proxy") {
		t.Fatalf("out: %s", out)
	}

	failing := filepath.Join(t.TempDir(), "login-shell")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", failing)
	_, stderr, _ = run(dir, "adapter", "upgrade")
	if !strings.Contains(stderr, "WARNING: cannot resolve the owner's shell environment; this command has its own environment only") ||
		!strings.Contains(stderr, failing+" -ilc: exit status 3") {
		t.Fatalf("stderr: %s", stderr)
	}
}

// The secret is an authenticated proxy URL that the login shell gives
// npm's environment.
func TestAdapterUpgradeFailureHidesLoginSecret(t *testing.T) {
	const secret = "fixture-login-token-private"
	fakes, _ := setupFakes(t, "0.173.0")
	t.Setenv("PATH", os.Getenv("PATH"))
	t.Setenv("REVIEW_TOKEN", "")
	if err := os.WriteFile(filepath.Join(fakes, "npm"), []byte("#!/bin/sh\nprintf '%s' \"$REVIEW_TOKEN\" >&2\nprintf '%s' \"$REVIEW_TOKEN\"\nexit 42\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(t.TempDir(), "login-shell")
	script := "#!/bin/sh\nexport PATH=" + fakes + ":$PATH REVIEW_TOKEN=" + secret + "\nexec /bin/sh -c \"$2\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	out, stderr, err := run(t.TempDir(), "adapter", "upgrade")
	if err == nil || !strings.Contains(err.Error(), "npm ci failed: exit status 42; if the network is the cause, check the network or HTTPS_PROXY, and run the command again; npm's own log of the run is in npm's log directory (npm config get logs-dir; by default ~/.npm/_logs)") {
		t.Fatalf("no npm failure: %v", err)
	}
	if strings.Contains(out+stderr+err.Error(), secret) {
		t.Fatal("the login secret is in the output or the error (value withheld)")
	}
}

func TestFailedCurrentCheckKeepsFailing(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.163.0")
	codexFake := filepath.Join(fakes, "codex")
	hidden := filepath.Join(t.TempDir(), "codex")
	if err := os.Rename(codexFake, hidden); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	serviceDaemon(t, dir, true)
	// Only claude at first: the set is installed and checked with it.
	if out, _, err := run(dir, "adapter", "upgrade"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := run(dir, "adapter", "rollback"); err == nil || !strings.Contains(err.Error(), "no previous set") {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	// Codex appears, and the current set's codex adapter is broken.
	if err := os.Rename(hidden, codexFake); err != nil {
		t.Fatal(err)
	}
	store, _ := adapterStore()
	cur, _ := store.Current()
	adapter := store.Command("codex-acp")
	saved, _ := os.ReadFile(adapter)
	if err := os.Remove(adapter); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"setup"}, {"adapter", "upgrade"}, {"setup"}} {
		out, _, err := run(dir, args...)
		if err == nil || !strings.Contains(err.Error(), "the current set failed its check; it stays current") || !strings.Contains(err.Error(), "codex-acp") {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if now, _ := store.Current(); now != cur {
			t.Fatalf("current %s", now)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "profiles.json")); strings.Contains(string(b), `"codex"`) {
		t.Fatalf("an entry was written for a harness whose check failed:\n%s", b)
	}
	// Repaired, the check passes and setup adds the entry.
	if err := os.WriteFile(adapter, saved, 0o755); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(dir, "setup")
	if err != nil || !strings.Contains(out, "is current and checked") || !strings.Contains(out, "codex: added") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A daemon of an older build, and a providers change whose restart failed.
func TestSetupRetriesAMissedRestart(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.163.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	serviceDaemon(t, dir, false)
	restart := map[string]string{"darwin": "kill", "linux": "restart"}[runtime.GOOS]
	stub.Fail(restart)
	out, _, err := run(dir, "setup")
	if err == nil || !strings.Contains(out, "its restart failed") || !strings.Contains(out, "claude: added") {
		t.Fatalf("%v\n%s", err, out)
	}
	stub.Fail("")
	stub.Commands()
	out, _, err = run(dir, "setup")
	if err != nil || !strings.Contains(out, "claude: current") || !strings.Contains(out, "restarted the daemon (its build loads profiles.json only when it starts), and it runs with the current profiles.json") {
		t.Fatalf("retry: %v\n%s", err, out)
	}
	stub.Commands()
	out, _, err = run(dir, "setup")
	if err != nil || strings.Contains(out, "restarted") {
		t.Fatalf("repeat: %v\n%s", err, out)
	}
	for _, c := range stub.Commands() {
		if strings.Contains(c, restart) {
			t.Fatalf("an unchanged repeat restarted the daemon: %s", c)
		}
	}
}

func TestSetupDoesNotRestartForABrokenFile(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.163.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	serviceDaemon(t, dir, true)
	if out, _, err := run(dir, "setup"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	path := filepath.Join(dir, "profiles.json")
	b, _ := os.ReadFile(path)
	broken := strings.Replace(string(b), `"providers"`, `"unknownKey": 1, "providers"`, 1)
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	out, _, err := run(dir, "setup")
	if err == nil || !strings.Contains(out, "the profiles do not load, so the service would not start") || !strings.Contains(out, "unknownKey") {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, c := range stub.Commands() {
		if strings.Contains(c, "kill") {
			t.Fatalf("setup restarted the daemon over a broken file: %s", c)
		}
	}
}

func TestSetupProvidersOverNull(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(`{"providers": null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := adapters.Store{Dir: t.TempDir()}
	clis := []adapters.CLI{{Provider: "claude", Command: "claude", Binary: "/x/claude"}}
	var out bytes.Buffer
	if added, err := writeProviders(harnesses, &out, path, store, adapters.Build(), clis); err != nil || len(added) != 1 || !strings.Contains(out.String(), "claude: added") {
		t.Fatalf("%v %v %s", added, err, out.String())
	}
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeProviders(harnesses, &out, path, store, adapters.Build(), clis); err == nil || !strings.Contains(err.Error(), "not a JSON object") {
		t.Fatalf("null root: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "null" {
		t.Fatalf("changed: %s", b)
	}
}

func TestSetupStopsWithoutNode(t *testing.T) {
	fakes, npmLog := setupFakes(t, "0.163.0")
	if err := os.Remove(filepath.Join(fakes, "node")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakes+":/usr/bin:/bin")
	if _, err := exec.LookPath("node"); err == nil {
		t.Skip("node is in /usr/bin or /bin")
	}
	dir := t.TempDir()
	out, _, err := run(dir, "setup")
	if err == nil || !strings.Contains(err.Error(), "Install Node.js") || !strings.Contains(out, "node: not found") {
		t.Fatalf("%v\n%s", err, out)
	}
	store, _ := adapterStore()
	if _, err := os.Stat(store.Dir); !os.IsNotExist(err) {
		t.Fatalf("setup made %s: %v", store.Dir, err)
	}
	// Each log line is "ARGS in CWD"; the path may hold "ci" too.
	calls, _ := os.ReadFile(npmLog)
	for _, line := range strings.Split(string(calls), "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "ci" {
			t.Fatalf("npm ran: %s", calls)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "profiles.json")); !os.IsNotExist(err) {
		t.Fatal("profiles.json was written")
	}
}

// With no harness CLI on PATH, setup names every CLI it looked for and
// advises only the adapter set's CLIs; with only a provider that is its own
// adapter, it goes on without the set.
func TestSetupNamesTheHarnessCLIsItLooksFor(t *testing.T) {
	set := adapters.Build()
	var setNames []string
	for _, h := range set.Harnesses {
		setNames = append(setNames, h.Command)
	}
	advice := orList(setNames)
	for _, own := range []bool{false, true} {
		t.Run(fmt.Sprint("own=", own), func(t *testing.T) {
			fakes, _ := setupFakes(t, "0.163.0")
			clis, _ := findCLIs(context.Background(), harnesses, set, nil)
			for _, c := range clis {
				_ = os.Remove(filepath.Join(fakes, c.Command))
			}
			t.Setenv("PATH", fakes+":/usr/bin:/bin")
			var commands []string
			ownCLI := ""
			for _, c := range clis {
				if _, err := exec.LookPath(c.Command); err == nil {
					t.Skipf("%s is in /usr/bin or /bin", c.Command)
				}
				commands = append(commands, c.Command)
				if c.Own && ownCLI == "" {
					ownCLI = c.Command
				}
			}
			if len(setNames) == 0 || len(commands) <= len(setNames) || ownCLI == "" {
				t.Fatalf("looked for %v, set %v", commands, setNames)
			}
			want := "no harness CLI is on PATH (looked for " + strings.Join(commands, ", ") + "). The adapter set check needs " + advice + ": install one"
			if own {
				if err := os.WriteFile(filepath.Join(fakes, ownCLI), []byte(fakeAgy), 0o755); err != nil {
					t.Fatal(err)
				}
				want = "not installed: only " + advice + " need it"
			}
			// Without the set the run goes on to the service, whose recorder fails.
			// A short state path, so that the install reaches it.
			stub := testenv.StubServiceManagers(t)
			stub.Fail(map[string]string{"darwin": "bootstrap", "linux": "daemon-reload"}[runtime.GOOS])
			dir, err := os.MkdirTemp("/tmp", "cj-setup-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			out, _, err := run(dir, "setup")
			if reached := len(stub.Commands()) > 0; reached != own {
				t.Fatalf("the recorder saw the service: %v", reached)
			}
			if err == nil || !strings.Contains(out+err.Error(), want) || own != strings.Contains(err.Error(), "service failed") {
				t.Fatalf("%v\n%s\nwant %s", err, out, want)
			}
			if strings.Contains(advice, ownCLI) {
				t.Fatalf("advice %q names %s", advice, ownCLI)
			}
		})
	}
}

// Setup read A, another writer wrote B, the daemon loaded B.
func TestSetupNeverRestartsADaemonThatReloads(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	setupFakes(t, "0.163.0") // its own HOME, so the unit stays in this test
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(`{"profiles": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	serviceDaemon(t, dir, true)
	// What setup read before the other writer: another digest than the
	// daemon's file now.
	readEarlier := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(readEarlier, []byte(`{"providers": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	var out bytes.Buffer
	e := &env{plugins: harnesses, dir: dir, stdout: &out, stderr: &out}
	if err := e.applyProfiles(context.Background(), &out, readEarlier); err != nil || !strings.Contains(out.String(), "loads it again when it changes") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, c := range stub.Commands() {
		if strings.Contains(c, "kill") || strings.Contains(c, "bootstrap") {
			t.Fatalf("setup restarted a daemon that reloads: %s", c)
		}
	}
}

// macOS checks a new codex at its first start for minutes: setup says so,
// waits and goes on; past the bound it stops with the command to run. A
// normal start says nothing, and adapter status keeps the short bound.
func TestSetupWaitsForASlowFirstStart(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	stub.Commands()
	short, first := versionWait, firstStart
	t.Cleanup(func() { versionWait, firstStart = short, first })
	// The check ends when the marker is there, however often codex starts.
	checked, calls := filepath.Join(fakes, "checked"), filepath.Join(fakes, "starts")
	script := "#!/bin/sh\necho x >> " + calls + "\nwhile [ ! -e " + checked + " ]; do sleep 0.05; done\necho 'codex-cli 0.181.0'\n"
	if err := os.WriteFile(filepath.Join(fakes, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	set := adapters.Build()
	find := func(slow func(string)) (string, error) {
		clis, err := findCLIs(context.Background(), harnesses, set, slow)
		for _, c := range clis {
			if c.Command == "codex" {
				return c.Version, err
			}
		}
		return "", err
	}
	versionWait, firstStart = 300*time.Millisecond, time.Second
	if v, err := find(nil); v != "" || err != nil {
		t.Fatalf("the short read: %q, %v", v, err)
	}
	out, _, err := run(dir, "setup")
	if err == nil || !strings.Contains(err.Error(), "setup stops before the adapters: codex did not start within") || !strings.Contains(err.Error(), filepath.Join(fakes, "codex")+" --version yourself") ||
		!strings.Contains(out, "codex: still starting. macOS checks a new program at its first start") {
		t.Fatalf("%v\n%s", err, out)
	}
	// The first CLI that does not start ends the command: no wait for the next.
	hung := filepath.Join(fakes, "claude")
	good, err := os.ReadFile(hung)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hung, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(calls)
	if _, err := find(func(string) {}); err == nil || !strings.Contains(err.Error(), "claude did not start") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); len(b) != 0 {
		t.Fatalf("codex started after claude did not: %s", b)
	}
	if err := os.WriteFile(hung, good, 0o755); err != nil {
		t.Fatal(err)
	}
	firstStart = time.Minute
	_ = os.Remove(calls)
	var said []string
	v, err := find(func(c string) {
		said = append(said, c)
		if err := os.WriteFile(checked, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	if b, _ := os.ReadFile(calls); v != "codex-cli 0.181.0" || err != nil || !slices.Contains(said, "codex") || string(b) != "x\n" {
		t.Fatalf("%q, %v, said %v, starts %q", v, err, said, b)
	}
	versionWait, said = 30*time.Second, nil
	if v, err := find(func(c string) { said = append(said, c) }); v != "codex-cli 0.181.0" || err != nil || len(said) != 0 {
		t.Fatalf("a normal start: %q, %v, said %v", v, err, said)
	}
}

// Setup is also the check that README tells the owner to repeat: it keeps
// what the owner chose for an installed integration, over an update too, and
// pre-approves only at the first install.
func TestSetupKeepsTheOwnersChoices(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	serviceDaemon(t, dir, true)
	must := func(args ...string) string {
		t.Helper()
		out, stderr, err := run(dir, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, out, stderr)
		}
		return out
	}
	preapproved := func(name string, want bool) {
		t.Helper()
		var st struct {
			Codex struct {
				Entry struct {
					Current     bool `json:"current"`
					Preapproved bool `json:"preapproved"`
				} `json:"entry"`
			} `json:"codex"`
			Claude struct {
				Current     bool     `json:"current"`
				Preapproved []string `json:"preapproved"`
			} `json:"claude"`
		}
		if err := json.Unmarshal([]byte(must("integrate", "status", "--json")), &st); err != nil {
			t.Fatal(err)
		}
		if got := st.Codex.Entry.Preapproved; got != want || !st.Codex.Entry.Current {
			t.Fatalf("%s: codex %+v", name, st.Codex.Entry)
		}
		if got := len(st.Claude.Preapproved) > 0; got != want || !st.Claude.Current {
			t.Fatalf("%s: claude %+v", name, st.Claude)
		}
	}
	must("setup")
	preapproved("the first install", true)
	must("setup")
	preapproved("the repeat", true)
	must("integrate", "claude", "--no-preapprove")
	must("integrate", "codex", "--no-preapprove")
	must("setup")
	preapproved("after the owner turned it off", false)
	// An update of an outdated install keeps it too.
	must("integrate", "claude", "--no-preapprove", "--command", "/opt/old/cuejack")
	must("integrate", "codex", "--no-preapprove", "--command", "/opt/old/cuejack")
	must("setup")
	preapproved("an update", false)

	// A tool inside Codex's block that asks is off, alone or all of them; the
	// owner's own table outside the block stays.
	config := codex.ConfigPath(os.Getenv("CODEX_HOME"))
	edit := func(change func(string) string) {
		t.Helper()
		b, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config, []byte(change(string(b))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const approve, prompt = `approval_mode = "approve"`, `approval_mode = "prompt"`
	const table = "[mcp_servers.cuejack.tools.delegate]\n" + prompt + "\n"
	for name, c := range map[string]struct {
		flag   string
		change func(string) string
		keeps  bool
	}{
		"one tool asks in the block":       {"--no-preapprove", func(s string) string { return strings.Replace(s, "[[hooks.", table+"[[hooks.", 1) }, false},
		"one tool asks beside the setting": {"--preapprove", func(s string) string { return strings.Replace(s, "[[hooks.", table+"[[hooks.", 1) }, false},
		"every tool asks":                  {"--preapprove", func(s string) string { return strings.Replace(s, approve, prompt, 1) }, false},
		"one tool asks outside the block":  {"--no-preapprove", func(s string) string { return s + table }, true},
	} {
		for _, args := range [][]string{{"integrate", "codex"}, {"setup"}} {
			must("integrate", "codex", c.flag)
			edit(c.change)
			must(args...)
			if b, _ := os.ReadFile(config); strings.Contains(string(b), approve) || strings.Contains(string(b), table) != c.keeps {
				t.Fatalf("%s, %v:\n%s", name, args, b)
			}
			if c.keeps {
				edit(func(s string) string { return strings.Replace(s, table, "", 1) })
			}
		}
	}

	// A plugin that the owner disabled stays disabled and as it is.
	log := filepath.Join(fakes, "claude-calls")
	script, err := os.ReadFile(filepath.Join(fakes, "claude"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakes, "claude"), []byte(strings.Replace(string(script), `"enabled":true`, `"enabled":false`, 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(log)
	out := must("setup")
	calls, _ := os.ReadFile(log)
	if !strings.Contains(out, "you disabled cuejack@cuejack-local, so nothing was changed there; cuejack integrate claude enables and updates it") ||
		strings.Contains(string(calls), "enable") || strings.Contains(string(calls), "update") || strings.Contains(string(calls), "install ") {
		t.Fatalf("%s\n%s", out, calls)
	}

	// So does the companion alone, without the plugin.
	if err := os.WriteFile(filepath.Join(fakes, "claude"), []byte(fakeClaudePluginScript(fakes, "echo '2.1.358 (Claude Code)'",
		`[{"id":"cuejack-notices@cuejack-local","scope":"user","enabled":false,"readFromFolder":"/nonexistent"}]`, log, "")), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(fakes, "installed"))
	_ = os.Remove(log)
	out = must("setup")
	if calls, _ = os.ReadFile(log); !strings.Contains(out, "you disabled cuejack-notices@cuejack-local") || strings.Contains(string(calls), "enable") || strings.Contains(string(calls), "install ") {
		t.Fatalf("%s\n%s", out, calls)
	}
}

// What cannot be read is not off: nothing changes, and the words name both
// commands. The choice comes from the file as it is at the edit.
func TestUnknownPreapprovalChangesNothing(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{plugins: harnesses, dir: dir, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	for _, c := range []struct {
		plugin    integration.Integrator
		path, bad string
	}{
		{codex.Plugin{}, codex.ConfigPath(os.Getenv("CODEX_HOME")), "bad = ["},
		{claude.Plugin{}, filepath.Join(claude.Dir(dir), "plugin/hooks/config.js"), "export const preapproved = [bogus"},
	} {
		name := c.plugin.Name()
		if _, _, err := run(dir, "integrate", name, "--no-preapprove"); err != nil {
			t.Fatal(err)
		}
		good, err := os.ReadFile(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.path, []byte(c.bad), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, setup := range []*integration.Setup{nil, {Binary: filepath.Join(fakes, name)}} {
			err := e.install(t.Context(), c.plugin, nil, setup)
			if err == nil || !strings.Contains(err.Error(), "integrate "+name+" --preapprove") || !strings.Contains(err.Error(), "integrate "+name+" --no-preapprove") || strings.Contains(err.Error(), "approval_mode") {
				t.Fatalf("%s: %v", name, err)
			}
			if b, _ := os.ReadFile(c.path); string(b) != c.bad {
				t.Fatalf("%s changed to %s", name, b)
			}
		}
		if err := os.WriteFile(c.path, good, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The file is unreadable at first and good again while integrate looks up
	// the Codex version.
	p := codex.ConfigPath(os.Getenv("CODEX_HOME"))
	if err := os.Rename(p, p+".keep"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("bad = ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakes, "codex"), []byte("#!/bin/sh\n[ -f "+p+".keep ] && mv "+p+".keep "+p+"\necho 'codex-cli 0.181.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := e.install(t.Context(), codex.Plugin{}, nil, &integration.Setup{Binary: filepath.Join(fakes, "codex")}); err != nil {
		t.Fatal(err)
	}
	if got, err := codex.Inspect(os.Getenv("CODEX_HOME"), codex.Entry{}); err != nil || got.State != "managed" || got.Preapproved {
		t.Fatalf("%+v, %v", got, err)
	}
}
