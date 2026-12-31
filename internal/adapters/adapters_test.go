package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

func TestBuildSetIsPinned(t *testing.T) {
	s := Build()
	want := map[string]string{
		"@agentclientprotocol/claude-agent-acp": "0.120.1",
		"@agentclientprotocol/codex-acp":        "2.18.0",
	}
	if len(s.Packages) != len(want) {
		t.Fatalf("packages %v", s.Packages)
	}
	for k, v := range want {
		if s.Packages[k] != v {
			t.Fatalf("%s = %q", k, s.Packages[k])
		}
	}
	if !setDir(s.ID) || len(s.ID) != len("set-")+12 {
		t.Fatalf("id %q", s.ID)
	}
	for _, p := range []string{"claude", "codex"} {
		if h, ok := s.Harness(p); !ok || version(h.CheckedWith) == nil || h.Adapter == "" {
			t.Fatalf("%s: %+v", p, h)
		}
	}
	// A range or a lock that disagrees is refused. The edits name the
	// package, not its version, so a later bump keeps them effective.
	const codexPin = `"@agentclientprotocol/codex-acp": "`
	files := clone(s.files)
	files[packageFile] = []byte(strings.Replace(string(files[packageFile]), codexPin, codexPin+"^", 1))
	if _, err := load(files); err == nil || !strings.Contains(err.Error(), "not an exact version") {
		t.Fatalf("range: %v", err)
	}
	files = clone(s.files)
	files[packageFile] = []byte(strings.Replace(string(files[packageFile]), codexPin, codexPin+"1", 1))
	if _, err := load(files); err == nil || !strings.Contains(err.Error(), "is locked at") {
		t.Fatalf("lock: %v", err)
	}
}

// The set brings no program built for one platform, such as the harnesses' own
// (hundreds of MB; a profile's path names the person's own): npm leaves
// out optional packages, and the lock marks every platform package optional.
// A platform package that is not optional would come with each install. The
// lock's optional ones are exactly the two harness programs', so an adapter
// update that adds another one, which the adapter could need, fails here.
func TestSetBringsNoPlatformProgram(t *testing.T) {
	if !slices.Contains(ciArgs, "--omit=optional") {
		t.Fatalf("npm arguments %q install optional packages", ciArgs)
	}
	var lock struct {
		Packages map[string]struct {
			Optional    bool     `json:"optional"`
			DevOptional bool     `json:"devOptional"`
			OS          []string `json:"os"`
			CPU         []string `json:"cpu"`
			Libc        []string `json:"libc"`
			Script      bool     `json:"hasInstallScript"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(Build().files[lockFile], &lock); err != nil {
		t.Fatal(err)
	}
	harnessProgram := regexp.MustCompile(`^node_modules/(@anthropic-ai/claude-agent-sdk|@openai/codex)-(darwin|linux|win32)-(arm64|x64)(-musl)?$`)
	left := 0
	for name, p := range lock.Packages {
		optional := p.Optional || p.DevOptional
		switch {
		case !optional && (len(p.OS)+len(p.CPU)+len(p.Libc) > 0 || harnessProgram.MatchString(name)):
			t.Errorf("%s is for one platform and is not optional, so each install brings it", name)
		case !optional && p.Script:
			t.Errorf("%s has an install script, which can download a program", name)
		case optional && !harnessProgram.MatchString(name):
			t.Errorf("%s is optional, so it is not installed: check that no adapter needs it", name)
		case optional:
			left++
		}
	}
	if left == 0 {
		t.Error("the lock names no harness program; is the pattern still right?")
	}
}

func clone(m map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// variant is another set: the build's with other checked versions.
func variant(t *testing.T, checked string) Set {
	t.Helper()
	files := clone(Build().files)
	h, _ := Build().Harness("codex")
	files[harnessesFile] = []byte(strings.ReplaceAll(string(files[harnessesFile]), h.CheckedWith, checked))
	s, err := load(files)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fakeNPM writes an npm whose ci makes node_modules with each adapter; it
// logs its calls.
func fakeNPM(t *testing.T) (npm, log string) {
	t.Helper()
	dir := t.TempDir()
	npm, log = filepath.Join(dir, "npm"), filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n[ \"$1\" = ci ] || exit 2\nmkdir -p node_modules/.bin\n" +
		"for a in claude-agent-acp codex-acp; do printf '#!/bin/sh\\n' > node_modules/.bin/$a; chmod 755 node_modules/.bin/$a; done\n"
	if err := os.WriteFile(npm, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return npm, log
}

func pass(context.Context, string) error { return nil }

func TestUpgradeSwitchesOnlyAfterTheCheck(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	npm, _ := fakeNPM(t)
	a, b, c := Build(), variant(t, "0.173.0"), variant(t, "0.181.0")

	failing := func(context.Context, string) error { return errors.New("no modes") }
	if _, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: failing}).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "failed its check: no modes") {
		t.Fatalf("failing check: %v", err)
	}
	if cur, _ := store.Current(); cur != "" {
		t.Fatalf("a failed check made %s current", cur)
	}
	if dirs := setDirs(store); len(dirs) != 0 {
		t.Fatalf("a set that failed its check stays: %v", dirs)
	}

	var checked string
	r, err := Upgrade{Store: store, Set: a, NPM: npm, Verify: func(_ context.Context, dir string) error { checked = dir; return nil }}.Run(context.Background())
	// The check ran on the new directory, <id>.<random>, which current
	// then names.
	curDir, _ := store.CurrentDir()
	if err != nil || !r.Switched || r.From != "" || checked != curDir || !strings.HasPrefix(filepath.Base(checked), a.ID+".") {
		t.Fatalf("%+v %v %s %s", r, err, checked, curDir)
	}
	real, err := filepath.EvalSymlinks(store.Command("claude-agent-acp"))
	if want, _ := filepath.EvalSymlinks(filepath.Join(curDir, "node_modules", ".bin", "claude-agent-acp")); err != nil || real != want {
		t.Fatalf("command resolves to %s, %v", real, err)
	}
	// The same set again is checked again: a failing check fails every
	// time and keeps the set current.
	for range 2 {
		if r, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: failing}).Run(context.Background()); err == nil ||
			!strings.Contains(err.Error(), "the current set failed its check; it stays current") || r.Switched {
			t.Fatalf("repeat: %+v %v", r, err)
		}
		if cur, _ := store.Current(); cur != a.ID {
			t.Fatalf("current %s", cur)
		}
	}
	if r, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: pass}).Run(context.Background()); err != nil || r.Switched || r.Prepared != "" {
		t.Fatalf("repeat: %+v %v", r, err)
	}

	// A failing check keeps the current set.
	if _, err := (Upgrade{Store: store, Set: b, NPM: npm, Verify: failing}).Run(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if cur, _ := store.Current(); cur != a.ID {
		t.Fatalf("current %s", cur)
	}
	if _, err := (Upgrade{Store: store, Set: b, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cur, prev := ids(store); cur != b.ID || prev != a.ID {
		t.Fatalf("current %s previous %s", cur, prev)
	}
	real, _ = filepath.EvalSymlinks(store.Command("claude-agent-acp"))
	if !strings.Contains(real, b.ID) {
		t.Fatalf("command resolves to %s", real)
	}
	if _, err := (Upgrade{Store: store, Set: c, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cur, prev := ids(store); cur != c.ID || prev != b.ID {
		t.Fatalf("current %s previous %s", cur, prev)
	}
	if dirs := setDirs(store); len(dirs) != 2 {
		t.Fatalf("not only current and previous stay: %v", dirs)
	}
}

// setDirs lists the set directories in the store.
func setDirs(s Store) []string {
	var out []string
	entries, _ := os.ReadDir(s.Dir)
	for _, e := range entries {
		if setDir(e.Name()) || strings.HasPrefix(e.Name(), ".") && e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func ids(s Store) (string, string) {
	cur, _ := s.Current()
	prev, _ := s.Previous()
	return cur, prev
}

// Without npm a set is not installed, and no set directory is left.
func TestInstallNeedsNPM(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	if err := os.MkdirAll(store.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := (Upgrade{Store: store, Set: Build(), Verify: pass}).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "npm is not on PATH") {
		t.Fatalf("no npm: %v", err)
	}
	if cur, _ := ids(store); cur != "" {
		t.Fatalf("current = %q", cur)
	}
}

func TestNPMFailureShowsNoOutput(t *testing.T) {
	const secret = "fixture-login-token-private"
	t.Setenv("REVIEW_TOKEN", secret)
	old := installTimeout
	t.Cleanup(func() { installTimeout = old })
	for name, c := range map[string]struct {
		script  string
		bound   time.Duration
		cancel  bool
		want    string
		notWant string
	}{
		"bound":  {"exec sleep 30", 300 * time.Millisecond, false, "npm ci did not finish within 300ms and was stopped after ", "signal"},
		"exit":   {"exit 42", time.Minute, false, "npm ci failed: exit status 42; if the network is the cause, " + InstallAdvice + ";", "the cause is usually"},
		"cancel": {"exec sleep 30", time.Minute, true, "npm ci was stopped: the parent stopped;", "the cause is usually"},
	} {
		t.Run(name, func(t *testing.T) {
			installTimeout = c.bound
			store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
			if err := os.MkdirAll(store.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			npm := filepath.Join(dir, "npm")
			// The stub prints the secret, then records its arguments
			// (written whole, then renamed), then blocks or exits.
			args := filepath.Join(dir, "args")
			script := "#!/bin/sh\nprintf '%s' \"$REVIEW_TOKEN\"\nprintf '%s' \"$REVIEW_TOKEN\" >&2\n" +
				"echo \"$*\" > " + args + ".tmp && mv " + args + ".tmp " + args + "\n" + c.script + "\n"
			if err := os.WriteFile(npm, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if c.cancel {
				cctx, cancel := context.WithCancelCause(ctx)
				t.Cleanup(func() { cancel(nil) })
				// The cancel comes only after npm recorded its arguments,
				// so it has printed the secret: no timing assumption.
				go func() {
					for cctx.Err() == nil {
						if _, err := os.Stat(args); err == nil {
							cancel(errors.New("the parent stopped"))
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
				}()
				ctx = cctx
			}
			_, err := Upgrade{Store: store, Set: Build(), NPM: npm, Verify: pass}.Run(ctx)
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatalf("error is nil or holds npm's output (value withheld): %v", err != nil)
			}
			if !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), c.notWant) ||
				!strings.HasSuffix(err.Error(), "; "+npmLogNote) {
				t.Fatalf("%s: %v", name, err)
			}
			if name == "bound" && !strings.Contains(err.Error(), "the cause is usually the network or a missing proxy: check the network or HTTPS_PROXY, and run the command again;") {
				t.Fatalf("bound: %v", err)
			}
			// The bound can stop npm before it records; exit and cancel
			// both wait for the record (no --logs-dir).
			if name != "bound" {
				if b, _ := os.ReadFile(args); strings.TrimSpace(string(b)) != "ci --no-audit --no-fund --omit=optional" {
					t.Fatalf("npm args %q", b)
				}
			}
			if cur, _ := ids(store); cur != "" || len(setDirs(store)) != 0 {
				t.Fatalf("current %q, left %v", cur, setDirs(store))
			}
		})
	}
}

func TestOneRunAtATime(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	unlock, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := (Upgrade{Store: store, Set: Build(), Verify: pass}).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "another cuejack setup") {
		t.Fatalf("%v", err)
	}
}

func TestStatusComparesCLIVersions(t *testing.T) {
	for _, c := range []struct{ installed, checked, want string }{
		{"2.1.303 (Claude Code)", "2.1.303", "checked"},
		{"2.1.304 (Claude Code)", "2.1.303", "unverified"},
		{"codex-cli 0.163.0", "0.163.0", "checked"},
		{"codex-cli 0.99.0", "0.163.0", "older"},
		{"codex-cli 1.0", "0.163.0", "unverified"},
		{"", "0.163.0", "unknown"},
	} {
		if got := Compare(c.installed, c.checked); got != c.want {
			t.Fatalf("%q vs %q: %s", c.installed, c.checked, got)
		}
	}
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	clis := []CLI{{Provider: "claude", Command: "claude", Binary: "/x/claude", Version: "2.1.358 (Claude Code)"},
		{Provider: "codex", Command: "codex", Binary: "/x/codex", Version: "codex-cli 0.181.0"}}
	if st := store.Status(Build(), clis); st.Current != "" || !strings.HasPrefix(st.Line, "no adapter set installed; run cuejack setup") {
		t.Fatalf("%+v", st)
	}
	if _, err := (Upgrade{Store: store, Set: Build(), NPM: mustNPM(t), Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := store.Status(Build(), clis)
	want := Build().ID + " (claude-agent-acp@0.120.1, codex-acp@2.18.0); claude 2.1.358 checked; codex 0.181.0 unverified (checked with 0.180.0)"
	if st.Line != want || st.CLIs[1].State != "unverified" || st.CLIs[0].Adapter != "0.120.1" || st.CLIs[1].Adapter != "2.18.0" {
		t.Fatalf("%q\n%+v", st.Line, st)
	}
	// The installed adapter has its version also when its CLI is not found.
	if st := store.Status(Build(), []CLI{{Provider: "claude", Command: "claude"}}); st.CLIs[0].State != "not found" || st.CLIs[0].Adapter != "0.120.1" {
		t.Fatalf("%+v", st.CLIs)
	}
	// Another build's set is named for the upgrade.
	if st := store.Status(variant(t, "0.173.0"), nil); !strings.Contains(st.Line, "run cuejack adapter upgrade") {
		t.Fatalf("%q", st.Line)
	}
}

func TestStatusComparesAttachedIntegrations(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	clis := []CLI{
		{Provider: "claude", Command: "claude", Binary: "/x/claude", Version: "2.1.326 (Claude Code)"},
		{Provider: "claude", Command: "claude", Binary: "/x/claude", Version: "2.1.326 (Claude Code)", CheckedWith: "2.1.322", Attached: "Claude Code CLI"},
		{Provider: "codex", Command: "codex", Binary: "/x/codex", Version: "codex-cli 0.167.1", CheckedWith: "0.167.1", Attached: "Codex CLI"},
		{Provider: "other", Command: "other", Binary: "/x/other", Version: "no version", CheckedWith: "1.0", Attached: "Other CLI"},
	}
	st := store.Status(Build(), clis)
	if got := []string{st.CLIs[1].State, st.CLIs[2].State, st.CLIs[3].State}; !slices.Equal(got, []string{"unverified", "checked", "unknown"}) {
		t.Fatalf("states %v", got)
	}
	if want := "; attached Claude Code CLI 2.1.326 unverified (checked with 2.1.322); attached Codex CLI 0.167.1 checked"; !strings.HasSuffix(st.Line, want) {
		t.Fatalf("%q", st.Line)
	}
}

func mustNPM(t *testing.T) string {
	npm, _ := fakeNPM(t)
	return npm
}

func TestRollbackSwitchesBackAfterTheCheck(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	npm, _ := fakeNPM(t)
	a, b := Build(), variant(t, "0.173.0")
	ok := func(context.Context, Set, string) error { return nil }
	if _, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Rollback(context.Background(), ok); err == nil || !strings.Contains(err.Error(), "no previous set") {
		t.Fatalf("no previous: %v", err)
	}
	if _, err := (Upgrade{Store: store, Set: b, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	failing := func(context.Context, Set, string) error { return errors.New("no modes") }
	if _, err := store.Rollback(context.Background(), failing); err == nil || !strings.Contains(err.Error(), "failed its check: no modes") {
		t.Fatalf("failing: %v", err)
	}
	if cur, prev := ids(store); cur != b.ID || prev != a.ID {
		t.Fatalf("after a failed rollback: current %s previous %s", cur, prev)
	}
	var checked Set
	var dir string
	prevDir, _ := os.Readlink(filepath.Join(store.Dir, "previous"))
	r, err := store.Rollback(context.Background(), func(_ context.Context, s Set, d string) error { checked, dir = s, d; return nil })
	if err != nil || !r.Switched || r.From != b.ID || r.To != a.ID || checked.ID != a.ID || dir != filepath.Join(store.Dir, prevDir) {
		t.Fatalf("%+v %v %s %s", r, err, checked.ID, dir)
	}
	if cur, prev := ids(store); cur != a.ID || prev != b.ID {
		t.Fatalf("current %s previous %s", cur, prev)
	}
	// Rolling back again returns to b; both sets stay.
	if _, err := store.Rollback(context.Background(), ok); err != nil {
		t.Fatal(err)
	}
	if cur, prev := ids(store); cur != b.ID || prev != a.ID {
		t.Fatalf("current %s previous %s", cur, prev)
	}
}

func TestRepairNeverRemovesALiveSet(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	npm, _ := fakeNPM(t)
	a := Build()
	if _, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	old, _ := store.CurrentDir()
	if err := os.WriteFile(filepath.Join(old, harnessesFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "npm")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 23\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	live := func(dir string) {
		t.Helper()
		if now, _ := store.CurrentDir(); now != dir {
			t.Fatalf("current names %s, not %s", now, dir)
		}
		if _, err := os.Stat(store.Command("claude-agent-acp")); err != nil {
			t.Fatalf("the live adapter is gone: %v", err)
		}
	}
	if _, err := (Upgrade{Store: store, Set: a, NPM: broken, Verify: pass}).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "npm ci failed") {
		t.Fatalf("broken npm: %v", err)
	}
	live(old)
	failing := func(context.Context, string) error { return errors.New("no modes") }
	if _, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: failing}).Run(context.Background()); err == nil {
		t.Fatal("a failing check passed")
	}
	live(old)
	if dirs := setDirs(store); len(dirs) != 1 {
		t.Fatalf("a failed repair left %v", dirs)
	}
	if _, err := os.Lstat(filepath.Join(store.Dir, "retired")); !os.IsNotExist(err) {
		t.Fatal("a failed repair retired the current directory")
	}
	r, err := Upgrade{Store: store, Set: a, NPM: npm, Verify: pass}.Run(context.Background())
	if err != nil || r.Switched || r.Prepared != "installed with npm ci" {
		t.Fatalf("%+v %v", r, err)
	}
	repaired, _ := store.CurrentDir()
	live(repaired)
	if cur, err := store.Current(); err != nil || cur != a.ID || repaired == old {
		t.Fatalf("not repaired: %s %v", cur, err)
	}
	// A host started from the old directory before the repair still finds
	// its files: retired keeps it, also across a same-set check, until the
	// next switch; then it has outlived two switches.
	hostFile := filepath.Join(old, "node_modules", ".bin", "claude-agent-acp")
	if retired, _ := os.Readlink(filepath.Join(store.Dir, "retired")); filepath.Join(store.Dir, retired) != old {
		t.Fatalf("retired names %q", retired)
	}
	if _, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(hostFile); err != nil {
		t.Fatalf("a same-set check removed the repaired-away directory: %v", err)
	}
	if _, err := (Upgrade{Store: store, Set: variant(t, "0.173.0"), NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("the retired directory stays after the next switch: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(store.Dir, "retired")); !os.IsNotExist(err) {
		t.Fatal("retired stays after the next switch")
	}
	if dirs := setDirs(store); len(dirs) != 2 {
		t.Fatalf("left %v", dirs)
	}
}

func TestCrashAtEachStepKeepsTheStablePath(t *testing.T) {
	npm, _ := fakeNPM(t)
	broken := filepath.Join(t.TempDir(), "npm")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 23\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a, b := Build(), variant(t, "0.173.0")
	type crash struct{}
	for _, repair := range []bool{false, true} {
		for _, step := range []string{"pruned", "staged", "checked", "retired linked", "previous linked", "current linked"} {
			store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
			if _, err := (Upgrade{Store: store, Set: a, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			target := b
			if repair {
				cur, _ := store.CurrentDir()
				if err := os.WriteFile(filepath.Join(cur, harnessesFile), []byte("{"), 0o644); err != nil {
					t.Fatal(err)
				}
				target = a
			}
			func() {
				boundary = func(s string) {
					if s == step {
						panic(crash{})
					}
				}
				defer func() {
					boundary = nil
					if p := recover(); p != nil && p != (crash{}) {
						panic(p)
					}
				}()
				_, _ = Upgrade{Store: store, Set: target, NPM: npm, Verify: pass}.Run(context.Background())
			}()
			works := func(when string) {
				t.Helper()
				b, err := os.ReadFile(store.Command("claude-agent-acp"))
				if err != nil || !strings.HasPrefix(string(b), "#!/bin/sh") {
					t.Fatalf("repair=%v stop at %s, %s: the stable path does not work: %v", repair, step, when, err)
				}
			}
			works("after the stop")
			if _, err := (Upgrade{Store: store, Set: target, NPM: broken, Verify: pass}).Run(context.Background()); err != nil &&
				!strings.Contains(err.Error(), "npm ci failed") {
				t.Fatalf("retry with npm failing: %v", err)
			}
			works("after a retry with npm failing")
			if _, err := (Upgrade{Store: store, Set: target, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
				t.Fatalf("repair=%v stop at %s: %v", repair, step, err)
			}
			works("after a full run")
			if cur, err := store.Current(); err != nil || cur != target.ID {
				t.Fatalf("repair=%v stop at %s: current %s %v", repair, step, cur, err)
			}
			// An upgrade keeps current and previous; a repair keeps current
			// and the retired directory.
			if dirs := setDirs(store); len(dirs) != 2 {
				t.Fatalf("repair=%v stop at %s: left %v", repair, step, dirs)
			}
		}
	}
}

func TestRollbackFromABrokenCurrentKeepsTheFallback(t *testing.T) {
	npm, _ := fakeNPM(t)
	a, b := Build(), variant(t, "0.173.0")
	ok := func(context.Context, Set, string) error { return nil }
	type crash struct{}
	for _, step := range []string{"", "rollback retired", "rollback published", "rollback previous"} {
		store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
		for _, set := range []Set{a, b} {
			if _, err := (Upgrade{Store: store, Set: set, NPM: npm, Verify: pass}).Run(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		broken, _ := store.CurrentDir()
		prevName, _ := os.Readlink(filepath.Join(store.Dir, "previous"))
		fallback := filepath.Join(store.Dir, prevName)
		if err := os.WriteFile(filepath.Join(broken, harnessesFile), []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
		func() {
			boundary = func(s string) {
				if s == step {
					panic(crash{})
				}
			}
			defer func() {
				boundary = nil
				if p := recover(); p != nil && p != (crash{}) {
					panic(p)
				}
			}()
			_, _ = store.Rollback(context.Background(), ok)
		}()
		named := func(dir string) bool {
			for _, l := range []string{"current", "previous", "retired"} {
				if n, err := os.Readlink(filepath.Join(store.Dir, l)); err == nil && filepath.Join(store.Dir, n) == dir {
					return true
				}
			}
			return false
		}
		if !named(fallback) || !named(broken) {
			t.Fatalf("stop at %q: a directory lost its link", step)
		}
		if _, err := os.ReadFile(store.Command("claude-agent-acp")); err != nil {
			t.Fatalf("stop at %q: the stable path does not work: %v", step, err)
		}
		// A retry finishes the rollback, or (when it finished) finds no
		// previous set; either way the fallback is current. An upgrade
		// to it with npm failing then needs no npm.
		if cur, _ := store.CurrentDir(); cur != fallback {
			if _, err := store.Rollback(context.Background(), ok); err != nil {
				t.Fatalf("stop at %q: retry: %v", step, err)
			}
		}
		if cur, _ := store.CurrentDir(); cur != fallback {
			t.Fatalf("stop at %q: current %s", step, cur)
		}
		brokenNPM := filepath.Join(t.TempDir(), "npm")
		if err := os.WriteFile(brokenNPM, []byte("#!/bin/sh\nexit 23\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := (Upgrade{Store: store, Set: a, NPM: brokenNPM, Verify: pass}).Run(context.Background()); err != nil {
			t.Fatalf("stop at %q: check of the fallback: %v", step, err)
		}
		if !named(broken) {
			t.Fatalf("stop at %q: the broken directory was removed while hosts may run from it", step)
		}
	}
}

// CurrentDir is the directory the current link names; "" when none.
func (s Store) CurrentDir() (string, error) {
	r, err := s.ref(currentLink)
	if err != nil || r.dir == "" {
		return "", err
	}
	return filepath.Join(s.Dir, r.dir), nil
}

func TestStatusComparesOwnAdapterHarnesses(t *testing.T) {
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	clis := []CLI{
		{Provider: "own", Command: "own", Binary: "/x/own", Version: "own 1.5.12", CheckedWith: "1.5.12", Own: true},
		{Provider: "newer", Command: "newer", Binary: "/x/newer", Version: "2.0.1", CheckedWith: "2.0.0", Own: true},
		{Provider: "never", Command: "never", Binary: "/x/never", Version: "3.0.0", Own: true},
		{Provider: "gone", Command: "gone", Own: true, CheckedWith: "1.0.0"},
	}
	st := store.Status(Build(), clis)
	var got []string
	for _, c := range st.CLIs {
		got = append(got, c.State)
	}
	if !slices.Equal(got, []string{"checked", "unverified", "unknown", "not found"}) || st.CLIs[0].CheckedWith != "1.5.12" {
		t.Fatalf("states %v", got)
	}
	if want := "; own 1.5.12 checked; newer 2.0.1 unverified (checked with 2.0.0); never 3.0.0; gone not found"; !strings.HasSuffix(st.Line, want) {
		t.Fatalf("%q", st.Line)
	}
}

// An install says that it starts, then how much is there while npm runs.
func TestInstallShowsItsProgress(t *testing.T) {
	old := progressEvery
	t.Cleanup(func() { progressEvery = old })
	progressEvery = 20 * time.Millisecond
	dir := t.TempDir()
	npm, seen := filepath.Join(dir, "npm"), filepath.Join(dir, "seen")
	script := "#!/bin/sh\nmkdir node_modules && head -c 3000000 /dev/zero > node_modules/big\nwhile [ ! -e " + seen + " ]; do sleep 0.02; done\n"
	if err := os.WriteFile(npm, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	started, largest := 0, int64(0)
	u := Upgrade{Store: Store{Dir: filepath.Join(dir, "acp")}, Set: Build(), NPM: npm, Verify: func(context.Context, string) error { return nil },
		Progress: func(size int64, after, _ time.Duration) {
			if after == 0 {
				started++
			}
			if largest = max(largest, size); size >= 3000000 {
				_ = os.WriteFile(seen, nil, 0o600)
			}
		}}
	for range 2 { // the repeat installs nothing
		if _, err := u.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if started != 1 || largest < 3000000 {
		t.Fatalf("%d starts, largest %d", started, largest)
	}
}

// Progress says for how long nothing new came; the npm that gets nothing is
// left to run, and its install counts.
func TestQuietInstallIsLeftToRun(t *testing.T) {
	old := progressEvery
	t.Cleanup(func() { progressEvery = old })
	progressEvery = 5 * time.Millisecond
	dir := t.TempDir()
	npm, end := filepath.Join(dir, "npm"), filepath.Join(dir, "end")
	if err := os.WriteFile(npm, []byte("#!/bin/sh\nwhile [ ! -e "+end+" ]; do sleep 0.02; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := Store{Dir: filepath.Join(dir, "acp")}
	starts, signs, last := 0, 0, time.Duration(0)
	_, err := Upgrade{Store: store, Set: Build(), NPM: npm, Verify: pass, Progress: func(_ int64, after, quiet time.Duration) {
		if after == 0 {
			starts++
			return
		}
		// Quiet for 20 signs, then a byte, then quiet again.
		switch signs++; {
		case signs == 1 || signs == 21:
			if quiet != 0 {
				t.Errorf("sign %d: quiet %v after a change", signs, quiet)
			}
		case quiet <= last:
			t.Errorf("sign %d: quiet %v, before %v", signs, quiet, last)
		}
		last = quiet
		switch signs {
		case 20:
			if err := os.WriteFile(filepath.Join(store.Dir, setDirs(store)[0], "part"), []byte("x"), 0o600); err != nil {
				t.Error(err)
			}
		case 25:
			_ = os.WriteFile(end, nil, 0o600)
		}
	}}.Run(t.Context())
	if err != nil || starts != 1 || signs < 25 {
		t.Fatal(err, starts, signs)
	}
}

// npm starts children: a cancel ends them with it.
func TestCancelledNPMLeavesNoChild(t *testing.T) {
	t.Parallel()
	store := Store{Dir: filepath.Join(t.TempDir(), "acp")}
	dir := t.TempDir()
	npm, child := filepath.Join(dir, "npm"), filepath.Join(dir, "child")
	if err := os.WriteFile(npm, []byte("#!/bin/sh\nsleep 60 &\necho $! > "+child+".tmp && mv "+child+".tmp "+child+"\nwait\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		_, err := Upgrade{Store: store, Set: Build(), NPM: npm, Verify: func(context.Context, string) error { return nil }}.Run(ctx)
		ended <- err
	}()
	var pid int
	testenv.Eventually(t, "npm starts its child", 20*time.Second, func() bool {
		b, _ := os.ReadFile(child)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	cancel()
	if err := <-ended; err == nil {
		t.Fatal("a cancelled install succeeded")
	}
	testenv.Eventually(t, "the child ends", 10*time.Second, func() bool { return syscall.Kill(pid, 0) != nil })
}
