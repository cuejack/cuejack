package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

func TestConfigReaderRejectsFIFO(t *testing.T) {
	home := t.TempDir()
	if err := syscall.Mkfifo(ConfigPath(home), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(home); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("FIFO without a writer must be refused: %v", err)
	}
}

// realistic is a Codex config with the constructs the scanner must pass
// over: comments, nested and dotted tables, multi-line arrays and strings
// (one holding text that looks like a cuejack table), inline tables and dates.
const realistic = `# my codex settings
model = "gpt-5.5"   # default model
approval_policy = 'on-request'
notify = [
  "say",   # trailing comment
  "done",
]
developer_instructions = """
Never edit [mcp_servers.cuejack] by hand.
Quotes: "" and \""" inside.
"""
literal = '''
[mcp_servers.cuejack]
'''
when = 1979-05-27 07:32:00Z
size = 1_000
ratio = -0.5e3

[profiles.fast]
model = "small"
sandbox_workspace_write.network_access = true

[mcp_servers.docs]
command = "npx"
args = ["-y", "docs-mcp"]
env = { TOKEN_FILE = "/x/y", "quoted key" = 1 }

[[hooks.Stop]]
hooks = [{ type = "command", command = "say done" }]`

func home(t *testing.T, content *string) string {
	t.Helper()
	dir := t.TempDir()
	if content != nil {
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(*content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func entry(dir string) Entry {
	return Entry{Command: "/opt/cuejack/bin/cuejack", StateDir: "/Users/me/.cuejack", CodexHome: dir}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestScannerReadsRealisticConfig(t *testing.T) {
	defs, err := scanTOML(realistic)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, d := range defs {
		paths = append(paths, strings.Join(d.path, "."))
	}
	got := strings.Join(paths, " ")
	want := "model approval_policy notify developer_instructions literal when size ratio profiles.fast profiles.fast.model " +
		"profiles.fast.sandbox_workspace_write.network_access mcp_servers.docs mcp_servers.docs.command mcp_servers.docs.args mcp_servers.docs.env hooks.Stop hooks.Stop.hooks"
	if got != want {
		t.Fatalf("definitions:\n%s\nwant:\n%s", got, want)
	}
}

func TestInstallIsIdempotentAndRemoveRestoresBytes(t *testing.T) {
	for name, original := range map[string]string{"no final newline": realistic, "final newline": realistic + "\n", "only a comment": "# empty\n"} {
		t.Run(name, func(t *testing.T) {
			original := original
			dir := home(t, &original)
			path := ConfigPath(dir)
			e := entry(dir)
			changed, err := Install(e)
			if err != nil || !changed {
				t.Fatal(changed, err)
			}
			installed := read(t, path)
			if !strings.HasPrefix(installed, original) || !strings.HasSuffix(installed, e.Block()) {
				t.Fatalf("install changed other bytes:\n%s", installed)
			}
			if read(t, path+".cuejack-backup") != original {
				t.Fatal("backup is not the original")
			}
			if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
				t.Fatalf("mode = %v", st.Mode())
			}
			got, err := Inspect(dir, e)
			if err != nil || got.State != "managed" || !got.Current {
				t.Fatalf("inspect = %+v, %v", got, err)
			}
			// A repeat is a no-op: no write and no new backup.
			os.Remove(path + ".cuejack-backup")
			if changed, err := Install(e); err != nil || changed {
				t.Fatal("repeat", changed, err)
			}
			if _, err := os.Stat(path + ".cuejack-backup"); !os.IsNotExist(err) || read(t, path) != installed {
				t.Fatal("a repeat wrote")
			}
			changed, err = Uninstall(dir)
			if err != nil || !changed {
				t.Fatal(changed, err)
			}
			if got := read(t, path); got != original {
				t.Fatalf("remove did not restore the bytes:\n%q\nwant\n%q", got, original)
			}
			if changed, err := Uninstall(dir); err != nil || changed {
				t.Fatal("second remove", changed, err)
			}
		})
	}
}

func TestInstallCreatesAndRemoveDeletesAMissingConfig(t *testing.T) {
	dir := home(t, nil)
	e := entry(dir)
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := read(t, ConfigPath(dir)); got != e.Block() {
		t.Fatalf("created config:\n%s", got)
	}
	if _, err := os.Stat(ConfigPath(dir) + ".cuejack-backup"); !os.IsNotExist(err) {
		t.Fatal("backup of a missing file")
	}
	if changed, err := Uninstall(dir); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if _, err := os.Stat(ConfigPath(dir)); !os.IsNotExist(err) {
		t.Fatal("the config Cuejack created was left behind")
	}
	if _, err := Install(Entry{Command: "cuejack", StateDir: "/s", CodexHome: dir}); err == nil {
		t.Fatal("relative command accepted")
	}
	if _, err := Install(entry(filepath.Join(dir, "missing"))); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatal(err)
	}
}

// An update rewrites only the managed block; comments and keys around it,
// including ones the user added after it, stay byte for byte.
func TestUpdateEditsOnlyTheManagedBlock(t *testing.T) {
	dir := home(t, nil)
	old := entry(dir)
	old.Command = "/old/cuejack"
	before := "# top comment\nmodel = \"m\"\n\n" + old.Block() + "\n# after the block\n[tui]\ntheme = \"dark\" # keep\n"
	if err := os.WriteFile(ConfigPath(dir), []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Inspect(dir, entry(dir))
	if err != nil || got.State != "managed" || got.Current {
		t.Fatalf("inspect = %+v, %v", got, err)
	}
	if changed, err := Install(entry(dir)); err != nil || !changed {
		t.Fatal(changed, err)
	}
	want := strings.Replace(before, old.Block(), entry(dir).Block(), 1)
	if after := read(t, ConfigPath(dir)); after != want {
		t.Fatalf("update:\n%s", after)
	}
	if changed, err := Uninstall(dir); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if after := read(t, ConfigPath(dir)); after != "# top comment\nmodel = \"m\"\n\n# after the block\n[tui]\ntheme = \"dark\" # keep\n" {
		t.Fatalf("remove:\n%q", after)
	}
}

func TestRefusalsChangeNothing(t *testing.T) {
	cases := map[string]string{
		"unterminated string":    "model = \"gpt\n",
		"unclosed header":        "[mcp_servers\n",
		"bare word":              "this is not toml\n",
		"unterminated multiline": "x = \"\"\"\nopen\n",
		"foreign table":          "[mcp_servers.cuejack]\ncommand = \"/x\"\n",
		"foreign dotted in sub":  "[mcp_servers]\ncuejack.tools.delegate.approval_mode = \"approve\"\n",
		"foreign array table":    "[[mcp_servers.cuejack.tools]]\nname = \"x\"\n",
		"foreign dotted key":     "mcp_servers.cuejack.command = \"/x\"\n",
		"foreign inline":         "[mcp_servers]\ncuejack = { command = \"/x\" }\n",
		"inline mcp_servers":     "mcp_servers = { docs = { command = \"d\" } }\n",
		"array of mcp_servers":   "[[mcp_servers]]\nname = \"d\"\n",
		"edited block":           entry("/h").Block()[:len(beginMarker)+1] + "[mcp_servers.cuejack]\ncommand = \"/x\"\n" + endMarker + "\n",
		"repeated markers":       beginMarker + "\n" + beginMarker + "\n" + endMarker + "\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := home(t, &content)
			_, err := Install(entry(dir))
			if err == nil || !strings.Contains(err.Error(), "nothing was changed") || !strings.Contains(err.Error(), "[mcp_servers.cuejack]") {
				t.Fatalf("install: %v", err)
			}
			if _, err := Uninstall(dir); err == nil && strings.Contains(name, "foreign") {
				t.Fatal("removed a foreign entry")
			}
			if read(t, ConfigPath(dir)) != content {
				t.Fatal("a refused edit changed the file")
			}
			if _, err := os.Stat(ConfigPath(dir) + ".cuejack-backup"); !os.IsNotExist(err) {
				t.Fatal("a refused edit wrote a backup")
			}
		})
	}
}

// A symlinked config (a dotfiles checkout) is edited at its target, and the
// link stays a link.
func TestSymlinkedConfigIsEditedInPlace(t *testing.T) {
	dir := home(t, nil)
	real := filepath.Join(t.TempDir(), "codex.toml")
	if err := os.WriteFile(real, []byte("model = \"m\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, ConfigPath(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(entry(dir)); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(ConfigPath(dir)); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced")
	}
	if !strings.Contains(read(t, real), "[mcp_servers.cuejack]") {
		t.Fatal("the target was not edited")
	}
}

func TestBlockQuotesPaths(t *testing.T) {
	e := Entry{Command: `/a "b"\c`, StateDir: "/s", CodexHome: "/h"}
	block := e.Block()
	if !strings.Contains(block, `command = "/a \"b\"\\c"`) || !strings.Contains(block, `env_vars = ["CUEJACK_ROLE", "CUEJACK_SESSION_INCARNATION"]`) ||
		!strings.Contains(block, `args = ["--state-dir", "/s", "mcp", "--client", "codex", "--codex-home", "/h"]`) {
		t.Fatal(block)
	}
	if _, err := scanTOML(block); err != nil {
		t.Fatal(err)
	}
}

// The owner's own sub-tables of the server (pre-approving a tool, extra env)
// are left alone by install and status; removal refuses while they remain,
// since Codex would then read a server with no command.
func TestOwnerSubtablesAreKept(t *testing.T) {
	custom := "model = \"m\"\n[mcp_servers.cuejack.tools.delegate]\napproval_mode = \"approve\"\n"
	dir := home(t, &custom)
	e := entry(dir)
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	got, err := Inspect(dir, e)
	if err != nil || got.State != "managed" || !got.Current || len(got.Custom) != 1 || !strings.Contains(got.Custom[0], "line 2: [mcp_servers.cuejack.tools.delegate]") {
		t.Fatalf("inspect = %+v, %v", got, err)
	}
	if read(t, ConfigPath(dir)) != custom+"\n"+e.Block() {
		t.Fatal("install touched the owner's table")
	}
	if _, err := Uninstall(dir); err == nil || !strings.Contains(err.Error(), "remove your own tables") {
		t.Fatal(err)
	}
	if read(t, ConfigPath(dir)) != custom+"\n"+e.Block() {
		t.Fatal("a refused remove changed the file")
	}
}

// oldBlock is e's block as written before Codex's setting for the whole server:
// one tools table per tool, each with its approval mode.
func oldBlock(e Entry, modes ...string) string {
	e.Preapprove = false
	var tables strings.Builder
	for i, mode := range modes {
		fmt.Fprintf(&tables, "[mcp_servers.cuejack.tools.tool_%c]\napproval_mode = %q\n", 'a'+i, mode)
	}
	return strings.Replace(e.Block(), "[[hooks.", tables.String()+"[[hooks.", 1)
}

// Pre-approval is one key of the server's table in the managed block, whatever
// the tools are. A repeat changes nothing, an entry without it is not the same
// one, and --remove takes it out with the block.
func TestPreapprovalInTheManagedBlock(t *testing.T) {
	before := "model = \"m\"\n"
	dir := home(t, &before)
	e := entry(dir)
	e.Preapprove = true
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	want := "env_vars = " + envVars() + "\ndefault_tools_approval_mode = \"approve\"\n" + hookGroups() + endMarker + "\n"
	if got := read(t, ConfigPath(dir)); got != before+"\n"+e.Block() || !strings.HasSuffix(got, want) {
		t.Fatalf("config = %q", got)
	}
	if got, err := Inspect(dir, e); err != nil || !got.Current || !got.Preapproved || len(got.Custom) != 0 {
		t.Fatalf("inspect = %+v, %v", got, err)
	}
	if changed, err := Install(e); err != nil || changed {
		t.Fatal("repeat changed", changed, err)
	}
	if off, err := Inspect(dir, entry(dir)); err != nil || off.Current {
		t.Fatalf("an entry without pre-approval reads current: %+v %v", off, err)
	}
	if changed, err := Install(entry(dir)); err != nil || !changed || read(t, ConfigPath(dir)) != before+"\n"+entry(dir).Block() {
		t.Fatal("turning pre-approval off", changed, err)
	}
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	if changed, err := Uninstall(dir); err != nil || !changed || read(t, ConfigPath(dir)) != before {
		t.Fatal("remove", changed, err)
	}
}

// A block with a table per tool is not current. An update without a flag
// replaces it and keeps the owner's choice: on when each table says approve, off
// when one has another value. The hook groups stay byte for byte.
func TestABlockWithTablesPerToolIsReplaced(t *testing.T) {
	for name, c := range map[string]struct {
		modes []string
		on    bool
	}{
		"each approves": {[]string{"approve", "approve"}, true},
		"one asks":      {[]string{"approve", "prompt"}, false},
	} {
		dir := home(t, nil)
		e := entry(dir)
		e.TokenHook = true
		old := oldBlock(e, c.modes...)
		if err := os.WriteFile(ConfigPath(dir), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Judge(e, Either); err != nil || got.State != "managed" || got.Current || got.Preapproved != c.on ||
			!reflect.DeepEqual(got.Differs, []Difference{{Part: "text"}}) {
			t.Fatalf("%s: judged %+v, %v", name, got, err)
		}
		update := e
		update.Preapproval = &integration.Preapproval{}
		if changed, err := Install(update); err != nil || !changed {
			t.Fatalf("%s: update = %v, %v", name, changed, err)
		}
		e.Preapprove = c.on
		if got := read(t, ConfigPath(dir)); got != e.Block() || blockHooks(got) != blockHooks(old) {
			t.Fatalf("%s: updated block:\n%s", name, got)
		}
		if changed, err := Install(update); err != nil || changed {
			t.Fatalf("%s: repeat = %v, %v", name, changed, err)
		}
	}
}

// An owner's tool settings, in every shape that TOML lets stand beside the
// server's table, stay as written, and Codex gives them precedence. The server's
// own table or key outside the block (default_tools_approval_mode too), and a
// shape its table cannot extend, are refused with nothing changed.
func TestOwnerToolShapes(t *testing.T) {
	for name, owner := range map[string]string{
		"sub-table":    "[mcp_servers.cuejack.tools.delegate]\napproval_mode = \"prompt\"\n",
		"dotted key":   "[mcp_servers.cuejack.tools]\ndelegate.approval_mode = \"prompt\"\n",
		"inline table": "[mcp_servers.cuejack.tools]\ndelegate = { approval_mode = \"prompt\" }\n",
		"quoted key":   "[mcp_servers.cuejack.tools]\n\"delegate\" . approval_mode = \"prompt\"\n",
		"deeper table": "[mcp_servers.cuejack.tools.delegate.extra]\nx = 1\n",
	} {
		before := "model = \"m\"\n" + owner
		dir := home(t, &before)
		e := entry(dir)
		e.Preapprove = true
		if changed, err := Install(e); err != nil || !changed || read(t, ConfigPath(dir)) != before+"\n"+e.Block() {
			t.Fatalf("%s: install %v %v", name, changed, err)
		}
		if got, err := Inspect(dir, e); err != nil || !got.Current || !got.Preapproved || len(got.Custom) != 1 {
			t.Fatalf("%s: inspect = %+v, %v", name, got, err)
		}
		if changed, err := Install(e); err != nil || changed {
			t.Fatalf("%s: repeat changed %v %v", name, changed, err)
		}
	}
	for name, owner := range map[string]string{
		"top-level dotted":    "mcp_servers.cuejack.tools.delegate.approval_mode = \"prompt\"\n",
		"array of tables":     "[[mcp_servers.cuejack.tools.delegate]]\napproval_mode = \"prompt\"\n",
		"default in a table":  "[mcp_servers.cuejack]\ndefault_tools_approval_mode = \"prompt\"\n",
		"default as a dotted": "mcp_servers.cuejack.default_tools_approval_mode = \"prompt\"\n",
	} {
		before := owner
		dir := home(t, &before)
		e := entry(dir)
		e.Preapprove = true
		if _, err := Install(e); err == nil || !strings.Contains(err.Error(), "nothing was changed") || !strings.Contains(err.Error(), e.Block()) {
			t.Fatalf("%s: install = %v", name, err)
		}
		if read(t, ConfigPath(dir)) != before {
			t.Fatalf("%s: a refused install changed the file", name)
		}
	}
}

// Every definition of a table at a Cuejack path in the managed block is
// checked by its full path and kind. An array of tables, an extra key or a
// hand-edited header there is refused, by install and remove alike, and
// nothing is deleted.
func TestBlockHoldsOnlyIntegratesDefinitions(t *testing.T) {
	good := oldBlock(entry("/h"), "approve")
	for name, edit := range map[string][2]string{
		"array table": {"[mcp_servers.cuejack.tools.tool_a]", "[[mcp_servers.cuejack.tools.tool_a]]"},
		"extra key":   {"approval_mode = \"approve\"\n", "approval_mode = \"approve\"\nenabled = false\n"},
		"other table": {"[mcp_servers.cuejack.tools.tool_a]", "[mcp_servers.cuejack.env]"},
		"other key":   {"approval_mode = \"approve\"", "mode = \"approve\""},
		"dotted tool": {"[mcp_servers.cuejack.tools.tool_a]\napproval_mode", "[mcp_servers.cuejack.tools]\ntool_a.approval_mode"},
	} {
		if !strings.Contains(good, edit[0]) {
			t.Fatalf("%s: fixture lacks %q", name, edit[0])
		}
		content := "model = \"m\"\n\n" + strings.Replace(good, edit[0], edit[1], 1)
		dir := home(t, &content)
		if _, err := Inspect(dir, entry(dir)); err == nil || !strings.Contains(err.Error(), "edited by hand") {
			t.Fatalf("%s: inspect = %v", name, err)
		}
		if _, err := Uninstall(dir); err == nil {
			t.Fatalf("%s: remove accepted a hand-edited block", name)
		}
		if read(t, ConfigPath(dir)) != content {
			t.Fatalf("%s: a refused remove changed the file", name)
		}
	}
}

// onCommit runs f before each final check of an edit, for the test's duration.
func onCommit(t *testing.T, f func(call int)) {
	t.Helper()
	calls := 0
	beforeCommit = func() { calls++; f(calls) }
	t.Cleanup(func() { beforeCommit = func() {} })
}

func noTemps(t *testing.T, dir string) {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(dir, ".cuejack-*"))
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

// Codex saving its config between integrate's read and its replace is never
// overwritten: the edit is planned again from the saved content, and the
// backup holds exactly the bytes replaced.
func TestConcurrentSaveIsReplanned(t *testing.T) {
	original := "model = \"a\"\n"
	dir := home(t, &original)
	path := ConfigPath(dir)
	saved := "model = \"saved by codex\"\n[tui]\ntheme = \"dark\"\n"
	onCommit(t, func(call int) {
		if call == 1 {
			if err := os.WriteFile(path, []byte(saved), 0o640); err != nil {
				t.Fatal(err)
			}
		}
	})
	e := entry(dir)
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := read(t, path); got != saved+"\n"+e.Block() {
		t.Fatalf("the concurrent save was lost:\n%s", got)
	}
	if read(t, path+".cuejack-backup") != saved {
		t.Fatal("the backup is not the bytes replaced")
	}
	noTemps(t, dir)

	// The same holds for removal, and for a save that replaces the file
	// (without the first backup, which a later change keeps).
	os.Remove(path + ".cuejack-backup")
	withComment := "# added by codex\n" + saved + "\n" + e.Block()
	onCommit(t, func(call int) {
		if call == 1 {
			if err := writeAtomicForTest(path, withComment); err != nil {
				t.Fatal(err)
			}
		}
	})
	if changed, err := Uninstall(dir); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := read(t, path); got != "# added by codex\n"+saved {
		t.Fatalf("remove lost the concurrent save:\n%q", got)
	}
	if read(t, path+".cuejack-backup") != withComment {
		t.Fatal("the backup is not the bytes replaced")
	}
	noTemps(t, dir)
}

// A config that keeps changing is refused: nothing is written, not even a
// backup, and the last save stays.
func TestConfigChangingDuringEditIsRefused(t *testing.T) {
	original := "model = \"a\"\n"
	dir := home(t, &original)
	path := ConfigPath(dir)
	var last string
	onCommit(t, func(call int) {
		last = fmt.Sprintf("model = \"save %d\"\n", call)
		if err := os.WriteFile(path, []byte(last), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	_, err := Install(entry(dir))
	if err == nil || !strings.Contains(err.Error(), "changed while integrate was editing it") || !strings.Contains(err.Error(), "[mcp_servers.cuejack]") {
		t.Fatal(err)
	}
	if read(t, path) != last {
		t.Fatal("a refused edit overwrote the save")
	}
	if _, err := os.Stat(path + ".cuejack-backup"); !os.IsNotExist(err) {
		t.Fatal("a refused edit wrote a backup")
	}
	noTemps(t, dir)

	// A config created while integrate creates one is not replaced either.
	empty := home(t, nil)
	created := "model = \"created by codex\"\n"
	onCommit(t, func(int) { os.WriteFile(ConfigPath(empty), []byte(created), 0o600) })
	if _, err := Install(entry(empty)); err == nil {
		t.Fatal("replaced a config created during the edit")
	}
	if read(t, ConfigPath(empty)) != created {
		t.Fatal("the created config changed")
	}
	noTemps(t, empty)
}

// A config.toml symlink whose target cannot be resolved is refused, never
// replaced by a regular file.
func TestUnresolvableSymlinkIsRefused(t *testing.T) {
	for name, target := range map[string]string{"dangling": "missing/codex.toml", "loop": "config.toml"} {
		t.Run(name, func(t *testing.T) {
			dir := home(t, nil)
			if err := os.Symlink(filepath.Join(dir, target), ConfigPath(dir)); err != nil {
				t.Fatal(err)
			}
			_, err := Install(entry(dir))
			if err == nil || !strings.Contains(err.Error(), "cannot be resolved") || !strings.Contains(err.Error(), "[mcp_servers.cuejack]") {
				t.Fatal(err)
			}
			if _, err := Uninstall(dir); err == nil {
				t.Fatal("remove through an unresolvable link")
			}
			if st, err := os.Lstat(ConfigPath(dir)); err != nil || st.Mode()&os.ModeSymlink == 0 {
				t.Fatal("the link was replaced")
			}
			if _, err := os.Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
				t.Fatal("the link target was created")
			}
			noTemps(t, dir)
		})
	}
}

// writeAtomicForTest replaces a file by rename, as an editor or Codex may.
func writeAtomicForTest(path, content string) error {
	tmp := path + ".test-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// The first backup holds the config from before Cuejack: a later install or
// remove keeps it instead of overwriting it with an integrated file.
func TestFirstBackupIsKept(t *testing.T) {
	original := "model = \"pristine\"\n"
	dir := home(t, &original)
	path := ConfigPath(dir)
	if changed, err := Install(entry(dir)); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got, ok, err := Backup(dir); err != nil || !ok || got != path+".cuejack-backup" || read(t, got) != original {
		t.Fatalf("first backup = %s %v %v", got, ok, err)
	}
	e := entry(dir)
	e.StateDir = "/Users/me/other-state" // a changed entry: a second write
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if changed, err := Uninstall(dir); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if read(t, path+".cuejack-backup") != original {
		t.Fatalf("the first backup was overwritten: %q", read(t, path+".cuejack-backup"))
	}
	noTemps(t, dir)
}

// linkedBinary makes a cuejack executable in a temporary app directory and a
// bin link to it, as ~/.local/bin/cuejack leads into Cuejack.app; it returns
// the link and its target.
func linkedBinary(t *testing.T) (link, target string) {
	t.Helper()
	dir := t.TempDir()
	target = filepath.Join(dir, "app", "cuejack")
	link = filepath.Join(dir, "bin", "cuejack")
	for _, d := range []string{filepath.Dir(target), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link, target
}

func TestALinkedBinaryIsTheSameBinary(t *testing.T) {
	link, target := linkedBinary(t)
	dir := home(t, nil)
	cli := Entry{Command: link, StateDir: "/Users/me/.cuejack", CodexHome: dir}
	if _, err := Install(cli); err != nil {
		t.Fatal(err)
	}
	installed := read(t, ConfigPath(dir))
	daemon := cli
	daemon.Command = target
	for name, e := range map[string]Entry{"cli": cli, "daemon": daemon} {
		if got, err := Inspect(dir, e); err != nil || !got.Current {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
	}
	if changed, err := Install(daemon); err != nil || changed || read(t, ConfigPath(dir)) != installed {
		t.Fatal("a repeat from the target rewrote the entry", changed, err)
	}
	// An update keeps the written command, in the server's entry and in the
	// token hook, whichever path it runs from, so their trust stays.
	for from, to := range map[string]string{link: target, target: link} {
		written := Entry{Command: from, StateDir: cli.StateDir, CodexHome: dir, TokenHook: true}
		old := oldBlock(written, "approve")
		if err := os.WriteFile(ConfigPath(dir), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		update := written
		update.Command, update.Preapproval = to, &integration.Preapproval{}
		written.Preapprove = true
		if changed, err := Install(update); err != nil || !changed || read(t, ConfigPath(dir)) != written.Block() || blockHooks(old) != blockHooks(written.Block()) {
			t.Fatalf("written as %s, updated from %s: %v, %v\n%s", from, to, changed, err, read(t, ConfigPath(dir)))
		}
	}
	if err := os.WriteFile(ConfigPath(dir), []byte(installed), 0o600); err != nil {
		t.Fatal(err)
	}
	// Another binary, and a link that does not resolve, compare as written.
	other := filepath.Join(filepath.Dir(target), "other")
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	daemon.Command = other
	if got, err := Inspect(dir, daemon); err != nil || got.Current {
		t.Fatalf("another binary: %+v, %v", got, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	daemon.Command = target
	if got, err := Inspect(dir, daemon); err != nil || got.Current {
		t.Fatalf("a dangling link: %+v, %v", got, err)
	}
	if got, err := Inspect(dir, cli); err != nil || !got.Current {
		t.Fatalf("the same path: %+v, %v", got, err)
	}
}

// An update over a command inside a Homebrew keg writes the stable path, in the
// server's entry and the token hook, so the entry outlives the keg.
func TestAnUpdateLeavesAKeg(t *testing.T) {
	prefix := t.TempDir()
	kegs, opt := filepath.Join(prefix, "Cellar", "cuejack"), filepath.Join(prefix, "opt")
	for _, version := range []string{"1", "2"} {
		if err := os.MkdirAll(filepath.Join(kegs, version), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(kegs, version, "cuejack"), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(kegs, "1"), opt); err != nil {
		t.Fatal(err)
	}
	dir := home(t, nil)
	e := Entry{Command: filepath.Join(kegs, "1", "cuejack"), StateDir: "/Users/me/.cuejack", CodexHome: dir, TokenHook: true}
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	e.Command = filepath.Join(opt, "cuejack")
	if changed, err := Install(e); err != nil || !changed || read(t, ConfigPath(dir)) != e.Block() {
		t.Fatal(changed, err, read(t, ConfigPath(dir)))
	}
	if err := errors.Join(os.Remove(opt), os.Symlink(filepath.Join(kegs, "2"), opt), os.RemoveAll(filepath.Join(kegs, "1"))); err != nil {
		t.Fatal(err)
	}
	c, _ := blockCommand(read(t, ConfigPath(dir)))
	if _, err := os.Stat(c); err != nil {
		t.Fatal(err)
	}
}

func TestInspectNamesWhatDiffers(t *testing.T) {
	dir := home(t, nil)
	want := entry(dir)
	want.Preapprove = true
	cases := []struct {
		name  string
		block func(Entry) string
		parts []Difference
	}{
		{"paths", func(e Entry) string {
			e.Command, e.StateDir, e.CodexHome = "/other/cuejack", "/other/state", "/other/home"
			return e.Block()
		}, []Difference{{Part: "binary", Have: "/other/cuejack", Want: want.Command},
			{Part: "stateDir", Have: "/other/state", Want: want.StateDir},
			{Part: "codexHome", Have: "/other/home", Want: dir}}},
		{"hook definitions", func(e Entry) string {
			return strings.Replace(e.Block(), "timeout = 10", "timeout = 5", 1)
		}, []Difference{{Part: "hooks"}}},
		{"a hook event missing", func(e Entry) string {
			b := e.Block()
			i := strings.Index(b, "[[hooks."+harness.HookPermission+"]]")
			j := strings.Index(b, endMarker)
			return b[:i] + b[j:]
		}, []Difference{{Part: "hooks", Added: []string{harness.HookPermission, harness.HookPostToolUse}}}},
	}
	for _, c := range cases {
		if err := os.WriteFile(ConfigPath(dir), []byte(c.block(want)), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Inspect(dir, want)
		if err != nil || got.State != "managed" || got.Current || !reflect.DeepEqual(got.Differs, c.parts) {
			t.Errorf("%s: %+v %v", c.name, got.Differs, err)
		}
	}
	if err := os.WriteFile(ConfigPath(dir), []byte(want.Block()), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Inspect(dir, want); err != nil || !got.Current || got.Differs != nil {
		t.Fatalf("current: %+v %v", got, err)
	}
}
