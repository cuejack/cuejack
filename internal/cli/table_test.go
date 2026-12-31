package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/testenv"
)

// One daemon with no settings; the relay setting's default is a local
// relay here.
func TestTableCommands(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	relayURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	otherURL := "ws" + strings.TrimPrefix(other.URL, "http")
	moved := httptest.NewServer(http.RedirectHandler(srv.URL+"/v1/table/"+strings.Repeat("0", 64), http.StatusFound))
	defer moved.Close()
	movedURL := "ws" + strings.TrimPrefix(moved.URL, "http")
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return local.ServeWithOptions(ctx, dir, ready, local.Options{DefaultRelay: relayURL})
	})
	defer stop()
	var code string
	for _, c := range []struct {
		args []string
		want string
		fail bool
	}{
		{[]string{"table", "list"}, "owner key fingerprint", false},
		{[]string{"admin", "settings"}, "relay " + relayURL + " (default)", false},
		{[]string{"relay", "check"}, "relay " + relayURL + ": ok (the room probe answered 503 host away)", false},
		{[]string{"relay", "check", "https://relay.example.dev"}, "is not a relay URL", true},
		{[]string{"relay", "check", otherURL}, "answered the room probe with HTTP 404", true},
		{[]string{"relay", "check", movedURL}, "answered the room probe with a redirect, HTTP 302 to", true},
		{[]string{"relay", "check", "ws://127.0.0.1:1"}, "cannot reach ws://127.0.0.1:1", true},
		{[]string{"admin", "settings", "--table-port", "7450"}, "flag provided but not defined: -table-port", true},
		{[]string{"table", "list"}, "relay " + relayURL + " (the rooms of the tables you host)", false},
		{[]string{"table", "create", "pair", "--temporary"}, "go together", true},
		{[]string{"table", "create", "pair", "--expires", "2h"}, "go together", true},
		{[]string{"table", "create", "pair", "--temporary", "--expires", "30m"}, "1h to 30d", true},
		{[]string{"table", "create", "pair", "--temporary", "--expires", "31d"}, "1h to 30d", true},
		{[]string{"table", "create", "pair", "--as", "Robin", "--temporary", "--expires", "7d"}, "you host it as Robin, breaks up at", false},
		{[]string{"table", "show", "pair"}, "room at the relay: open since", false},
		{[]string{"table", "invite", "pair", "--once", "--reusable"}, "not both", true},
		{[]string{"table", "invite", "pair", "--reusable", "--expires", "2h"}, "admits any number of players", false},
		{[]string{"table", "show", "pair"}, "reusable, used 0 times", false},
		{[]string{"table", "leave", "pair"}, "you host table", true},
		{[]string{"table", "kick", "pair", "--player", "Bob"}, `no player "Bob"`, true},
		{[]string{"table", "join", "cjt1.eyJhIjoibWluaS50YWlsMTIzNC50cy5uZXQ6ODQ0MyJ9"}, "it must start with cjt2.", true},
		{[]string{"table", "join", "CODE"}, "a table you host", true},
		{[]string{"admin", "settings", "--relay-url", otherURL}, "you host 1 table on " + relayURL + "; close them first, or add --force", true},
		{[]string{"admin", "settings", "--relay-url", "default"}, "relay " + relayURL + " (default)", false},
		{[]string{"admin", "settings", "--relay-url", otherURL, "--force"}, "their players' codes still point to " + relayURL, false},
		{[]string{"admin", "settings"}, "relay " + otherURL, false},
		{[]string{"admin", "settings", "--relay-url", "default", "--force"}, "relay " + relayURL + " (default)", false},
		{[]string{"table", "close", "pair"}, "broke up", false},
		{[]string{"table", "list"}, "no tables", false},
	} {
		args := c.args
		if args[len(args)-1] == "CODE" {
			args = append(append([]string{}, args[:len(args)-1]...), code)
		}
		out, stderr, err := run(dir, args...)
		if (err != nil) != c.fail || !strings.Contains(strings.Join(strings.Fields(out+stderr+errText(err)), " "), c.want) {
			t.Errorf("%v: %v\n%s%s", args, err, out, stderr)
		}
		if i := strings.Index(out, "code cjt2."); i >= 0 {
			code = strings.Fields(out[i:])[1]
		}
	}
	if out, stderr, _ := run(dir, "admin", "--help"); !strings.Contains(out+stderr, "--open-to-agents") || strings.Contains(out+stderr, "--table-") {
		t.Errorf("admin help:\n%s%s", out, stderr)
	}
}
