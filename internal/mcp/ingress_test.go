package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The ingress, end to end through a relay.
func TestCloudIngress(t *testing.T) {
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	relayURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dir := stateDir(t)
	options := daemonOptions{ingress: true}
	health := func() map[string]string {
		c := local.NewClient(dir, service.Owner)
		defer c.Close()
		h, err := c.Health(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	d := startRelayDaemon(t, dir, options)
	if h := health(); h["cloudMCP"] != "" {
		t.Fatalf("on by default: %v", h)
	}
	d.stop()

	s, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := s.Settings(context.Background())
	on := true
	if _, err := s.UpdateSettings(context.Background(), task.SettingsPatch{Revision: &cur.Revision, RelayURL: &relayURL, CloudIngress: &on}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	startRelayDaemon(t, dir, options)
	key, err := relay.LoadOrCreateMacKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	url := health()["cloudMCP"]
	if want := srv.URL + "/o/" + connector.IngressID(key) + "/mcp"; url != want || url != local.IngressBase(relayURL, key)+"/mcp" {
		t.Fatalf("cloudMCP = %q, want %q", url, want)
	}
	_, token := newGrant(t, dir, "cloud")
	c := newRemote(t, url, token, "cloud")
	var status int
	var m map[string]json.RawMessage
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		// 503 until the ingress socket is open.
		if status, m = c.request("tools/list", nil, nil); status != http.StatusServiceUnavailable || time.Now().After(deadline) {
			break
		}
	}
	if status != http.StatusOK || !strings.Contains(string(m["result"]), `"name":"delegate"`) {
		t.Fatalf("tools/list through the relay = %d %s", status, frame(m))
	}
	mirroredAliases(t, c)
	if status, _ := newRemote(t, url, "cjk_wrong", "cloud").request("tools/list", nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("a wrong token = %d", status)
	}
	base := strings.TrimSuffix(url, "/mcp")
	for _, path := range []string{"/v1/health", "/v1/settings", "/"} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
	}

	// Push through the relay: the stream is Server-Sent Events, active
	// first, then an event as it happens.
	h := c.join("chat")
	_, token2 := newGrant(t, dir, "other")
	other := newRemote(t, url, token2, "other")
	h2 := other.join("chat")
	if _, m := c.request("events/list", nil, nil); !strings.Contains(string(m["result"]), `"push"`) {
		t.Fatalf("events/list through the relay: %s", frame(m))
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "events/stream", "params": pollArgs(h, nil)})
	req, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	for k, v := range map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2026-07-28",
		"Authorization": "Bearer " + token, "Mcp-Method": "events/stream", "Mcp-Name": events.EventName} {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("events/stream through the relay: %d %s %s", res.StatusCode, res.Header.Get("Content-Type"), b)
	}
	sse := sseReader{t: t, r: bufio.NewReader(res.Body)}
	if m := sse.next(); string(m["method"]) != `"`+events.NotifyActive+`"` {
		t.Fatalf("first through the relay: %s", frame(m))
	}
	ok(t, other.tool("send", map[string]any{"handle": h2, "to": h, "text": "through the relay"}))
	var ev streamNote
	if m := sse.next(); string(m["method"]) != `"`+events.NotifyEvent+`"` || json.Unmarshal(m["params"], &ev) != nil || !strings.Contains(ev.Data.Text, "through the relay") {
		t.Fatalf("event through the relay: %s", frame(m))
	}
}
