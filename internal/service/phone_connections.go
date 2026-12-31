package service

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/cuejack/cuejack/internal/task"
)

// PhoneConnection is one record of a phone's connection to this Mac, as the
// phone sends it while its owner turned that on (rc-connection-record.md).
// Every field is a number, a flag or a value of a closed list: none can hold
// an address, a name, a key or an error's text. Times are milliseconds, but
// for Start: microseconds since 1970 on the phone's clock.
type PhoneConnection struct {
	Start     int64                  `json:"start"`
	Reason    string                 `json:"reason"`
	Network   string                 `json:"network,omitempty"`
	VPN       *bool                  `json:"vpn,omitempty"`
	Routes    []PhoneConnectionRoute `json:"routes"`
	Open      *int64                 `json:"open,omitempty"`
	View      *PhoneConnectionView   `json:"view,omitempty"`
	FirstView *int64                 `json:"firstView,omitempty"`
	Life      *int64                 `json:"life,omitempty"`
	PingP50   *int64                 `json:"pingP50,omitempty"`
	PingP95   *int64                 `json:"pingP95,omitempty"`
	End       string                 `json:"end"`
}

// PhoneConnectionRoute is one route the attempt could take.
type PhoneConnectionRoute struct {
	Kind    string               `json:"kind"`
	Outcome string               `json:"outcome"`
	Wait    *int64               `json:"wait,omitempty"`
	Connect *int64               `json:"connect,omitempty"`
	Steps   PhoneConnectionSteps `json:"steps"`
	Noise   *int64               `json:"noise,omitempty"`
}

// PhoneConnectionSteps are the socket's own steps inside Connect.
type PhoneConnectionSteps struct {
	Proxied bool   `json:"proxied"`
	DNS     *int64 `json:"dns,omitempty"`
	TCP     *int64 `json:"tcp,omitempty"`
	TLS     *int64 `json:"tls,omitempty"`
	Upgrade *int64 `json:"upgrade,omitempty"`
}

// PhoneConnectionView is the wait for the first view, and its size.
type PhoneConnectionView struct {
	Ask    int64 `json:"ask"`
	Answer int64 `json:"answer"`
	Apply  int64 `json:"apply"`
	Bytes  int64 `json:"bytes"`
}

// PhoneConnections is what a phone sends in one call.
type PhoneConnections struct {
	Connections []PhoneConnection `json:"connections"`
}

// UnmarshalJSON takes only what the phone's own form writes: a field that is
// missing, null, unknown or given twice refuses the whole call, so no value is
// read that the phone did not send.
func (p *PhoneConnections) UnmarshalJSON(b []byte) error {
	type plain PhoneConnections
	return decodeExact(b, (*plain)(p))
}

// The closed lists of a record: the phone's case names
// (testdata/connection-values.json, which both sides' tests read).
var phoneConnectionValues = struct {
	Reasons, Networks, Kinds, Outcomes, Ends []string
}{
	Reasons:  []string{"appStart", "returnToTheApp", "networkChange", "connectionLost", "callInTheBackground", "retry", "routeChange"},
	Networks: []string{"wifi", "cellular", "other", "none"},
	Kinds:    []string{"direct", "relay"},
	Outcomes: []string{"won", "slower", "cancelled", "notTried", "noAnswerInTime", "macNotOnTheRelay", "macBusy", "macNeedsAnUpdate", "refused",
		"connectionFailed", "answerNotValid"},
	Ends: []string{"closedInTheBackground", "phoneChangedNetworks", "noAnswerToAPing", "connectionBroke", "macClosedIt", "messageNotValid", "routeChanged",
		"machineForgotten", "startedAgain", "notConnected", "appStoppedFirst"},
}

// maxPhoneConnectionRoutes is what one race tries.
const maxPhoneConnectionRoutes = 4

// maxPhoneConnectionNumber is the greatest whole number that every JSON reader
// keeps exact.
const maxPhoneConnectionNumber = 1 << 53

func (c PhoneConnection) valid() bool {
	v := phoneConnectionValues
	number := func(list ...*int64) bool {
		return !slices.ContainsFunc(list, func(n *int64) bool { return n != nil && (*n < 0 || *n > maxPhoneConnectionNumber) })
	}
	if c.Start <= 0 || c.Routes == nil || !slices.Contains(v.Reasons, c.Reason) || (c.Network != "" && !slices.Contains(v.Networks, c.Network)) || !slices.Contains(v.Ends, c.End) ||
		len(c.Routes) > maxPhoneConnectionRoutes || !number(&c.Start, c.Open, c.FirstView, c.Life, c.PingP50, c.PingP95) {
		return false
	}
	if w := c.View; w != nil && !number(&w.Ask, &w.Answer, &w.Apply, &w.Bytes) {
		return false
	}
	return !slices.ContainsFunc(c.Routes, func(r PhoneConnectionRoute) bool {
		return !slices.Contains(v.Kinds, r.Kind) || !slices.Contains(v.Outcomes, r.Outcome) ||
			!number(r.Wait, r.Connect, r.Noise, r.Steps.DNS, r.Steps.TCP, r.Steps.TLS, r.Steps.Upgrade)
	})
}

var phoneConnectionMessages = messages{
	invalid:  "A connection record is not valid.",
	notFound: "This device is not paired, or it was revoked.",
}

// KeepPhoneConnections records what device deviceID sends of its connections,
// in its order; of two records with one start the first stays. The device id is the
// caller's own, from its channel key. Owner only.
func (s *Service) KeepPhoneConnections(ctx context.Context, role Role, deviceID string, in PhoneConnections) error {
	if err := require(role, Owner, "keeping a phone's connection records"); err != nil {
		return err
	}
	if len(in.Connections) == 0 {
		return translate(task.ErrInvalid, phoneConnectionMessages)
	}
	list := make([]task.PhoneConnection, 0, len(in.Connections))
	for _, c := range in.Connections {
		b, err := json.Marshal(c)
		if !c.valid() || err != nil {
			return translate(task.ErrInvalid, phoneConnectionMessages)
		}
		list = append(list, task.PhoneConnection{Start: c.Start, Body: b})
	}
	if err := s.store.KeepPhoneConnections(ctx, deviceID, list); err != nil {
		return translate(err, phoneConnectionMessages)
	}
	return nil
}

// DeviceConnection is a kept record with the device that sent it.
type DeviceConnection struct {
	DeviceID string `json:"deviceId"`
	Device   string `json:"device"`
	PhoneConnection
}

type DeviceConnectionList struct {
	Connections []DeviceConnection `json:"connections"`
}

// PhoneConnections reads the kept records of device deviceID, of every device
// when it is "": those that arrived last first. Owner only.
func (s *Service) PhoneConnections(ctx context.Context, role Role, deviceID string) (DeviceConnectionList, error) {
	if err := require(role, Owner, "reading phones' connection records"); err != nil {
		return DeviceConnectionList{}, err
	}
	list, err := s.store.PhoneConnections(ctx, deviceID)
	if err != nil {
		return DeviceConnectionList{}, translate(err, phoneConnectionMessages)
	}
	out := DeviceConnectionList{Connections: make([]DeviceConnection, 0, len(list))}
	for _, c := range list {
		d := DeviceConnection{DeviceID: c.DeviceID, Device: c.Device}
		if err := json.Unmarshal(c.Body, &d.PhoneConnection); err != nil {
			return DeviceConnectionList{}, translate(err, phoneConnectionMessages)
		}
		out.Connections = append(out.Connections, d)
	}
	return out, nil
}
