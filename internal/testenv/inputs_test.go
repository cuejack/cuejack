package testenv

import (
	"os"
	"path/filepath"
	"testing"
)

// A file, a directory, and a file it cannot read.
func TestChildInputsReadsEveryFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "web", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"page.html", "web/a.cjs", "web/sub/b.json"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// fails runs ChildInputs on a fatalTB (testenv_test.go) and returns
	// its failure, "" when none.
	fails := func(paths ...string) string {
		ft := &fatalTB{TB: t}
		done := make(chan struct{})
		go func() { defer close(done); ChildInputs(ft, paths...) }()
		<-done
		return ft.msg
	}
	if msg := fails(filepath.Join(dir, "page.html"), filepath.Join(dir, "web")); msg != "" {
		t.Fatalf("readable inputs: %s", msg)
	}
	if fails(filepath.Join(dir, "absent")) == "" {
		t.Fatal("a missing input did not fail the test")
	}
	if err := os.Chmod(filepath.Join(dir, "web", "sub", "b.json"), 0); err != nil {
		t.Fatal(err)
	}
	if fails(filepath.Join(dir, "web")) == "" {
		t.Fatal("an unreadable input did not fail the test")
	}
}

// With an inherited NODE_OPTIONS.
func TestChildEnvGivesOnlyNamedVariables(t *testing.T) {
	t.Setenv("NODE_OPTIONS", "--require=/elsewhere.cjs")
	t.Setenv("CHILDENV_NAMED", "kept")
	env := ChildEnv("CHILDENV_NAMED", "CHILDENV_ABSENT")
	if len(env) != 1 || env[0] != "CHILDENV_NAMED=kept" {
		t.Fatalf("env = %q, want the named variable alone", env)
	}
	if env := ChildEnv(); env == nil || len(env) != 0 {
		t.Fatalf("ChildEnv() = %#v, want an empty, non-nil environment (nil inherits)", env)
	}
}
