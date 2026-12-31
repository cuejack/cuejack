package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay/route"
)

// ChannelHealth is one channel's in-memory record as the owner reads it.
// Route is relay or direct: the newest channel's route; Host is a machine's
// direct address host. Connected is when the newest channel opened; Ended
// when one ended after it (zero: none, or still open). The latency fields
// are a machine's only, one window per route kind: the calls in the window
// of Route's kind, the newest call's round trip and the window's p50 and
// p95, in milliseconds; Other is the other kind's window when it has calls.
// Known is a relay route's direct hosts that a race would try now, typed
// and learned: known, not in use.
type ChannelHealth struct {
	Name      string       `json:"name"`
	Route     string       `json:"route"`
	Host      string       `json:"host,omitempty"`
	Connected time.Time    `json:"connected,omitzero"`
	Ended     time.Time    `json:"ended,omitzero"`
	Connects  int          `json:"connects,omitempty"`
	Calls     int          `json:"calls,omitempty"`
	LastMS    int64        `json:"lastMs,omitempty"`
	P50MS     int64        `json:"p50Ms,omitempty"`
	P95MS     int64        `json:"p95Ms,omitempty"`
	Other     *RouteWindow `json:"other,omitempty"`
	Known     []string     `json:"known,omitempty"`
}

// RouteWindow is the latency window of one route kind.
type RouteWindow struct {
	Route  string `json:"route"`
	Calls  int    `json:"calls"`
	LastMS int64  `json:"lastMs"`
	P50MS  int64  `json:"p50Ms"`
	P95MS  int64  `json:"p95Ms"`
}

// machineChannel is a paired machine's record as the owner reads it. A
// pairing whose channel never opened is listed as relay. known is the
// direct addresses a race would try now; a relay route lists their
// hosts.
func machineChannel(name string, r federation.LatencyRecord, known []federation.Address) ChannelHealth {
	out := ChannelHealth{Name: name, Route: route.KindRelay.String(), Connected: r.Connected, Ended: r.Ended, Connects: r.Connects}
	own, other, otherKind := r.Relay, r.Direct, route.KindDirect
	if r.Kind == route.KindDirect {
		out.Route, out.Host = route.KindDirect.String(), r.Host
		own, other, otherKind = r.Direct, r.Relay, route.KindRelay
	} else {
		for _, a := range known {
			out.Known = append(out.Known, a.Host)
		}
	}
	out.Calls, out.LastMS, out.P50MS, out.P95MS = own.Calls, own.Last.Milliseconds(), own.P50.Milliseconds(), own.P95.Milliseconds()
	if other.Calls > 0 {
		out.Other = &RouteWindow{Route: otherKind.String(), Calls: other.Calls, LastMS: other.Last.Milliseconds(),
			P50MS: other.P50.Milliseconds(), P95MS: other.P95.Milliseconds()}
	}
	return out
}

// DeviceChannel is a device key's newest native channel: Key
// is the relay key in hex, as the device record keeps it.
type DeviceChannel struct {
	Key    string
	Route  string
	Opened time.Time
	Ended  time.Time
}

// DeviceChannels is the RC server's record of the devices' channels.
type DeviceChannels interface {
	DeviceChannels() []DeviceChannel
	// EndDevice ends the live channel of the revoked device id with the
	// refusal, and returns once it ended or a bound passed. A channel of
	// another device with the same key stays.
	EndDevice(id string)
}

// SetDeviceChannels sets where the runtime health reads the devices'
// channels; without it the health lists none.
func (s *Service) SetDeviceChannels(d DeviceChannels) { s.deviceChannels = d }

// channelsHealth reads the paired machines' kept channels and the
// devices' channels, by name: only active pairings and devices not
// revoked, and only those with a record since this process started.
func (s *Service) channelsHealth(ctx context.Context) (machines, devices []ChannelHealth, err error) {
	machines, devices = []ChannelHealth{}, []ChannelHealth{}
	ms, err := s.store.Machines(ctx)
	if err != nil {
		return nil, nil, err
	}
	s.linkMu.Lock()
	for _, m := range ms {
		l := s.links[m.PairingID]
		if m.State != "active" || l == nil {
			continue
		}
		machines = append(machines, machineChannel(m.Name, l.lat.Read(), l.addrs.Candidates(typedOf(m.Typed))))
	}
	s.linkMu.Unlock()
	if s.deviceChannels == nil {
		return machines, devices, nil
	}
	ds, err := s.store.Devices(ctx)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]DeviceChannel{}
	for _, c := range s.deviceChannels.DeviceChannels() {
		seen[c.Key] = c
	}
	for _, d := range ds {
		c, ok := seen[d.RelayKey]
		if d.RevokedAt != "" || d.RelayKey == "" || !ok {
			continue
		}
		devices = append(devices, ChannelHealth{Name: d.Name, Route: c.Route, Connected: c.Opened, Ended: c.Ended})
	}
	byName := func(a, b ChannelHealth) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(machines, byName)
	slices.SortFunc(devices, byName)
	return machines, devices, nil
}
