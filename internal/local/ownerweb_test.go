package local

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	ownerrelay "github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestOwnerWebListener(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-ownerweb-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var gotPort int
	var gotHosts []string
	var gotKey *ownerrelay.MacKey
	options := func(addr string) Options {
		return Options{Config: host.ProfilesConfig(plugins, []host.Profile{fakeProfile}), OwnerWebAddr: addr, RemoteAddr: "127.0.0.1:0",
			Remote: func(_ *service.Service, _ int) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "remote") })
			},
			OwnerWeb: func(_ *service.Service, port int, hosts []string, key *ownerrelay.MacKey) http.Handler {
				mu.Lock()
				gotPort, gotHosts, gotKey = port, hosts, key
				mu.Unlock()
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "owner web") })
			}}
	}
	run := func(o Options) (stop func() error) {
		return testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return ServeWithOptions(ctx, dir, ready, o) })
	}
	set := func(port int, hosts []string) {
		s, err := task.Open(filepath.Join(dir, "tasks.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		cur, _ := s.Settings(context.Background())
		if _, err := s.UpdateSettings(context.Background(), task.SettingsPatch{Revision: &cur.Revision, OwnerWebPort: &port, OwnerWebHosts: &hosts}); err != nil {
			t.Fatal(err)
		}
	}
	health := func() map[string]string {
		c := NewClient(dir, service.Owner)
		defer c.Close()
		h, err := c.Health(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	get := func(url string) string {
		res, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}

	// Off by default.
	stop := run(options(""))
	if h := health(); h["ownerWeb"] != "" || h["remoteMCP"] == "" || gotPort != 0 {
		t.Fatalf("on by default: %v", h)
	}
	stop()

	// On at the setting's port with the setting's hosts, apart from the
	// remote MCP endpoint.
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	set(port, []string{"mac.tail.ts.net"})
	stop = run(options(""))
	want := fmt.Sprintf("http://127.0.0.1:%d/", port)
	h := health()
	mu.Lock()
	if h["ownerWeb"] != want || gotPort != port || !slices.Equal(gotHosts, []string{"mac.tail.ts.net"}) {
		t.Fatalf("health %v, served %d %v", h, gotPort, gotHosts)
	}
	// The native channel needs the Mac key with the relay off.
	if key, err := ownerrelay.LoadOrCreateMacKey(dir); err != nil || gotKey == nil || gotKey.Fingerprint() != key.Fingerprint() {
		t.Fatalf("Mac key %v, %v", gotKey, err)
	}
	mu.Unlock()
	if h["remoteMCP"] == "" || strings.HasPrefix(h["remoteMCP"], want) {
		t.Fatalf("shares the remote MCP endpoint: %v", h)
	}
	if got := get(want + "mcp"); got != "owner web" {
		t.Fatalf("owner web = %q", got)
	}
	if got := get(h["remoteMCP"]); got != "remote" {
		t.Fatalf("remote = %q", got)
	}
	stop()

	// A port that another program has stops nothing else: health answers, the
	// port's state is said, no other port serves, and it comes back by itself.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port = busy.Addr().(*net.TCPAddr).Port
	set(port, nil)
	waiting := options("")
	waiting.PortRetry = 20 * time.Millisecond
	stop = run(waiting)
	taken := func() []service.PortTaken {
		t.Helper()
		c := NewClient(dir, service.Owner)
		defer c.Close()
		rt, err := c.Runtime(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return rt.PortsTaken
	}
	if got := taken(); !slices.Equal(got, []service.PortTaken{{Setting: service.PortOwnerWeb, Port: port}}) || health()["ownerWeb"] != "" {
		t.Fatalf("a busy port: %v, health %v", got, health())
	}
	c := NewClient(dir, service.Owner)
	defer c.Close()
	if st, err := c.Status(context.Background(), service.StatusRequest{}); err != nil || !slices.Equal(st.PortsTaken, []service.PortTaken{{Setting: service.PortOwnerWeb, Port: port}}) {
		t.Fatalf("status %+v, %v", st.PortsTaken, err)
	}
	busy.Close()
	for end := time.Now().Add(testenv.Scale(10 * time.Second)); len(taken()) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the free port does not serve")
		}
	}
	if got := get(health()["ownerWeb"]); got != "owner web" {
		t.Fatalf("after the port came free = %q", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	// The daemon stops while the port is still taken.
	if busy, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		t.Fatal(err)
	}
	stop = run(waiting)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	busy.Close()
	// Loopback only.
	for _, addr := range []string{"0.0.0.0:0", ":0", "localhost:0"} {
		if err := ServeWithOptions(context.Background(), dir, io.Discard, options(addr)); err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("%s: %v", addr, err)
		}
	}
}
