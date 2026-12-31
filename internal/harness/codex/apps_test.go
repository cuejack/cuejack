package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAppEditPreservesOtherBytes(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"new", "# owner\r\n[apps.other]\r\nenabled = true", "# owner\r\n[apps.other]\r\nenabled = true\n[apps.a]\nenabled = false\n"},
		{"boolean", "[apps.'a'] # owner\r\n enabled\t= true # keep\r\n[apps.other]\nenabled=true\n", "[apps.'a'] # owner\r\n enabled\t= false # keep\r\n[apps.other]\nenabled=true\n"},
		{"missing-key", "[apps.a]\n# keep\nfoo = 1\n", "[apps.a]\nenabled = false\n# keep\nfoo = 1\n"},
		{"eof", "[apps.a]", "[apps.a]\nenabled = false\n"},
		{"root-dotted", "apps.a.enabled = true # keep\n", "apps.a.enabled = false # keep\n"},
		{"parent-dotted", "[apps]\na.foo = 1\n", "[apps]\na.enabled = false\na.foo = 1\n"},
		{"root-dotted-missing", "apps.a.foo = 1\n", "apps.a.enabled = false\napps.a.foo = 1\n"},
		{"implicit", "[apps.a.tools.foo]\nenabled = true\n", "[apps.a.tools.foo]\nenabled = true\n\n[apps.a]\nenabled = false\n"},
		{"already", "[apps.a]\nenabled = false # keep\n", "[apps.a]\nenabled = false # keep\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := disableApps(tc.before, []string{"a"})
			if err != nil || got != tc.after {
				t.Fatalf("%v\n%q\nwant %q", err, got, tc.after)
			}
			again, err := disableApps(got, []string{"a"})
			if err != nil || again != got {
				t.Fatalf("not idempotent: %v %q", err, again)
			}
		})
	}
}

func TestAppEditRefusesUnsafeShapesAtomically(t *testing.T) {
	for _, content := range []string{
		"apps = {}\n", "[apps]\na = {}\n", "[[apps.a]]\n", "[[apps]]\n", "[apps.a]\nenabled='true'\n",
		"[apps.a]\nenabled=true\nenabled=false\n", "[apps.a]\n[apps.a]\n", "[apps.a]\nenabled={}\n", "[apps.a.enabled]\n", "bad = \"unterminated",
	} {
		t.Run(content, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(ConfigPath(home), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			e := Entry{Command: "/bin/cuejack", StateDir: "/tmp/state", CodexHome: home, DisableApps: []string{"first", "a"}}
			if changed, err := Install(e); err == nil || changed {
				t.Fatalf("unsafe edit accepted: %v %v", changed, err)
			}
			b, _ := os.ReadFile(ConfigPath(home))
			if string(b) != content {
				t.Fatal("partial write")
			}
			if _, err := os.Stat(ConfigPath(home) + ".cuejack-backup"); !os.IsNotExist(err) {
				t.Fatal("backup on refusal")
			}
		})
	}
	for _, id := range []string{"", "_default", "a.b", "a\n"} {
		if _, err := disableApps("", []string{id}); err == nil {
			t.Fatalf("accepted id %q", id)
		}
	}
}

func TestAppInstallBackupRemovalAndConcurrentSave(t *testing.T) {
	home := t.TempDir()
	original := "[apps.a]\nenabled = true # mine\n[apps.other]\nenabled = true\n"
	os.WriteFile(ConfigPath(home), []byte(original), 0o640)
	e := Entry{Command: "/bin/cuejack", StateDir: "/tmp/state", CodexHome: home, DisableApps: []string{"a", "b"}}
	if changed, err := PlanInstall(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	b, _ := os.ReadFile(ConfigPath(home))
	if string(b) != original {
		t.Fatal("plan wrote config")
	}
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if changed, err := Install(e); err != nil || changed {
		t.Fatal(changed, err)
	}
	backup, _ := os.ReadFile(ConfigPath(home) + ".cuejack-backup")
	if string(backup) != original {
		t.Fatal("wrong first backup")
	}
	if _, err := Uninstall(home); err != nil {
		t.Fatal(err)
	}
	if st := InspectApps(home); st.State != "disabled" || !reflect.DeepEqual(st.IDs, []string{"a", "b"}) {
		t.Fatal("records must survive removal", st)
	}
	b, _ = os.ReadFile(ConfigPath(home))
	if !strings.Contains(string(b), "enabled = false # mine") || !strings.Contains(string(b), "[apps.b]\n"+appSettingMarker+"\nenabled = false") || !strings.Contains(string(b), "[apps.other]\nenabled = true") {
		t.Fatalf("removal: %s", b)
	}
	info, _ := os.Stat(ConfigPath(home))
	if info.Mode().Perm() != 0o640 {
		t.Fatal(info.Mode())
	}
	// The existing edit transaction must replan the app's boolean too.
	beforeCommit = func() {
		os.WriteFile(ConfigPath(home), []byte(original+"# concurrent\n"), 0o640)
		beforeCommit = func() {}
	}
	t.Cleanup(func() { beforeCommit = func() {} })
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(ConfigPath(home))
	if !strings.Contains(string(b), "# concurrent\n") || !strings.Contains(string(b), "enabled = false # mine") {
		t.Fatalf("concurrent save lost: %s", b)
	}
	if _, err := filepath.EvalSymlinks(ConfigPath(home)); err != nil {
		t.Fatal(err)
	}
}

func catalogClient(t *testing.T, answer func(string, map[string]any) (any, error)) *Client {
	t.Helper()
	var method string
	var params map[string]any
	var id int
	return &Client{
		send: func(_ context.Context, b []byte) error {
			var req struct {
				ID     int
				Method string
				Params map[string]any
			}
			if err := json.Unmarshal(b, &req); err != nil {
				return err
			}
			method, params, id = req.Method, req.Params, req.ID
			return nil
		},
		recv: func(_ context.Context, out any) error {
			result, err := answer(method, params)
			if err != nil {
				return err
			}
			b, _ := json.Marshal(map[string]any{"id": id, "result": result})
			return json.Unmarshal(b, out)
		}, closeFn: func() {},
	}
}

func inventoryTools(id, namespace string, sig []AppTool, nested bool) map[string]any {
	tools := map[string]any{}
	for _, tool := range sig {
		meta := map[string]any{"connector_id": id}
		if nested {
			meta = map[string]any{"_codex_apps": meta}
		}
		name := namespace + "." + tool.Name
		tools[name] = map[string]any{"name": name, "description": tool.Description, "_meta": meta}
	}
	return tools
}

func inventoryResponse(tools any) map[string]any {
	return map[string]any{"data": []any{map[string]any{"name": "codex_apps", "tools": tools}}}
}

func TestAppIdentityUsesPublicToolSignature(t *testing.T) {
	sig := []AppTool{{"join", "join signature"}, {"leave", "leave signature"}, {"delegate", "delegate signature"}}
	merge := func(groups ...map[string]any) map[string]any {
		all := map[string]any{}
		for _, tools := range groups {
			for key, tool := range tools {
				all[key] = tool
			}
		}
		return all
	}
	badTool := func(meta any) any {
		tools := inventoryTools("a", "cuejack", sig, false)
		for _, value := range tools {
			value.(map[string]any)["_meta"] = meta
		}
		return inventoryResponse(tools)
	}
	both := inventoryTools("a", "both", sig, false)
	for _, value := range both {
		value.(map[string]any)["_meta"].(map[string]any)["_codex_apps"] = map[string]any{"connector_id": "a"}
	}
	for _, tc := range []struct {
		name     string
		response any
		fail     bool
		want     []string
		bad      bool
	}{
		{"renamed-and-multiple", inventoryResponse(merge(inventoryTools("a", "renamed", sig, false), inventoryTools("b", "another_mac", sig, true))), false, []string{"a", "b"}, false},
		{"both-id-fields", inventoryResponse(both), false, []string{"a"}, false},
		{"name-only", inventoryResponse(inventoryTools("a", "cuejack", []AppTool{{"join", "unrelated"}}, false)), false, nil, true},
		{"no-match", inventoryResponse(inventoryTools("calendar", "calendar", []AppTool{{"list", "events"}}, false)), false, []string{}, false},
		{"partial", inventoryResponse(inventoryTools("a", "renamed", sig[:1], false)), false, nil, true},
		{"description-drift", inventoryResponse(inventoryTools("a", "cuejack", []AppTool{{"join", "join signaturE"}, sig[1], sig[2]}, false)), false, nil, true},
		{"split-connectors", inventoryResponse(merge(inventoryTools("a", "first", sig[:1], false), inventoryTools("b", "second", sig[1:], false))), false, nil, true},
		{"conflict-after-match", inventoryResponse(merge(inventoryTools("a", "real", sig, false), inventoryTools("b", "cuejack", []AppTool{{"join", "other"}}, false))), false, nil, true},
		{"duplicate-signature", inventoryResponse(merge(inventoryTools("a", "first", sig, false), inventoryTools("a", "second", sig[:1], false))), false, nil, true},
		{"missing-metadata", badTool(nil), false, nil, true},
		{"missing-id", badTool(map[string]any{}), false, nil, true},
		{"invalid-id", badTool(map[string]any{"connector_id": "a.b"}), false, nil, true},
		{"default-id", badTool(map[string]any{"connector_id": "_default"}), false, nil, true},
		{"conflicting-ids", badTool(map[string]any{"connector_id": "a", "_codex_apps": map[string]any{"connector_id": "b"}}), false, nil, true},
		{"wrong-id-type", badTool(map[string]any{"connector_id": 123}), false, nil, true},
		{"empty-inventory", inventoryResponse(map[string]any{}), false, nil, true},
		{"missing-tools", map[string]any{"data": []any{map[string]any{"name": "codex_apps"}}}, false, nil, true},
		{"tool-error", map[string]any{"data": []any{map[string]any{"name": "codex_apps", "tools": inventoryTools("a", "renamed", sig, false), "toolsError": "failed"}}}, false, nil, true},
		{"missing-server", map[string]any{"data": []any{}}, false, nil, true},
		{"wrong-server", map[string]any{"data": []any{map[string]any{"name": "another", "tools": inventoryTools("a", "renamed", sig, false)}}}, false, nil, true},
		{"repeated-server", map[string]any{"data": []any{map[string]any{"name": "codex_apps", "tools": inventoryTools("a", "first", sig, false)}, map[string]any{"name": "codex_apps", "tools": inventoryTools("b", "second", sig, false)}}}, false, nil, true},
		{"malformed-list", map[string]any{}, false, nil, true},
		{"transport-loss", nil, true, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := catalogClient(t, func(method string, p map[string]any) (any, error) {
				if method != "mcpServerStatus/list" || p["serverName"] != "codex_apps" || p["detail"] != "toolsAndAuthOnly" || len(p) != 2 {
					t.Fatalf("unexpected call: %s %v", method, p)
				}
				if tc.fail {
					return nil, errors.New("lost")
				}
				return tc.response, nil
			})
			got, err := cuejackApps(context.Background(), c, sig)
			if (err != nil) != tc.bad || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%v %v", got, err)
			}
		})
	}
}

// An app table outlives the MCP block; its separator must outlive it too.
func TestAppSettingsSurviveRemovalWithoutFinalNewline(t *testing.T) {
	home := t.TempDir()
	original := "model = 'owner'"
	if err := os.WriteFile(ConfigPath(home), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	e := Entry{Command: "/bin/cuejack", StateDir: "/tmp/state", CodexHome: home, DisableApps: []string{"a"}}
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(home); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ConfigPath(home))
	if string(b) != original+"\n[apps.a]\n"+appSettingMarker+"\nenabled = false\n" {
		t.Fatalf("%q", b)
	}
	if _, err := scanTOML(string(b)); err != nil {
		t.Fatal(err)
	}
}

func TestAppInventoryPagination(t *testing.T) {
	sig := []AppTool{{"join", "j"}, {"leave", "l"}, {"delegate", "d"}}
	calls := 0
	c := catalogClient(t, func(method string, p map[string]any) (any, error) {
		calls++
		if method != "mcpServerStatus/list" || p["serverName"] != "codex_apps" || p["detail"] != "toolsAndAuthOnly" {
			t.Fatal(method, p)
		}
		if calls == 1 {
			return map[string]any{"data": []any{}, "nextCursor": "next"}, nil
		}
		if p["cursor"] != "next" {
			t.Fatal(p)
		}
		return inventoryResponse(inventoryTools("a", "renamed", sig, true)), nil
	})
	ids, err := cuejackApps(context.Background(), c, sig)
	if err != nil || !reflect.DeepEqual(ids, []string{"a"}) || calls != 2 {
		t.Fatal(ids, calls, err)
	}
	c = catalogClient(t, func(method string, p map[string]any) (any, error) {
		return map[string]any{"data": []any{}, "nextCursor": "same"}, nil
	})
	if _, err := cuejackApps(context.Background(), c, sig); err == nil || !strings.Contains(err.Error(), "repeated its cursor") {
		t.Fatal("accepted a repeated cursor", err)
	}
}

func TestAppInventoryIncludesDeveloperApps(t *testing.T) {
	sig := []AppTool{{"join", "j"}, {"leave", "l"}, {"delegate", "d"}}
	tools := inventoryTools("asdk_app_synthetic", "renamed", sig, true)
	for i := 0; i < 297; i++ {
		name := fmt.Sprintf("tool_%d", i)
		tools[name] = map[string]any{"name": name, "description": "unrelated", "_meta": map[string]any{"connector_id": fmt.Sprintf("connector_%d", i%9)}}
	}
	calls := 0
	c := catalogClient(t, func(method string, p map[string]any) (any, error) {
		calls++
		if method != "mcpServerStatus/list" || p["serverName"] != "codex_apps" {
			t.Fatal("developer apps must not depend on app/list or app/read", method, p)
		}
		return inventoryResponse(tools), nil
	})
	start := time.Now()
	ids, err := cuejackApps(context.Background(), c, sig)
	if err != nil || !reflect.DeepEqual(ids, []string{"asdk_app_synthetic"}) || calls != 1 {
		t.Fatal(ids, calls, err)
	}
	t.Logf("300 tools from 10 connectors, including a developer app: one inventory RPC, %v (synthetic)", time.Since(start))
}

func TestRecordedAppSettings(t *testing.T) {
	for _, before := range []string{
		"# owner\r\n[apps.'a']\r\n enabled\t= true # keep\r\n",
		"apps.a.enabled = true # keep\n",
		"[apps]\na.enabled = true\n",
		"[apps.a]\nenabled = false",
	} {
		t.Run(before, func(t *testing.T) {
			home := t.TempDir()
			os.WriteFile(ConfigPath(home), []byte(before), 0o600)
			if st := InspectApps(home); st.State != "unverified" || !strings.Contains(st.Detail, "run cuejack integrate codex to check") {
				t.Fatal("unmarked owner setting proves no Cuejack identity", st)
			}
			after, err := disableRecordedApps(before, []string{"a"})
			if err != nil {
				t.Fatal(err)
			}
			// Apart from the exact boolean and marker, every byte remains.
			want, _ := disableApps(before, []string{"a"})
			if strings.ReplaceAll(after, appSettingMarker+"\n", "") != want {
				t.Fatal("changed owner bytes", after)
			}
			again, err := disableRecordedApps(after, []string{"a"})
			if err != nil || again != after {
				t.Fatal("not idempotent", again, err)
			}
			os.WriteFile(ConfigPath(home), []byte(after), 0o600)
			if st := InspectApps(home); st.State != "disabled" || !reflect.DeepEqual(st.IDs, []string{"a"}) {
				t.Fatal(st)
			}
			os.WriteFile(ConfigPath(home), []byte(strings.Replace(after, "false", "true", 1)), 0o600)
			if st := InspectApps(home); st.State != "enabled" {
				t.Fatal("owner re-enabled app", st)
			}
			for _, bad := range []string{
				strings.Replace(after, "false", "'false'", 1),
				after + "\n[apps.a]\nenabled = false\n",
				"note = '''\n" + appSettingMarker + "\napps.a.enabled = false\n'''\n",
			} {
				os.WriteFile(ConfigPath(home), []byte(bad), 0o600)
				if st := InspectApps(home); st.State != "unverified" {
					t.Fatal("malformed or quoted evidence", st)
				}
			}
		})
	}
}

// A setup's edit is planned again on what the owner saved meanwhile: a setting
// that stands there then stays, and only what the written edit turned off is told.
func TestSetupEditKeepsASettingSavedBeforeTheRetry(t *testing.T) {
	home := t.TempDir()
	var off []string
	e := Entry{Command: "/bin/cuejack", StateDir: "/tmp/state", CodexHome: home, DisableApps: []string{"a", "b"}, AppsOff: &off}
	const saved = "[apps.a]\nenabled = true\n"
	beforeCommit = func() {
		beforeCommit = func() {}
		if !reflect.DeepEqual(off, []string{"a", "b"}) {
			t.Errorf("the first plan turns off %v", off)
		}
		os.WriteFile(ConfigPath(home), []byte(saved), 0o600)
	}
	t.Cleanup(func() { beforeCommit = func() {} })
	if changed, err := Install(e); err != nil || !changed || !reflect.DeepEqual(off, []string{"b"}) {
		t.Fatal(changed, err, off)
	}
	b, _ := os.ReadFile(ConfigPath(home))
	if !strings.HasPrefix(string(b), saved) || !strings.Contains(string(b), "[apps.b]\n"+appSettingMarker+"\nenabled = false\n") {
		t.Fatalf("%s", b)
	}
	// The explicit command turns a verified app off, whatever stands there.
	e.AppsOff = nil
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	if st := InspectApps(home); st.State != "disabled" || !reflect.DeepEqual(st.IDs, []string{"a", "b"}) {
		t.Fatal(st)
	}
}
