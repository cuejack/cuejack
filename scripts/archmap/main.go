// Command archmap writes or checks the generated architecture map
// (docs/architecture-map.md) from docs/architecture-groups.yml,
// docs/map.yml and the Go import graph, and writes the Archify candidates
// that make archmap renders. Run it from the repository root: -write
// rewrites the map; -check fails when it is stale, a package is in no
// component or one reaches a package that it must not (mustNotReach); -archify DIR writes the candidates into DIR, a new or empty
// directory.
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/procrun"
)

// The import graph is the union of these platforms', so the map is the
// same on every machine that checks it.
var platforms = []string{"darwin", "linux"}

// selection is the fixed build selection of go list, whatever the caller's
// environment or go env file says: no cgo, the base arm64 level, no Go
// experiments, no workspace, and GOFLAGS set (an empty value would let the
// go env file's GOFLAGS, such as -tags or -race, apply).
var selection = []string{
	"GOARCH=arm64", "GOARM64=v8.0", "CGO_ENABLED=0", "GOEXPERIMENT=none",
	"GOWORK=off", "GOFLAGS=-mod=readonly",
}

// childTimeout bounds each go and git call, its output included.
var childTimeout = time.Minute

// maxOutput bounds what one call may print.
const maxOutput = 8 << 20

func main() {
	write := flag.Bool("write", false, "rewrite the map")
	check := flag.Bool("check", false, "fail when the map is stale")
	archify := flag.String("archify", "", "write the Archify candidates into this new or empty directory")
	flag.Parse()
	// SIGINT and SIGTERM cancel the copy and the go list process group,
	// so the temporary copy is removed before the exit.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m, err := load(ctx)
	if err != nil {
		fail("the architecture map cannot be built:\n%v", err)
	}
	want := []byte(m.Text())
	switch {
	case *write:
		if err := os.WriteFile(MapPath, want, 0o644); err != nil {
			fail("%v", err)
		}
	case *check:
		if err := checkReach(m.Imports, mustNotReach); err != nil {
			fail("%v", err)
		}
		got, err := os.ReadFile(MapPath)
		if err != nil || !bytes.Equal(got, want) {
			fail("%s is not the generated map: run go run ./scripts/archmap -write", MapPath)
		}
	case *archify != "":
		if err := writeCandidates(ctx, *archify, m); err != nil {
			fail("%v", err)
		}
	default:
		os.Stdout.Write(want)
	}
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func load(ctx context.Context) (*Map, error) {
	groupsText, err := os.ReadFile(GroupsPath)
	if err != nil {
		return nil, err
	}
	groups, err := ParseGroups(string(groupsText))
	if err != nil {
		return nil, err
	}
	modulesText, err := os.ReadFile(ModulesPath)
	if err != nil {
		return nil, err
	}
	modules, err := ParseModules(string(modulesText))
	if err != nil {
		return nil, err
	}
	graph, err := importGraph(ctx)
	if err != nil {
		return nil, err
	}
	return Build(groups, modules, graph)
}

// importGraph lists each package of the module, relative to the module
// root, with its production imports, the union over platforms.
func importGraph(ctx context.Context) (map[string][]string, error) {
	gomod, err := os.ReadFile("go.mod")
	if err != nil {
		return nil, err
	}
	module := ""
	for _, line := range strings.Split(string(gomod), "\n") {
		if rest, ok := strings.CutPrefix(line, "module "); ok {
			module = strings.TrimSpace(rest)
		}
	}
	if module == "" {
		return nil, fmt.Errorf("go.mod names no module")
	}
	gotool := os.Getenv("GO")
	if gotool == "" {
		gotool = "go"
	}
	tree, skipped, err := trackedCopy(ctx)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tree)
	if len(skipped) > 0 {
		shown := skipped[:min(len(skipped), 20)]
		fmt.Fprintf(os.Stderr, "archmap: left out %d tracked paths that resolve outside the checkout or to a file git does not track: %s",
			len(skipped), strings.Join(shown, ", "))
		if len(shown) < len(skipped) {
			fmt.Fprintf(os.Stderr, " and %d more", len(skipped)-len(shown))
		}
		fmt.Fprintln(os.Stderr)
	}
	graph := map[string]map[string]bool{}
	for _, goos := range platforms {
		env := append(os.Environ(), "GOOS="+goos)
		out, err := runIn(ctx, tree, append(env, selection...), gotool, "list", "-f", "{{.ImportPath}}{{range .Imports}} {{.}}{{end}}", "./...")
		if err != nil {
			return nil, fmt.Errorf("go list (GOOS=%s): %v", goos, err)
		}
		scan := bufio.NewScanner(bytes.NewReader(out))
		scan.Buffer(make([]byte, 1<<20), 1<<20)
		for scan.Scan() {
			fields := strings.Fields(scan.Text())
			if len(fields) == 0 {
				continue
			}
			pkg := strings.TrimPrefix(strings.TrimPrefix(fields[0], module), "/")
			if graph[pkg] == nil {
				graph[pkg] = map[string]bool{}
			}
			for _, imp := range fields[1:] {
				if rest, ok := strings.CutPrefix(imp, module+"/"); ok {
					graph[pkg][rest] = true
				}
			}
		}
		if err := scan.Err(); err != nil {
			return nil, err
		}
	}
	out := map[string][]string{}
	for pkg, imps := range graph {
		list := make([]string, 0, len(imps))
		for imp := range imps {
			list = append(list, imp)
		}
		sort.Strings(list)
		out[pkg] = list
	}
	return out, nil
}

// maxCopy bounds the bytes trackedCopy copies.
const maxCopy = 1 << 30

// trackedCopy copies each file git tracks, as the working tree has it, into
// a new temporary directory and returns it; the caller removes it. go list
// runs there, so nothing git does not track (an untracked or ignored file,
// package or nested checkout) exists where it looks. A path is read
// through its real path: a tracked symbolic link becomes a copy of its
// target. A path whose real path is outside the checkout or a file git
// does not track (through a linked directory or a link) is left out and
// returned in skipped. A tracked path the working tree no longer has, or a
// directory (a submodule), is left out, as go list in the tree would.
func trackedCopy(ctx context.Context) (dir string, skipped []string, err error) {
	out, err := run(ctx, nil, "git", "ls-files", "-z")
	if err != nil {
		return "", nil, fmt.Errorf("git ls-files: %v", err)
	}
	root, err := filepath.Abs(".")
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return "", nil, err
	}
	var names []string
	tracked := map[string]bool{}
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			names = append(names, name)
			tracked[name] = true
		}
	}
	dir, err = os.MkdirTemp("", "archmap-")
	if err != nil {
		return "", nil, err
	}
	budget := int64(maxCopy)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			os.RemoveAll(dir)
			return "", nil, fmt.Errorf("copy the tracked files: %v", err)
		}
		resolved, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			os.RemoveAll(dir)
			return "", nil, fmt.Errorf("copy the tracked files: %v", err)
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || !tracked[filepath.ToSlash(rel)] {
			skipped = append(skipped, name)
			continue
		}
		if err := copyFile(resolved, filepath.Join(dir, filepath.FromSlash(name)), &budget); err != nil {
			os.RemoveAll(dir)
			return "", nil, fmt.Errorf("copy the tracked files: %v", err)
		}
	}
	return dir, skipped, nil
}

// copyFile copies a regular file with its mode within the budget; a
// directory (a submodule) is skipped.
func copyFile(src, dst string, budget *int64) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	if *budget -= info.Size(); *budget < 0 {
		return fmt.Errorf("the tracked files pass %d bytes", maxCopy)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	// A file that grew since Lstat is cut at the size counted.
	if _, err := io.Copy(out, io.LimitReader(in, info.Size())); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func writeCandidates(ctx context.Context, dir string, m *Map) error {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty: give a new directory", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	repo, err := repository(ctx)
	if err != nil {
		return err
	}
	files := m.Archify(repo)
	for _, name := range sortedKeys(files) {
		if err := os.WriteFile(filepath.Join(dir, name+".candidate.json"), files[name], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// repository pins the source links to HEAD and the origin without its
// credentials; the links stay local. A dirty tree is said: Archify checks
// the links against HEAD's bytes.
func repository(ctx context.Context) (*Repository, error) {
	revision, err := git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	origin, err := git(ctx, "remote", "get-url", "origin")
	if err != nil || origin == "" {
		origin = "file://" + mustAbs(".")
	}
	if u, err := url.Parse(origin); err == nil && u.User != nil {
		u.User = nil
		origin = u.String()
	}
	if status, err := git(ctx, "status", "--porcelain"); err == nil && status != "" {
		fmt.Fprintln(os.Stderr, "archmap: the working tree has changes; source links point at HEAD, and a package not in HEAD has none")
	}
	tree, err := git(ctx, "ls-tree", "-r", "-d", "--name-only", revision)
	if err != nil {
		return nil, err
	}
	dirs := map[string]bool{}
	for _, d := range strings.Split(tree, "\n") {
		dirs[d] = true
	}
	return &Repository{URL: origin, LinkMode: "local-only", Revision: revision, Dirs: dirs}, nil
}

func git(ctx context.Context, args ...string) (string, error) {
	out, err := run(ctx, nil, "git", args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// run runs a command in the current directory (runIn).
func run(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	return runIn(ctx, "", env, name, args...)
}

// runIn runs a command in dir ("" is the current directory) in its own
// process group within childTimeout, output included (procrun.RunGroup),
// and returns its stdout; ctx's end (a signal) kills the group too. env
// nil keeps the caller's environment.
func runIn(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, childTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Dir = dir
	stdout := &capped{max: maxOutput}
	stderr := &capped{max: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := procrun.RunGroup(ctx, cmd); err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.buf.String()))
	}
	if stdout.over {
		return nil, fmt.Errorf("the output passed %d bytes", maxOutput)
	}
	return stdout.buf.Bytes(), nil
}

// capped keeps at most max bytes and notes that more came.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); len(p) > room {
		c.over = true
		c.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return c.buf.Write(p)
}

func mustAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}
