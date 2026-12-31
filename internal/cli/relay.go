package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/task"
)

func init() {
	register(command{"relay", "check", "Check that a relay serves Cuejack: a table room probe at its /v1 answers 503 host away (URL, or else this computer's relay setting). To run your own relay, follow relay/README.md in the Cuejack source", relayCheck})
}

// probeRoom is a room that no host opens: its SHA-256 preimage is
// unknown, so a Cuejack relay answers a player 503 host away.
var probeRoom = strings.Repeat("0", 64)

// relayCheck is `relay check`. It reads the daemon only when
// no URL is given.
func relayCheck(ctx context.Context, e *env, args []string) error {
	f := e.flags("relay check", ownerOnly)
	target := f.idFlag("url", "the relay's URL, such as wss://relay.example.dev; default: this computer's relay setting")
	if err := f.parse(args); err != nil {
		return err
	}
	base := *target
	if base == "" {
		c := f.client()
		defer c.Close()
		s, err := c.Settings(ctx)
		if err != nil {
			return err
		}
		base = task.Settings(s).Relay()
	}
	if !task.RelayURLValid(base) {
		return fmt.Errorf("%q is not a relay URL: wss://HOST with an optional port and path (ws:// only on a loopback host), without credentials, query or fragment", base)
	}
	probe := strings.TrimSuffix(base, "/") + "/v1/table/" + probeRoom
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// A redirect is an answer, never followed: the check is of base.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ws, resp, err := websocket.Dial(dctx, probe, &websocket.DialOptions{HTTPClient: noRedirect})
	if err == nil {
		ws.CloseNow()
		return fmt.Errorf("%s admitted a player to a room that has no host: it is not a Cuejack relay", base)
	}
	if resp == nil {
		return fmt.Errorf("cannot reach %s: %v", base, err)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("%s answered the room probe with a redirect, HTTP %d to %q: check the relay at its own URL", base, resp.StatusCode, resp.Header.Get("Location"))
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	reason := strings.TrimSpace(string(b))
	if resp.StatusCode != 503 || reason != "host away" {
		return fmt.Errorf("%s answered the room probe with HTTP %d %q, not 503 \"host away\": it is not a Cuejack relay with table rooms. See relay/README.md in the Cuejack source", base, resp.StatusCode, reason)
	}
	return f.print(map[string]any{"relay": base, "ok": true}, func(w io.Writer) {
		fmt.Fprintf(w, "relay %s: ok (the room probe answered 503 host away)\n", base)
	})
}
