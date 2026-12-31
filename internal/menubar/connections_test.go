package menubar

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

func TestConnectionNeedNotifiesOnce(t *testing.T) {
	s := service.Status{Connections: []service.Connection{{Code: "K7Q-49M", Client: "ChatGPT", State: service.ConnectionWaiting}}}
	if Shape(plugins, s).Icon != "needs-you" {
		t.Fatal("a waiting connection does not show on the icon")
	}
	var p Policy
	p.Observe(service.Status{}, true, false, nil, nil)
	first := p.Observe(s, true, false, nil, nil)
	if len(first) != 1 || first[0].ID != "connection:K7Q-49M" || first[0].Title != "ChatGPT wants to use Cuejack" || !strings.Contains(first[0].Body, "K7Q-49M") {
		t.Fatalf("%+v", first)
	}
	if again := p.Observe(s, true, false, nil, nil); len(again) != 0 {
		t.Fatalf("told twice: %+v", again)
	}
}

func TestConnectionDecision(t *testing.T) {
	var decisions []service.ConnectionDecision
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/connections":
			json.NewEncoder(w).Encode(service.ConnectionList{Connections: []service.Connection{
				{Code: "K7Q-49M", Client: "ChatGPT", ClientHost: "chatgpt.com", State: service.ConnectionWaiting},
				{Code: "OLD-0000", Client: "x", State: service.ConnectionExpired}}})
		case "/v1/connections/K7Q-49M/decide":
			var in service.ConnectionDecision
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil {
				t.Error("wrong decision")
			}
			decisions = append(decisions, in)
			json.NewEncoder(w).Encode(service.Connection{Code: "K7Q-49M"})
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	approve := []byte(`{"action":"connection-decide","id":"K7Q-49M","value":true,"allMacs":true,"risky":"agents"}`)
	if err := c.Handle(t.Context(), approve, ui); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"ChatGPT", "chatgpt.com", "K7Q-49M", "All my Macs", "Let its agents decide", "same code"} {
		if !strings.Contains(ui.body, word) {
			t.Fatal("review omitted", word, ui.body)
		}
	}
	if len(decisions) != 0 {
		t.Fatal("wrote before confirmation")
	}
	ui.confirmed = true
	if err := c.Handle(t.Context(), approve, ui); err != nil {
		t.Fatal(err)
	}
	ui.body = ""
	if err := c.Handle(t.Context(), []byte(`{"action":"connection-decide","id":"K7Q-49M","value":false}`), ui); err != nil || ui.body != "" {
		t.Fatal("deny", err, ui.body)
	}
	if len(decisions) != 2 || !decisions[0].Approve || decisions[0].AllMacs == nil || !*decisions[0].AllMacs || decisions[0].Risky != "agents" ||
		decisions[1] != (service.ConnectionDecision{}) {
		t.Fatalf("%+v", decisions)
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"connection-decide","id":"OLD-0000","value":false}`), ui); err == nil || len(decisions) != 2 {
		t.Fatal("a request that no longer waits was decided", err)
	}
	for _, bad := range []string{
		`{"action":"connection-decide","id":"K7Q-49M"}`,
		`{"action":"connection-decide","id":"K7Q-49M","value":true}`,
		`{"action":"connection-decide","id":"K7Q-49M","value":true,"risky":"always"}`,
		`{"action":"connection-decide","id":"K7Q-49M","value":false,"allMacs":true}`,
		`{"action":"connection-decide","id":"../x","value":false}`,
		`{"action":"grant-scope","id":"grt_1","risky":"ask"}`,
		`{"action":"grant-scope","id":"grt_1","allMacs":false,"risky":""}`,
		`{"action":"grant-revoke","id":"grt_1","risky":"ask"}`,
	} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
}

func TestConnectedAgents(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	grants := []service.RemoteGrant{
		{ID: "grt_old", Name: "made by hand", CreatedAt: "2026-10-20T00:00:00Z", Risky: "ask"},
		{ID: "grt_used", Name: "ChatGPT", CreatedAt: "2026-10-01T00:00:00Z", UsedAt: "2026-10-29T11:58:00Z", Risky: "ask",
			Wakes: "MCP events", LastWakeAt: "2026-10-29T11:55:00.000000000Z"},
		{ID: "grt_gone", Name: "gone", CreatedAt: "2026-10-28T00:00:00Z", RevokedAt: "2026-10-28T01:00:00Z", Risky: "ask"},
		{ID: "grt_all", Name: "grok", CreatedAt: "2026-10-25T00:00:00Z", AllMacs: true, Risky: "never", Wakes: "a webhook"},
	}
	got := presentGrants(grants, now)
	lines := []string{}
	for _, g := range got {
		lines = append(lines, g.Initial+" "+g.Name+": "+g.Used)
		if g.Wakes != "" {
			lines = append(lines, g.Wakes)
		}
	}
	want := []string{"C ChatGPT: used 2 min ago", "Wakes by MCP events · last wake 5 min ago", "G grok: Not used", "Wakes by a webhook · no wake yet",
		"M made by hand: Not used"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("%q", lines)
	}

	var scopes []service.GrantScopeRequest
	var revokes int
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/grants":
			json.NewEncoder(w).Encode(service.GrantList{Grants: grants})
		case "/v1/grants/grt_used/scope":
			var in service.GrantScopeRequest
			json.NewDecoder(r.Body).Decode(&in)
			scopes = append(scopes, in)
			json.NewEncoder(w).Encode(grants[1])
		case "/v1/grants/grt_used/revoke":
			revokes++
			json.NewEncoder(w).Encode(grants[1])
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	if err := c.Handle(t.Context(), []byte(`{"action":"grant-scope","id":"grt_used","allMacs":true,"risky":"agents"}`), ui); err != nil {
		t.Fatal(err)
	}
	if len(scopes) != 1 || scopes[0] != (service.GrantScopeRequest{AllMacs: true, Risky: "agents"}) {
		t.Fatalf("%+v", scopes)
	}
	revoke := []byte(`{"action":"grant-revoke","id":"grt_used"}`)
	if err := c.Handle(t.Context(), revoke, ui); err != nil || revokes != 0 || !strings.Contains(ui.body, "ChatGPT") {
		t.Fatal("revoke without confirmation", err, revokes, ui.body)
	}
	ui.confirmed = true
	if err := c.Handle(t.Context(), revoke, ui); err != nil || revokes != 1 {
		t.Fatal(err, revokes)
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"grant-revoke","id":"grt_gone"}`), ui); err == nil || revokes != 1 {
		t.Fatal("a revoked grant was revoked again", err)
	}
}

func TestWebConnections(t *testing.T) {
	node := webNode(t)
	s := service.Status{Connections: []service.Connection{{Code: "K7Q-49M", Client: "ChatGPT", State: service.ConnectionWaiting}},
		CloudURL: "https://relay.example/m/abc/mcp"}
	m := Shape(plugins, s)
	m.Here = "mini"
	m.Grants = presentGrants([]service.RemoteGrant{{ID: "grt_1", Name: "ChatGPT", Risky: "ask"}}, time.Now())
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "connections").CombinedOutput(); err != nil {
		t.Fatalf("connections: %v\n%s", err, out)
	}
}

func TestOpenToAgentsSwitch(t *testing.T) {
	var patches []service.SettingsPatch
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/settings" || r.Method != "PATCH" {
			t.Error("unexpected route", r.Method, r.URL.Path)
			return
		}
		var in service.SettingsPatch
		_ = json.NewDecoder(r.Body).Decode(&in)
		patches = append(patches, in)
		json.NewEncoder(w).Encode(service.Settings{})
	}), Plugins: plugins}

	ui := &fakeUI{}
	on := []byte(`{"action":"open-to-agents","value":true,"revision":3}`)
	if err := c.Handle(t.Context(), on, ui); err != nil || len(patches) != 0 {
		t.Fatal("wrote before confirmation", err, patches)
	}
	for _, word := range []string{"relay", "code", "restarts"} {
		if !strings.Contains(ui.body, word) {
			t.Fatal("review omitted", word, ui.body)
		}
	}
	ui.confirmed = true
	if err := c.Handle(t.Context(), on, ui); err != nil || len(patches) != 1 || patches[0].CloudIngress == nil || !*patches[0].CloudIngress {
		t.Fatal(err, patches)
	}
	ui.confirmed, ui.body = false, ""
	if err := c.Handle(t.Context(), []byte(`{"action":"open-to-agents","value":false,"revision":4}`), ui); err != nil || len(patches) != 2 || *patches[1].CloudIngress || ui.body != "" {
		t.Fatal("off", err, patches, ui.body)
	}
}
