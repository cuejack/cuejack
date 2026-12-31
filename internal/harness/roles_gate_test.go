package harness_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/openai"
)

// This fails when a production file splits a string on ":" outside the
// files below, each of which splits something that is not an originator.
func TestNoOriginatorSplit(t *testing.T) {
	allowed := map[string]string{
		"internal/harness/harness.go":     "For and SessionNative: the one split of a key",
		"internal/zone/zone.go":           "a TZ value",
		"internal/redact/redact.go":       "a digest's algorithm",
		"internal/supervisor/shellenv.go": "a PATH list",
	}
	split := regexp.MustCompile(`strings\.(Cut|CutPrefix|CutSuffix|TrimPrefix|Split|SplitN|SplitAfter|Index|LastIndex|IndexByte|Fields)\([^\n]*(":"|':'|\+ ?":")|== ':'`)
	productionFiles(t, func(rel string, b []byte) {
		if _, ok := allowed[rel]; ok {
			return
		}
		for i, line := range strings.Split(string(b), "\n") {
			if split.MatchString(line) {
				t.Errorf("%s:%d splits on \":\"; a role's native session comes from nativeOf: %s", rel, i+1, strings.TrimSpace(line))
			}
		}
	})
}

// productionFiles calls f with each production Go file of the
// repository, by its path from the repository root (productionFilesIn).
func productionFiles(t *testing.T, f func(rel string, src []byte)) {
	t.Helper()
	if err := productionFilesIn(filepath.Join("..", ".."), f); err != nil {
		t.Fatal(err)
	}
}

// nonProduction are the subtrees, from the repository root, that hold no
// production code.
var nonProduction = map[string]string{
	".git":              "version control",
	"_references":       "read-only prior-art clones (main checkout)",
	".claude/worktrees": "other checkouts of this repository (main checkout)",
	"scripts/testdata":  "check-docs fixtures, never compiled",
}

// productionFilesIn calls f with every *.go file under root that is not a
// test file, outside the nonProduction subtrees, by its slash path from
// root. It reads the tree, not the go tool's package list, so a file of
// any platform or build tag is seen.
func productionFilesIn(root string, f func(rel string, src []byte)) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if _, skip := nonProduction[rel]; skip {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f(rel, b)
		return nil
	})
}

// The walker sees a package of another platform only (a *_linux.go file
// the go tool does not list on macOS), and leaves test files and the
// nonProduction subtrees.
func TestProductionFilesSeeEveryPlatform(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"internal/future/probe_linux.go", "internal/future/probe_windows.go", "internal/future/probe_linux_test.go",
		"scripts/testdata/fixture.go", "rootprobe.go"} {
		path := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	if err := productionFilesIn(root, func(rel string, _ []byte) { seen = append(seen, rel) }); err != nil {
		t.Fatal(err)
	}
	slices.Sort(seen)
	if want := []string{"internal/future/probe_linux.go", "internal/future/probe_windows.go", "rootprobe.go"}; !slices.Equal(seen, want) {
		t.Fatalf("seen %v, want %v", seen, want)
	}
}

// namedPlugins are the plugins under internal/harness/
// (TestNoHarnessNameInCore checks the list against the directories).
var namedPlugins = []harness.Plugin{antigravity.Plugin{}, claude.Plugin{}, codex.Plugin{}, openai.New()}

// harnessName matches what names a harness: a plugin's name, agy's command
// and the prefixes of its owner's variables, as each plugin declares them.
var harnessName = func() *regexp.Regexp {
	names := []string{antigravity.Command}
	for _, p := range namedPlugins {
		names = append(names, p.Name())
		if h, ok := p.(harness.Hosted); ok {
			names = append(names, h.OwnerEnvPrefixes()...)
		}
	}
	return regexp.MustCompile(`(?i)` + strings.Join(names, "|"))
}()

// tagValue is one key:"value" pair of a struct tag.
var tagValue = regexp.MustCompile(`\w+:"((?:[^"\\]|\\.)*)"`)

// The gate guards against accidents, not against an author who hides a
// name: a string built from parts ("co"+"dex"), an escape inside a struct
// tag's value, runtime input and generated code that is not in the tree
// are outside it.
// The composition root's plugin list and the files below may; the list
// only shrinks, each entry with its reason.
func TestNoHarnessNameInCore(t *testing.T) {
	allowed := map[string]struct {
		// names counts the places that name a harness, so one more fails
		// too; 0 in the composition root and test data, which may name any.
		names int
		why   string
	}{
		"internal/cli/plugins.go": {0, "the composition root: the one list of plugins"},
		// Names as data or display.
		"internal/mcp/clients.go":                           {1, "the setup snippet of the generic MCP client Claude Code, by its id"},
		"integrations/claude-code/embed.go":                 {1, "the Claude Code Mod's embed: that harness's own integration (AGENTS.md Layout)"},
		"internal/acp/acptest/agent.go":                     {0, "a synthetic adapter for tests: it speaks each harness's wire shapes"},
		"internal/acp/acptest/wakes.go":                     {0, "a synthetic adapter for tests: it speaks each harness's wire shapes"},
		"internal/acp/acptest/ask.go":                       {0, "a synthetic adapter for tests: it speaks each harness's wire shapes"},
		"internal/testenv/testenv.go":                       {0, "the test stubs of harness binaries and homes; it cannot import the plugins (harness.R4)"},
		"internal/usageview/viewtest/viewtest.go":           {0, "synthetic usage rows for view tests"},
		"internal/ownerview/ownerviewtest/ownerviewtest.go": {0, "synthetic statuses for the tests of the owner's view and its screens"},
		"internal/limitsview/limitstest/limitstest.go":      {0, "synthetic limit readings for view tests"},
	}
	dirs, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d.Name(), "plugin.go")); d.IsDir() && err == nil && !slices.ContainsFunc(namedPlugins, func(p harness.Plugin) bool { return p.Name() == d.Name() }) {
			t.Errorf("plugin directory %s is not in namedPlugins", d.Name())
		}
	}
	seen := map[string]bool{}
	productionFiles(t, func(rel string, src []byte) {
		for _, p := range namedPlugins {
			if strings.HasPrefix(rel, "internal/harness/"+p.Name()+"/") {
				return // a plugin's own subtree
			}
		}
		hits, err := harnessNamesIn(rel, src)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
		}
		if a, ok := allowed[rel]; ok && len(hits) > 0 {
			seen[rel] = true
			if a.names != 0 && len(hits) != a.names {
				t.Errorf("%s names a harness in %d places, not %d: %v; a new one moves behind a capability in internal/harness/<name>", rel, len(hits), a.names, hits)
			}
			return
		}
		for _, h := range hits {
			t.Errorf("%s: %q names a harness; move it behind a capability in internal/harness/<name>", h.at, h.text)
		}
	})
	for rel := range allowed {
		if !seen[rel] {
			t.Errorf("allowed file %s names no harness now: take it off the list", rel)
		}
	}
}

// nameHit is one place where code names a harness.
type nameHit struct {
	at   string // file:line:column
	text string
}

// harnessNamesIn lists where a Go file's code names a harness:
// identifiers, string literals without a space once their
// escapes are decoded, and each value of a struct tag.
func harnessNamesIn(rel string, src []byte) ([]nameHit, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var hits []nameHit
	found := func(pos token.Pos, text string) {
		if harnessName.MatchString(text) {
			hits = append(hits, nameHit{fset.Position(pos).String(), text})
		}
	}
	tags := map[*ast.BasicLit]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field:
			if n.Tag != nil {
				// Each value of a struct tag on its own: one key's value
				// is code, whatever the other keys say.
				tags[n.Tag] = true
				tag, _ := strconv.Unquote(n.Tag.Value)
				for _, m := range tagValue.FindAllStringSubmatch(tag, -1) {
					found(n.Tag.Pos(), m[1])
				}
			}
		case *ast.Ident:
			found(n.Pos(), n.Name)
		case *ast.BasicLit:
			if n.Kind != token.STRING || tags[n] {
				return true
			}
			text, err := strconv.Unquote(n.Value) // escapes decoded
			if err != nil {
				text = n.Value
			}
			if !strings.ContainsAny(text, " \t\n") {
				found(n.Pos(), text)
			}
		}
		return true
	})
	return hits, nil
}

// The gate finds the accidental spellings, an
// escaped literal and one value of a struct tag among others, and leaves
// comments and prose; a string built from parts is outside it, by rule.
func TestHarnessNameGateSpellings(t *testing.T) {
	for src, want := range map[string]int{
		"var a = \"codex\"":      1,
		"var a = \"co\\x64ex\"":  1,
		"var a = `CLAUDE_`":      1,
		"var a = \"ANTHROPIC_\"": 1,
		"func codexLimit() {}":   1,
		"type T struct{ X string `json:\"codex\" yaml:\"v\"` }":      1,
		"type T struct{ X string `yaml:\"a b\" json:\"x,openai\"` }": 1,
		"// codex in a comment\nvar a = 1":                           0,
		"var a = \"the provider (claude, codex)\"":                   0,
		"const a = \"co\" + \"dex\"":                                 0,
	} {
		hits, err := harnessNamesIn("probe.go", []byte("package p\n\n"+src+"\n"))
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if len(hits) != want {
			t.Errorf("%s: hits %v, want %d", src, hits, want)
		}
	}
}
