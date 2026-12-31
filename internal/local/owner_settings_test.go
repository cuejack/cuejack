package local

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// Seed a closed context with activity younger than the current retention.
// No executor process runs: only synthetic host observations enter the ledger.
func closedOwnerActivity(t *testing.T, d *fedDaemon, days int) (*task.Store, task.Scope) {
	t.Helper()
	ctx := context.Background()
	s, err := task.Open(filepath.Join(d.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "test", Key: "retention", Profile: "synthetic", Brief: "synthetic", Cwd: d.dir})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_synthetic"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "synthetic" })
	if err != nil || a == nil {
		t.Fatalf("attempt: %+v %v", a, err)
	}
	obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, {Kind: task.ObsActivity, AttemptID: a.ID, Line: "keep until synced change"}, {Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "synthetic"}}}
	for i := range obs {
		obs[i].Seq = int64(i + 1)
		obs[i].At = task.Stamp(time.Now())
	}
	if err := s.Import(ctx, c.SessionID, 0, 3, obs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseContext(ctx, "test", tk.ContextID); err != nil {
		t.Fatal(err)
	}
	db, err := testenv.OpenLedger(filepath.Join(d.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE contexts SET closed_at=? WHERE id=?`, task.Stamp(time.Now().AddDate(0, 0, -days)), tk.ContextID); err != nil {
		t.Fatal(err)
	}
	return s, task.Scope{TaskID: tk.ID}
}

// writeSettings writes p over the settings as they are now: a sync with a
// paired machine can change them between the read and the write.
func writeSettings(t *testing.T, client *Client, p service.SettingsPatch) {
	t.Helper()
	testenv.Eventually(t, "settings write", ownerWait, func() bool {
		cur, err := client.Settings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		p.Revision = &cur.Revision
		_, err = client.UpdateSettings(context.Background(), p)
		if err != nil && service.CodeOf(err) != service.Conflict {
			t.Fatal(err)
		}
		return err == nil
	})
}

func TestOwnerSettingsAcrossMachines(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := ownerPair(t)
	ac, bc := a.owner(), b.owner()
	a.waitOwner("b", "synced")
	b.waitOwner("mini", "synced")
	bs, scopeB := closedOwnerActivity(t, b, 20)
	// 5 days, not the default 7: a change of the value in effect runs the
	// retention at once.
	writeSettings(t, ac, service.SettingsPatch{ActivityRetentionDays: new(5), NestedDelegation: new(true), Originators: map[string]bool{}, KeepAwake: new("off")})
	testenv.Eventually(t, "a to b settings and retention effect", ownerWait, func() bool {
		got, err := bc.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		deleted, err := bs.ActivityDeletedAt(ctx, scopeB)
		if err != nil {
			t.Fatal(err)
		}
		return got.ActivityRetention() == 5 && got.NestedDelegation && deleted.At != ""
	})
	as, scopeA := closedOwnerActivity(t, a, 5)
	writeSettings(t, bc, service.SettingsPatch{ActivityRetentionDays: new(3), NestedDelegation: new(false)})
	testenv.Eventually(t, "b to a settings and retention effect", ownerWait, func() bool {
		got, err := ac.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		deleted, err := as.ActivityDeletedAt(ctx, scopeA)
		if err != nil {
			t.Fatal(err)
		}
		return got.ActivityRetention() == 3 && !got.NestedDelegation && deleted.At != ""
	})
	local, err := bc.Settings(ctx)
	if err != nil || local.KeepAwake == "off" {
		t.Fatalf("This Mac travelled: %+v %v", local, err)
	}
	conflicts := a.list().OwnerConflicts
	labels := map[string]string{}
	for _, c := range conflicts {
		labels[c.Key] = c.Setting
	}
	if labels["activityRetentionDays"] != "Keep activity of closed work" || labels["nestedDelegation"] != "Nested delegation" {
		t.Fatalf("labels: %+v", conflicts)
	}
}

// A document that omits keys of this Mac deletes none of them, including
// after a rename changes the peer's revision.
func TestOwnerOmittedKeysStay(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := ownerPair(t)
	ac := a.owner()
	a.faults.setRewrite(federation.OwnerPath, func(body []byte) []byte {
		var doc federation.OwnerDocument
		if json.Unmarshal(body, &doc) != nil {
			return body
		}
		entries := doc.Entries[:0]
		for _, e := range doc.Entries {
			if strings.HasPrefix(e.Key, task.OwnerMachineNames) {
				entries = append(entries, e)
			}
		}
		doc.Entries = entries
		out, _ := json.Marshal(doc)
		return out
	})
	// 5 days, not the default 7, which a lost key reads as too.
	writeSettings(t, ac, service.SettingsPatch{ActivityRetentionDays: new(5), NestedDelegation: new(true)})
	id := b.list().Identity.MachineID
	b.setName(id, "Renamed")
	a.waitName(id, "Renamed")
	got, err := ac.Settings(ctx)
	if err != nil || got.ActivityRetention() != 5 || !got.NestedDelegation {
		t.Fatalf("an omitted key was removed: %+v %v", got, err)
	}
}

// Each moved scalar and map entry survives the public PATCH and GET.
func TestOwnerSettingsPATCH(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	cfg := host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	cfg.Seeds = map[string]harness.Catalog{"codex": {Harness: "codex", Modes: []harness.Choice{{ID: "read-only"}}}}
	h := newHandler(service.New(s, cfg, plugins), service.Owner, Environment{}, nil, nil)
	for _, raw := range []string{
		`"profiles":{"fake":false}`, `"nestedDelegation":true`, `"keepExecutorSessions":true`,
		`"defaultModes":{"codex":"read-only"}`, `"executorSleepAfter":60`, `"activityRetentionDays":7`, `"relayURL":"wss://patch.example"`,
	} {
		cur, err := s.Settings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		body := []byte(`{` + raw + `}`)
		var fields map[string]json.RawMessage
		json.Unmarshal(body, &fields)
		rev, _ := json.Marshal(cur.Revision)
		fields["revision"] = rev
		body, _ = json.Marshal(fields)
		w := serveHTTP(h, "PATCH", "/v1/settings", string(body))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", raw, w.Code, w.Body)
		}
		got := serveHTTP(h, "GET", "/v1/settings", "")
		var values map[string]json.RawMessage
		if err := json.Unmarshal(got.Body.Bytes(), &values); err != nil {
			t.Fatal(err)
		}
		for key, value := range fields {
			if key != "revision" && string(values[key]) != string(value) {
				t.Fatalf("%s: got %s want %s", key, values[key], value)
			}
		}
	}
}
