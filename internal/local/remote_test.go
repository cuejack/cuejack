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
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The remote MCP endpoint listens only when the owner's setting names a
// port, read at start, on 127.0.0.1 only; a port in use is waited for, never
// another port, and a non-loopback address is refused. Health names it.
func TestRemoteListener(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-remote-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var served atomic.Int64
	options := func(addr string) Options {
		return Options{Config: host.ProfilesConfig(plugins, []host.Profile{fakeProfile}), RemoteAddr: addr,
			Remote: func(_ *service.Service, port int) http.Handler {
				served.Store(int64(port))
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "remote") })
			}}
	}
	run := func(o Options) (stop func() error) {
		return testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return ServeWithOptions(ctx, dir, ready, o) })
	}
	setPort := func(port int) {
		s, err := task.Open(filepath.Join(dir, "tasks.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		cur, _ := s.Settings(context.Background())
		if _, err := s.UpdateSettings(context.Background(), task.SettingsPatch{Revision: &cur.Revision, RemoteMCPPort: &port}); err != nil {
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

	// Off by default.
	stop := run(options(""))
	if h := health(); h["remoteMCP"] != "" || served.Load() != 0 {
		t.Fatalf("on by default: %v", h)
	}
	stop()

	// On at the setting's port.
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	setPort(port)
	stop = run(options(""))
	want := fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
	if h := health(); h["remoteMCP"] != want || served.Load() != int64(port) {
		t.Fatalf("health %v, served %d", h, served.Load())
	}
	res, err := http.Get(want)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "remote" {
		t.Fatalf("%q", body)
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
	setPort(port)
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
	if got := taken(); !slices.Equal(got, []service.PortTaken{{Setting: service.PortRemoteMCP, Port: port}}) || health()["remoteMCP"] != "" {
		t.Fatalf("a busy port: %v, health %v", got, health())
	}
	c := NewClient(dir, service.Owner)
	defer c.Close()
	if st, err := c.Status(context.Background(), service.StatusRequest{}); err != nil || !slices.Equal(st.PortsTaken, []service.PortTaken{{Setting: service.PortRemoteMCP, Port: port}}) {
		t.Fatalf("status %+v, %v", st.PortsTaken, err)
	}
	busy.Close()
	for end := time.Now().Add(testenv.Scale(10 * time.Second)); len(taken()) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the free port does not serve")
		}
	}
	res, err = http.Get(health()["remoteMCP"])
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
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
	// Set to 0 while it waits, the port does not come up when it is free, and
	// is said to be off; the saved port again, it does.
	stop = run(waiting)
	set := func(port int) {
		t.Helper()
		cur, err := c.Settings(context.Background())
		if err == nil {
			_, err = c.UpdateSettings(context.Background(), service.SettingsPatch{Revision: &cur.Revision, RemoteMCPPort: &port})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	set(0)
	if got := taken(); len(got) != 0 {
		t.Fatalf("off, but taken: %v", got)
	}
	busy.Close()
	time.Sleep(10 * waiting.PortRetry)
	if h := health()["remoteMCP"]; h != "" {
		t.Fatalf("a port that was turned off serves: %s", h)
	}
	set(port)
	for end := time.Now().Add(testenv.Scale(10 * time.Second)); health()["remoteMCP"] == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the port that is saved again does not serve")
		}
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	// Loopback only.
	for _, addr := range []string{"0.0.0.0:0", ":0", "localhost:0"} {
		if err := ServeWithOptions(context.Background(), dir, io.Discard, options(addr)); err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("%s: %v", addr, err)
		}
	}
}
