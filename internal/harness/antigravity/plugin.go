// Package antigravity is the hosted plugin of the Antigravity CLI, whose
// command is agy. agy is its own ACP server (`agy acp`): the
// plugin declares its launch arguments, a launch mode for the highest
// permission level (a process flag), its version anchor, its catalog seed
// (no discovery: agy cannot sign in under a temporary HOME), the bridge
// tools' names, its credential variables, its token usage and the files of
// a session, which it removes when Cuejack deletes a closed session, and
// it reads the account's limit windows and credits (usage.go).
package antigravity

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Name is the plugin's name and the provider's name.
const Name = "antigravity"

// Command is the Antigravity CLI's binary: its version command and the
// usual name of the profile's path.
const Command = "agy"

// The launch mode: the flag that makes agy approve every tool permission
// request itself, and the ACP mode its sessions report.
const (
	LaunchMode = "skip-permissions"
	ACPMode    = "default"
	SkipFlag   = "--dangerously-skip-permissions"
)

// GeminiDirKey is the only config key: agy's data directory, passed as
// --gemini-dir. Unset, agy uses its default under HOME.
const GeminiDirKey = "geminiDir"

//go:embed seed.json
var seedJSON []byte

// Plugin is the agy plugin. VersionBound, when set, replaces versionBound
// for the `agy --version` check of a usage read; the daemon leaves it zero.
// Tests whose fake agy is a shell script set it, so a slow process start
// on a loaded machine does not end the check before the rule under test
// runs (in a full gate the script took more than 3 s to start).
//
// Environ gives the environment of the agy processes a usage read starts:
// this process's without the other harnesses' credentials.
type Plugin struct {
	VersionBound time.Duration
	Environ      func() []string
}

// New is the daemon's agy plugin.
func New(environ func() []string) Plugin { return Plugin{Environ: environ} }

func (Plugin) Name() string  { return Name }
func (Plugin) Title() string { return "Antigravity CLI" }

func (Plugin) Display() harness.Display {
	return harness.Display{Name: "Antigravity", Logo: logo, ShortModel: shortModel}
}

// shortModel shortens agy's models of other vendors as their own harnesses
// do; a Gemini model keeps its name.
func shortModel(model string) string {
	if strings.HasPrefix(model, "gpt-") {
		return strings.TrimPrefix(model, "gpt-")
	}
	return harness.ModelFamilies("claude-", "opus", "sonnet")(model)
}

// Seed is the catalog read from agy 1.5.12: the models with their efforts and
// the effort each starts with, agy's four modes, and the launch mode
// skip-permissions, the Cuejack default. Limited work gets accept-edits, the
// highest mode that still asks.
func (Plugin) Seed() harness.Catalog {
	var c harness.Catalog
	if err := json.Unmarshal(seedJSON, &c); err != nil {
		panic("agy seed.json: " + err.Error()) // a build defect; TestCapabilityConformance catches it
	}
	return c
}

// Check takes an optional absolute binary path and one config key,
// geminiDir, an absolute directory. It sets nothing itself, so any
// adapter env is the profile's own.
func (Plugin) Check(l harness.Launch, _ map[string]string) (harness.Launch, error) {
	if l.Path != "" && !filepath.IsAbs(l.Path) {
		return l, errors.New("path must be an absolute path to the agy binary")
	}
	for k, v := range l.Config {
		if k != GeminiDirKey {
			return l, fmt.Errorf("config %q is not supported; agy takes only %s", k, GeminiDirKey)
		}
		dir, ok := v.(string)
		if !ok || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
			return l, fmt.Errorf("config %s must be a clean absolute directory path", GeminiDirKey)
		}
	}
	return l, nil
}

// geminiDir is the launch's config geminiDir, or "".
func geminiDir(l harness.Launch) string {
	s, _ := l.Config[GeminiDirKey].(string)
	return s
}

// AdapterArgs start agy's ACP server: `acp`, then --gemini-dir when the launch
// sets it, then the skip flag in the launch mode only. The flag belongs to the
// process, so every start of the session (a load after an adapter stop too)
// passes it again.
func (Plugin) AdapterArgs(l harness.Launch) []string {
	args := []string{"acp"}
	if dir := geminiDir(l); dir != "" {
		args = append(args, "--gemini-dir", dir)
	}
	if l.Mode == LaunchMode {
		args = append(args, SkipFlag)
	}
	return args
}

// LogArgs send agy's acp-server log to the session's own file, which the host
// gives each start; without it agy writes a log per start into its own log/
// directory.
func (Plugin) LogArgs(file string) []string { return []string{"--log-file", file} }

// Anchor: agy 1.5.12 was checked by a real run, whose
// record lists the cells it confirmed; an agy update shows unverified until the
// next record.
func (Plugin) Anchor() harness.Anchor {
	return harness.Anchor{Command: Command, CheckedWith: "1.5.12"}
}

// NoDiscovery: agy reads its sign-in from the owner's real HOME, and a
// discovery run has a temporary one.
func (Plugin) NoDiscovery() string {
	return "agy cannot sign in under the temporary HOME of a discovery run"
}

// BridgeTools are the bridge's tools as agy names them in a permission
// request, mcp_<server>_<tool>: the host allows them itself in the
// modes that ask, with no profile autoAllow.
func (Plugin) BridgeTools(server string, tools []string) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = "mcp_" + server + "_" + t
	}
	return out
}

// BridgeInSession: agy takes the bridge in session/new and session/load.
func (Plugin) BridgeInSession() bool { return true }

// LaunchEnv sets nothing: the binary and its arguments carry the launch.
func (Plugin) LaunchEnv(string, harness.Launch, *harness.BridgeEnv) ([]string, error) {
	return nil, nil
}

func (Plugin) LaunchEnvNames() []string { return nil }

// HomeEnv is nil: agy's directory is a flag (--gemini-dir), not a
// variable.
func (Plugin) HomeEnv(string) []string { return nil }

// PrepareDiscovery is never called: the plugin has no discovery.
func (Plugin) PrepareDiscovery(string) error { return nil }

func (Plugin) OwnerEnvPrefixes() []string      { return nil }
func (Plugin) Without(harness.Launch) []string { return nil }
func (Plugin) Speed() *harness.SpeedOption     { return nil }

// ResolvesModels is false: agy fails a session start with a model id it
// does not list.
func (Plugin) ResolvesModels() bool { return false }

// ComesBackAfterBackground is yes: agy starts work by itself when an IsDaemon
// command it left running at the turn's end ends. The host reads that command's
// open tool call.
func (Plugin) ComesBackAfterBackground() (bool, string) {
	return true, "probe P3 run g (agy 1.5.15): an IsDaemon command ended 56 s after the turn; " +
		"its tool_call_update came, then agy called task_done outside a turn 3 s later"
}

// CredentialEnv names the API key agy reads: GEMINI_API_KEY, which agy's
// changelog names for its gemini-api-key sign-in. Another name is declared only
// once agy's own text names it. The Agent Platform sign-in's key file path,
// GOOGLE_APPLICATION_CREDENTIALS, is not declared, as Claude's Vertex path is
// not: withholding it would break other harnesses' Google sign-ins. agy's own
// sign-in is in the macOS keychain; a generic profile that runs agy with the
// key sets it in its adapter env.
func (Plugin) CredentialEnv() []string { return []string{"GEMINI_API_KEY"} }

var bridgeTool = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)

// CuejackCall finds a bridge call by the tool name agy sends with it,
// mcp_cuejack_executor_<tool>; a title is never read.
func (Plugin) CuejackCall(name string) (string, bool) {
	t, ok := strings.CutPrefix(name, "mcp_"+harness.BridgeServer+"_")
	if !ok || !bridgeTool.MatchString(t) {
		return "", false
	}
	return t, true
}

var (
	_ harness.OwnAdapter     = Plugin{}
	_ harness.Undiscovered   = Plugin{}
	_ harness.Titled         = Plugin{}
	_ harness.Credentialed   = Plugin{}
	_ harness.CuejackCalls   = Plugin{}
	_ harness.SessionSizer   = Plugin{}
	_ harness.SessionDeleter = Plugin{}
)

// SignIn: `agy login --status` counts agy's own sign-in only. agy's updater is
// off, since the read ends agy's whole process group.
func (Plugin) SignIn() harness.SignIn {
	return harness.SignIn{Command: "agy login", Status: []string{Command, "login", "--status"}, Env: []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"},
		SignedOut: func(stdout, stderr string) bool {
			return stdout == "" && stderr == "Error: not signed in; run 'antigravity login' to sign in\n"
		},
		Else: []string{"GEMINI_API_KEY", "AGY_ADC_AUTH"}}
}
