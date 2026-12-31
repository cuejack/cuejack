package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// builds counts the builds of once, a template made at package level.
var (
	builds int
	once   = NewTemplate(func(path string) error {
		builds++
		return os.WriteFile(path, []byte("ledger"), 0o600)
	})
)

// A template is built once and copied whole for each use; a build that
// leaves sidecar files (an unclosed ledger's -wal) is refused.
func TestTemplateBuildsOnceAndCopies(t *testing.T) {
	for i := 0; i < 2; i++ {
		path := filepath.Join(t.TempDir(), "tasks.db")
		once.Copy(t, path)
		if b, err := os.ReadFile(path); err != nil || string(b) != "ledger" {
			t.Fatalf("copy %d: %q %v", i, b, err)
		}
	}
	if builds != 1 {
		t.Fatalf("built %d times", builds)
	}
	sidecar := NewTemplate(func(path string) error {
		if err := os.WriteFile(path+"-wal", nil, 0o600); err != nil {
			return err
		}
		return os.WriteFile(path, nil, 0o600)
	})
	if _, err := sidecar.make(); err == nil {
		t.Fatal("a build with a sidecar file was accepted")
	}
}

// A template made after Main started (here inside a test, under this
// package's real Main) is refused and never built, so no copy migrates on
// a test's clock. A process whose TestMain does not call Main builds no
// template early, so its copies are refused the same way.
func TestTemplateNeedsTheEarlyBuild(t *testing.T) {
	built := false
	late := NewTemplate(func(path string) error {
		built = true
		return os.WriteFile(path, nil, 0o600)
	})
	err := late.CopyTo(filepath.Join(t.TempDir(), "tasks.db"))
	if err == nil || !strings.Contains(err.Error(), "testenv.Main") || built {
		t.Fatalf("late template: copy error %v, built %v", err, built)
	}
}

// slowBuildEnv makes slow's build sleep for its duration in a child.
const slowBuildEnv = "TESTENV_SLOW_TEMPLATE_BUILD"

var slow = NewTemplate(func(path string) error {
	if d, err := time.ParseDuration(os.Getenv(slowBuildEnv)); err == nil {
		time.Sleep(d)
	}
	return os.WriteFile(path, nil, 0o600)
})

// Main builds the templates made before it, so the first copy pays no
// build: the package-level template below is built when the test starts.
var early = NewTemplate(func(path string) error { return os.WriteFile(path, []byte("early"), 0o600) })

func TestMainBuildsTemplatesBeforeTheTests(t *testing.T) {
	if !early.early || early.data == nil || early.err != nil {
		t.Fatalf("not built before the tests: %q %v", early.data, early.err)
	}
}

// The package timeout covers the early build: a build longer than a short
// -test.timeout fails the package as Go's own timeout does.
func TestEarlyBuildIsInsideThePackageTimeout(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainBuildsTemplatesBeforeTheTests$", "-test.timeout=500ms")
	cmd.Env = append(os.Environ(), slowBuildEnv+"=5s")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "panic: test timed out after 500ms") {
		t.Fatalf("a build past the package timeout: %v\n%s", err, out)
	}
}
