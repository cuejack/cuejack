// Package adapters holds the ACP adapter set this build was checked with and
// installs it for the owner (adapters.md). A set is a package.json and
// package-lock.json with exact versions of the official ACP adapters, plus
// the harness CLI versions they were checked with. Installed sets live side
// by side under <data>/acp/<set id>/, and the symlink <data>/acp/current
// names the one in use, so a providers entry names an adapter through it
// and a switch needs no profile edit. The adapters are owner tooling that
// npm installs, not a Go dependency: Cuejack runs them as external commands.
package adapters

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed set/package.json set/package-lock.json set/harnesses.json
var embedded embed.FS

// The files of a set, in its directory and in the build.
const (
	packageFile   = "package.json"
	lockFile      = "package-lock.json"
	harnessesFile = "harnesses.json"
)

var setFiles = []string{packageFile, lockFile, harnessesFile}

// Harness is one harness the set serves: the provider (a hosted plugin's
// name), its CLI command, the adapter executable in node_modules/.bin and
// the CLI version the set was checked with.
type Harness struct {
	Provider    string `json:"provider"`
	Command     string `json:"command"`
	Adapter     string `json:"adapter"`
	CheckedWith string `json:"checkedWith"`
}

// Set is one adapter set: its id (a hash of its files), the exact versions
// of its direct dependencies and the harnesses it serves.
type Set struct {
	ID        string
	Packages  map[string]string
	Harnesses []Harness
	files     map[string][]byte
}

var build Set

func init() {
	files := map[string][]byte{}
	for _, name := range setFiles {
		b, err := embedded.ReadFile("set/" + name)
		if err != nil {
			panic(err)
		}
		files[name] = b
	}
	var err error
	if build, err = load(files); err != nil {
		panic("embedded adapter set: " + err.Error())
	}
}

// Build is the set this build embeds.
func Build() Set { return build }

// exact is a version npm installs as written.
var exact = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// load reads a set from its files and checks that every dependency is
// pinned and locked at that version.
func load(files map[string][]byte) (Set, error) {
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(files[packageFile], &pkg); err != nil {
		return Set{}, fmt.Errorf("%s: %w", packageFile, err)
	}
	var lock struct {
		Packages map[string]struct {
			Version string `json:"version"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(files[lockFile], &lock); err != nil {
		return Set{}, fmt.Errorf("%s: %w", lockFile, err)
	}
	var hs struct {
		Harnesses []Harness `json:"harnesses"`
	}
	if err := json.Unmarshal(files[harnessesFile], &hs); err != nil {
		return Set{}, fmt.Errorf("%s: %w", harnessesFile, err)
	}
	if len(pkg.Dependencies) == 0 || len(hs.Harnesses) == 0 {
		return Set{}, fmt.Errorf("the set names no dependencies or no harnesses")
	}
	for name, v := range pkg.Dependencies {
		if !exact.MatchString(v) {
			return Set{}, fmt.Errorf("%s: %s is %q, not an exact version", packageFile, name, v)
		}
		if got := lock.Packages["node_modules/"+name].Version; got != v {
			return Set{}, fmt.Errorf("%s: %s is locked at %q, not %s", lockFile, name, got, v)
		}
	}
	for _, h := range hs.Harnesses {
		if h.Provider == "" || h.Command == "" || h.Adapter == "" || version(h.CheckedWith) == nil {
			return Set{}, fmt.Errorf("%s: incomplete entry %+v", harnessesFile, h)
		}
	}
	sum := sha256.New()
	for _, name := range setFiles {
		sum.Write(files[name])
		sum.Write([]byte{0})
	}
	return Set{ID: "set-" + hex.EncodeToString(sum.Sum(nil))[:12], Packages: pkg.Dependencies, Harnesses: hs.Harnesses, files: files}, nil
}

// Versions lists the direct dependencies as name@version, sorted.
func (s Set) Versions() string {
	out := make([]string, 0, len(s.Packages))
	for name, v := range s.Packages {
		out = append(out, name+"@"+v)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

// Harness returns the set's entry for a provider.
func (s Set) Harness(provider string) (Harness, bool) {
	for _, h := range s.Harnesses {
		if h.Provider == provider {
			return h, true
		}
	}
	return Harness{}, false
}

var versionText = regexp.MustCompile(`\d+(\.\d+)+`)

// version finds the first dotted number in a --version line
// ("2.1.303 (Claude Code)", "codex-cli 0.163.0"); nil when there is none.
func version(text string) []int {
	m := versionText.FindString(text)
	if m == "" {
		return nil
	}
	var out []int
	for _, part := range strings.Split(m, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

// Compare tells how an installed CLI version (its --version line) relates
// to the version the set was checked with: "checked", "unverified" (newer),
// "older" or "unknown" (no version read).
func Compare(installed, checkedWith string) string {
	a, b := version(installed), version(checkedWith)
	if a == nil || b == nil {
		return "unknown"
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		switch {
		case x > y:
			return "unverified"
		case x < y:
			return "older"
		}
	}
	return "checked"
}

// Version is the dotted version in a --version line, or the line itself.
func Version(line string) string {
	if m := versionText.FindString(line); m != "" {
		return m
	}
	return line
}
