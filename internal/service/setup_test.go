package service

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/permissions"
)

// setupFS denies one folder and records every read.
type setupFS struct {
	mu   sync.Mutex
	deny string
	read []string
}

func (f *setupFS) Read(dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = append(f.read, dir)
	if dir == f.deny {
		return &fs.PathError{Op: "open", Path: dir, Err: syscall.EPERM}
	}
	return nil
}

func (f *setupFS) IsNetwork(string) (bool, error) { return false, nil }

// The setup read is the owner's: the daemon's facts, the integrations as
// the composition root reads them with the delivery the daemon's settings
// give, the folders that uses lie in as the daemon reads them, and the
// policy in force. The agent socket is refused.
func TestSetupReadsTheOwnersSetup(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	home := t.TempDir()
	reg, err := harness.NewRegistry(hostedOnly{codex.Plugin{}})
	if err != nil {
		t.Fatal(err)
	}
	p := fixtureProfile
	p.Name, p.Provider, p.Permissions, p.AutoAllow = "reviewer", "codex", host.PermissionsReject, []string{"read"}
	p.WorktreeRoot, p.Path = filepath.Join(home, "Documents", "trees"), "/opt/bin/codex"
	q := fixtureProfile
	q.Permissions = ""
	config := host.ProfilesConfig(plugins, []host.Profile{p, q})
	config.Seeds = map[string]harness.Catalog{"codex": {CuejackDefaultMode: "full-access",
		Modes: []harness.Choice{{ID: "auto"}, {ID: "full-access", HighPermission: true}}}}
	svc := New(openFresh(t), config, reg)
	f := &setupFS{deny: filepath.Join(home, "Documents")}
	var asked []string
	t.Setenv("PATH", os.Getenv("PATH")+string(filepath.ListSeparator)+filepath.Join(home, "Downloads", "bin"))
	svc.SetSetup(SetupOptions{Version: "v1", Binary: "/opt/bin/cuejack", StateDir: "/state", UnderService: true, Held: func() string { return "v2 cannot start." },
		ServiceName: "launchd user agent dev.cuejack.daemon", Folders: f, Home: home,
		Grants: func(_ context.Context, ask string) map[string]bool {
			asked = append(asked, ask)
			return map[string]bool{permissions.Screen: true, permissions.Control: false}
		},
		SaysSignedOut: func(_ context.Context, p host.Profile) bool { return p.Provider == "codex" },
		Integrations: []SetupProbe{{Harness: "codex", Name: "Codex", Read: func(context.Context) SetupIntegration {
			return SetupIntegration{Harness: "codex", Name: "Codex", State: "outdated", Facts: []Fact{{Label: "entry", Value: "x"}}}
		}}}})
	if _, err := svc.Setup(context.Background(), Agent, SetupRequest{}); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent: %v", err)
	}
	st, err := svc.Setup(context.Background(), Owner, SetupRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if want := (SetupSignIn{Provider: "codex", Name: "codex"}); len(st.NotSignedIn) != 1 || st.NotSignedIn[0] != want {
		t.Fatalf("sign-ins: %+v", st.NotSignedIn)
	}
	if d := st.Daemon; d.Version != "v1" || d.StateDir != "/state" || d.Held != "v2 cannot start." || !strings.Contains(d.Service, "user service (launchd") {
		t.Fatalf("daemon: %+v", d)
	}
	if rt, err := svc.Runtime(context.Background(), Owner); err != nil || !slices.Equal(rt.Mismatches, []string{"v2 cannot start."}) {
		t.Fatalf("runtime: %q %v", rt.Mismatches, err)
	}
	if len(st.Integrations) != 1 || st.Integrations[0].Delivery != "pull" || st.Integrations[0].State != "outdated" {
		t.Fatalf("integrations: %+v", st.Integrations)
	}
	perm := st.Permissions
	if perm == nil || perm.Background.State != GrantAllowed || !perm.Allows(permissions.Screen) || perm.Grants[1].State != GrantNotAllowed || perm.Grants[2].State != GrantUnknown || perm.Grants[2].Pane != permissions.PaneFullDisk {
		t.Fatalf("permissions: %+v", perm)
	}
	// A normal read reads no protected folder: a used one is not checked.
	for _, f := range perm.Folders {
		if f.Name == "Documents" || f.Name == "Downloads" {
			if f.State != permissions.NotChecked || len(f.Uses) != 1 {
				t.Fatalf("unasked %s: %+v", f.Name, f)
			}
		}
	}
	if len(f.read) != 0 {
		t.Fatalf("a normal read read %v", f.read)
	}
	// The owner's check reads the folders it names, and asks for a grant only
	// when it names one.
	st, err = svc.Setup(context.Background(), Owner, SetupRequest{Check: []string{
		filepath.Join(home, "Documents"), filepath.Join(home, "Downloads"), permissions.Control}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []string{"", permissions.Control}) {
		t.Fatalf("asked %q", asked)
	}
	perm = st.Permissions
	by := map[string]permissions.Folder{}
	for _, f := range perm.Folders {
		by[f.Name] = f
	}
	if d := by["Documents"]; d.State != permissions.Denied || len(d.Uses) != 1 || d.Uses[0].Why != "profile worktree root" {
		t.Fatalf("documents: %+v", d)
	}
	if d := by["Downloads"]; d.State != permissions.Allowed || d.Uses[0].Why != "service PATH entry" {
		t.Fatalf("downloads: %+v", d)
	}
	if by["Desktop"].State != permissions.NotUsed || len(f.read) != 2 {
		t.Fatalf("desktop: %+v, read %v", by["Desktop"], f.read)
	}
	// A later normal read shows the last check and reads nothing.
	if again, err := svc.Setup(context.Background(), Owner, SetupRequest{}); err != nil || again.Permissions.Folders[1].State != permissions.Denied ||
		again.Permissions.Folders[2].State != permissions.Allowed || len(f.read) != 2 {
		t.Fatalf("after the check: %v %+v, read %v", err, again.Permissions, f.read)
	}
	pol := st.Policy
	var codexProvider *SetupProvider
	for i, v := range pol.Providers {
		// Only the providers of the two profiles say how they start.
		if want := v.Name != "codex" && v.Name != fixtureProfile.Provider; v.Unset != want {
			t.Errorf("%s: unset %v", v.Name, v.Unset)
		}
		if v.Name == "codex" {
			codexProvider = &pol.Providers[i]
		}
	}
	if codexProvider == nil || codexProvider.DefaultMode == nil || !codexProvider.DefaultMode.HighPermission ||
		codexProvider.DefaultMode.Source != host.ModeFromCuejack {
		t.Fatalf("providers: %+v", pol.Providers)
	}
	if len(pol.Profiles) != 2 || pol.Profiles[0].Approvals != "reject" || pol.Profiles[0].AutoAllow[0] != "read" ||
		pol.Profiles[0].Mode == nil || !pol.Profiles[0].Mode.HighPermission || pol.Profiles[1].Approvals != "relay" || !pol.Profiles[1].Enabled {
		t.Fatalf("profiles: %+v %+v", pol.Profiles, pol.Profiles[0].Mode)
	}
	if strings.Join(pol.ExecutorTools, ",") != "task_done,ask,send,task" {
		t.Fatalf("executor tools: %v", pol.ExecutorTools)
	}
	// Off macOS (no folder reader) there is no permissions section, and
	// started by hand the daemon says so.
	svc.SetSetup(SetupOptions{})
	if st, err := svc.Setup(context.Background(), Owner, SetupRequest{}); err != nil || st.Permissions != nil || st.Daemon.Service != "started by hand" || st.Integrations == nil {
		t.Fatalf("plain: %+v %v", st, err)
	}
}

// Setup's policy and Providers give a provider the same owner limits and
// default mode, speed default included.
func TestSetupAndProvidersAgreeOnOwnerLimits(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	sh := host.AdapterCommand{Command: []string{"/bin/sh"}}
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"codex": {Adapter: sh, Path: "/bin/sh",
		Model: "m1", Effort: "high", Speed: "fast", Models: []string{"m1", "m2"}, Efforts: []string{"low", "high"}, Modes: []string{"auto", "full-access"}}},
		Seeds: map[string]harness.Catalog{"codex": {CuejackDefaultMode: "full-access",
			Modes: []harness.Choice{{ID: "auto"}, {ID: "full-access", HighPermission: true}}}}})
	ctx := context.Background()
	st, err := svc.Setup(ctx, Owner, SetupRequest{})
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.Providers(ctx, Agent)
	if err != nil {
		t.Fatal(err)
	}
	var setup SetupProvider
	for _, p := range st.Policy.Providers {
		if p.Name == "codex" {
			setup = p
		}
	}
	var listed ProviderView
	for _, p := range list.Providers {
		if p.Name == "codex" {
			listed = p
		}
	}
	if !reflect.DeepEqual(setup.Owner, listed.Owner) || setup.Owner.Defaults["speed"] != "fast" || len(setup.Owner.Models) != 2 {
		t.Fatalf("setup %+v, providers %+v", setup.Owner, listed.Owner)
	}
	if setup.DefaultMode == nil || listed.DefaultMode == nil || *setup.DefaultMode != *listed.DefaultMode || !setup.DefaultMode.HighPermission {
		t.Fatalf("setup %+v, providers %+v", setup.DefaultMode, listed.DefaultMode)
	}
}

// A person's Update makes a part current after the daemon's own try: its reason goes.
func TestSetupClearsASolvedUpdate(t *testing.T) {
	t.Parallel()
	in, set := SetupIntegration{Harness: "claude", State: "outdated", Skill: "outdated"}, adapters.Status{Current: "set-a", Build: "set-b"}
	svc := New(openFresh(t), host.ProfilesConfig(nil, nil), nil)
	svc.SetSetup(SetupOptions{Integrations: []SetupProbe{{Harness: "claude", Read: func(context.Context) SetupIntegration { return in }}},
		Adapters: func(context.Context) adapters.Status { return set },
		Updates: func() *PartUpdates {
			failed := PartUpdate{State: "failed", Reason: "x"}
			return &PartUpdates{Done: true, Parts: map[string]PartUpdate{"claude": failed, "skill": failed, "adapters": failed}}
		}})
	for _, want := range []string{"failed", "current"} {
		if want == "current" {
			in.State, in.Skill, set.Current = "current", "current", "set-b"
		}
		st, err := svc.Setup(t.Context(), Owner, SetupRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for id, u := range st.Updates.Parts {
			if u.State != want {
				t.Errorf("%s: %+v, want %s", id, u, want)
			}
		}
	}
}

func TestSetupDelivery(t *testing.T) {
	t.Parallel()
	reg, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(openFresh(t), host.ProfilesConfig(reg, nil), reg)
	probe := func(h string) SetupProbe {
		return SetupProbe{Harness: h, Name: h, Read: func(context.Context) SetupIntegration {
			return SetupIntegration{Harness: h, Name: h, State: "current"}
		}}
	}
	svc.SetSetup(SetupOptions{Integrations: []SetupProbe{probe("codex"), probe("claude"), probe("other")}})
	ctx := context.Background()
	read := func() map[string]SetupIntegration {
		t.Helper()
		st, err := svc.Setup(ctx, Owner, SetupRequest{})
		if err != nil {
			t.Fatal(err)
		}
		by := map[string]SetupIntegration{}
		for _, in := range st.Integrations {
			by[in.Harness] = in
		}
		return by
	}
	by := read()
	if c := by["codex"]; c.Delivery != "push" || !strings.Contains(c.DeliveryDetail, "daemon pushes") {
		t.Fatalf("codex: %+v", c)
	}
	if c := by["claude"]; c.Delivery != "push" || !strings.Contains(c.DeliveryDetail, "waiter") {
		t.Fatalf("claude: %+v", c)
	}
	if c := by["other"]; c.Delivery != "pull" || !strings.Contains(c.DeliveryDetail, "next Cuejack tool call") {
		t.Fatalf("no plugin: %+v", c)
	}
	zero := int64(0)
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &zero, Originators: map[string]bool{"claude": false}}); err != nil {
		t.Fatal(err)
	}
	by = read()
	if c := by["claude"]; c.Delivery != "pull" || !strings.Contains(c.DeliveryDetail, "--enable-push claude") {
		t.Fatalf("claude disabled: %+v", c)
	}
	if by["codex"].Delivery != "push" {
		t.Fatalf("codex with claude disabled: %+v", by["codex"])
	}
}

// blockingFS never answers a read.
type blockingFS struct{ stop chan struct{} }

func (f blockingFS) Read(string) error              { <-f.stop; return nil }
func (f blockingFS) IsNetwork(string) (bool, error) { return false, nil }

// The later reads get an hour's budget, so one that waited for the check would
// stay far past the guard; the guard measures no machine speed.
func TestSetupReadIsBounded(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	stop := make(chan struct{})
	defer close(stop)
	p := fixtureProfile
	p.WorktreeRoot = filepath.Join(home, "Documents", "trees")
	svc := New(openFresh(t), host.ProfilesConfig(plugins, []host.Profile{p}), nil)
	svc.SetSetup(SetupOptions{Folders: blockingFS{stop}, Home: home, Budget: time.Second})
	for i := range 3 {
		// The owner's check, again, then a normal read: none waits again.
		in := SetupRequest{Check: []string{filepath.Join(home, "Documents")}}
		if i == 2 {
			in = SetupRequest{}
		}
		if i == 1 {
			svc.setup.Budget = time.Hour
		}
		type answer struct {
			st  Setup
			err error
		}
		done := make(chan answer, 1)
		go func() {
			st, err := svc.Setup(context.Background(), Owner, in)
			done <- answer{st, err}
		}()
		var a answer
		select {
		case a = <-done:
		case <-time.After(time.Minute):
			t.Fatalf("read %d waited for the folder check", i)
		}
		if a.err != nil {
			t.Fatalf("read %d: %v", i, a.err)
		}
		if d := a.st.Permissions.Folders[1]; d.Name != "Documents" || d.State != permissions.Waiting || !strings.Contains(d.Detail, "macOS may be asking you") {
			t.Fatalf("documents: %+v", d)
		}
	}
}

func TestIntegrationReadsAreBoundedAndNeverPileUp(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	stop := make(chan struct{})
	var mu sync.Mutex
	started := 0
	svc := New(openFresh(t), host.ProfilesConfig(plugins, nil), nil)
	svc.SetSetup(SetupOptions{Budget: 200 * time.Millisecond, Integrations: []SetupProbe{
		{Harness: "codex", Name: "Codex", Read: func(context.Context) SetupIntegration {
			mu.Lock()
			started++
			mu.Unlock()
			<-stop
			return SetupIntegration{Harness: "codex", Name: "Codex", State: "current"}
		}},
		{Harness: "claude", Name: "Claude Code", Read: func(context.Context) SetupIntegration {
			return SetupIntegration{Harness: "claude", Name: "Claude Code", State: "absent"}
		}}}})
	for range 3 {
		start := time.Now()
		st, err := svc.Setup(context.Background(), Owner, SetupRequest{})
		if err != nil || time.Since(start) > 5*time.Second {
			t.Fatalf("%v after %s", err, time.Since(start))
		}
		if c := st.Integrations[0]; c.State != "unreadable" || c.Facts[0].Value != "the check did not finish in time" || st.Integrations[1].State != "absent" {
			t.Fatalf("%+v", st.Integrations)
		}
	}
	mu.Lock()
	n := started
	mu.Unlock()
	if n != 1 {
		t.Fatalf("%d reads started for one stuck integration", n)
	}
	close(stop)
	deadline := time.Now().Add(20 * time.Second)
	for {
		st, _ := svc.Setup(context.Background(), Owner, SetupRequest{})
		if st.Integrations[0].State == "current" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the read never came back")
		}
	}
}

func TestRosterDeliveryMatchesSetup(t *testing.T) {
	t.Parallel()
	reg, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(openFresh(t), host.ProfilesConfig(reg, nil), reg)
	ctx := context.Background()
	w := WaiterRequest{Originator: "claude:s1", Waiter: "w1", Cwd: "/"}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "codex:thr-1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]AgentView {
		t.Helper()
		list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine, Gone: true})
		if err != nil {
			t.Fatal(err)
		}
		by := map[string]AgentView{}
		for _, a := range list.Agents {
			by[a.Harness] = a
		}
		return by
	}
	by := read()
	if c := by["claude"]; c.Delivery != "push" || !strings.Contains(c.DeliveryDetail, "waiter fetches notices") {
		t.Fatalf("claude with a live waiter: %+v", c)
	}
	if c := by["codex"]; c.Delivery != "push" || !strings.Contains(c.DeliveryDetail, "daemon pushes") {
		t.Fatalf("codex: %+v", c)
	}
	zero := int64(0)
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &zero, Originators: map[string]bool{"codex": false}}); err != nil {
		t.Fatal(err)
	}
	if c := read()["codex"]; c.Delivery != "pull" || !strings.Contains(c.DeliveryDetail, "--enable-push codex") {
		t.Fatalf("codex disabled: %+v", c)
	}
	if _, err := svc.ReleaseWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	by = read()
	if c := by["claude"]; c.Status != "stopped" || c.Why != StoppedReason || c.Delivery != "pull" || !strings.Contains(c.DeliveryDetail, "does not queue them") {
		t.Fatalf("claude released: %+v", c)
	}
	// agent show says the same. (Not while the waiter is live: show asks
	// it to report first and waits for that.)
	for _, a := range by {
		d, err := svc.Agent(ctx, Owner, AgentRequest{AgentsRequest: AgentsRequest{Scope: ScopeMachine}, Agent: a.Handle})
		if err != nil || d.Delivery != a.Delivery || d.DeliveryDetail != a.DeliveryDetail {
			t.Fatalf("show %+v, list %+v: %v", d.AgentView, a, err)
		}
	}
}

func TestSetupReadShowsTheAdapters(t *testing.T) {
	t.Parallel()
	svc := New(openFresh(t), host.ProfilesConfig(plugins, nil), nil)
	if st, err := svc.Setup(context.Background(), Owner, SetupRequest{}); err != nil || st.Adapters != nil {
		t.Fatalf("without a reader: %v %+v", err, st.Adapters)
	}
	var bounded bool
	svc.SetSetup(SetupOptions{Budget: time.Second, Adapters: func(ctx context.Context) adapters.Status {
		_, bounded = ctx.Deadline()
		return adapters.Status{Current: "set-1", Line: "set-1 (x@1); claude 2.1.303 checked"}
	}})
	st, err := svc.Setup(context.Background(), Owner, SetupRequest{})
	if err != nil || st.Adapters == nil || st.Adapters.Line != "set-1 (x@1); claude 2.1.303 checked" || !bounded {
		t.Fatalf("%v %+v %v", err, st.Adapters, bounded)
	}
}
