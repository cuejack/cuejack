package testenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// Template is a file a test process builds once and copies for each test
// that needs it. A fresh ledger replays every migration, which takes about
// 30 ms but 0.8 s under -race, and 2.6 to 9 s under -race at load 16 to
// 26; a package that opens one per test spends half its -race time there. The ledger's tests build it with task.Open, so
// each copy is what a real fresh open leaves, and each test opens its copy
// with task.Open again.
//
// Main builds every template before the first test starts, so no test's
// own clock pays for the build: under -race and load it took over 10 s and
// broke 5 s budgets of the first test that opened a store. A template that
// Main did not build (made inside a test, or in a process whose TestMain
// does not call Main) is refused, so no copy migrates on a test's clock.
type Template struct {
	build func(path string) error
	// early, data and err are set once, by Main before the tests start.
	early bool
	data  []byte
	err   error
}

// NewTemplate returns a template that build makes at the given path, which
// must be a single file once build returns (a closed, checkpointed ledger
// with no -wal or -shm beside it). Make it at package level: Main builds
// only the templates that exist before it starts.
func NewTemplate(build func(path string) error) *Template {
	tp := &Template{build: build}
	templates.mu.Lock()
	templates.all = append(templates.all, tp)
	templates.mu.Unlock()
	return tp
}

// templates are the templates of this process, in creation order.
var templates struct {
	mu  sync.Mutex
	all []*Template
}

// buildTemplates builds every template made so far: the package-level
// ones of the test binary. A failed build is kept and fails each copy.
// They build in creation order, so a build may copy an earlier template.
func buildTemplates() {
	templates.mu.Lock()
	all := slices.Clone(templates.all)
	templates.mu.Unlock()
	for _, tp := range all {
		data, err := tp.make()
		templates.mu.Lock()
		tp.early, tp.data, tp.err = true, data, err
		templates.mu.Unlock()
	}
}

// Copy writes a copy of the template to path.
func (tp *Template) Copy(t testing.TB, path string) {
	t.Helper()
	if err := tp.CopyTo(path); err != nil {
		t.Fatal(err)
	}
}

// CopyTo is Copy that returns its error, for the build of another
// template that starts from this one.
func (tp *Template) CopyTo(path string) error {
	templates.mu.Lock()
	early, data, err := tp.early, tp.data, tp.err
	templates.mu.Unlock()
	if !early {
		return errors.New("template: not built before the tests: make it at package level, and call testenv.Main from TestMain")
	}
	if err != nil {
		return fmt.Errorf("template: %w", err)
	}
	return os.WriteFile(path, data, 0o600)
}

func (tp *Template) make() ([]byte, error) {
	dir, err := os.MkdirTemp("", "cj-template-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "template")
	if err := tp.build(path); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(entries) != 1 {
		return nil, fmt.Errorf("build left %d files, want only the template", len(entries))
	}
	return os.ReadFile(path)
}
