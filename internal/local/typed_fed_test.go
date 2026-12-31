package local_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A typed address, end to end.
func TestTypedAddressEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	relaySrv := httptest.NewServer(&devrelay.Server{})
	t.Cleanup(relaySrv.Close)
	proxy := newCutProxy(t, relaySrv.Listener.Addr().String())
	url := "ws://" + proxy.l.Addr().String()
	b := startDirectWith(t, directConfig{relay: url})
	a := startDirectWith(t, directConfig{relay: url})
	pairTo(t, a, b, "b")

	live := func(d *directDaemon) service.ChannelHealth {
		m := channelOf(t, d, "b")
		if m.Connected.IsZero() || !m.Ended.IsZero() {
			return service.ChannelHealth{}
		}
		return m
	}
	testenv.Eventually(t, "a relay channel to b", 30*time.Second, func() bool { return live(a).Route == "relay" })

	agent := local.NewClient(a.dir, service.Agent)
	t.Cleanup(agent.Close)
	var se *service.Error
	if _, err := agent.MachineAddress(ctx, "b", service.MachineAddressRequest{Add: "wss://b.example"}); !errors.As(err, &se) || se.Code != service.PermissionDenied {
		t.Fatalf("an agent typed an address: %v", err)
	}
	owner := a.owner()
	for _, bad := range []string{"wss://b.example/path", "https://b.example", "ws://b.example", "wss://user@b.example", strings.Repeat("a", 201)} {
		if _, err := owner.MachineAddress(ctx, "b", service.MachineAddressRequest{Add: bad}); !errors.As(err, &se) || se.Code != service.InvalidArgument ||
			!strings.Contains(se.Message, "Nothing was changed") {
			t.Fatalf("invalid %q: %v", bad, err)
		}
	}
	direct := "ws://" + strings.TrimPrefix(b.url, "http://")
	host := strings.TrimPrefix(direct, "ws://")
	out, err := owner.MachineAddress(ctx, "b", service.MachineAddressRequest{Add: direct})
	if err != nil || !slices.Equal(out.Typed, []federation.TypedAddress{{URL: direct}}) || len(out.Learned) != 0 {
		t.Fatalf("add: %+v %v", out, err)
	}
	// The change does not close the live channel.
	if m := live(a); m.Route != "relay" {
		t.Fatalf("the add changed the live channel: %+v", m)
	}
	// The next channel races the typed address and goes direct.
	direct1 := func(d *directDaemon) {
		t.Helper()
		testenv.Eventually(t, "a direct channel to b", 60*time.Second, func() bool {
			m := live(d)
			if m.Route == "relay" {
				proxy.cut()
				time.Sleep(300 * time.Millisecond)
			}
			return m.Route == "direct" && m.Host == host
		})
	}
	direct1(a)
	list, err := owner.Machines(ctx)
	if err != nil || len(list.Paired) != 1 || !slices.Equal(list.Paired[0].TypedAddresses, []federation.TypedAddress{{URL: direct}}) || len(list.Paired[0].LearnedAddresses) != 0 {
		t.Fatalf("machine list: %+v %v", list.Paired, err)
	}

	// A restart keeps the typed address, and it races again.
	if err := a.stop(); err != nil {
		t.Fatal(err)
	}
	a = startDirectWith(t, directConfig{relay: url, dir: a.dir})
	if out, err := a.owner().MachineAddress(ctx, "b", service.MachineAddressRequest{}); err != nil || !slices.Equal(out.Typed, []federation.TypedAddress{{URL: direct}}) {
		t.Fatalf("after a restart: %+v %v", out, err)
	}
	direct1(a)
}
