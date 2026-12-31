package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

// A synthetic Codex app-server. Every request and its configuration root
// are recorded; EOF records its exit. It never starts a model or a tool.
func fakeApps(t *testing.T, home string) (string, string) {
	t.Helper()
	bin := t.TempDir()
	fixture, log := filepath.Join(bin, "apps.json"), filepath.Join(bin, "rpc.log")
	code := `#!/usr/bin/env python3
import json, os, sys, time
if sys.argv[1:] == ['--version']:
 print('codex-cli 0.163.0'); sys.exit(0)
if sys.argv[1:] == ['login', 'status']:
 out = os.environ.get('CJ_SIGNED_OUT') and os.environ['CODEX_HOME'] == '` + home + `'
 print('Not logged in' if out else 'Logged in using ChatGPT', file=sys.stderr); sys.exit(1 if out else 0)
with open(os.environ['CJ_APP_LOG'], 'a') as log:
 for line in sys.stdin:
  req = json.loads(line)
  method = req['method']
  log.write(json.dumps({'method':method, 'params':req.get('params'), 'home':os.environ.get('CODEX_HOME'), 'sqliteHome':os.environ.get('CODEX_SQLITE_HOME')})+'\n'); log.flush()
  if 'id' not in req: continue
  apps = json.load(open(os.environ['CJ_APP_FIXTURE']))
  if method == 'initialize': result = {}
  elif method == 'hooks/list': result = {'data':[]}
  elif method == 'mcpServerStatus/list':
   assert req['params']['serverName'] == 'codex_apps'
   assert req['params']['detail'] == 'toolsAndAuthOnly'
   assert 'server' not in req['params'] and 'threadId' not in req['params']
   time.sleep(float(os.environ.get('CJ_APP_DELAY', '0')))
   if isinstance(apps, list):
    tools = {}
    for a in apps:
     namespace = a.get('name', a['id']).lower().replace(' ', '_')
     for tool in a['tools']:
      name = namespace+'.'+tool['name']
      meta = {'connector_id':a['id']}
      if a.get('nested'): meta = {'_codex_apps':meta}
      tools[name] = {'name':name, 'description':tool['description'], '_meta':meta}
    result = {'data':[{'name':'codex_apps', 'tools':tools}], 'nextCursor':None}
   else: result = apps
  else: raise RuntimeError('unexpected method '+method)
  print(json.dumps({'id':req['id'], 'result':result}), flush=True)
 log.write('closed\n')
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(code), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_HOME", home)
	t.Setenv("CODEX_SQLITE_HOME", "/should-not-be-inherited")
	t.Setenv("CJ_APP_FIXTURE", fixture)
	t.Setenv("CJ_APP_LOG", log)
	return fixture, log
}

func TestExplicitAppDiscoveryAllowsSlowInventory(t *testing.T) {
	user, home, state := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	fixture, _ := fakeApps(t, home)
	t.Setenv("CJ_APP_DELAY", "6")
	writeApps(t, fixture, []any{map[string]any{"id": "slow", "tools": cuejackAppSignature()}})
	start := time.Now()
	out, stderr, err := run(state, "integrate", "codex", "--dry-run", "--json")
	var result struct {
		Apps codex.AppCheck `json:"cuejackApps"`
	}
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Apps.State != "enabled" || !strings.Contains(stderr, "Looking up your ChatGPT apps…") {
		t.Fatal(err, out, stderr)
	}
	if elapsed := time.Since(start); elapsed < 6*time.Second {
		t.Fatal("slow server did not run", elapsed)
	} else {
		t.Logf("explicit discovery completed after %v (above the old 5 s budget)", elapsed)
	}
	if _, err := os.Stat(codex.ConfigPath(home)); !os.IsNotExist(err) {
		t.Fatal("dry run wrote config", err)
	}
}

func TestAlreadyDisabledDeveloperApp(t *testing.T) {
	user, home, state := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	fixture, log := fakeApps(t, home)
	writeApps(t, fixture, []any{map[string]any{"id": "asdk_app_synthetic", "name": "Cuejack", "nested": true, "tools": cuejackAppSignature()}})
	original := "# owner\r\n[apps.asdk_app_synthetic]\r\nenabled = false # keep\r\n"
	if err := os.WriteFile(codex.ConfigPath(home), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(state, "integrate", "codex", "--dry-run", "--json")
	var result struct {
		Apps codex.AppCheck `json:"cuejackApps"`
	}
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Apps.State != "disabled" || !strings.Contains(result.Apps.Detail, "already off") || len(result.Apps.IDs) != 1 || result.Apps.IDs[0] != "asdk_app_synthetic" {
		t.Fatal(err, out)
	}
	content, _ := os.ReadFile(codex.ConfigPath(home))
	if string(content) != original {
		t.Fatal("dry run changed already-off app", string(content))
	}
	requests, _ := os.ReadFile(log)
	if strings.Count(string(requests), `"method": "mcpServerStatus/list"`) != 1 || strings.Contains(string(requests), "app/list") || strings.Contains(string(requests), "app/read") {
		t.Fatal("unexpected discovery calls", string(requests))
	}
	out, _, err = run(state, "integrate", "codex", "--dry-run")
	if err != nil || !strings.Contains(out, "already off") {
		t.Fatal(err, out)
	}
}

// A setup looks the ChatGPT apps up as integrate codex does, until one is
// recorded: Codex can be signed in after the first setup.
func TestSetupLooksUpAppsUntilOneIsRecorded(t *testing.T) {
	user, home, state := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	fixture, log := fakeApps(t, home)
	config := func() string { b, _ := os.ReadFile(codex.ConfigPath(home)); return string(b) }
	lookups := func() int { b, _ := os.ReadFile(log); return strings.Count(string(b), "mcpServerStatus/list") }
	setup := func(lookup int, says string) (out, left string) {
		t.Helper()
		before := lookups()
		var o, e bytes.Buffer
		l, err := setupCodex(&env{plugins: harnesses, dir: state, stdout: &o, stderr: &e})
		out, left = o.String(), strings.Join(besideTheHooks(l), "\n")
		if err != nil || lookups()-before != lookup || strings.Contains(e.String(), "Looking up") != (lookup > 0) || strings.Contains(out, codex.AppHelp) ||
			!strings.Contains(left, says) || (says == "") != (left == "") || strings.Contains(left, "\n") {
			t.Fatalf("%v, %d lookups\n%s\n%s\nleft: %s", err, lookups()-before, out, e.String(), left)
		}
		return out, left
	}
	// Not signed in: no lookup, one line. An unmarked setting is no record.
	writeApps(t, fixture, []any{map[string]any{"id": "asdk_mini", "tools": cuejackAppSignature()}, map[string]any{"id": "asdk_own", "tools": cuejackAppSignature()}})
	os.WriteFile(codex.ConfigPath(home), []byte("[apps.other]\nenabled = false\n[apps.asdk_own]\nenabled = true # mine\n"), 0o600)
	t.Setenv("CJ_SIGNED_OUT", "1")
	setup(0, "After you sign in to Codex, run cuejack setup again to turn off a Cuejack app")
	if strings.Contains(config(), "asdk_mini") {
		t.Fatal(config())
	}
	// Signed in, and the lookup fails.
	t.Setenv("CJ_SIGNED_OUT", "")
	good, _ := os.ReadFile(fixture)
	writeApps(t, fixture, map[string]any{"broken": true})
	setup(1, "Your ChatGPT apps, or their settings in the Codex config, could not be checked. Run cuejack integrate codex to turn off")
	// The entry is current: the lookup still turns the app off, and an app that
	// the owner turned on stays on.
	os.WriteFile(fixture, good, 0o600)
	if out, _ := setup(1, ""); !strings.Contains(out, "Disabled ChatGPT Cuejack apps in this Codex config: asdk_mini. ") {
		t.Fatal(out)
	}
	if got := config(); !strings.Contains(got, "[apps.asdk_mini]\n# cuejack: verified ChatGPT Cuejack app\nenabled = false\n") || !strings.Contains(got, "[apps.asdk_own]\nenabled = true # mine\n") {
		t.Fatal(got)
	}
	// A recorded app: no lookup, also when the owner turned it on again.
	recorded := config()
	setup(0, "")
	os.WriteFile(codex.ConfigPath(home), []byte(strings.Replace(recorded, "app\nenabled = false", "app\nenabled = true", 1)), 0o600)
	setup(0, "")
	if st := codex.InspectApps(home); st.State != "enabled" {
		t.Fatal("setup changed the owner's app setting", st)
	}
	// Only the owner's own app, and an account without one.
	os.WriteFile(codex.ConfigPath(home), []byte("[apps.asdk_own]\nenabled = true # mine\n"), 0o600)
	writeApps(t, fixture, []any{map[string]any{"id": "asdk_own", "tools": cuejackAppSignature()}})
	if out, _ := setup(1, ""); strings.Contains(out, "Disabled") || !strings.Contains(config(), "[apps.asdk_own]\nenabled = true # mine\n") {
		t.Fatal(out, config())
	}
	// A form that the edit cannot extend, beside the owner's own setting: one line.
	inline := "[apps]\nasdk_mini = { enabled = true }\n[apps.asdk_own]\nenabled = true\n"
	os.WriteFile(codex.ConfigPath(home), []byte(inline), 0o600)
	os.WriteFile(fixture, good, 0o600)
	if setup(1, "could not be checked"); !strings.HasPrefix(config(), inline) || strings.Contains(config(), "enabled = false") {
		t.Fatal(config())
	}
	os.WriteFile(codex.ConfigPath(home), nil, 0o600)
	writeApps(t, fixture, []any{map[string]any{"id": "calendar", "tools": []any{map[string]any{"name": "list", "description": "Lists."}}}})
	setup(1, "")
	// The reads look nothing up.
	before := lookups()
	read := codex.Plugin{}.SetupRead(context.Background(), (&env{plugins: harnesses, dir: state}).integrationEnv(codex.Name, nil))
	if !slices.ContainsFunc(read.Facts, func(f integration.Fact) bool {
		return f.Label == "Cuejack app" && strings.Contains(f.Value, "run cuejack integrate codex to check")
	}) {
		t.Fatal(read.Facts)
	}
	jsonOut, _, err := run(state, "integrate", "status", "--client", "codex", "--json")
	var st integrationStatus
	if err != nil || json.Unmarshal([]byte(jsonOut), &st) != nil || st.Codex.CuejackApps.State != "unverified" || lookups() != before {
		t.Fatal(err, jsonOut)
	}
}

// What the owner saves between a setup's lookup and its write stays.
func TestSetupKeepsAnAppSettingSavedMeanwhile(t *testing.T) {
	for _, saved := range []string{"[apps.asdk_real]\nenabled = true # saved\n", "apps.\"asdk_real\".enabled = false # saved\n"} {
		user, home := t.TempDir(), t.TempDir()
		t.Setenv("HOME", user)
		fixture, _ := fakeApps(t, home)
		writeApps(t, fixture, []any{map[string]any{"id": "asdk_real", "tools": cuejackAppSignature()}, map[string]any{"id": "asdk_other", "tools": cuejackAppSignature()}})
		var out bytes.Buffer
		e := &env{plugins: harnesses, dir: t.TempDir(), stdout: &out, stderr: io.Discard}
		ie := e.integrationEnv(codex.Name, func(_ any, human func(io.Writer)) error { human(&out); return nil })
		version := ie.Version
		ie.Version = func(ctx context.Context, provider, bin string) string {
			if err := os.WriteFile(codex.ConfigPath(home), []byte(saved), 0o600); err != nil {
				t.Error(err)
			}
			return version(ctx, provider, bin)
		}
		if err := (codex.Plugin{}).Install(flag.NewFlagSet("", flag.ContinueOnError), &integration.Setup{})(t.Context(), ie); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(codex.ConfigPath(home))
		if !strings.HasPrefix(string(b), saved) || strings.Count(string(b), "asdk_real") != 1 || !strings.Contains(string(b), "[apps.asdk_other]\n# cuejack: verified ChatGPT Cuejack app\nenabled = false\n") ||
			!strings.Contains(out.String(), "Disabled ChatGPT Cuejack apps in this Codex config: asdk_other. ") {
			t.Fatalf("%s\n%s", b, out.String())
		}
	}
}

// The sign-in, the lookup and the edit are those of the home that the daemon
// names, not of this process's.
func TestSetupAsksTheSelectedCodexHome(t *testing.T) {
	user, home, other, state := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	fixture, log := fakeApps(t, home) // signed out is said of this home alone
	writeApps(t, fixture, []any{map[string]any{"id": "asdk_mini", "tools": cuejackAppSignature()}})
	t.Setenv("CODEX_HOME", other)
	t.Setenv("CJ_SIGNED_OUT", "1")
	e := &env{plugins: harnesses, dir: state, stdout: io.Discard, stderr: io.Discard}
	setup := &integration.Setup{Read: integration.SetupIntegration{Home: home}}
	if err := e.install(t.Context(), codex.Plugin{}, nil, setup); err != nil || len(besideTheHooks(setup.Left)) != 1 || !strings.Contains(setup.Left[0], "After you sign in") {
		t.Fatal(err, setup.Left)
	}
	if b, err := os.ReadFile(log); err != nil || strings.Contains(string(b), "mcpServerStatus") {
		t.Fatalf("a signed-out home was looked up: %s", b)
	}
	t.Setenv("CJ_SIGNED_OUT", "")
	if err := e.install(t.Context(), codex.Plugin{}, nil, setup); err != nil || codex.InspectApps(home).State != "disabled" {
		t.Fatal(err, codex.InspectApps(home))
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Fatal("the process's own home was written", entries)
	}
}

// besideTheHooks is left without the trust in the hooks: the fake of the apps lists no hook.
func besideTheHooks(left []string) []string {
	return slices.DeleteFunc(slices.Clone(left), func(l string) bool { return strings.HasPrefix(l, "Cuejack could not record Codex's trust") })
}

// setupCodex installs the Codex integration as cuejack setup does, and gives
// what it leaves to the owner.
func setupCodex(e *env) ([]string, error) {
	it, _ := integration.Get(harnesses, codex.Name)
	setup := &integration.Setup{}
	err := e.install(context.Background(), it, nil, setup)
	return setup.Left, err
}

// cuejackAppSignature is the signature the Codex plugin looks for: the
// join mode's join, leave and delegate tools as the server describes them.
func cuejackAppSignature() []codex.AppTool {
	var out []codex.AppTool
	for _, tool := range (&env{plugins: harnesses}).integrationEnv(codex.Name, nil).JoinTools {
		if slices.Contains([]string{"join", "leave", "delegate"}, tool.Name) {
			out = append(out, codex.AppTool{Name: tool.Name, Description: tool.Description})
		}
	}
	return out
}

func writeApps(t *testing.T, path string, apps any) {
	t.Helper()
	b, err := json.Marshal(apps)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrateDisablesOnlyVerifiedCuejackApps(t *testing.T) {
	user, home, state := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	fixture, log := fakeApps(t, home)
	sig := cuejackAppSignature()
	if len(sig) != 3 {
		t.Fatal(sig)
	}
	writeApps(t, fixture, []any{
		map[string]any{"id": "asdk_mini", "name": "renamed Mini", "tools": sig},
		map[string]any{"id": "calendar", "name": "Calendar", "tools": []any{}},
		map[string]any{"id": "asdk_mbp", "name": "renamed MBP", "nested": true, "tools": sig},
	})
	original := "# mine\r\n[apps.asdk_mini]\r\nenabled = true # keep\r\n[apps.calendar]\nenabled = true\n"
	os.WriteFile(codex.ConfigPath(home), []byte(original), 0o600)
	args := []string{"integrate", "codex", "--command", "/opt/bin/cuejack"}
	out, stderr, err := run(state, append(args, "--dry-run")...)
	if err != nil || !strings.Contains(stderr, "Looking up your ChatGPT apps…") || !strings.Contains(out, "record enabled = false") {
		t.Fatal(err, out)
	}
	b, _ := os.ReadFile(codex.ConfigPath(home))
	if string(b) != original {
		t.Fatal("dry run changed config")
	}
	out, _, err = run(state, args...)
	if err != nil || !strings.Contains(out, "Disabled ChatGPT Cuejack apps") {
		t.Fatal(err, out)
	}
	installed, _ := os.ReadFile(codex.ConfigPath(home))
	if !strings.Contains(string(installed), "enabled = false # keep\r\n") || !strings.Contains(string(installed), "[apps.calendar]\nenabled = true\n") || !strings.Contains(string(installed), "[apps.asdk_mbp]\n# cuejack: verified ChatGPT Cuejack app\nenabled = false\n") {
		t.Fatalf("config: %s", installed)
	}
	out, _, err = run(state, args...)
	if err != nil || !strings.Contains(out, "already has the current") {
		t.Fatal(err, out)
	}
	b, _ = os.ReadFile(codex.ConfigPath(home))
	if string(b) != string(installed) {
		t.Fatal("repeat changed bytes")
	}
	backup, _ := os.ReadFile(codex.ConfigPath(home) + ".cuejack-backup")
	if string(backup) != original {
		t.Fatal("wrong backup")
	}

	// Re-enabling just one verified app makes an app-only plan; the MCP
	// entry stays current, and the plan must not claim to update it.
	reenabled := strings.Replace(string(installed), "enabled = false # keep", "enabled = true # keep", 1)
	if err := os.WriteFile(codex.ConfigPath(home), []byte(reenabled), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(state, append(args, "--dry-run")...)
	if err != nil || !strings.Contains(out, "record enabled = false") || strings.Contains(out, "update the Cuejack MCP server") {
		t.Fatal(err, out)
	}
	out, _, err = run(state, args...)
	if err != nil || !strings.Contains(out, "updated the settings integrate keeps beside its entry") {
		t.Fatal(err, out)
	}
	b, _ = os.ReadFile(codex.ConfigPath(home))
	if string(b) != string(installed) {
		t.Fatal("app-only update changed other bytes")
	}
	// Setup and status read recorded config only. A server that now fails
	// cannot affect these reads, and the request log must not grow.
	beforeStatusLog, _ := os.ReadFile(log)
	writeApps(t, fixture, map[string]any{"broken": true})
	e := &env{plugins: harnesses, dir: state}
	setup := codex.Plugin{}.SetupRead(context.Background(), e.integrationEnv(codex.Name, nil))
	found := false
	for _, f := range setup.Facts {
		if f.Label == "Cuejack app" && strings.Contains(f.Value, "disabled") {
			found = true
		}
	}
	if !found {
		t.Fatal(setup.Facts)
	}
	out, _, err = run(state, "integrate", "status", "--client", "codex", "--json")
	var st integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Codex.CuejackApps.State != "disabled" {
		t.Fatal(err, out)
	}
	afterStatusLog, _ := os.ReadFile(log)
	if lookups := func(b []byte) int { return strings.Count(string(b), "mcpServerStatus") }; lookups(beforeStatusLog) != lookups(afterStatusLog) {
		t.Fatal("setup/status looked up apps")
	}
	// Removal must neither look up apps nor re-enable them.
	beforeLog, _ := os.ReadFile(log)
	out, _, err = run(state, "integrate", "codex", "--remove")
	if err != nil || !strings.Contains(out, "does not re-enable") {
		t.Fatal(err, out)
	}
	b, _ = os.ReadFile(codex.ConfigPath(home))
	if strings.Contains(string(b), "mcp_servers.cuejack") || !strings.Contains(string(b), "enabled = false # keep") {
		t.Fatal(string(b))
	}
	afterLog, _ := os.ReadFile(log)
	if string(beforeLog) != string(afterLog) { // nor ask Codex of hooks: there is no hooks.state
		t.Fatal("remove looked up apps")
	}
	if !strings.HasSuffix(string(afterLog), "closed\n") || strings.Contains(string(afterLog), "/should-not-be-inherited") || !strings.Contains(string(afterLog), home) {
		t.Fatalf("process/root: %s", afterLog)
	}
}

func TestIntegrateUnknownAppsChangesNoAppSettings(t *testing.T) {
	for _, kind := range []string{"absent", "name-only", "partial", "partial-after-match", "unsupported", "missing-metadata", "conflicting-metadata", "tools-error"} {
		t.Run(kind, func(t *testing.T) {
			user, home, state := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("HOME", user)
			fixture, _ := fakeApps(t, home)
			var apps any = []any{}
			switch kind {
			case "name-only":
				apps = []any{map[string]any{"id": "impostor", "name": "Cuejack", "tools": []codex.AppTool{{Name: "join", Description: "unrelated"}}}}
			case "partial":
				apps = []any{map[string]any{"id": "partial", "name": "renamed", "tools": cuejackAppSignature()[:1]}}
			case "partial-after-match":
				apps = []any{
					map[string]any{"id": "complete", "name": "real", "tools": cuejackAppSignature()},
					map[string]any{"id": "partial", "name": "renamed", "tools": cuejackAppSignature()[:1]},
				}
			case "unsupported":
				apps = map[string]any{"bad": "shape"}
			case "missing-metadata", "conflicting-metadata", "tools-error":
				tools := map[string]any{}
				for _, tool := range cuejackAppSignature() {
					name := "cuejack." + tool.Name
					meta := map[string]any{"connector_id": "synthetic"}
					if kind == "conflicting-metadata" {
						meta["_codex_apps"] = map[string]any{"connector_id": "different"}
					} else if kind == "missing-metadata" {
						meta = nil
					}
					tools[name] = map[string]any{"name": name, "description": tool.Description, "_meta": meta}
				}
				server := map[string]any{"name": "codex_apps", "tools": tools}
				if kind == "tools-error" {
					server["toolsError"] = "synthetic inventory failure"
				}
				apps = map[string]any{"data": []any{server}}
			}
			writeApps(t, fixture, apps)
			// Install the local MCP first. Repeating integrate with unknown
			// discovery then leaves every config byte unchanged.
			e := codex.Entry{Command: "/opt/bin/cuejack", StateDir: state, CodexHome: home, Preapprove: true,
				ExcludeEnv: harnesses.ForeignCredentials(codex.Name)}
			if _, err := codex.Install(e); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(codex.ConfigPath(home))
			out, _, err := run(state, "integrate", "codex", "--command", e.Command)
			if err != nil || !strings.Contains(out, "app settings unchanged") || !strings.Contains(out, "[apps.<id>]\nenabled = false") || !strings.Contains(out, "serverName=codex_apps") {
				t.Fatal(err, out)
			}
			after, _ := os.ReadFile(codex.ConfigPath(home))
			if string(before) != string(after) {
				t.Fatal("unknown discovery changed config")
			}
		})
	}
}
