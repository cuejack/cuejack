package local

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire"
)

// refuseRelay refuses every descriptor, as the daemon's MCP server refuses
// a bad one.
type refuseRelay struct{ got *RelayDescriptor }

func (r refuseRelay) Accept(_ context.Context, d RelayDescriptor) (RelaySession, error) {
	*r.got = d
	return nil, &service.Error{Code: service.InvalidArgument, Message: "no"}
}

func TestRelayRouteIsAgentOnly(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	svc := service.New(s, host.ProfilesConfig(plugins, nil), nil)
	var got RelayDescriptor
	rs := newRelays(context.Background(), refuseRelay{got: &got}, 0)
	defer rs.close()
	relay := func(role service.Role, rs *relays, header map[string]string, body string) (int, service.Error) {
		r := httptest.NewRequest("POST", relayPath, strings.NewReader(body))
		r.Header.Set(wire.Header, wire.Text)
		for k, v := range header {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		newHandler(svc, role, Environment{}, rs, nil).ServeHTTP(w, r)
		var e service.Error
		_ = json.Unmarshal(w.Body.Bytes(), &e)
		return w.Code, e
	}
	ok := map[string]string{"Upgrade": relayUpgrade, headerRelayProtocol: "1"}
	if code, e := relay(service.Owner, rs, ok, `{"instance":"mcp-00"}`); code != http.StatusForbidden || e.Code != service.PermissionDenied {
		t.Fatalf("owner socket: %d %+v", code, e)
	}
	if code, e := relay(service.Agent, nil, ok, `{"instance":"mcp-00"}`); code != http.StatusServiceUnavailable || !strings.Contains(e.Message, "does not serve the MCP relay") {
		t.Fatalf("no MCP server: %d %+v", code, e)
	}
	if code, _ := relay(service.Agent, rs, map[string]string{headerRelayProtocol: "1"}, `{}`); code != http.StatusBadRequest {
		t.Fatalf("no upgrade: %d", code)
	}
	if code, e := relay(service.Agent, rs, map[string]string{"Upgrade": relayUpgrade, headerRelayProtocol: "2"}, `{}`); code != http.StatusUpgradeRequired ||
		!strings.Contains(e.Message, "relay protocol 1") {
		t.Fatalf("protocol 2: %d %+v", code, e)
	}
	// A bootstrap this daemon cannot read, as an older relay's with
	// codexHome, gets the same 426 as another protocol.
	for _, body := range []string{`{"instance":"mcp-00","role":"owner"}`, `{"instance":"mcp-review","client":"codex","codexHome":"/h"}`, `{"instance":1}`} {
		if code, e := relay(service.Agent, rs, ok, body); code != http.StatusUpgradeRequired || !strings.Contains(e.Message, "Restart the MCP client") {
			t.Fatalf("a bootstrap of another build %s: %d %+v", body, code, e)
		}
	}
	if code, e := relay(service.Agent, rs, ok, `{"instance":"mcp-00","join":true,"executor":true}`); code != http.StatusBadRequest || e.Message != "no" ||
		got != (RelayDescriptor{Instance: "mcp-00", Join: true, Executor: true}) {
		t.Fatalf("refused descriptor: %d %+v %+v", code, e, got)
	}
}
