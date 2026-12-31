package discovery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"

	"github.com/cuejack/cuejack/internal/acp/acptest"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

const roleEnv = "CUEJACK_DISCOVERY_TEST_ROLE"

// plugins are the registry these tests pass.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{})

// The test binary re-executes itself as the fake ACP agent.
func TestMain(m *testing.M) {
	if os.Getenv(roleEnv) == "agent" {
		acptest.Main()
	}
	testenv.Main(m)
}

type env struct {
	t     *testing.T
	store *task.Store
	agent string // the fake agent's state: prompts.log shows any prompt
	cfg   host.Config
}

func newEnv(t *testing.T) *env { return newEnvWith(t, nil) }

// newEnvWith adds extra variables to the provider's adapter env.
func newEnvWith(t *testing.T, extra map[string]string) *env {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(root, "tmp")) // discovery's temporary home goes here
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := task.Open(freshPath(t, filepath.Join(root, "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	bin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, store: store, agent: filepath.Join(root, "agent")}
	if err := os.Mkdir(e.agent, 0o700); err != nil {
		t.Fatal(err)
	}
	adapterEnv := map[string]string{roleEnv: "agent", "FAKE_ACP_STATE": e.agent}
	for k, v := range extra {
		adapterEnv[k] = v
	}
	p, err := host.Profile{Name: "fake", Purpose: "fake agent", Provider: "claude", Path: "/bin/sh", Adapter: host.AdapterCommand{
		Command: []string{bin}, Env: adapterEnv}}.Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	e.cfg = host.ProfilesConfig(plugins, []host.Profile{p})
	return e
}

func (e *env) catalog() (task.ProviderCatalog, harness.Catalog) {
	e.t.Helper()
	rec, err := e.store.Catalog(context.Background(), "claude")
	if err != nil {
		e.t.Fatal(err)
	}
	var c harness.Catalog
	if rec.Catalog != nil {
		if err := json.Unmarshal(rec.Catalog, &c); err != nil {
			e.t.Fatal(err)
		}
	}
	return rec, c
}

// Discovery reads the adapter's models, the efforts of each model and its
// modes without a prompt, in a temporary home it removes, and the daemon's
// start records it for the provider.
func TestDiscoveryReadsTheCatalogWithoutAPrompt(t *testing.T) {
	e := newEnv(t)
	r := New(context.Background(), e.store, plugins, func() host.Config { return e.cfg }, nil)
	r.Start()
	r.Wait()
	rec, c := e.catalog()
	if rec.ProbedAt == "" || rec.Error != "" || rec.Fingerprint != Fingerprint(e.cfg.Profiles[0]) {
		t.Fatalf("record = %+v", rec)
	}
	var models []string
	for _, m := range c.Models {
		models = append(models, m.ID+":"+strings.Join(m.Efforts, ","))
	}
	if strings.Join(models, " ") != "fake-a:low,high fake-b:low,high,max fake-c:" || c.DefaultModel != "fake-a" ||
		c.Models[0].Description != "Fake A fixture" || c.DefaultMode != "default" || len(c.Modes) != 3 || !strings.HasPrefix(c.Adapter, "cuejack-fake-agent@") {
		t.Fatalf("catalog = %+v", c)
	}
	if _, err := os.Stat(filepath.Join(e.agent, "prompts.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("discovery sent a prompt")
	}
	left, _ := os.ReadDir(os.Getenv("TMPDIR"))
	for _, d := range left {
		if strings.HasPrefix(d.Name(), "cuejack-discovery-") {
			t.Fatalf("the temporary home was not removed: %s", d.Name())
		}
	}
}

func TestDiscoveryReadsSpeedsPerModel(t *testing.T) {
	e := newEnvWith(t, map[string]string{"FAKE_ACP_SPEED": "fast"})
	r := New(context.Background(), e.store, plugins, func() host.Config { return e.cfg }, nil)
	r.Start()
	r.Wait()
	_, c := e.catalog()
	var models []string
	for _, m := range c.Models {
		models = append(models, m.ID+":"+strings.Join(m.Speeds, ","))
	}
	if strings.Join(models, " ") != "fake-a:normal,fast fake-b:normal,fast fake-c:normal" {
		t.Fatalf("speeds = %v", models)
	}
}

// A listing starts a refresh when the catalog is missing or was read from
// another adapter or binary, never two at once, and does not wait for it. A
// failed run is recorded for its provider and keeps the last good catalog.
func TestRefreshScheduleAndFailures(t *testing.T) {
	e := newEnv(t)
	r := New(context.Background(), e.store, plugins, func() host.Config { return e.cfg }, nil)
	release := make(chan struct{})
	var calls atomic.Int32
	r.discover = func(ctx context.Context, p host.Profile) (harness.Catalog, error) {
		n := calls.Add(1)
		<-release
		if n == 2 {
			return harness.Catalog{}, errors.New("adapter went away")
		}
		return harness.Catalog{DefaultModel: "m", Models: []harness.CatalogModel{{ID: "m", Efforts: []string{}}}}, nil
	}
	if refreshing, stale := r.Ensure("claude"); !refreshing || stale {
		t.Fatalf("missing catalog: refreshing %v stale %v", refreshing, stale)
	}
	if refreshing, _ := r.Ensure("claude"); !refreshing {
		t.Fatal("the running refresh is not reported")
	}
	release <- struct{}{}
	r.Wait()
	if rec, c := e.catalog(); rec.ProbedAt == "" || c.DefaultModel != "m" {
		t.Fatalf("after refresh: %+v", rec)
	}
	// Fresh and from the same files: nothing to do.
	if refreshing, stale := r.Ensure("claude"); refreshing || stale || calls.Load() != 1 {
		t.Fatalf("fresh catalog refreshed: %v %v %d", refreshing, stale, calls.Load())
	}
	// Another adapter or binary: stale, and refreshed.
	if err := e.store.SaveCatalog(context.Background(), "claude", "other", []byte(`{"defaultModel":"m","models":[]}`)); err != nil {
		t.Fatal(err)
	}
	if refreshing, stale := r.Ensure("claude"); !refreshing || !stale {
		t.Fatalf("changed adapter: %v %v", refreshing, stale)
	}
	release <- struct{}{}
	r.Wait()
	rec, c := e.catalog()
	if !strings.Contains(rec.Error, "adapter went away") || rec.FailedAt == "" || c.DefaultModel != "m" || rec.ProbedAt == "" {
		t.Fatalf("after a failed run: %+v", rec)
	}
	// The catalog is still stale, but the failure is recent: listings keep
	// the old catalog and the failure, and start no new run.
	for i := 0; i < 3; i++ {
		if refreshing, stale := r.Ensure("claude"); refreshing || !stale {
			t.Fatalf("listing during the cooldown: refreshing %v stale %v", refreshing, stale)
		}
	}
	r.Wait()
	if calls.Load() != 2 {
		t.Fatalf("%d runs; the cooldown was bypassed", calls.Load())
	}
	// An unavailable or unconfigured provider is never run.
	if refreshing, stale := r.Ensure("codex"); refreshing || stale || calls.Load() != 2 {
		t.Fatalf("codex: %v %v %d", refreshing, stale, calls.Load())
	}
}

// gone waits until no process has pid (kill(pid, 0) answers ESRCH).
func gone(t *testing.T, pid int) bool {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
	}
	return false
}

func (e *env) pid(name string) int {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.agent, name))
	if err != nil {
		e.t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		e.t.Fatal(err)
	}
	return pid
}

// An adapter env that names the owner's home and configuration does not
// reach the adapter: it runs in the temporary home.
func TestDiscoveryKeepsTheOwnersHome(t *testing.T) {
	owner := t.TempDir()
	e := newEnvWith(t, map[string]string{"HOME": owner, "CODEX_HOME": filepath.Join(owner, ".codex"),
		"CLAUDE_CONFIG_DIR": filepath.Join(owner, ".claude"), "ANTHROPIC_API_KEY": "not-a-key", "FAKE_ACP_WRITE_IN_HOMEDIR": "1"})
	if _, err := host.DiscoverCatalog(context.Background(), plugins, e.cfg.Profiles[0]); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(owner); len(left) != 0 {
		t.Fatalf("discovery wrote into the owner's home: %v", left)
	}
}

// A process the adapter started, even in its own session, is killed by
// identity and confirmed gone before the run returns.
func TestDiscoveryKillsWhatTheAdapterStarted(t *testing.T) {
	e := newEnvWith(t, map[string]string{"FAKE_ACP_SPAWN_AT_START": "1"})
	if _, err := host.DiscoverCatalog(context.Background(), plugins, e.cfg.Profiles[0]); err != nil {
		t.Fatal(err)
	}
	if pid := e.pid("spawned.pid"); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("the adapter's child %d outlived discovery", pid)
	}
}

// An adapter that stops reading while a 512 KiB set_config_option is being
// written cannot hold the run: the deadline closes the pipes and kills the
// group, the run fails, and its processes are gone.
func TestDiscoveryDeadlineEndsABlockedWrite(t *testing.T) {
	e := newEnvWith(t, map[string]string{"FAKE_ACP_STOP_READ": "1", "FAKE_ACP_BIG_MODEL": "1", "FAKE_ACP_SPAWN_AT_START": "1"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The deadline falls once the run is parked in the pipe write of the
	// set_config_option to the adapter that stopped reading after
	// session/new: that write can never end. Being in SetConfigOption is
	// not enough (it also encodes the frame before writing), and a fixed
	// deadline from the start also covered the adapter's start.
	var blocked atomic.Bool
	var cancelled atomic.Int64
	go func() {
		defer func() { cancelled.Store(time.Now().UnixNano()); cancel() }()
		buf := make([]byte, 1<<20)
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if blockedInWrite(buf[:runtime.Stack(buf, true)]) {
				blocked.Store(true)
				return
			}
		}
	}()
	_, err := host.DiscoverCatalog(ctx, plugins, e.cfg.Profiles[0])
	at := cancelled.Load()
	if at == 0 || !blocked.Load() {
		t.Fatalf("the run was not seen blocked in its write before it ended or the wait gave up: %v", err)
	}
	took := time.Since(time.Unix(0, at))
	if err == nil || !strings.Contains(err.Error(), "set model") || took > 25*time.Second || strings.Contains(err.Error(), "cleanup could not be confirmed") {
		t.Fatalf("blocked write: %v, %v after the deadline", err, took)
	}
	if pid := e.pid("spawned.pid"); !gone(t, pid) {
		t.Fatalf("the adapter's child %d outlived the aborted run", pid)
	}
}

// blockedInWrite reports whether a goroutine in the dump is parked waiting
// for its pipe to take more bytes (IO wait in the poller's write) inside
// SetConfigOption.
func blockedInWrite(dump []byte) bool {
	for _, g := range bytes.Split(dump, []byte("\n\n")) {
		header, _, _ := bytes.Cut(g, []byte("\n"))
		if bytes.Contains(header, []byte("[IO wait")) && bytes.Contains(g, []byte("internal/poll.(*FD).Write(")) &&
			bytes.Contains(g, []byte("acp.(*Client).SetConfigOption(")) {
			return true
		}
	}
	return false
}

// A cleanup the daemon cannot confirm (here ps fails, so descendants cannot
// be listed) is a failure for that provider, never a clean result.
func TestUnconfirmedCleanupIsAFailure(t *testing.T) {
	e := newEnv(t)
	stub := t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := New(context.Background(), e.store, plugins, func() host.Config { return e.cfg }, nil)
	r.Start()
	r.Wait()
	rec, _ := e.catalog()
	if rec.Catalog != nil || !strings.Contains(rec.Error, "cleanup could not be confirmed") || rec.FailedAt == "" {
		t.Fatalf("record = %+v", rec)
	}
}

// A providers entry names its adapter through the current set's symlink.
func TestFingerprintFollowsTheCurrentSet(t *testing.T) {
	root := t.TempDir()
	for set, body := range map[string]string{"set-a": "#!/bin/sh\n", "set-b": "#!/bin/sh\n# another\n"} {
		bin := filepath.Join(root, set, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "claude-agent-acp"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	current := filepath.Join(root, "current")
	p := host.Profile{Adapter: host.AdapterCommand{Command: []string{filepath.Join(current, "node_modules", ".bin", "claude-agent-acp")}}}
	if err := os.Symlink("set-a", current); err != nil {
		t.Fatal(err)
	}
	a := Fingerprint(p)
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("set-b", current); err != nil {
		t.Fatal(err)
	}
	if b := Fingerprint(p); a == b {
		t.Fatal("the fingerprint did not change with the set")
	}
}

// Only the adapter env of a providers entry changes, while the daemon runs
// (provider set).
func TestChangedLaunchConfigurationRefreshes(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(`{"providers": {"claude": {"path": "/bin/sh", "adapter": {"command": ["/bin/sh"], "env": {"CHOICE": "old"}}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := host.OpenProfiles(plugins, path, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := New(context.Background(), e.store, plugins, f.Config, nil)
	var seen []string
	r.discover = func(ctx context.Context, p host.Profile) (harness.Catalog, error) {
		seen = append(seen, p.Adapter.Env["CHOICE"])
		return harness.Catalog{DefaultModel: p.Adapter.Env["CHOICE"], Models: []harness.CatalogModel{{ID: p.Adapter.Env["CHOICE"]}}}, nil
	}
	r.Start()
	r.Wait()
	if refreshing, stale := r.Ensure("claude"); refreshing || stale {
		t.Fatalf("a fresh catalog: refreshing %v stale %v", refreshing, stale)
	}
	if _, err := f.Update(func(old []byte) ([]byte, error) {
		return host.ChangeProvider(old, host.EntryChange{Name: "claude", Set: map[string]json.RawMessage{
			"adapter": json.RawMessage(`{"command": ["/bin/sh"], "env": {"CHOICE": "new"}}`)}})
	}); err != nil {
		t.Fatal(err)
	}
	if _, stale := r.Ensure("claude"); !stale {
		t.Fatal("a changed adapter env left the catalog fresh")
	}
	r.Wait()
	if _, c := e.catalog(); strings.Join(seen, ",") != "old,new" || c.DefaultModel != "new" {
		t.Fatalf("discovery runs %v, catalog %q", seen, c.DefaultModel)
	}
	if refreshing, stale := r.Ensure("claude"); refreshing || stale {
		t.Fatalf("after the refresh: refreshing %v stale %v", refreshing, stale)
	}
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}

// The adapter's failed answer carries a canary in its message and data.
func TestDiscoveryFailureKeepsNoAdapterText(t *testing.T) {
	const canary = "canary-Df4k-token"
	for _, c := range []struct{ method, want string }{
		{"initialize", "initialize: rpc error -32603"},
		{"session/set_config_option", "set model: rpc error -32603"},
	} {
		t.Run(c.method, func(t *testing.T) {
			e := newEnvWith(t, map[string]string{"FAKE_ACP_FAIL": c.method, "FAKE_ACP_FAIL_TEXT": canary})
			var log bytes.Buffer
			r := New(context.Background(), e.store, plugins, func() host.Config { return e.cfg }, &log)
			r.Ensure("claude")
			r.Wait()
			rec, _ := e.catalog()
			if rec.FailedAt == "" || !strings.Contains(rec.Error, c.want) || strings.Contains(rec.Error, canary) ||
				!strings.Contains(log.String(), c.want) || strings.Contains(log.String(), canary) {
				t.Fatalf("stored %q, log %q", rec.Error, log.String())
			}
		})
	}
}
