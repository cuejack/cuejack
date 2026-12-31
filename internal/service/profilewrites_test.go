package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
)

// ownerProfiles is a file with a claude entry with limits and a
// hand-written profile.
const ownerProfiles = `{"providers": {"claude": {"path": "/bin/sh", "adapter": {"command": ["/bin/sh"]}, "models": ["m1", "m2"], "modes": ["default", "plan"]}},
 "profiles": [{"name": "review", "purpose": "written by hand", "provider": "claude", "model": "m1", "permissions": "reject"}]}`

func openProfiles(t *testing.T, body string) (*Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := host.OpenProfiles(plugins, path, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(openFresh(t), host.Config{}, plugins)
	svc.SetProfiles(f)
	return svc, path
}

func TestProfileWrites(t *testing.T) {
	t.Parallel()
	svc, path := openProfiles(t, ownerProfiles)
	ctx := context.Background()
	// The owner's modes do not allow Cuejack's default mode.
	set, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &set.Revision, DefaultModes: map[string]string{"claude": "default"}}); err != nil {
		t.Fatal(err)
	}
	create := func(in ProfileWrite) error { _, err := svc.CreateProfile(ctx, Owner, in); return err }
	edit := func(in ProfileWrite) error { _, err := svc.EditProfile(ctx, Owner, in); return err }

	// The agent socket changes nothing.
	for _, call := range []func() error{
		func() error {
			_, err := svc.CreateProfile(ctx, Agent, ProfileWrite{Name: "x", Purpose: "p", Provider: "claude"})
			return err
		},
		func() error {
			_, err := svc.EditProfile(ctx, Agent, ProfileWrite{Name: "review", Model: "m2"})
			return err
		},
		func() error { _, err := svc.RemoveProfile(ctx, Agent, "review"); return err },
	} {
		if err := call(); CodeOf(err) != PermissionDenied {
			t.Fatalf("an agent socket write: %v", err)
		}
	}
	before, _ := os.ReadFile(path)
	for _, c := range []struct {
		in   ProfileWrite
		code Code
		text string
	}{
		{ProfileWrite{Name: "mine", Purpose: "p", Provider: "claude", Model: "m3"}, InvalidArgument, `model "m3" is not allowed`},
		{ProfileWrite{Name: "mine", Purpose: "p", Provider: "claude", Mode: "bypassPermissions"}, InvalidArgument, `mode "bypassPermissions" is not allowed`},
		{ProfileWrite{Name: "mine", Purpose: "p", Provider: "nope"}, InvalidArgument, "unknown provider"},
		{ProfileWrite{Name: "mine", Provider: "claude"}, InvalidArgument, "purpose is required"},
		{ProfileWrite{Name: "Bad Name", Purpose: "p", Provider: "claude"}, InvalidArgument, "invalid profile name"},
		{ProfileWrite{Name: "review", Purpose: "p", Provider: "claude"}, Conflict, "the profile exists"},
		{ProfileWrite{Purpose: "p"}, InvalidArgument, "name is required"},
	} {
		if err := create(c.in); CodeOf(err) != c.code || !strings.Contains(err.Error(), c.text) {
			t.Fatalf("%+v: %v, want %s %q", c.in, err, c.code, c.text)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != string(before) {
		t.Fatalf("a refused write changed the file:\n%s", b)
	}

	// A profile without an adapter takes its provider entry's; one with
	// its own adapter, env, path and config is the same interface.
	keep := true
	if err := create(ProfileWrite{Name: "mine", Purpose: "work", Provider: "claude", Model: "m2", Mode: "plan", KeepSession: &keep}); err != nil {
		t.Fatal(err)
	}
	if p, ok := svc.profile("mine"); !ok || p.Model != "m2" || p.Mode != "plan" || p.Adapter.Command[0] != "/bin/sh" || p.KeepSession == nil || !*p.KeepSession {
		t.Fatalf("created profile: %v %+v", ok, p)
	}
	if err := create(ProfileWrite{Name: "own", Purpose: "p", Provider: "claude", Adapter: &host.AdapterCommand{Command: []string{"/bin/sh", "-c"}, Env: map[string]string{"A": "1"}},
		Path: "/bin/sh", Config: json.RawMessage(`{"advisor": true}`)}); err != nil {
		t.Fatal(err)
	}
	if p, _ := svc.profile("own"); p.Adapter.Env["A"] != "1" || p.Path != "/bin/sh" || p.Config["advisor"] != true {
		t.Fatalf("own adapter: %+v", p)
	}

	first, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "k1", Profile: "mine", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if err := edit(ProfileWrite{Name: "mine", Model: "m1"}); err != nil {
		t.Fatal(err)
	}
	second, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "k2", Profile: "mine", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func(contextID string) host.Profile {
		c, err := svc.store.Context(ctx, contextID)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := svc.contextProfile(c)
		return p
	}
	if a, b := snapshot(first.ContextID), snapshot(second.ContextID); a.Model != "m2" || b.Model != "m1" {
		t.Fatalf("snapshots: first %q, second %q", a.Model, b.Model)
	}

	// The hand-written profile is edited like any other; its other keys
	// stay as written.
	if err := edit(ProfileWrite{Name: "review", Model: "m2", Unset: []string{"provider"}}); CodeOf(err) != InvalidArgument {
		t.Fatalf("an edit that leaves no adapter: %v", err)
	}
	if err := edit(ProfileWrite{Name: "review", Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := svc.profile("review"); p.Model != "m2" || p.Permissions != host.PermissionsReject {
		t.Fatalf("hand-written profile after the edit: %+v", p)
	}
	for _, c := range []struct {
		in   ProfileWrite
		code Code
	}{
		{ProfileWrite{Name: "gone", Model: "m2"}, NotFound},
		{ProfileWrite{Name: "mine", Unset: []string{"purpose"}}, InvalidArgument},
		{ProfileWrite{Name: "mine", Model: "m2", Unset: []string{"model"}}, InvalidArgument},
		{ProfileWrite{Name: "mine", Unset: []string{"permissions"}}, InvalidArgument},
	} {
		if err := edit(c.in); CodeOf(err) != c.code {
			t.Fatalf("%+v: %v, want %s", c.in, err, c.code)
		}
	}
	if _, err := svc.CreateProfile(ctx, Owner, ProfileWrite{Name: "x", Purpose: "p", Unset: []string{"model"}}); CodeOf(err) != InvalidArgument {
		t.Fatalf("unset at create: %v", err)
	}
	if out, err := svc.RemoveProfile(ctx, Owner, "mine"); err != nil || !out.Removed {
		t.Fatalf("remove: %v", err)
	}
	if _, ok := svc.profile("mine"); ok {
		t.Fatal("the removed profile is still in effect")
	}
	if _, err := svc.RemoveProfile(ctx, Owner, "mine"); CodeOf(err) != NotFound {
		t.Fatalf("remove of a missing profile: %v", err)
	}
	// The listing shows the profiles as before, and why the file as it is
	// now does not load.
	if err := os.WriteFile(path, []byte(`{"profiles": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := svc.Providers(ctx, Agent)
	if err != nil || len(list.Profiles) != 2 || list.ProfilesError == "" {
		t.Fatalf("listing over a broken file: %v %d %q", err, len(list.Profiles), list.ProfilesError)
	}
}

func TestProviderWrites(t *testing.T) {
	t.Parallel()
	svc, path := openProfiles(t, ownerProfiles)
	ctx := context.Background()
	for _, call := range []func() error{
		func() error {
			_, err := svc.SetProvider(ctx, Agent, ProviderWrite{Name: "claude", Models: []string{"m1"}})
			return err
		},
		func() error { _, err := svc.RemoveProvider(ctx, Agent, "claude"); return err },
	} {
		if err := call(); CodeOf(err) != PermissionDenied {
			t.Fatalf("an agent socket write: %v", err)
		}
	}
	before, _ := os.ReadFile(path)
	// m1 is the review profile's model: narrowing it away does not load.
	if _, err := svc.SetProvider(ctx, Owner, ProviderWrite{Name: "claude", Models: []string{"m2"}}); CodeOf(err) != InvalidArgument {
		t.Fatalf("a narrowing that breaks a profile: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(before) {
		t.Fatal("a refused providers write changed the file")
	}
	if _, err := svc.SetProvider(ctx, Owner, ProviderWrite{Name: "codex", Adapter: &host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh", Efforts: []string{"low"}}); err != nil {
		t.Fatal(err)
	}
	if h := svc.cfg().Providers["codex"]; h.Derived || h.Efforts[0] != "low" {
		t.Fatalf("codex entry: %+v", h)
	}
	if _, err := svc.SetProvider(ctx, Owner, ProviderWrite{Name: "codex", Unset: []string{"efforts"}}); err != nil || svc.cfg().Providers["codex"].Efforts != nil {
		t.Fatalf("unset efforts: %v", err)
	}
	if _, err := svc.SetProvider(ctx, Owner, ProviderWrite{Name: "nope"}); CodeOf(err) != InvalidArgument {
		t.Fatalf("unknown provider: %v", err)
	}
	if _, err := svc.RemoveProvider(ctx, Owner, "codex"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RemoveProvider(ctx, Owner, "codex"); CodeOf(err) != NotFound {
		t.Fatalf("remove of a missing entry: %v", err)
	}
	// A configuration given in memory cannot be written.
	static := New(openFresh(t), host.Config{}, plugins)
	if _, err := static.CreateProfile(ctx, Owner, ProfileWrite{Name: "x", Purpose: "p"}); CodeOf(err) != Unavailable {
		t.Fatalf("write without a file: %v", err)
	}
}
