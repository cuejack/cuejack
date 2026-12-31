package cli

import (
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

func TestDeviceConnectionsText(t *testing.T) {
	t.Parallel()
	n := func(v int64) *int64 { return &v }
	vpn := true
	var b strings.Builder
	printConnection(&b, service.DeviceConnection{Device: "phone", PhoneConnection: service.PhoneConnection{
		Start: 1798070400123456, Reason: "appStart", Network: "wifi", VPN: &vpn, End: "macClosedIt", FirstView: n(985), Open: n(5),
		View: &service.PhoneConnectionView{Ask: 0, Answer: 300, Apply: 10, Bytes: 32000},
		Routes: []service.PhoneConnectionRoute{{Kind: "direct", Outcome: "connectionFailed", Wait: n(0)},
			{Kind: "relay", Outcome: "won", Wait: n(1), Connect: n(350), Steps: service.PhoneConnectionSteps{TCP: n(100)}, Noise: n(320)}}}})
	_, rest, _ := strings.Cut(b.String(), " phone: ")
	want := `appStart, wifi, VPN, end macClosedIt: first view 985 ms
  direct connectionFailed: wait 0 ms
  relay won: wait 1 ms, connect 350 ms, TCP 100 ms, handshake 320 ms
  view: open 5 ms, ask 0 ms, answer 300 ms, apply 10 ms, 32000 bytes
`
	if rest != want {
		t.Fatalf("got\n%s", b.String())
	}
	b.Reset()
	printConnection(&b, service.DeviceConnection{Device: "phone", PhoneConnection: service.PhoneConnection{Start: 1, Reason: "retry", End: "notConnected"}})
	if !strings.HasSuffix(b.String(), "phone: retry, network unknown, end notConnected\n") {
		t.Fatalf("got %q", b.String())
	}
}
