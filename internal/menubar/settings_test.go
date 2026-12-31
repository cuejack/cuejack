package menubar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/permissions"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire"
	"github.com/cuejack/cuejack/internal/worktree"
)

// seenRequest is a request as it left the client, with the time it had.
type seenRequest struct {
	path string
	left time.Duration
}

// overHandler answers a client's requests by handler, with no socket, and
// notes each one.
type overHandler struct {
	handler http.HandlerFunc
	seen    []seenRequest
}

func (o *overHandler) RoundTrip(r *http.Request) (*http.Response, error) {
	s := seenRequest{path: r.URL.Path, left: -1}
	if at, ok := r.Context().Deadline(); ok {
		s.left = time.Until(at)
	}
	o.seen = append(o.seen, s)
	w := httptest.NewRecorder()
	w.Header().Set(wire.Header, wire.Text)
	o.handler(w, r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return w.Result(), nil
}

// A settings read that is never answered ends at its own bound, and each read
// after it still has a whole bound: the clock moves only while that read waits.
func TestPerReadBoundsKeepPartsAndTypedFaults(t *testing.T) {
	synctest.Test(t, perReadBoundsKeepPartsAndTypedFaults)
}

func perReadBoundsKeepPartsAndTypedFaults(t *testing.T) {
	var stall, statusFails bool
	daemon := &overHandler{handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/status":
			if statusFails {
				w.WriteHeader(500)
				w.Write([]byte(`{"error":{"code":"INTERNAL","message":"status failed"}}`))
				return
			}
			w.Write([]byte(`{}`))
		case "/v1/settings":
			if stall {
				<-r.Context().Done()
				return
			}
			json.NewEncoder(w).Encode(service.Settings{Revision: 7, NestedDelegation: true})
		case "/v1/grants":
			json.NewEncoder(w).Encode(service.GrantList{Grants: []service.RemoteGrant{{ID: "g1", Name: "ChatGPT"}}})
		default:
			w.Write([]byte(`{}`))
		}
	}}
	c := Controller{Client: local.NewClientOver(daemon, "", service.Owner), Plugins: plugins}

	m, _ := c.Poll(t.Context(), false)
	if !m.SettingsRead || len(m.Unread) != 0 || len(m.Grants) != 1 {
		t.Fatalf("good poll: %+v %v", m.Settings, m.Unread)
	}
	stall, daemon.seen = true, nil
	began := time.Now()
	m, _ = c.Poll(t.Context(), false)
	if d := time.Since(began); d != partTimeout {
		t.Errorf("the poll with the stalled read took %v, want %v", d, partTimeout)
	}
	if !slices.Equal(m.Unread, []string{PartSettings}) || m.Settings.Revision != 7 || len(m.Grants) != 1 {
		t.Fatalf("a stalled settings read: unread %v, settings %+v, grants %d", m.Unread, m.Settings, len(m.Grants))
	}
	at := slices.IndexFunc(daemon.seen, func(s seenRequest) bool { return s.path == "/v1/settings" })
	if at < 0 || len(daemon.seen[at:]) < 4 {
		t.Fatalf("few reads from the settings on: %v", daemon.seen)
	}
	for _, s := range daemon.seen[at:] {
		if s.left != partTimeout {
			t.Errorf("%s had %v, want its own %v", s.path, s.left, partTimeout)
		}
	}
	statusFails = true
	m, _ = c.Poll(t.Context(), false)
	if m.ReadFault != FaultFailed || !m.Online || !m.Stale || m.LastRead == "" {
		t.Fatalf("failed status read: %q online %v", m.ReadFault, m.Online)
	}
	raw, _ := json.Marshal(m)
	for _, text := range []string{"status failed", "deadline", "slow to answer", "\"error\""} {
		if strings.Contains(string(raw), text) {
			t.Fatalf("raw text %q in the model", text)
		}
	}
}

func TestThisMacNameWithoutPairing(t *testing.T) {
	var machines atomic.Int32
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/machines":
			machines.Add(1)
			json.NewEncoder(w).Encode(service.MachineList{Identity: service.MachineIdentity{MachineID: "mch_self"}})
		case "/v1/settings":
			json.NewEncoder(w).Encode(service.Settings{Revision: 1, MachineNames: map[string]string{"mch_self": "Studio mini"}})
		default:
			w.Write([]byte(`{}`))
		}
	}), Plugins: plugins}

	m, _ := c.Poll(t.Context(), false)
	m, _ = c.Poll(t.Context(), false)
	if m.Here != "Studio mini" || m.Host == "" || machines.Load() != 1 || len(m.Macs) != 0 {
		t.Fatalf("here %q host %q, machine reads %d, macs %v", m.Here, m.Host, machines.Load(), m.Macs)
	}
}

func TestKeepAwakeSwitchPatchesTheSetting(t *testing.T) {
	var patches []service.SettingsPatch
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		var p service.SettingsPatch
		json.NewDecoder(r.Body).Decode(&p)
		patches = append(patches, p)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"revision":4}`))
	}), Plugins: plugins}

	ui := &fakeUI{}
	for _, raw := range []string{`{"action":"keep-awake","value":false,"revision":3}`, `{"action":"keep-awake","value":true,"revision":4}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil {
			t.Fatal(err)
		}
	}
	if len(patches) != 2 || *patches[0].KeepAwake != "off" || *patches[0].Revision != 3 || *patches[1].KeepAwake != "onPower" || ui.confirmations != 0 {
		t.Fatalf("patches %+v, confirmations %d", patches, ui.confirmations)
	}
	if _, err := DecodeAction([]byte(`{"action":"keep-awake","value":true}`)); err == nil {
		t.Fatal("a switch without the revision was accepted")
	}
}

func TestOrbitSwitchPatchesTheSetting(t *testing.T) {
	var patches []service.SettingsPatch
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		var p service.SettingsPatch
		json.NewDecoder(r.Body).Decode(&p)
		patches = append(patches, p)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"revision":4}`))
	}), Plugins: plugins}

	ui := &fakeUI{}
	for _, raw := range []string{`{"action":"orbit","value":false,"revision":3}`, `{"action":"orbit","value":true,"revision":4}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil {
			t.Fatal(err)
		}
	}
	if len(patches) != 2 || *patches[0].Orbit || *patches[0].Revision != 3 || !*patches[1].Orbit || patches[1].KeepAwake != nil || ui.confirmations != 0 {
		t.Fatalf("patches %+v, confirmations %d", patches, ui.confirmations)
	}
	if _, err := DecodeAction([]byte(`{"action":"orbit","value":true}`)); err == nil {
		t.Fatal("a switch without the revision was accepted")
	}
}

func TestMenuBarMotionChoicePatchesTheSetting(t *testing.T) {
	var patches []service.SettingsPatch
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		var p service.SettingsPatch
		json.NewDecoder(r.Body).Decode(&p)
		patches = append(patches, p)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"revision":4}`))
	}), Plugins: plugins}

	ui := &fakeUI{}
	for _, raw := range []string{`{"action":"menubar-motion","text":"strip","revision":3}`, `{"action":"menubar-motion","text":"off","revision":4}`, `{"action":"menubar-motion","text":"island","revision":5}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil {
			t.Fatal(err)
		}
	}
	if len(patches) != 3 || *patches[0].MenuBarMotion != "strip" || *patches[0].Revision != 3 || *patches[1].MenuBarMotion != "off" || patches[1].Orbit != nil || *patches[2].MenuBarMotion != "island" || ui.confirmations != 0 {
		t.Fatalf("patches %+v, confirmations %d", patches, ui.confirmations)
	}
	for _, raw := range []string{`{"action":"menubar-motion","text":"strip"}`, `{"action":"menubar-motion","text":"spin","revision":1}`, `{"action":"menubar-motion","value":true,"revision":1}`} {
		if _, err := DecodeAction([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestOpenPaneOnlyFromTheSetupRead(t *testing.T) {
	const pane = "x-apple.systempreferences:com.apple.preference.security?Privacy_DownloadsFolder"
	c := Controller{}
	c.Model.Setup.Permissions = &service.SetupPermissions{Background: service.Grant{Pane: "x-apple.systempreferences:com.apple.LoginItems-Settings.extension"}}
	ui := &fakeUI{}
	if err := c.Handle(t.Context(), []byte(`{"action":"open-pane","text":"`+pane+`"}`), ui); err == nil || ui.opens != 0 {
		t.Fatalf("a pane the read did not name: %v, opens %d", err, ui.opens)
	}
	c.Model.Setup.Permissions.Folders = append(c.Model.Setup.Permissions.Folders, permissions.Folder{Name: "Downloads", Pane: pane, State: permissions.Denied})
	if err := c.Handle(t.Context(), []byte(`{"action":"open-pane","text":"`+pane+`"}`), ui); err != nil || ui.opened != pane {
		t.Fatalf("open: %v %q", err, ui.opened)
	}
	if _, err := DecodeAction([]byte(`{"action":"open-pane","text":"https://example.com"}`)); err == nil {
		t.Fatal("a web URL was accepted as a pane")
	}
}

func TestKeptDetailAndRemove(t *testing.T) {
	var fail, safe atomic.Bool
	var closes []service.WorkspaceCloseRequest
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/workspaces/ws_k" && r.Method == http.MethodGet:
			if fail.Load() {
				w.WriteHeader(500)
				w.Write([]byte(`{"error":{"code":"INTERNAL","message":"git failed"}}`))
				return
			}
			now := &service.Cleanup{OwnerForce: true, Kept: &worktree.Kept{Files: 2, StrayCommits: 1}}
			if safe.Load() {
				now = &service.Cleanup{Kept: &worktree.Kept{Refusal: worktree.RefusedSession}, Sessions: []worktree.OpenSession{{Handle: "claude-cli-a1b2c3", Forget: true}, {Handle: "codex-load-d4e5f6"}}}
			}
			json.NewEncoder(w).Encode(service.Workspace{ID: "ws_k", Name: "search-results", Branch: "cuejack/search-results", State: "kept", CleanupNow: now})
		case r.URL.Path == "/v1/workspaces/ws_k/close":
			var in service.WorkspaceCloseRequest
			json.NewDecoder(r.Body).Decode(&in)
			closes = append(closes, in)
			json.NewEncoder(w).Encode(service.Workspace{ID: "ws_k", State: "kept", Force: true})
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	if err := c.Handle(t.Context(), []byte(`{"action":"workspace-kept","id":"ws_k"}`), ui); err != nil {
		t.Fatal(err)
	}
	if k := c.Model.Kept; k == nil || k.WorkspaceID != "ws_k" || !k.Removable || *k.Kept != (worktree.Kept{Files: 2, StrayCommits: 1}) {
		t.Fatalf("kept view %+v", k)
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"workspace-remove","id":"ws_k"}`), ui); err != nil || len(closes) != 0 {
		t.Fatalf("declined: %v %v", err, closes)
	}
	for _, want := range []string{"Remove the worktree “search-results”?", "This deletes all uncommitted files, 2 now, and 1 commit on no branch and not in the base.", "The branch cuejack/search-results stays unless the base has it."} {
		if !strings.Contains(ui.body, want) {
			t.Fatalf("dialog lacks %q:\n%s", want, ui.body)
		}
	}
	ui.confirmed = true
	if err := c.Handle(t.Context(), []byte(`{"action":"workspace-remove","id":"ws_k"}`), ui); err != nil || len(closes) != 1 || !closes[0].Force || c.Model.Kept != nil {
		t.Fatalf("remove: %v %+v kept %+v", err, closes, c.Model.Kept)
	}
	safe.Store(true)
	if err := c.Handle(t.Context(), []byte(`{"action":"workspace-remove","id":"ws_k"}`), ui); err != nil || len(closes) != 1 || c.Model.Kept.Removable ||
		c.Model.Kept.Advice != `End sessions claude-cli-a1b2c3, codex-load-d4e5f6. If one is long gone: cuejack agent forget HANDLE --reason "..."` {
		t.Fatalf("a refusal was removed: %v %+v", err, c.Model.Kept)
	}
	fail.Store(true)
	if err := c.Handle(t.Context(), []byte(`{"action":"workspace-kept","id":"ws_k"}`), ui); err != nil || c.Model.Kept == nil || !c.Model.Kept.Failed || c.Model.Kept.Removable {
		t.Fatalf("failed read: %v %+v", err, c.Model.Kept)
	}
}

func TestFailedRecheckRevokesRemoval(t *testing.T) {
	for _, recheck := range []string{"failed", "locked"} {
		var reads atomic.Int32
		var closes int
		c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/v1/workspaces/ws_k/close" {
				closes++
				return
			}
			if reads.Add(1) > 1 {
				if recheck == "failed" {
					w.WriteHeader(500)
					w.Write([]byte(`{"error":{"code":"INTERNAL","message":"probe-private-read-error"}}`))
					return
				}
				json.NewEncoder(w).Encode(service.Workspace{ID: "ws_k", State: "kept", CleanupNow: &service.Cleanup{Kept: &worktree.Kept{Refusal: worktree.RefusedLocked}}})
				return
			}
			json.NewEncoder(w).Encode(service.Workspace{ID: "ws_k", State: "kept", CleanupNow: &service.Cleanup{OwnerForce: true, Kept: &worktree.Kept{Files: 1}}})
		}), Plugins: plugins}

		ui := &fakeUI{confirmed: true}
		if err := c.Handle(t.Context(), []byte(`{"action":"workspace-kept","id":"ws_k"}`), ui); err != nil || !c.Model.Kept.Removable {
			t.Fatalf("%s: open %v %+v", recheck, err, c.Model.Kept)
		}
		err := c.Handle(t.Context(), []byte(`{"action":"workspace-remove","id":"ws_k"}`), ui)
		k := c.Model.Kept
		if err != nil || k.Removable || k.Failed != (recheck == "failed") || closes != 0 || ui.confirmations != 0 {
			t.Fatalf("%s: err %v view %+v closes %d confirmations %d", recheck, err, k, closes, ui.confirmations)
		}
	}
}

func TestServiceReadKeepsValueWithoutRawError(t *testing.T) {
	c := pollingController(t, nil)
	running := JobState{Installed: true, Current: true, Running: true}
	c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
		return ServiceSnapshot{Summary: "user service (launchd dev.cuejack.daemon)", Daemon: running, MenuBar: running}, nil
	}
	c.Poll(t.Context(), true)
	c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
		return ServiceSnapshot{}, errors.New("probe-service-private-error")
	}
	m, _ := c.Poll(t.Context(), true)
	raw, _ := json.Marshal(m)
	if m.Service != "user service (launchd dev.cuejack.daemon)" || m.ServiceControls != nil || !slices.Contains(m.Unread, PartService) || strings.Contains(string(raw), "probe-service-private-error") {
		t.Fatalf("service %q controls %+v unread %v", m.Service, m.ServiceControls, m.Unread)
	}
	c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
		return ServiceSnapshot{Summary: "back", Daemon: running, MenuBar: running}, nil
	}
	if m, _ = c.Poll(t.Context(), true); slices.Contains(m.Unread, PartService) || m.Service != "back" {
		t.Fatalf("a good read: %q %v", m.Service, m.Unread)
	}
}

func TestSetupRetryActuallyReads(t *testing.T) {
	var reads atomic.Int32
	var broken atomic.Bool
	broken.Store(true)
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/setup" {
			reads.Add(1)
			if broken.Load() {
				w.WriteHeader(500)
				w.Write([]byte(`{"error":{"code":"INTERNAL","message":"setup failed"}}`))
				return
			}
		}
		w.Write([]byte(`{}`))
	}), Plugins: plugins}

	ui := &fakeUI{}
	m, _ := c.Poll(t.Context(), true)
	if reads.Load() != 1 || !slices.Contains(m.Unread, PartSetup) {
		t.Fatalf("first poll: reads %d unread %v", reads.Load(), m.Unread)
	}
	broken.Store(false)
	if m, _ = c.Poll(t.Context(), true); reads.Load() != 1 || !slices.Contains(m.Unread, PartSetup) {
		t.Fatalf("a routine poll read Setup within the minute: reads %d", reads.Load())
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"refresh"}`), ui); err != nil {
		t.Fatal(err)
	}
	if m, _ = c.Poll(t.Context(), true); reads.Load() != 2 || slices.Contains(m.Unread, PartSetup) {
		t.Fatalf("Retry: reads %d unread %v", reads.Load(), m.Unread)
	}
}

func TestSetupCheckChecksOnlyNotCheckedFolders(t *testing.T) {
	var checks [][]string
	var state atomic.Value
	state.Store(permissions.Waiting)
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/setup" {
			w.Write([]byte(`{}`))
			return
		}
		checks = append(checks, r.URL.Query()["check"])
		json.NewEncoder(w).Encode(service.Setup{Permissions: &service.SetupPermissions{Folders: []permissions.Folder{
			{Name: "Documents", Path: "/u/Documents", State: state.Load().(string)},
			{Name: "Downloads", Path: "/u/Downloads", State: permissions.Allowed},
		}}})
	}), Plugins: plugins}

	c.Model.Setup.Permissions = &service.SetupPermissions{Folders: []permissions.Folder{
		{Name: "Documents", Path: "/u/Documents", State: permissions.NotChecked},
		{Name: "Downloads", Path: "/u/Downloads", State: permissions.Allowed},
		{Name: "Desktop", Path: "/u/Desktop", State: permissions.NotUsed},
	}}
	c.setupAt = time.Now()
	if err := c.Handle(t.Context(), []byte(`{"action":"setup-check"}`), &fakeUI{}); err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || !slices.Equal(checks[0], []string{"/u/Documents"}) {
		t.Fatalf("checks %v", checks)
	}
	state.Store(permissions.Denied)
	m, _ := c.Poll(t.Context(), true)
	if len(checks) != 2 || m.Setup.Permissions.Folders[0].State != permissions.Denied {
		t.Fatalf("a waiting check is not read again: %v", checks)
	}
	if m, _ = c.Poll(t.Context(), true); len(checks) != 2 {
		t.Fatalf("a routine poll read Setup within the minute: %v", checks)
	}
	c.setupAt = time.Now().Add(-time.Minute)
	if c.Poll(t.Context(), false); len(checks) != 2 {
		t.Fatalf("a poll with the popover closed read Setup: %v", checks)
	}
	if c.Poll(t.Context(), true); len(checks) != 3 {
		t.Fatalf("a poll with the popover open did not read Setup after a minute: %v", checks)
	}
	if _, err := DecodeAction([]byte(`{"action":"setup-check","text":"/etc"}`)); err == nil {
		t.Fatal("a path from the page was accepted")
	}
}

func TestWebOfflineRefusesDaemonActions(t *testing.T) {
	offlineActions(t, "")
}

// Offline, peer Rename, Use mine and Dismiss are unavailable and send
// nothing, and a This Mac name editor opened before sends nothing on Enter.
func TestOfflineSettingsActionsUnavailable(t *testing.T) {
	offlineActions(t, "probe")
}

func offlineActions(t *testing.T, mode string) {
	t.Helper()
	node := webNode(t)
	m := fixtureModel(t)
	m.Grants = []GrantPresentation{{ID: "g1", Name: "ChatGPT", AllMacs: true, Risky: "ask"}}
	m.Devices = []DevicePresentation{{ID: "d1", Name: "Audit iPhone", CreatedAt: "2026-10-20T08:00:00Z"}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/offline-actions.test.cjs", path, mode).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
