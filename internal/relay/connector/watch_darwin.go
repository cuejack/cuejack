package connector

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"syscall"
	"time"
)

// watchNetwork reads the routing socket until ctx ends. A message about
// an unscoped default route starts a check of the default routes; other
// messages are ignored.
func watchNetwork(ctx context.Context, events chan<- event) error {
	fd, err := syscall.Socket(syscall.AF_ROUTE, syscall.SOCK_RAW, syscall.AF_UNSPEC)
	if err != nil {
		return err
	}
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return err
	}
	// Nonblocking, so the file uses the poller and Close ends the Read.
	f := os.NewFile(uintptr(fd), "route")
	stop := context.AfterFunc(ctx, func() { f.Close() })
	defer stop()
	defer f.Close()
	changed := make(chan struct{}, 1)
	go watchDefaults(ctx, readDefaults, changed, coalesce, events)
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		if err != nil {
			return err
		}
		if defaultRouteMessage(buf[:n]) {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	}
}

// defaultRouteMessage says whether a routing message adds, deletes or
// changes an unscoped route to 0.0.0.0 or :: (the default route, or a
// VPN's split default routes). Scoped default routes (one per utun,
// bridge or other interface), host routes, interface and address
// messages are not.
func defaultRouteMessage(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch b[3] {
	case syscall.RTM_ADD, syscall.RTM_DELETE, syscall.RTM_CHANGE:
	default:
		return false
	}
	for _, m := range routeMessages(b) {
		if _, _, ok := defaultRoute(m); ok {
			return true
		}
	}
	return false
}

// A gateway is one unscoped default route: its interface and gateway.
type gateway struct {
	index int
	via   string
}

// defaults are the unscoped default routes, sorted, per family. No
// route in either family is an unreachable network.
type defaults struct{ v4, v6 []gateway }

func (d defaults) none() bool { return len(d.v4) == 0 && len(d.v6) == 0 }

// defaultRoute gives the family (4 or 6) and gateway of m when m is an
// unscoped route to 0.0.0.0 or ::.
func defaultRoute(m *syscall.RouteMessage) (int, gateway, bool) {
	if m.Header.Flags&syscall.RTF_IFSCOPE != 0 {
		return 0, gateway{}, false
	}
	sas, err := syscall.ParseRoutingSockaddr(m)
	if err != nil || len(sas) <= syscall.RTAX_GATEWAY {
		return 0, gateway{}, false
	}
	g := gateway{index: int(m.Header.Index)}
	switch gw := sas[syscall.RTAX_GATEWAY].(type) {
	case *syscall.SockaddrInet4:
		g.via = net.IP(gw.Addr[:]).String()
	case *syscall.SockaddrInet6:
		g.via = net.IP(gw.Addr[:]).String()
	case *syscall.SockaddrDatalink:
		g.via = "link#" + strconv.Itoa(int(gw.Index))
	}
	switch dst := sas[syscall.RTAX_DST].(type) {
	case *syscall.SockaddrInet4:
		if dst.Addr == [4]byte{} {
			return 4, g, true
		}
	case *syscall.SockaddrInet6:
		if dst.Addr == [16]byte{} {
			return 6, g, true
		}
	}
	return 0, gateway{}, false
}

// routeMessages gives the route messages of b (one from the routing
// socket, or a table dump). It decodes their headers itself:
// syscall.ParseRoutingMessage converts each message's bytes to a larger
// struct, which the checkptr checks of -race reject for a short or a
// 4-byte aligned message.
func routeMessages(b []byte) []*syscall.RouteMessage {
	var out []*syscall.RouteMessage
	for len(b) >= 4 {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 4 || n > len(b) {
			break
		}
		m := b[:n]
		b = b[n:]
		if m[2] != syscall.RTM_VERSION || n < syscall.SizeofRtMsghdr {
			continue
		}
		switch m[3] {
		case syscall.RTM_ADD, syscall.RTM_DELETE, syscall.RTM_CHANGE, syscall.RTM_GET:
		default:
			continue
		}
		rm := &syscall.RouteMessage{Data: m[syscall.SizeofRtMsghdr:]}
		rm.Header.Msglen, rm.Header.Version, rm.Header.Type = uint16(n), m[2], m[3]
		rm.Header.Index = binary.NativeEndian.Uint16(m[4:])
		rm.Header.Flags = int32(binary.NativeEndian.Uint32(m[8:]))
		rm.Header.Addrs = int32(binary.NativeEndian.Uint32(m[12:]))
		out = append(out, rm)
	}
	return out
}

// parseDefaults reads the unscoped default routes from a routing table
// dump.
func parseDefaults(rib []byte) defaults {
	var d defaults
	for _, m := range routeMessages(rib) {
		if m.Header.Flags&syscall.RTF_UP == 0 {
			continue
		}
		family, g, ok := defaultRoute(m)
		if !ok {
			continue
		}
		if family == 4 {
			d.v4 = append(d.v4, g)
		} else {
			d.v6 = append(d.v6, g)
		}
	}
	order := func(a, b gateway) int {
		return cmp.Or(cmp.Compare(a.index, b.index), cmp.Compare(a.via, b.via))
	}
	slices.SortFunc(d.v4, order)
	slices.SortFunc(d.v6, order)
	return d
}

// readDefaults reads the unscoped default routes of the routing table.
func readDefaults() (defaults, error) {
	rib, err := syscall.RouteRIB(syscall.NET_RT_DUMP, 0)
	if err != nil {
		return defaults{}, err
	}
	return parseDefaults(rib), nil
}

// watchDefaults reads the default routes wait after the first signal on
// changed, so a burst of messages is one check, and sends an event when
// they differ from the last check: wakeMoved when a family's default
// route is on other interfaces than the last time it had one, otherwise
// wakeNetwork (a new gateway, or the network unreachable or reachable
// again).
func watchDefaults(ctx context.Context, read func() (defaults, error), changed <-chan struct{}, wait time.Duration, events chan<- event) {
	prev, _ := read()
	last := prev // per family, the last routes that were not none
	var due <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
			if due == nil {
				due = time.After(wait)
			}
			continue
		case <-due:
			due = nil
		}
		cur, err := read()
		if err != nil {
			continue
		}
		if e, ok := compareDefaults(prev, cur, last); ok {
			notify(ctx, events, e)
		}
		prev = cur
		if len(cur.v4) > 0 {
			last.v4 = cur.v4
		}
		if len(cur.v6) > 0 {
			last.v6 = cur.v6
		}
	}
}

// compareDefaults gives the event, if any, of a change from prev to cur;
// last holds each family's last routes that were not none.
func compareDefaults(prev, cur, last defaults) (event, bool) {
	if slices.Equal(prev.v4, cur.v4) && slices.Equal(prev.v6, cur.v6) {
		return event{}, false
	}
	for _, f := range [][2][]gateway{{last.v4, cur.v4}, {last.v6, cur.v6}} {
		was, now := interfaces(f[0]), interfaces(f[1])
		if len(was) > 0 && len(now) > 0 && !slices.Equal(was, now) {
			return event{wakeMoved, fmt.Sprintf("the default route moved from %s to %s", names(was), names(now))}, true
		}
	}
	switch {
	case cur.none():
		return event{wakeNetwork, "the network became unreachable"}, true
	case prev.none():
		return event{wakeNetwork, "the network is reachable again"}, true
	}
	return event{wakeNetwork, "the default route changed"}, true
}

// interfaces are the sorted distinct interface indexes of gs.
func interfaces(gs []gateway) []int {
	var out []int
	for _, g := range gs {
		out = append(out, g.index)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func names(ifs []int) string {
	s := ""
	for i, n := range ifs {
		if i > 0 {
			s += ","
		}
		if ifi, err := net.InterfaceByIndex(n); err == nil {
			s += ifi.Name
		} else {
			s += "interface " + strconv.Itoa(n)
		}
	}
	return s
}
