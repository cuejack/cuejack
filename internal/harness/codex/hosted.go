package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/harness"
)

// The hosted Codex: the official adapter (codex-acp) runs `$CODEX_PATH
// app-server`. Codex reads app-server configuration once at startup, before
// any thread, so the profile's config is passed as `codex -c key=value`
// flags: CODEX_PATH points at a generated wrapper that execs the profile's
// real codex binary (path) with those flags. The owner's Codex config is
// never edited.

// envPath is how the adapter is told which codex to run.
const envPath = "CODEX_PATH"

// discoveryConfig lets Codex open a session in an empty home: a model
// provider that needs no sign-in, at an address nothing listens on, and no
// model chosen, so Codex lists its built-in catalog and default. Discovery
// sends no prompt, so the address is never used. It also turns off the
// features that contact remote services at app-server startup. An executor keeps the
// owner's features: it is a full Codex session.
const discoveryConfig = `model_provider = "cuejack-discovery"

[model_providers.cuejack-discovery]
name = "Cuejack discovery"
base_url = "http://127.0.0.1:9/v1"
wire_api = "responses"
requires_openai_auth = false

[features]
plugins = false
remote_plugin = false
apps = false
`

func (Plugin) Seed() harness.Catalog { return Seed() }

// Check requires the absolute path of the real codex binary, refuses a
// config that takes the bridge's server name or sets the service tier,
// which is the session's speed.
func (Plugin) Check(l harness.Launch, adapterEnv map[string]string) (harness.Launch, error) {
	for _, k := range []string{envPath, "CODEX_CONFIG"} {
		if _, ok := adapterEnv[k]; ok {
			return l, fmt.Errorf("set %s through path and config, not the adapter env", k)
		}
	}
	if !filepath.IsAbs(l.Path) {
		return l, fmt.Errorf("path must be the absolute path of the codex binary (or start with ~/ or ./)")
	}
	if _, ok := l.Config["service_tier"]; ok {
		return l, fmt.Errorf("config service_tier is not used: Cuejack sets the speed of each session (speed)")
	}
	if servers, ok := l.Config["mcp_servers"].(map[string]any); ok && servers[harness.BridgeServer] != nil {
		return l, fmt.Errorf("config mcp_servers.%s is reserved for the executor bridge", harness.BridgeServer)
	}
	if _, err := flags(l.Config); err != nil {
		return l, err
	}
	return l, nil
}

// BridgeTools is nil: Codex's ACP approval requests carry no tool identity,
// so the host cannot recognize the bridge's tools there; the wrapper's
// config pre-approves them instead (bridgeConfig).
func (Plugin) BridgeTools(string, []string) []string { return nil }

// BridgeInSession is false: Codex gets the bridge from the app-server config
// in its CODEX_PATH wrapper, where the report tool can be pre-approved.
func (Plugin) BridgeInSession() bool { return false }

// LaunchEnv points CODEX_PATH at the generated wrapper under stateRoot and,
// with a bridge, sets the bridge identity the app-server forwards to it.
func (Plugin) LaunchEnv(stateRoot string, l harness.Launch, be *harness.BridgeEnv) ([]string, error) {
	var b *harness.Bridge
	if be != nil {
		b = &be.Bridge
	}
	path, err := ensureWrapper(stateRoot, l, b)
	if err != nil {
		return nil, fmt.Errorf("codex wrapper: %w", err)
	}
	out := []string{envPath + "=" + path}
	if be != nil {
		out = append(out, harness.EnvHostSocket+"="+be.Socket, harness.EnvIncarnation+"="+be.Incarnation)
	}
	return out, nil
}

func (Plugin) LaunchEnvNames() []string { return []string{envPath} }

func (Plugin) HomeEnv(home string) []string {
	return []string{"CODEX_HOME=" + filepath.Join(home, ".codex")}
}

func (Plugin) PrepareDiscovery(home string) error {
	return os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(discoveryConfig), 0o600)
}

func (Plugin) OwnerEnvPrefixes() []string { return []string{"CODEX_", "OPENAI_"} }

// CredentialEnv lists the variables whose values Codex signs in with, for each
// of its providers: its login (codex-rs login/src/auth/manager.rs) and Amazon
// Bedrock, by bearer token or AWS keys
// (model-provider/src/amazon_bedrock/auth.rs and the AWS SDK's environment
// credentials). Claude declares the AWS names too, so they stay each one's own.
func (Plugin) CredentialEnv() []string {
	return []string{"OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN",
		"AWS_BEARER_TOKEN_BEDROCK", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"}
}

// Without is nil: a profile's config sets Codex options, and Cuejack
// names none of them as a capability turned off.
func (Plugin) Without(harness.Launch) []string { return nil }

// Speed is the adapter's fast-mode option: codex-acp 2.2.2 lists
// "fast-mode" (select "off"/"on", category model_config) only while the
// model offers the fast service tier (dist/index.js:39859-39869, 44022),
// and every turn/start carries the tier it implies, "fast" or an explicit
// null (35598-35614, 45019), which Codex takes as the default tier over
// the configured service_tier (codex-rs/core/src/config/mod.rs:4000-4003).
// The option starts from the thread's tier, so from the owner's
// config.toml (42860); an explicit set replaces it. Since codex-acp 2.8.0
// its category is "speed" (src/FastModeConfig.ts); the host finds the
// option by its id, so the category does not matter (host speed.go).
// Since codex-acp 2.16.0 the option is one select, "off", "fast" and
// "ultrafast", each listed only when the model offers it; "on" is refused
// (src/FastModeConfig.ts, #902). Cuejack has no ultrafast tier (update 23's
// decision: none until a model offers it), so that value shows as no tier.
func (Plugin) Speed() *harness.SpeedOption {
	return &harness.SpeedOption{ConfigID: "fast-mode", Values: map[string]string{harness.SpeedNormal: "off", harness.SpeedFast: "fast"}}
}

// flags flattens a config into sorted `-c key=value` arguments with TOML
// values. JSON scalars and arrays of scalars are valid TOML; tables nested
// inside arrays are not supported.
func flags(config map[string]any) ([]string, error) {
	var pairs []string
	var walk func(prefix string, m map[string]any) error
	walk = func(prefix string, m map[string]any) error {
		for k, v := range m {
			if k == "" || strings.ContainsAny(k, ".=\"' \t\n") {
				return fmt.Errorf("unsupported config key %q", k)
			}
			key := prefix + k
			if sub, ok := v.(map[string]any); ok {
				if err := walk(key+".", sub); err != nil {
					return err
				}
				continue
			}
			if list, ok := v.([]any); ok {
				for _, item := range list {
					switch item.(type) {
					case map[string]any, []any:
						return fmt.Errorf("config %s: nested tables or arrays in arrays are not supported", key)
					}
				}
			}
			if v == nil {
				return fmt.Errorf("config %s: null is not a TOML value", key)
			}
			b, err := json.Marshal(v)
			if err != nil {
				return fmt.Errorf("config %s: %v", key, err)
			}
			pairs = append(pairs, key+"="+string(b))
		}
		return nil
	}
	if err := walk("", config); err != nil {
		return nil, err
	}
	sort.Strings(pairs)
	out := make([]string, 0, 2*len(pairs))
	for _, p := range pairs {
		out = append(out, "-c", p)
	}
	return out, nil
}

// merge overlays b onto a recursively; b wins.
func merge(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		if am, ok := out[k].(map[string]any); ok {
			if bm, ok := v.(map[string]any); ok {
				out[k] = merge(am, bm)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// bridgeConfig declares the bridge as an app-server MCP server. Codex's own
// per-tool approval_mode pre-approves task_done, ask, send and task. The per-session
// identity is forwarded from the adapter's environment (env_vars), so the
// wrapper stays per profile.
func bridgeConfig(b harness.Bridge) map[string]any {
	args := make([]any, len(b.Args))
	for i, a := range b.Args {
		args[i] = a
	}
	// The full definition is generated; enabled is explicit so no inherited
	// field can switch the bridge off.
	server := map[string]any{
		"enabled":  true,
		"command":  b.Command,
		"args":     args,
		"env_vars": []any{harness.EnvHostSocket, harness.EnvIncarnation},
		"tools": map[string]any{"task_done": map[string]any{"approval_mode": "approve"},
			"ask":  map[string]any{"approval_mode": "approve"},
			"send": map[string]any{"approval_mode": "approve"},
			"task": map[string]any{"approval_mode": "approve"}},
	}
	if len(b.Env) > 0 {
		env := map[string]any{}
		for k, v := range b.Env {
			env[k] = v
		}
		server["env"] = env
	}
	return map[string]any{"mcp_servers": map[string]any{harness.BridgeServer: server}}
}

// wrapper renders the wrapper script for a checked launch and, for a
// session, its bridge.
func wrapper(l harness.Launch, b *harness.Bridge) ([]byte, error) {
	config := l.Config
	if b != nil {
		config = merge(config, bridgeConfig(*b))
	}
	fl, err := flags(config)
	if err != nil {
		return nil, err
	}
	// The owner's leave-out list comes last, so it wins over the profile's
	// config.
	fl = append(fl, leaveOutFlags(l.LeaveOut)...)
	var out bytes.Buffer
	fmt.Fprintf(&out, "#!/bin/sh\n# Generated by Cuejack for profile %s. Do not edit; it is regenerated from the profile.\nexec %s", l.Profile, shellQuote(l.Path))
	for _, f := range fl {
		out.WriteString(" " + shellQuote(f))
	}
	out.WriteString(" \"$@\"\n")
	return out.Bytes(), nil
}

// WrapperPath is where the wrapper for this checked launch lives, with its
// content. The name carries the content hash, so a changed profile gets a
// new file and two hosts holding different snapshots of a profile never
// overwrite each other's.
func WrapperPath(stateRoot string, l harness.Launch, b *harness.Bridge) (string, []byte, error) {
	script, err := wrapper(l, b)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(script)
	return filepath.Join(stateRoot, "profiles", l.Profile, "codex-"+hex.EncodeToString(sum[:6])), script, nil
}

// ensureWrapper writes the wrapper atomically with mode 0700 unless an
// identical one exists.
func ensureWrapper(stateRoot string, l harness.Launch, b *harness.Bridge) (string, error) {
	path, script, err := WrapperPath(stateRoot, l, b)
	if err != nil {
		return "", err
	}
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, script) {
		if st, err := os.Stat(path); err == nil && st.Mode().Perm() == 0o700 {
			return path, nil
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return path, atomicfile.Write(path, script, 0o700)
}

// ResolvesModels is false: codex-acp refuses a model id its session does
// not list ("unknown model"; src/CodexAcpClient.ts and the test "rejects
// unknown model, effort, and mode values" in the codex-acp sources).
func (Plugin) ResolvesModels() bool { return false }

// SignIn: `codex login status` does not count a key in the environment
// (codex-rs cli/src/login.rs: enable_codex_api_key_env false).
func (Plugin) SignIn() harness.SignIn {
	return harness.SignIn{Command: "codex login", NoBrowser: "codex login --device-auth", Status: []string{"codex", "login", "status"},
		SignedOut: func(stdout, stderr string) bool { return stdout == "" && stderr == "Not logged in\n" },
		Else:      []string{"OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN"}}
}
