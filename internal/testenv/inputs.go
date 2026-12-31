package testenv

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// ChildEnv is the whole environment for a child process of a test, in place
// of the test's own: only the named variables, read with os.LookupEnv, so
// Go's test cache sees each value the child gets. Without it the child
// inherits variables the cache never records (Node reads NODE_OPTIONS,
// which can load any file), and a cached pass hides a failure the same
// command shows fresh. Name no variable whose value changes every run (the
// test's temporary HOME or PATH): the package would then never be cached.
func ChildEnv(names ...string) []string {
	env := []string{}
	for _, name := range names {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// ChildInputs reads, in the test process, every repository file that a
// child process of the test reads. Go's test cache records only the files
// the test process itself opens, so a test whose child (a Node script, for
// example) reads a changed file would otherwise print "(cached)" with the
// old result. A path is a file, or a directory whose listing and regular
// files are read, recursively.
func ChildInputs(t testing.TB, paths ...string) {
	t.Helper()
	for _, p := range paths {
		err := filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			_, err = os.ReadFile(path)
			return err
		})
		if err != nil {
			t.Fatalf("read the child's inputs: %v", err)
		}
	}
}
