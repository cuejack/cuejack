package relay

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// keyPath is the key file of a state directory.
func keyPath(state string) string { return filepath.Join(state, MacKeyDir, macKeyName) }

// TestMacKeyStorage: the key file is created once with mode 0600 in a
// private directory and is never replaced; a file that is not exactly
// the key is an error.
func TestMacKeyStorage(t *testing.T) {
	state := t.TempDir()
	k, err := LoadOrCreateMacKey(state)
	if err != nil {
		t.Fatal(err)
	}
	path := keyPath(state)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() != 32 {
		t.Fatalf("key file: %v %v", info, err)
	}
	if dirInfo, _ := os.Stat(filepath.Dir(path)); dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("key directory mode %v", dirInfo.Mode())
	}
	raw, _ := os.ReadFile(path)
	if !bytes.Equal(raw, k.priv.Bytes()) {
		t.Fatal("file is not the raw private key")
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("temporary file left: %v", entries)
	}

	for name, bad := range map[string]func(p string){
		"wide mode": func(p string) { os.Chmod(p, 0o644) },
		"short":     func(p string) { os.WriteFile(p, raw[:31], 0o600) },
		"long":      func(p string) { os.WriteFile(p, append(raw, 0), 0o600) },
		"empty":     func(p string) { os.WriteFile(p, nil, 0o600) },
		"directory": func(p string) { os.Remove(p); os.Mkdir(p, 0o700) },
		"symlink": func(p string) {
			target := p + ".target"
			os.WriteFile(target, raw, 0o600)
			os.Remove(p)
			os.Symlink(target, p)
		},
		// os.Root follows a relative link inside the directory even with
		// O_NOFOLLOW; the entry check refuses it.
		"relative symlink": func(p string) {
			os.WriteFile(p+".target", raw, 0o600)
			os.Remove(p)
			os.Symlink(macKeyName+".target", p)
		},
		"fifo": func(p string) { os.Remove(p); syscall.Mkfifo(p, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			p := keyPath(d)
			os.Mkdir(filepath.Dir(p), 0o700)
			if err := os.WriteFile(p, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			bad(p)
			before, _ := os.Lstat(p)
			// A FIFO without a writer must not block the open.
			done := make(chan error, 1)
			go func() {
				_, err := LoadOrCreateMacKey(d)
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("a bad key file was accepted")
				} else if strings.Contains(err.Error(), h(raw)) {
					t.Fatal("the error shows the key")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("loading the key blocked")
			}
			after, _ := os.Lstat(p)
			if before.ModTime() != after.ModTime() || before.Mode() != after.Mode() || before.Size() != after.Size() {
				t.Fatal("a bad key file was replaced")
			}
		})
	}

	// A file made by another process between the check and the link wins.
	root, err := openKeyDir(t.TempDir(), MacKeyDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := writeNew(root, macKeyName, raw); err != nil {
		t.Fatal(err)
	}
	if err := writeNew(root, macKeyName, bytes.Repeat([]byte{1}, 32)); !os.IsExist(err) {
		t.Fatalf("second write: %v", err)
	}
	if got, err := loadMacKey(root, macKeyName); err != nil || !bytes.Equal(got.priv.Bytes(), raw) {
		t.Fatal("the first key was replaced")
	}
}

// TestMacKeyDirectory: an existing key directory that is readable by
// others, or a symbolic link, or not a directory, is refused on load and
// on create, and nothing is written through it.
func TestMacKeyDirectory(t *testing.T) {
	for _, mode := range []os.FileMode{0o755, 0o777, 0o750} {
		for _, withKey := range []bool{false, true} {
			state := t.TempDir()
			dir := filepath.Join(state, MacKeyDir)
			if withKey {
				if _, err := LoadOrCreateMacKey(state); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadOrCreateMacKey(state); err == nil {
				t.Fatalf("mode %v, key %v: accepted", mode, withKey)
			}
			if !withKey {
				if _, err := os.Lstat(keyPath(state)); !os.IsNotExist(err) {
					t.Fatalf("mode %v: a key was written", mode)
				}
			}
		}
	}
	for _, withKey := range []bool{false, true} {
		state, target := t.TempDir(), t.TempDir()
		os.Chmod(target, 0o700)
		if withKey {
			if _, err := LoadOrCreateMacKey(target); err != nil {
				t.Fatal(err)
			}
			target = filepath.Join(target, MacKeyDir)
		}
		if err := os.Symlink(target, filepath.Join(state, MacKeyDir)); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreateMacKey(state); err == nil {
			t.Fatalf("symlinked directory (key %v) accepted", withKey)
		}
		if !withKey {
			if _, err := os.Lstat(filepath.Join(target, macKeyName)); !os.IsNotExist(err) {
				t.Fatal("a key was written through the symbolic link")
			}
		}
	}
	state := t.TempDir()
	os.WriteFile(filepath.Join(state, MacKeyDir), nil, 0o600)
	if _, err := LoadOrCreateMacKey(state); err == nil {
		t.Fatal("a file as the key directory was accepted")
	}
}

// KeyDir gives another key file the Mac key's directory and
// file checks. Replace puts the whole new file in place by one rename
// and leaves no temporary file; a name that is not a regular file is
// refused and stays; Read refuses a file that is not private, a link
// and a file over its bound, and a missing file is fs.ErrNotExist.
func TestKeyDirReadAndReplace(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	dir, err := OpenKeyDir(state, "push")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := dir.Read("k", 64); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a missing file: %v", err)
	}
	for _, content := range []string{"first", "second, longer than the first"} {
		if err := dir.Replace("k", []byte(content)); err != nil {
			t.Fatal(err)
		}
		got, err := dir.Read("k", 64)
		if err != nil || string(got) != content {
			t.Fatalf("read %q, %v", got, err)
		}
	}
	path := filepath.Join(state, "push", "k")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v", info, err)
	}
	if entries, err := os.ReadDir(filepath.Join(state, "push")); err != nil || len(entries) != 1 {
		t.Fatalf("%d entries, %v: a temporary file stayed", len(entries), err)
	}
	if _, err := dir.Read("k", 4); err == nil {
		t.Fatal("a file over its bound was read")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Read("k", 64); err == nil {
		t.Fatal("a file that others can read was read")
	}
	// A link is neither read nor replaced, and nothing is written
	// through it.
	outside := filepath.Join(state, "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Read("k", 64); err == nil {
		t.Fatal("a link was read")
	}
	if err := dir.Replace("k", []byte("new")); err == nil {
		t.Fatal("a link was replaced")
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "outside" {
		t.Fatalf("the link's target changed: %q %v", got, err)
	}
	if err := os.Mkdir(filepath.Join(state, "push", "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := dir.Replace("d", []byte("new")); err == nil {
		t.Fatal("a directory was replaced")
	}
	// A directory that others can enter is not a key directory.
	if err := os.Chmod(filepath.Join(state, "push"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenKeyDir(state, "push"); err == nil {
		t.Fatal("an open directory was accepted")
	}
}

// Read-only key loading leaves a missing directory absent and
// keeps a missing key absent in an existing directory. Creation remains the
// job of LoadOrCreateKey/OpenKeyDir, with the same private-directory checks.
func TestLoadKeyDoesNotCreateDirectory(t *testing.T) {
	for _, dir := range []string{MacKeyDir, filepath.Join("machines", "pai_read")} {
		t.Run(dir, func(t *testing.T) {
			state := t.TempDir()
			path := filepath.Join(state, dir)
			if dir != MacKeyDir {
				if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := LoadKey(state, dir, "key"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("missing directory: %v", err)
			}
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("read created a directory: %v", err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadKey(state, dir, "key"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("missing file: %v", err)
			}
			if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
				t.Fatalf("read changed empty directory: %v, %v", entries, err)
			}
			created, err := LoadOrCreateKey(state, dir, "key")
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := LoadKey(state, dir, "key")
			if err != nil || !loaded.Public().Equal(created.Public()) {
				t.Fatalf("read created key: %v", err)
			}
			// The read-only path retains the checks used by creation.
			if err := os.Chmod(path, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadKey(state, dir, "key"); err == nil {
				t.Fatal("read accepted a shared directory")
			}
		})
	}
}
