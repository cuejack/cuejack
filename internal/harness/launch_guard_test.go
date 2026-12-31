package harness

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// processSites classifies every production file that starts a process or
// reads os.Environ. A new site fails this test until it is classified
// here.
var processSites = map[string]struct {
	environ, exec int
	why           string
}{
	"internal/cli/plugins.go":                        {1, 0, "the environment codex.New and antigravity.New get: through Registry.Environ"},
	"internal/harness/integration/integration.go":    {1, 0, "Env.Environ, without Env.ForeignCredentials"},
	"internal/host/host.go":                          {1, 1, "the adapter: os.Environ goes through AdapterEnv, which applies Registry.Environ"},
	"internal/host/cleanup.go":                       {1, 0, "the deleting adapter and Codex delete app-server: through AdapterEnv"},
	"internal/host/discover.go":                      {1, 2, "discovery adapter and --version: an allow-list without credentials, then AdapterEnv"},
	"internal/harness/signin.go":                     {0, 1, "a CLI's sign-in status command: Profile.SaysSignedOut"},
	"internal/host/signin.go":                        {1, 0, "Profile.SaysSignedOut: Registry.Environ and the profile's adapter env"},
	"internal/harness/codex/doorbell.go":             {0, 1, "stdioServer: its callers pass New's environ (private.go), integration.Env.Environ (apps.go) or AdapterEnv (delete.go)"},
	"internal/harness/claude/integrate.go":           {0, 1, "claude plugin commands: integration.Env.Environ, through configRoot.environ"},
	"internal/cli/adapter.go":                        {1, 1, "harness --version: Registry.Environ of its provider"},
	"internal/harness/antigravity/windows_darwin.go": {0, 1, "lsof, with a fixed environment of its own"},
	"internal/harness/antigravity/usage.go":          {0, 1, "agy --version, -p /usage and /credits through procrun.RunGroup: Plugin.Environ"},
	"internal/host/spec.go":                          {1, 1, "the detached cuejack host, which applies AdapterEnv to its adapter; a nil env is the daemon's, plus the lock's descriptor"},
	"internal/executor/cleanup.go":                   {1, 1, "the cuejack delete host; os.Environ is read for values only"},
	"internal/host/procs.go":                         {1, 1, "ps (one, LC_ALL=C TZ=UTC0)"},
	"internal/procrun/group.go":                      {0, 1, "a comment: RunGroup runs the caller's command with the caller's environment"},
	"internal/launcher/launcher.go":                  {0, 1, "ps"},
	"internal/harness/process_ps.go":                 {0, 1, "ps"},
	"internal/worktree/worktree.go":                  {1, 1, "git"},
	"internal/worktree/include.go":                   {0, 1, "cp"},
	"internal/worktree/setup.go":                     {0, 1, "the owner's workspace setup script"},
	"internal/worktree/supervisor.go":                {1, 1, "the owner's workspace setup script"},
	"internal/executor/workspaces.go":                {1, 0, "the owner's workspace setup script"},
	"internal/cli/service.go":                        {0, 1, "cuejack __serves of the program that the service starts"},
	"internal/cli/follow.go":                         {0, 1, "cuejack version of the program at the service's path"},
	"internal/cli/setup.go":                          {0, 1, "cuejack __grants, this binary: it reads the macOS grants and starts no harness"},
	"internal/adapters/store.go":                     {0, 1, "npm ci for the ACP adapters"},
	"internal/supervisor/supervisor.go":              {0, 1, "launchctl and systemctl"},
	"internal/supervisor/shellenv.go":                {0, 1, "the owner's login shell, to read its environment"},
	"internal/awake/awake.go":                        {0, 1, "caffeinate"},
}

var (
	environCall = regexp.MustCompile(`os\.Environ\(\)`)
	execCall    = regexp.MustCompile(`exec\.Command(Context)?\(|os\.StartProcess\(|syscall\.(Fork)?Exec\(`)
)

func TestProcessSitesClassified(t *testing.T) {
	root := filepath.Join("..", "..")
	seen := map[string]bool{}
	for _, dir := range []string{"cmd", "internal", "integrations"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			for _, testOnly := range []string{"internal/testenv/", "/acptest/", "/codextest/", "/seedtest/"} {
				if strings.Contains(rel, testOnly) {
					return nil
				}
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			environ, exec := len(environCall.FindAll(b, -1)), len(execCall.FindAll(b, -1))
			if environ == 0 && exec == 0 {
				return nil
			}
			seen[rel] = true
			want, ok := processSites[rel]
			if !ok || want.environ != environ || want.exec != exec {
				t.Errorf("%s: %d os.Environ, %d process starts; classify each in processSites (want %d, %d). A harness process gets its environment through Registry.Environ.",
					rel, environ, exec, want.environ, want.exec)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for rel := range processSites {
		if !seen[rel] {
			t.Errorf("%s is classified but starts no process now; remove it", rel)
		}
	}
}
