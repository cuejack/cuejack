package connector

import (
	"context"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// An rtMsg is one routing message's content, as the routing socket and a
// table dump give it.
type rtMsg struct {
	typ   uint8
	flags int32
	index uint16
	dst   [4]byte // IPv4, or IPv6 :: when v6
	v6    bool
	gw    [4]byte // IPv4 gateway (none for v6)
}

const (
	en0, en7, utun4, bridge100 = 15, 22, 31, 26
	up                         = syscall.RTF_UP | syscall.RTF_GATEWAY
	scoped                     = up | syscall.RTF_IFSCOPE
)

// msg is r as the routing socket sends it.
func (r rtMsg) msg() []byte {
	var h syscall.RtMsghdr
	h.Version, h.Type, h.Flags, h.Index = syscall.RTM_VERSION, r.typ, r.flags, r.index
	h.Addrs = syscall.RTA_DST
	var sas []byte
	raw := func(p unsafe.Pointer, n uintptr) []byte { return append([]byte(nil), unsafe.Slice((*byte)(p), n)...) }
	if r.v6 {
		sa := syscall.RawSockaddrInet6{Len: syscall.SizeofSockaddrInet6, Family: syscall.AF_INET6}
		sas = raw(unsafe.Pointer(&sa), unsafe.Sizeof(sa))
	} else {
		sa := syscall.RawSockaddrInet4{Len: syscall.SizeofSockaddrInet4, Family: syscall.AF_INET, Addr: r.dst}
		sas = raw(unsafe.Pointer(&sa), unsafe.Sizeof(sa))
	}
	if r.gw != [4]byte{} {
		h.Addrs |= syscall.RTA_GATEWAY
		sa := syscall.RawSockaddrInet4{Len: syscall.SizeofSockaddrInet4, Family: syscall.AF_INET, Addr: r.gw}
		sas = append(sas, raw(unsafe.Pointer(&sa), unsafe.Sizeof(sa))...)
	}
	h.Msglen = uint16(unsafe.Sizeof(h)) + uint16(len(sas))
	return append(raw(unsafe.Pointer(&h), unsafe.Sizeof(h)), sas...)
}

// dump is a routing table dump of rs.
func dump(rs ...rtMsg) []byte {
	var b []byte
	for _, r := range rs {
		r.typ = syscall.RTM_GET
		b = append(b, r.msg()...)
	}
	return b
}

func TestDefaultRouteMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  []byte
		want bool
	}{
		{"default route added", rtMsg{typ: syscall.RTM_ADD, flags: up, index: en0, gw: [4]byte{10, 0, 0, 1}}.msg(), true},
		{"default route deleted", rtMsg{typ: syscall.RTM_DELETE, flags: up, index: en0}.msg(), true},
		{"default route changed", rtMsg{typ: syscall.RTM_CHANGE, flags: up, index: en0}.msg(), true},
		{"IPv6 default route", rtMsg{typ: syscall.RTM_ADD, flags: up, index: en0, v6: true}.msg(), true},
		{"utun scoped default", rtMsg{typ: syscall.RTM_ADD, flags: scoped, index: utun4, v6: true}.msg(), false},
		{"bridge scoped default", rtMsg{typ: syscall.RTM_DELETE, flags: scoped, index: bridge100}.msg(), false},
		{"host route", rtMsg{typ: syscall.RTM_ADD, flags: up, index: en0, dst: [4]byte{192, 168, 1, 7}}.msg(), false},
		{"interface", []byte{0, 0, syscall.RTM_VERSION, syscall.RTM_IFINFO}, false},
		{"new address", []byte{0, 0, syscall.RTM_VERSION, syscall.RTM_NEWADDR}, false},
		{"miss", []byte{0, 0, syscall.RTM_VERSION, syscall.RTM_MISS}, false},
		{"short", []byte{1}, false},
	} {
		if got := defaultRouteMessage(tc.msg); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The table's default routes are the unscoped ones that are
// up; and this machine's table reads.
func TestParseDefaults(t *testing.T) {
	d := parseDefaults(dump(
		rtMsg{flags: up, index: en0, gw: [4]byte{10, 0, 0, 2}},
		rtMsg{flags: scoped, index: bridge100},
		rtMsg{flags: scoped, index: utun4, v6: true},
		rtMsg{flags: syscall.RTF_GATEWAY, index: en7, gw: [4]byte{10, 0, 0, 1}}, // not up
		rtMsg{flags: up, index: en0, dst: [4]byte{192, 168, 1, 7}},
	))
	if want := []gateway{{en0, "10.0.0.2"}}; len(d.v4) != 1 || d.v4[0] != want[0] || len(d.v6) != 0 {
		t.Fatalf("defaults %+v, want v4 %+v only", d, want)
	}
	if _, err := readDefaults(); err != nil {
		t.Fatalf("read this machine's table: %v", err)
	}
}

// table is a routing table that the test changes and the watch reads,
// fed by injected routing messages.
type table struct {
	mu     sync.Mutex
	routes []rtMsg
	reads  atomic.Int32
}

func (tb *table) set(rs ...rtMsg) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	tb.routes = rs
}

func (tb *table) read() (defaults, error) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	tb.reads.Add(1)
	return parseDefaults(dump(tb.routes...)), nil
}

// Injected routing messages through the watch.
func TestWatchDefaults(t *testing.T) {
	wifi := rtMsg{flags: up, index: en0, gw: [4]byte{10, 0, 0, 2}}
	tb := &table{}
	tb.set(wifi, rtMsg{flags: scoped, index: bridge100})
	changed := make(chan struct{}, 1)
	events := make(chan event, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const wait = 30 * time.Millisecond
	go watchDefaults(ctx, tb.read, changed, wait, events)
	waitFor(t, "the first read", func() bool { return tb.reads.Load() == 1 })
	// send gives the watch the messages as the routing socket would.
	send := func(rs ...rtMsg) {
		for _, r := range rs {
			if defaultRouteMessage(r.msg()) {
				select {
				case changed <- struct{}{}:
				default:
				}
			}
		}
	}
	expect := func(step string, want wakeKind) {
		t.Helper()
		select {
		case e := <-events:
			if e.kind != want {
				t.Fatalf("%s: event %+v, want kind %d", step, e, want)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: no event", step)
		}
	}
	quiet := func(step string) {
		t.Helper()
		select {
		case e := <-events:
			t.Fatalf("%s: event %+v", step, e)
		case <-time.After(3 * wait):
		}
	}

	// utun and bridge churn: scoped routes come and go.
	for range 20 {
		tb.set(wifi, rtMsg{flags: scoped, index: utun4, v6: true}, rtMsg{flags: scoped, index: bridge100})
		send(rtMsg{typ: syscall.RTM_ADD, flags: scoped, index: utun4, v6: true},
			rtMsg{typ: syscall.RTM_DELETE, flags: scoped, index: bridge100},
			rtMsg{typ: syscall.RTM_ADD, flags: up, index: utun4, dst: [4]byte{100, 64, 0, 1}})
	}
	quiet("utun and bridge churn")
	if n := tb.reads.Load(); n != 1 {
		t.Fatalf("the churn read the table %d times", n-1)
	}

	// A burst that leaves the default route as it was: one read, no event.
	for range 10 {
		send(rtMsg{typ: syscall.RTM_CHANGE, flags: up, index: en0})
	}
	quiet("an unchanged default route")
	if n := tb.reads.Load(); n != 2 {
		t.Fatalf("a burst read the table %d times, want once", n-1)
	}

	// A new gateway on the same interface.
	wifi2 := rtMsg{flags: up, index: en0, gw: [4]byte{10, 27, 240, 1}}
	tb.set(wifi2)
	send(rtMsg{typ: syscall.RTM_CHANGE, flags: up, index: en0}, rtMsg{typ: syscall.RTM_CHANGE, flags: up, index: en0})
	expect("a new gateway", wakeNetwork)
	quiet("after a new gateway")

	// The network goes and comes back on the same interface.
	tb.set()
	send(rtMsg{typ: syscall.RTM_DELETE, flags: up, index: en0})
	expect("unreachable", wakeNetwork)
	tb.set(wifi2)
	send(rtMsg{typ: syscall.RTM_ADD, flags: up, index: en0})
	expect("reachable again", wakeNetwork)

	// The default route moves to another interface.
	tb.set(rtMsg{flags: up, index: en7, gw: [4]byte{192, 168, 0, 1}})
	send(rtMsg{typ: syscall.RTM_DELETE, flags: up, index: en0}, rtMsg{typ: syscall.RTM_ADD, flags: up, index: en7})
	expect("moved to en7", wakeMoved)

	// Gone, then back on another interface: a move.
	tb.set()
	send(rtMsg{typ: syscall.RTM_DELETE, flags: up, index: en7})
	expect("unreachable", wakeNetwork)
	tb.set(wifi)
	send(rtMsg{typ: syscall.RTM_ADD, flags: up, index: en0})
	expect("back on en0", wakeMoved)
}

// The routing socket opens, and the end of the context ends
// its read.
func TestWatchNetworkStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- watchNetwork(ctx, make(chan event, 1)) }()
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("the watch ended before its context: %v", err)
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the watch did not stop")
	}
}
