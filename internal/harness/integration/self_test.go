package integration

import (
	"os"
	"path/filepath"
	"testing"
)

// A path that is kept outlives the version of a Homebrew formula.
func TestSelfOutlivesAKeg(t *testing.T) {
	t.Parallel()
	prefix := t.TempDir()
	kegs := filepath.Join(prefix, "Cellar", "cuejack")
	for _, version := range []string{"1", "2"} {
		if err := os.MkdirAll(filepath.Join(kegs, version, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(kegs, version, "bin", "cuejack"), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(prefix, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	opt := filepath.Join(prefix, "opt", "cuejack")
	if err := os.Symlink("../Cellar/cuejack/2", opt); err != nil {
		t.Fatal(err)
	}
	linked, old := filepath.Join(kegs, "2", "bin", "cuejack"), filepath.Join(kegs, "1", "bin", "cuejack")
	for path, want := range map[string]string{
		linked:                   filepath.Join(opt, "bin", "cuejack"),
		old:                      old, // the link leads to another version
		"/usr/local/bin/cuejack": "/usr/local/bin/cuejack",
		filepath.Join(kegs, "0", "bin", "cuejack"): filepath.Join(opt, "bin", "cuejack"), // deleted by an upgrade
	} {
		if got := throughOpt(path); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	// An update keeps a link to the binary, but not a path inside the keg.
	stable, link := filepath.Join(opt, "bin", "cuejack"), filepath.Join(prefix, "cuejack")
	if err := os.Symlink(linked, link); err != nil {
		t.Fatal(err)
	}
	for written, want := range map[string]string{link: link, linked: stable, old: stable, "": stable} {
		if got := Kept(written, stable); got != want {
			t.Errorf("kept over %q: %s, want %s", written, got, want)
		}
	}
}
