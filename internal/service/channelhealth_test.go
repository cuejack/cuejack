package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay/route"
)

type fakeDeviceChannels []DeviceChannel

func (f fakeDeviceChannels) DeviceChannels() []DeviceChannel { return f }
func (f fakeDeviceChannels) EndDevice(string)                {}

func TestRuntimeChannelsOwnerOnly(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	e, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{})
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("ab", 32)
	if _, err := svc.PairDevice(ctx, Owner, PairRequest{Code: e.Code, Key: key, Name: "phone"}); err != nil {
		t.Fatal(err)
	}
	opened := time.Now().Add(-time.Minute).UTC()
	svc.SetDeviceChannels(fakeDeviceChannels{
		{Key: key, Route: "direct", Opened: opened},
		{Key: strings.Repeat("cd", 32), Route: "relay", Opened: opened},
	})
	if _, err := svc.Runtime(ctx, Agent); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent runtime: %v", err)
	}
	rt, err := svc.Runtime(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	if rt.Window != 64 || len(rt.Machines) != 0 || len(rt.Devices) != 1 {
		t.Fatalf("runtime channels = %+v %+v window %d", rt.Machines, rt.Devices, rt.Window)
	}
	if d := rt.Devices[0]; d.Name != "phone" || d.Route != "direct" || !d.Connected.Equal(opened) || !d.Ended.IsZero() || d.Calls != 0 {
		t.Fatalf("device = %+v", d)
	}
}

func TestMachineChannelNamesRoute(t *testing.T) {
	t.Parallel()
	var lat federation.Latency
	if c := machineChannel("mini", lat.Read(), nil); c.Route != "relay" || c.Host != "" || c.Calls != 0 || c.Other != nil {
		t.Fatalf("before a channel: %+v", c)
	}
	lat.Connected(time.Now(), route.KindRelay, "")
	lat.Observe(route.KindRelay, 400*time.Millisecond)
	lat.Observe(route.KindRelay, 500*time.Millisecond)
	if c := machineChannel("mini", lat.Read(), nil); c.Route != "relay" || c.Calls != 2 || c.LastMS != 500 || c.Other != nil {
		t.Fatalf("relay: %+v", c)
	}
	// A relay route with a known direct address lists its host.
	known := []federation.Address{{URL: "wss://mini.example:8443", Host: "mini.example:8443"}}
	if c := machineChannel("mini", lat.Read(), known); len(c.Known) != 1 || c.Known[0] != "mini.example:8443" {
		t.Fatalf("relay with a known address: %+v", c)
	}
	lat.Connected(time.Now(), route.KindDirect, "mini.example:8443")
	lat.Observe(route.KindDirect, 12*time.Millisecond)
	c := machineChannel("mini", lat.Read(), known)
	if c.Route != "direct" || c.Host != "mini.example:8443" || c.Calls != 1 || c.LastMS != 12 || c.Connects != 2 || c.Known != nil {
		t.Fatalf("direct: %+v", c)
	}
	if o := c.Other; o == nil || o.Route != "relay" || o.Calls != 2 || o.LastMS != 500 || o.P50MS != 400 || o.P95MS != 500 {
		t.Fatalf("the relay's window beside it: %+v", c.Other)
	}
}

type noChannel struct{}

func (noChannel) Close() error { return nil }

func TestWakeResetsRouteMemory(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	var mu sync.Mutex
	cur := make(chan struct{})
	fire := func() {
		mu.Lock()
		defer mu.Unlock()
		close(cur)
		cur = make(chan struct{})
	}
	svc.SetFederation(Federation{Wake: func() <-chan struct{} {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}})
	mem := svc.fed.RouteMemory
	if mem == nil {
		t.Fatal("the service has no route memory")
	}
	cooled := func() bool {
		t.Helper()
		res, err := route.Race(context.Background(), []route.Candidate[noChannel]{
			{Kind: route.KindDirect, Host: "stale.example", Dial: func(context.Context, func() bool) (noChannel, error) {
				return noChannel{}, errors.New("no answer")
			}},
			{Kind: route.KindRelay, Host: "relay", Dial: func(_ context.Context, confirm func() bool) (noChannel, error) {
				if !confirm() {
					return noChannel{}, errors.New("no claim")
				}
				return noChannel{}, nil
			}},
		}, route.Policy{Memory: mem, Peer: "pair_1"})
		if err != nil {
			t.Fatal(err)
		}
		res.End(route.EndChosen)
		return res.Attempts[0].Cooled
	}
	if cooled() {
		t.Fatal("a new address is in cooldown")
	}
	if !cooled() {
		t.Fatal("a failed address is not in cooldown")
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); svc.WatchRoutes(ctx) }()
	// A wake that fires before the watch took the signal is not heard,
	// as in the daemon; the next one is.
	deadline := time.Now().Add(10 * time.Second)
	for fire(); cooled(); fire() {
		if time.Now().After(deadline) {
			t.Fatal("the address stayed in cooldown after a wake")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done
}
