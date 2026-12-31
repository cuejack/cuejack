package menubar

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// syncList is a machine list with one active pairing per sync state, an ended
// one, which My Macs leaves out, and four settings that sync changed, one
// with long values.
func syncList(now time.Time) service.MachineList {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	paired := func(id, name string, s service.OwnerSync) service.PairedMachine {
		return service.PairedMachine{PairingID: "pair_" + id, Name: id, DisplayName: name, MachineID: "m_" + id, State: "active", OwnerSync: &s}
	}
	conflict := func(key, setting, mine, theirs, from string, ago time.Duration) service.OwnerConflict {
		c := service.OwnerConflict{Key: key, Setting: setting, MachineID: "m_" + from, From: from, At: at(ago)}
		if mine != "" {
			c.Mine, _ = json.Marshal(mine)
		}
		if theirs != "" {
			c.Theirs, _ = json.Marshal(theirs)
		}
		return c
	}
	return service.MachineList{Identity: service.MachineIdentity{MachineID: "m_self", DisplayName: "mac-mini"}, Paired: []service.PairedMachine{
		paired("mbp", "MacBook Pro", service.OwnerSync{Synced: true, Revision: 4, SyncedAt: at(2 * time.Minute)}),
		paired("offline", "work-mini", service.OwnerSync{Revision: 3, SyncedAt: at(26 * time.Hour), Reason: service.OwnerUnreachable}),
		paired("restored", "Lab Mac", service.OwnerSync{Reason: service.OwnerPeerRestored}),
		paired("large", "Studio", service.OwnerSync{Revision: 2, SyncedAt: at(3 * time.Hour), Reason: service.OwnerTooLarge}),
		paired("bad", "Air", service.OwnerSync{Reason: service.OwnerCannotApply}),
		paired("new", "Spare", service.OwnerSync{Reason: service.OwnerNotRead}),
		{PairingID: "pair_gone", Name: "gone", MachineID: "m_gone", State: "removed"},
	}, OwnerConflicts: []service.OwnerConflict{
		conflict("machineNames/m_self", "Name of mac-mini", "Basement Mac mini", "mac-mini", "MacBook Pro", 5*time.Minute),
		conflict("machineNames/m_mbp", "Name of MacBook Pro", "MacBook Pro", "", "MacBook Pro", 2*time.Hour),
		conflict("machineNames/m_studio", "Name of Studio Mac Pro in the back office", "Studio Mac Pro in the back office",
			"The studio Mac Pro with the long name", "work-mini", 26*time.Hour),
		conflict("machineNames/m_air", "Name of Air", "", "Air", "work-mini", 50*time.Hour),
	}}
}

func TestMyMacsLines(t *testing.T) {
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.Local)
	got := []string{}
	for _, m := range presentMacs(syncList(now), now) {
		got = append(got, strings.Join([]string{m.Name, m.Line, m.Tone}, "|"))
	}
	want := []string{
		"mac-mini|Synced|",
		"MacBook Pro|Synced · 2 min ago|ok",
		"work-mini|Offline · last synced yesterday|",
		"Lab Mac|Not synced · that Mac was restored|wait",
		"Studio|Not synced · its settings are too large · last synced 3 h ago|warn",
		"Air|Not synced · its settings cannot be applied here|warn",
		"Spare|Checking|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if m := presentMacs(syncList(now), now); m[1].Age != "2 min ago" || m[1].SyncedAt == "" || m[2].Age != "" {
		t.Fatalf("ages: %+v", m[1:3])
	}
	// This Mac restored: each pairing says so; nothing is synced.
	list := syncList(now)
	list.Paired = list.Paired[:1]
	list.Paired[0].OwnerSync = &service.OwnerSync{Reason: service.OwnerQuarantine}
	if m := presentMacs(list, now); m[0].Line != "" || m[1].Line != "Not synced · this Mac was restored" || m[1].Tone != "wait" {
		t.Fatalf("restored: %+v", m)
	}
	// No active pairing: no section.
	if m := presentMacs(service.MachineList{Paired: syncList(now).Paired[7:]}, now); m != nil {
		t.Fatalf("no pairing: %+v", m)
	}
}

func TestSyncConflicts(t *testing.T) {
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.Local)
	got := presentConflicts(syncList(now), now)
	want := []SyncConflict{
		{"machineNames/m_self", "Name of mac-mini", "Basement Mac mini", "mac-mini", "MacBook Pro", "5 min ago"},
		{"machineNames/m_mbp", "Name of MacBook Pro", "MacBook Pro", "not set", "MacBook Pro", "2 h ago"},
		{"machineNames/m_studio", "Name of Studio Mac Pro in the back office", "Studio Mac Pro in the back office", "The studio Mac Pro with the long name", "work-mini", "yesterday"},
		{"machineNames/m_air", "Name of Air", "not set", "Air", "work-mini", "2 days ago"},
	}
	if len(got) != len(want) {
		t.Fatalf("conflicts: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("conflict %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	var calls []service.OwnerConflictRequest
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/machines/owner-conflict" || r.Method != "POST" {
			t.Error("unexpected route", r.Method, r.URL.Path)
			return
		}
		var in service.OwnerConflictRequest
		json.NewDecoder(r.Body).Decode(&in)
		calls = append(calls, in)
		if in.Key == "machineNames/m_gone" {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(service.Error{Code: service.NotFound, Message: "No setting with this key was changed by sync."})
			return
		}
		json.NewEncoder(w).Encode(service.MachineList{})
	}), Plugins: plugins}

	ui := &fakeUI{}
	for _, raw := range []string{`{"action":"sync-use-mine","key":"machineNames/m_self"}`, `{"action":"sync-dismiss","key":"machineNames/m_air"}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil {
			t.Fatal(raw, err)
		}
	}
	if len(calls) != 2 || calls[0] != (service.OwnerConflictRequest{Key: "machineNames/m_self", UseMine: true}) || calls[1] != (service.OwnerConflictRequest{Key: "machineNames/m_air"}) {
		t.Fatalf("calls: %+v", calls)
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"sync-use-mine","key":"machineNames/m_gone"}`), ui); err == nil || !strings.Contains(err.Error(), "changed by sync") {
		t.Fatal("a refusal", err)
	}
	for _, bad := range []string{`{"action":"sync-use-mine"}`, `{"action":"sync-dismiss","key":"a\nb"}`, `{"action":"sync-dismiss","key":"k","id":"x"}`, `{"action":"sync-preview","id":"pair_mbp"}`} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
}

func TestWebMyMacs(t *testing.T) {
	node := webNode(t)
	now := time.Now()
	list := syncList(now)
	m := Shape(plugins, service.Status{})
	m.Macs, m.Conflicts = presentMacs(list, now), presentConflicts(list, now)
	m.Status.KeepAwake = &awake.View{Setting: "onPower", State: "holding"}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// The model of a poll whose owner socket is missing.
	var c Controller
	var l *net.UnixListener
	c.Client, l = ownerSocket(t, http.NotFound)
	l.SetUnlinkOnClose(true)
	l.Close()
	down, _ := c.Poll(context.Background(), false)
	if down.Online {
		t.Fatal("a missing socket polled online")
	}
	if raw, err = json.Marshal(down); err != nil {
		t.Fatal(err)
	}
	offline := filepath.Join(t.TempDir(), "offline.json")
	if err := os.WriteFile(offline, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// The label of each setting's group is the owner
	// document's answer. The connected agents' scopes, the theme and the
	// open conflicts are no Settings field.
	labels := map[string]string{"theme": "This Mac"}
	for action, field := range map[string]string{"nested": "nestedDelegation", "keep": "keepExecutorSessions", "keep-activity": "activityRetentionDays",
		"machine-rename": "machineNames", "keep-awake": "keepAwake", "orbit": "orbit", "menubar-motion": "menuBarMotion", "open-to-agents": "cloudIngress"} {
		labels[action] = "This Mac"
		if task.OwnerSetting(field) {
			labels[action] = "All my Macs"
		}
	}
	words, _ := json.Marshal(labels)
	rows, _ := json.Marshal([]string{"Agents, None", "Macs and phones, 7 Macs · no phone", "Outside agents, Closed", "Tasks, Kept 7 days", "Appearance, Graphite", "Notifications", "About, Unknown build · Running"})
	if out, err := nodeCommand(node, "web/my-macs.test.cjs", path, offline, string(words), string(rows)).CombinedOutput(); err != nil {
		t.Fatalf("my macs: %v\n%s", err, out)
	}
}

func TestRenameFromMyMacs(t *testing.T) {
	var got []service.MachineNameRequest
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/machines/name" || r.Method != "POST" {
			t.Error("unexpected route", r.Method, r.URL.Path)
			return
		}
		var in service.MachineNameRequest
		json.NewDecoder(r.Body).Decode(&in)
		got = append(got, in)
		if len(in.Name) > 40 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(service.Error{Code: service.InvalidArgument, Message: "A display name is 1 to 40 characters on one line, without space at either end."})
			return
		}
		json.NewEncoder(w).Encode(service.MachineName{})
	}), Plugins: plugins}

	ui := &fakeUI{}
	for _, raw := range []string{`{"action":"machine-rename","id":"pair_off","text":"MacBook Pro"}`, `{"action":"machine-rename","text":"Studio"}`, `{"action":"machine-rename","id":"pair_off","text":""}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil {
			t.Fatal(raw, err)
		}
	}
	want := []service.MachineNameRequest{{Machine: "pair_off", Name: "MacBook Pro"}, {Name: "Studio"}, {Machine: "pair_off"}}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("requests: %+v", got)
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"machine-rename","text":"`+strings.Repeat("x", 41)+`"}`), ui); err == nil || !strings.Contains(err.Error(), "1 to 40 characters") {
		t.Fatal("a refused name", err)
	}
	for _, bad := range []string{`{"action":"machine-rename","text":"a\nb"}`, `{"action":"machine-rename","id":"a b","text":"x"}`} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
}
