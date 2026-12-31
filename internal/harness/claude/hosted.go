package claude

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/harness"
)

// The hosted Claude Code: the official adapter (claude-agent-acp) runs
// Claude Code through the Claude Agent SDK. The bridge goes in the session's
// `_meta` (bridge.go), and the adapter names Claude Code's tool in each permission request, so the
// host allows the bridge's tools itself.

// envExecutable is how the adapter is told which claude to run. Without it
// the adapter looks for the binary that npm brings with its SDK, which the
// adapter set leaves out, so a profile's path is required.
const envExecutable = "CLAUDE_CODE_EXECUTABLE"

// envNoAdvisor turns off Claude Code's server-side advisor tool for the
// session, whatever the owner's advisorModel setting or --advisor says.
// Claude Code 2.1.302 documents it in its release notes
// ("CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1 turns it off") and checks it before
// the setting: the advisor beta and tool are added only when its gate
// passes, and the gate returns false on this variable. The adapter passes
// its own environment to Claude Code (claude-agent-acp 0.90.0
// dist/acp-agent.js:7879-7888).
const envNoAdvisor = "CLAUDE_CODE_DISABLE_ADVISOR_TOOL"

// configAdvisor leaves the advisor to Claude Code unless explicitly false.
// Adapters from 0.97.0 keep advisor results.
const configAdvisor = "advisor"

func (Plugin) Seed() harness.Catalog { return Seed() }

// Check requires the absolute path of the claude binary and takes an
// optional config {"advisor": bool}.
func (Plugin) Check(l harness.Launch, adapterEnv map[string]string) (harness.Launch, error) {
	for k, v := range l.Config {
		if k != configAdvisor {
			return l, fmt.Errorf("provider claude config takes only %q, not %q", configAdvisor, k)
		}
		if _, ok := v.(bool); !ok {
			return l, fmt.Errorf("config %q must be true or false", k)
		}
	}
	if _, ok := adapterEnv[envExecutable]; ok {
		return l, fmt.Errorf("set %s through path, not the adapter env", envExecutable)
	}
	if _, ok := adapterEnv[envNoAdvisor]; ok {
		return l, fmt.Errorf("set %s through config %q, not the adapter env", envNoAdvisor, configAdvisor)
	}
	if !filepath.IsAbs(l.Path) {
		return l, fmt.Errorf("path must be the absolute path of the claude binary (or start with ~/ or ./)")
	}
	return l, nil
}

// BridgeTools are the Claude Code tool names (toolCall.name) of the bridge's
// tools.
func (Plugin) BridgeTools(server string, tools []string) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = "mcp__" + server + "__" + t
	}
	return out
}

// LaunchEnv passes the profile's path as CLAUDE_CODE_EXECUTABLE. It sets
// CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1 only when config advisor is false.
// Each value overrides an inherited value.
func (Plugin) LaunchEnv(_ string, l harness.Launch, _ *harness.BridgeEnv) ([]string, error) {
	env := []string{envExecutable + "=" + l.Path}
	if noAdvisor(l) {
		env = append(env, envNoAdvisor+"=1")
	}
	return env, nil
}

func (Plugin) LaunchEnvNames() []string {
	return []string{envExecutable, envNoAdvisor}
}

// Without names the features this launch turns off.
func (Plugin) Without(l harness.Launch) []string {
	var out []string
	if noAdvisor(l) {
		out = append(out, configAdvisor)
	}
	return out
}

func noAdvisor(l harness.Launch) bool {
	on, set := l.Config[configAdvisor].(bool)
	return set && !on
}

func (Plugin) HomeEnv(home string) []string {
	return []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude")}
}

// TempEnv: Claude Code writes its temporary files (prompt images among
// them) under CLAUDE_CODE_TMPDIR, else /tmp/claude-UID, whatever TMPDIR is.
func (Plugin) TempEnv(tmp string) []string { return []string{"CLAUDE_CODE_TMPDIR=" + tmp} }

func (Plugin) PrepareDiscovery(string) error { return nil }

func (Plugin) OwnerEnvPrefixes() []string { return []string{"CLAUDE_", "ANTHROPIC_"} }

// CredentialEnv lists the variables whose values Claude Code signs in with, for
// each of its providers, as Claude Code 2.1.316 reads them: Anthropic (API key,
// auth, OAuth, session, identity and device tokens, the client key passphrase),
// Bedrock and Claude on AWS (bearer token, AWS keys, its AWS API key), Foundry
// (its key and token, the Azure identity secrets). Vertex signs in through a
// key file path, which holds no secret itself. Codex declares the AWS names
// too.
func (Plugin) CredentialEnv() []string {
	return []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_IDENTITY_TOKEN",
		"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_OAUTH_REFRESH_TOKEN", "CLAUDE_CODE_SESSION_ACCESS_TOKEN",
		"CLAUDE_TRUSTED_DEVICE_TOKEN", "CLAUDE_CODE_CLIENT_KEY_PASSPHRASE",
		"AWS_BEARER_TOKEN_BEDROCK", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "ANTHROPIC_AWS_API_KEY",
		"ANTHROPIC_FOUNDRY_API_KEY", "ANTHROPIC_FOUNDRY_AUTH_TOKEN",
		"AZURE_CLIENT_SECRET", "AZURE_CLIENT_CERTIFICATE_PASSWORD", "AZURE_PASSWORD",
	}
}

// Speed is the adapter's Fast mode option: claude-agent-acp 0.90.0 lists
// "fast" (select "on"/"off", category model_config) only while the model
// supports fast mode (dist/acp-agent.js:8849-8854, 8961-8963) and applies
// it with the SDK's fastMode flag (7552-7558), over the owner's own
// setting that seeded it (8192). Since claude-agent-acp 0.109.0 its
// category is "speed" (dist/session-fast-mode.js); the host finds the
// option by its id, so the category does not matter (host speed.go).
func (Plugin) Speed() *harness.SpeedOption {
	return &harness.SpeedOption{ConfigID: "fast", Values: map[string]string{harness.SpeedNormal: "off", harness.SpeedFast: "on"}}
}

// SignIn: Claude Code itself counts a token, an API key and a cloud provider
// in the environment, so nothing else signs it in.
func (Plugin) SignIn() harness.SignIn {
	return harness.SignIn{Command: "claude auth login", Status: []string{"claude", "auth", "status"},
		SignedOut: func(stdout, _ string) bool {
			var st struct {
				LoggedIn *bool `json:"loggedIn"`
			}
			return json.Unmarshal([]byte(stdout), &st) == nil && st.LoggedIn != nil && !*st.LoggedIn
		}}
}
