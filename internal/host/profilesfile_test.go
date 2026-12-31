package host_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/host"
)

const emptyProfiles = `{"profiles": []}` + "\n"

func TestUpdateProfilesRefusesAChangedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(emptyProfiles), 0o640); err != nil {
		t.Fatal(err)
	}
	hand := `{"profiles": [], "providers": {}}` + "\n"
	wrote, err := host.UpdateProfiles(plugins, path, func(old []byte) ([]byte, error) {
		if err := os.WriteFile(path, []byte(hand), 0o640); err != nil {
			t.Fatal(err)
		}
		return []byte(`{"providers": {}, "profiles": []}`), nil
	})

	if wrote || !errors.Is(err, host.ErrProfilesChanged) {
		t.Fatalf("%v %v", wrote, err)
	}
	if b, _ := os.ReadFile(path); string(b) != hand {
		t.Fatalf("the hand edit was lost: %s", b)
	}
	// A file that appears while a writer edits an absent one is a conflict too.
	path = filepath.Join(t.TempDir(), "profiles.json")
	if _, err := host.UpdateProfiles(plugins, path, func(old []byte) ([]byte, error) {
		if err := os.WriteFile(path, []byte(hand), 0o600); err != nil {
			t.Fatal(err)
		}
		return []byte(emptyProfiles), nil
	}); !errors.Is(err, host.ErrProfilesChanged) {
		t.Fatalf("appeared: %v", err)
	}
	// Unchanged, the write goes through with the old mode.
	path = filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(emptyProfiles), 0o640); err != nil {
		t.Fatal(err)
	}
	if wrote, err := host.UpdateProfiles(plugins, path, func(old []byte) ([]byte, error) { return []byte(hand), nil }); !wrote || err != nil {
		t.Fatalf("%v %v", wrote, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}
	// A result that does not load is refused and the file stays.
	if _, err := host.UpdateProfiles(plugins, path, func(old []byte) ([]byte, error) { return []byte(`{"unknown": 1}`), nil }); err == nil ||
		!strings.Contains(err.Error(), "do not load") {
		t.Fatalf("invalid: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != hand {
		t.Fatalf("changed: %s", b)
	}
}

func TestUpdateProfilesSerializesWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(emptyProfiles), 0o600); err != nil {
		t.Fatal(err)
	}
	inFirst, secondStarted := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	var secondSaw string
	var secondErr error
	wg.Add(1)
	_, err := host.UpdateProfiles(plugins, path, func(old []byte) ([]byte, error) {
		close(inFirst)
		go func() {
			defer wg.Done()
			close(secondStarted)
			_, secondErr = host.UpdateProfiles(plugins, path, func(old []byte) ([]byte, error) {
				secondSaw = string(old)
				return []byte(strings.Replace(string(old), `"profiles"`, `"providers": {}, "profiles"`, 1)), nil
			})

		}()
		<-secondStarted

		time.Sleep(100 * time.Millisecond)
		return []byte(`{"profiles": [] }` + "\n"), nil
	})

	<-inFirst
	wg.Wait()
	if err != nil || secondErr != nil || secondSaw != `{"profiles": [] }`+"\n" {
		t.Fatalf("%v %v saw %q", err, secondErr, secondSaw)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"providers": {}, "profiles": [] }`+"\n" {
		t.Fatalf("final: %s", b)
	}
}

func TestProfilesFileReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	profile := func(name string) string {
		return `{"profiles":[{"name":"` + name + `","purpose":"p","adapter":{"command":["/bin/sh"]}}]}`
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	names := func(f *host.ProfilesFile) string {
		var out []string
		for _, p := range f.Config().Profiles {
			out = append(out, p.Name)
		}
		return strings.Join(out, ",")
	}
	// The default file may be missing: an empty configuration, as at start.
	f, err := host.OpenProfiles(plugins, path, true, nil)
	if err != nil || names(f) != "" || f.Config().Digest != "none" {
		t.Fatalf("missing optional file: %v %q %s", err, names(f), f.Config().Digest)
	}
	write(profile("one"))
	if names(f) != "one" || f.Err() != nil {
		t.Fatalf("a new file was not loaded: %q %v", names(f), f.Err())
	}
	digest := f.Config().Digest
	if want, _ := host.ReadProfilesDigest(path); digest != want {
		t.Fatalf("digest %s, the file's %s", digest, want)
	}
	// An in-place rewrite of the same size, with the modification time
	// set back, is seen: each read compares the content's digest.
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	write(profile("two"))
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.Stat(path); now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
		t.Fatalf("the rewrite changed the size or time: %v %v", now.Size(), now.ModTime())
	}
	if names(f) != "two" {
		t.Fatalf("a same-size, same-time rewrite was not loaded: %q", names(f))
	}
	write(`{"profiles": [`)
	if names(f) != "two" || f.Err() == nil {
		t.Fatalf("a broken file replaced the profiles: %q %v", names(f), f.Err())
	}
	write(profile("three"))
	if names(f) != "three" || f.Err() != nil {
		t.Fatalf("the repaired file was not loaded: %q %v", names(f), f.Err())
	}
	// Its own write is in effect when Update returns.
	if _, err := f.Update(func([]byte) ([]byte, error) { return []byte(profile("four")), nil }); err != nil || names(f) != "four" {
		t.Fatalf("own write: %v %q", err, names(f))
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if names(f) != "" || f.Config().Digest != "none" {
		t.Fatalf("a removed default file: %q %s", names(f), f.Config().Digest)
	}
	// A file named by --profiles must exist, at start and later.
	if _, err := host.OpenProfiles(plugins, path, false, nil); err == nil {
		t.Fatal("a missing named file was accepted")
	}
	write(profile("five"))
	named, err := host.OpenProfiles(plugins, path, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	if names(named) != "five" || named.Err() == nil {
		t.Fatalf("a removed named file: %q %v", names(named), named.Err())
	}
}

func TestChangeProfileKeepsTheRest(t *testing.T) {
	old := []byte(`{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/bin/sh"],"package":"x@1"}}},
	  "profiles":[{"name":"keep","purpose":"p","provider":"claude","permissions":"reject"}]}`)
	set := func(k, v string) map[string]json.RawMessage { return map[string]json.RawMessage{k: json.RawMessage(v)} }
	next, err := host.ChangeProfile(old, host.EntryChange{Name: "new", Create: true,
		Set: map[string]json.RawMessage{"purpose": json.RawMessage(`"q"`), "provider": json.RawMessage(`"claude"`)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.ChangeProfile(next, host.EntryChange{Name: "new", Create: true}); !errors.Is(err, host.ErrProfileExists) {
		t.Fatalf("create of an existing profile: %v", err)
	}
	if _, err := host.ChangeProfile(next, host.EntryChange{Name: "none", Set: set("model", `"m"`)}); !errors.Is(err, host.ErrNoProfile) {
		t.Fatalf("edit of a missing profile: %v", err)
	}
	next, err = host.ChangeProfile(next, host.EntryChange{Name: "keep", Set: set("model", `"m"`), Unset: []string{"permissions"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := host.ParseConfig(plugins, next, filepath.Join(t.TempDir(), "profiles.json"))
	if err != nil {
		t.Fatalf("%v\n%s", err, next)
	}
	keep, _ := cfg.Profile("keep")
	added, _ := cfg.Profile("new")
	if keep.Model != "m" || keep.Permissions != host.PermissionsRelay || added.Adapter.Command[0] != "/bin/sh" ||
		!strings.Contains(string(next), `"package": "x@1"`) {
		t.Fatalf("change lost or kept the wrong keys: %+v %+v\n%s", keep, added, next)
	}
	next, err = host.ChangeProfile(next, host.EntryChange{Name: "new", Remove: true})
	if err != nil {
		t.Fatal(err)
	}
	next, err = host.ChangeProvider(next, host.EntryChange{Name: "claude", Set: set("models", `["m"]`)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err = host.ParseConfig(plugins, next, "profiles.json"); err != nil || len(cfg.Profiles) != 1 || cfg.Providers["claude"].Models[0] != "m" ||
		cfg.Providers["claude"].Adapter.Package != "x@1" {
		t.Fatalf("after remove and provider change: %v %+v\n%s", err, cfg, next)
	}
	if _, err := host.ChangeProvider(next, host.EntryChange{Name: "codex", Remove: true}); !errors.Is(err, host.ErrNoProvider) {
		t.Fatalf("remove of a missing entry: %v", err)
	}
	if _, err := host.ChangeProfile([]byte("null"), host.EntryChange{Name: "x", Create: true}); err == nil {
		t.Fatal("a null file was changed")
	}
}

func TestChangeRefusesKeysInAnotherCase(t *testing.T) {
	create := host.EntryChange{Name: "new", Create: true, Set: map[string]json.RawMessage{"purpose": json.RawMessage(`"q"`)}}
	for _, c := range []struct {
		file, key string
		change    func([]byte) ([]byte, error)
	}{
		{`{"Profiles": [{"name": "keep", "purpose": "p", "adapter": {"command": ["/bin/sh"]}}]}`, `"Profiles"`, nil},
		{`{"profiles": [{"Name": "keep", "purpose": "p", "adapter": {"command": ["/bin/sh"]}}]}`, `"Name"`, nil},
		{`{"profiles": [{"name": "keep", "purpose": "p", "Model": "m", "adapter": {"command": ["/bin/sh"]}}]}`, `"Model"`, nil},
		{`{"providers": {"claude": {"path": "/bin/sh", "adapter": {"command": ["/bin/sh"]}, "Models": ["m"]}}}`, `"Models"`,
			func(b []byte) ([]byte, error) {
				return host.ChangeProvider(b, host.EntryChange{Name: "claude", Set: map[string]json.RawMessage{"model": json.RawMessage(`"m"`)}})
			}},
	} {
		// The file loads as it is: the loader's key semantics stay.
		if _, err := host.ParseConfig(plugins, []byte(c.file), filepath.Join(t.TempDir(), "profiles.json")); err != nil {
			t.Fatalf("%s does not load: %v", c.file, err)
		}
		change := c.change
		if change == nil {
			change = func(b []byte) ([]byte, error) { return host.ChangeProfile(b, create) }
		}
		if out, err := change([]byte(c.file)); err == nil || !strings.Contains(err.Error(), c.key) || !strings.Contains(err.Error(), "by hand") {
			t.Fatalf("%s: %v\n%s", c.file, err, out)
		}
	}
}

func TestUpdateProfilesNotDurableIsWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(emptyProfiles), 0o600); err != nil {
		t.Fatal(err)
	}
	host.SetWriteChecked(func(path string, data []byte, mode fs.FileMode, check func() error) error {
		if err := atomicfile.WriteChecked(path, data, mode, check); err != nil {
			return err
		}
		return fmt.Errorf("%w: injected", atomicfile.ErrNotDurable)
	})
	t.Cleanup(func() { host.SetWriteChecked(atomicfile.WriteChecked) })
	next := `{"profiles": [], "providers": {}}` + "\n"
	wrote, err := host.UpdateProfiles(plugins, path, func([]byte) ([]byte, error) { return []byte(next), nil })
	if !wrote || !errors.Is(err, atomicfile.ErrNotDurable) {
		t.Fatalf("wrote %v, err %v", wrote, err)
	}
	if b, _ := os.ReadFile(path); string(b) != next {
		t.Fatalf("content %q", b)
	}
}

func TestProfilesReloadLogKeepsNoFileText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const sentinel = "PRIVATE_SENTINEL"
	write(`{"profiles":[]}`)
	var log bytes.Buffer
	f, err := host.OpenProfiles(plugins, path, false, &log)
	if err != nil {
		t.Fatal(err)
	}
	good := f.Config().Digest
	for _, c := range []struct {
		body, class string
		detail      bool // the decoder's detail names the sentinel
	}{
		{`{"` + sentinel + `":true}`, "profiles decode: unknown key", true},
		{`{"profiles":[{"name":"` + sentinel + `","purpose":"p","adapter":{"command":["/bin/sh"]}},{"name":"` + sentinel + `","purpose":"p","adapter":{"command":["/bin/sh"]}}]}`, "profiles check: invalid content", true},
		{`{"profiles":"` + sentinel + `"}`, "profiles decode: decode error", false},
		{`{"profiles":[],"` + sentinel, "profiles decode: truncated", false},
		{``, "profiles decode: closed", false},
		// One document only: a second one, or bytes after it.
		{`{"profiles":[]} {"` + sentinel + `":true}`, "profiles decode: more than one document", false},
		{`{"profiles":[]} ` + sentinel, "profiles decode: more than one document", false},
	} {
		// From a good file, so each failure is a new error and is logged.
		write(`{"profiles":[]}`)
		f.Config()
		log.Reset()
		write(c.body)
		if f.Config().Digest != good {
			t.Fatalf("%s: a broken file replaced the configuration", c.body)
		}
		if err := f.Err(); err == nil || c.detail && !strings.Contains(err.Error(), sentinel) {
			t.Fatalf("%s: Err lost the detail: %v", c.body, err)
		}
		if strings.Contains(log.String(), sentinel) || !strings.Contains(log.String(), "("+c.class+")") {
			t.Fatalf("%s: log %q", c.body, log.String())
		}
	}
	// Negative control: a good file again logs no failure.
	log.Reset()
	write(`{"profiles":[]}`)
	if f.Err() != nil || strings.Contains(log.String(), "does not load") {
		t.Fatalf("the repaired file: %v %q", f.Err(), log.String())
	}
}
