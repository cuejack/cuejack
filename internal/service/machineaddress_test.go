package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// urlsOf is the URLs of typed entries.
func urlsOf(typed []federation.TypedAddress) []string {
	var out []string
	for _, t := range typed {
		out = append(out, t.URL)
	}
	return out
}

// A typed entry that an earlier parser stored and this one refuses (an IPv6
// address without brackets).
func TestLegacyTypedAddressLeaves(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	m := pairedB(t, s, true)
	ctx := context.Background()
	const old, bracketed = "wss://fd7a::1:8443", "wss://[fd7a::1]:8443"
	if _, err := federation.ParseAddress(old); err == nil {
		t.Fatalf("%s is an address: the test needs a stored text that is not one", old)
	}
	// What an earlier parser accepted is in the ledger as it stored it.
	if _, err := s.TypeAddress(ctx, m.PairingID, task.TypedAddress{URL: old}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{})
	if err != nil || !slices.Equal(urlsOf(got.Typed), []string{old}) || !slices.Equal(got.Unusable, []string{old}) {
		t.Fatalf("the read: %+v %v", got, err)
	}
	if c := (&federation.Addresses{}).Candidates(got.Typed); len(c) != 0 {
		t.Fatalf("the race tries %v", c)
	}
	list, err := svc.Machines(ctx, Owner)
	if err != nil || len(list.Paired) != 1 || !slices.Equal(list.Paired[0].UnusableAddresses, []string{old}) {
		t.Fatalf("machine list: %+v %v", list.Paired, err)
	}
	// The address in its valid form is another text: it removes nothing.
	if got, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Remove: bracketed}); err != nil || !slices.Equal(urlsOf(got.Typed), []string{old}) {
		t.Fatalf("removing the bracketed form: %+v %v", got, err)
	}
	// A text that is no address and no typed entry is refused.
	if _, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Remove: "wss://fd7a::9:8443"}); CodeOf(err) != InvalidArgument {
		t.Fatalf("removing a text that is not there and not an address: %v", err)
	}
	// An add is strict.
	if _, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Add: old}); CodeOf(err) != InvalidArgument {
		t.Fatalf("adding the unbracketed form: %v", err)
	}
	// The listed text removes the entry.
	if got, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Remove: old}); err != nil || len(got.Typed) != 0 || len(got.Unusable) != 0 {
		t.Fatalf("removing the listed text: %+v %v", got, err)
	}

	// The control: a bracketed entry is stored normalized and leaves by
	// any spelling of the address.
	if got, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Add: "WSS://[FD7A::1]:8443"}); err != nil ||
		!slices.Equal(urlsOf(got.Typed), []string{bracketed}) || len(got.Unusable) != 0 {
		t.Fatalf("adding the bracketed form: %+v %v", got, err)
	}
	if got, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Remove: "WSS://[FD7A::1]:8443"}); err != nil || len(got.Typed) != 0 {
		t.Fatalf("removing the bracketed entry: %+v %v", got, err)
	}

	// A full set of old entries: no add alone, but each call replaces one.
	var olds []string
	for i := range 8 {
		olds = append(olds, fmt.Sprintf("wss://fd7a::%d:8443", i+1))
		if _, err := s.TypeAddress(ctx, m.PairingID, task.TypedAddress{URL: olds[i]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Add: "wss://good.example"}); CodeOf(err) != Conflict {
		t.Fatalf("a ninth address: %v", err)
	}
	var want []string
	for i, o := range olds {
		add := fmt.Sprintf("wss://good%d.example", i)
		want = append(want, add)
		got, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Remove: o, Add: add})
		if err != nil || len(got.Typed) != 8 || slices.Contains(urlsOf(got.Typed), o) || !slices.Contains(urlsOf(got.Typed), add) {
			t.Fatalf("replacing %s: %+v %v", o, got, err)
		}
	}
	if !slices.Equal(urlsOf(got.Typed), want) || len(got.Unusable) != 0 || len((&federation.Addresses{}).Candidates(got.Typed)) != 8 {
		t.Fatalf("after the repair: %+v", got)
	}
}

func TestMachineAddressPin(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	m := pairedB(t, s, true)
	ctx := context.Background()
	call := func(in MachineAddressRequest) MachineAddresses {
		t.Helper()
		got, err := svc.MachineAddress(ctx, Owner, m.PairingID, in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		return got
	}
	const u = "wss://mbp.example.ts.net"
	got := call(MachineAddressRequest{Add: "WSS://MBP.example.ts.net:443", Dial: "100.64.57.30"})
	if !slices.Equal(got.Typed, []federation.TypedAddress{{URL: u, Dial: "100.64.57.30"}}) || got.PinChange != nil {
		t.Fatalf("an add with a pin: %+v", got)
	}
	if got = call(MachineAddressRequest{Add: u, Dial: "100.64.57.30"}); got.PinChange != nil || len(got.Typed) != 1 {
		t.Fatalf("an exact repeat: %+v", got)
	}
	call(MachineAddressRequest{Add: "wss://other.example"})
	got = call(MachineAddressRequest{Add: u, Dial: "FD7A:115C:A1E0:0::1"})
	if want := []federation.TypedAddress{{URL: u, Dial: "fd7a:115c:a1e0::1"}, {URL: "wss://other.example"}}; !slices.Equal(got.Typed, want) ||
		got.PinChange == nil || *got.PinChange != (PinChange{URL: u, From: "100.64.57.30", To: "fd7a:115c:a1e0::1"}) {
		t.Fatalf("a replaced pin: %+v %+v", got, got.PinChange)
	}
	got = call(MachineAddressRequest{Add: u})
	if got.Typed[0] != (federation.TypedAddress{URL: u}) || got.PinChange == nil || *got.PinChange != (PinChange{URL: u, From: "fd7a:115c:a1e0::1"}) {
		t.Fatalf("a removed pin: %+v %+v", got, got.PinChange)
	}
	// A pin on a listed address without one is no change of a pin.
	if got = call(MachineAddressRequest{Add: "wss://other.example", Dial: "100.64.0.9"}); got.PinChange != nil || got.Typed[1].Dial != "100.64.0.9" {
		t.Fatalf("a pin added to a listed address: %+v", got)
	}
	list, err := svc.Machines(ctx, Owner)
	if err != nil || len(list.Paired) != 1 || list.Paired[0].TypedAddresses[1] != (federation.TypedAddress{URL: "wss://other.example", Dial: "100.64.0.9"}) {
		t.Fatalf("machine list: %+v %v", list.Paired, err)
	}
	if got = call(MachineAddressRequest{Remove: "wss://other.example"}); len(got.Typed) != 1 || got.Typed[0].URL != u {
		t.Fatalf("a remove of a pinned entry: %+v", got)
	}
	for in, want := range map[MachineAddressRequest]string{
		{Dial: "100.64.0.1"}:                                "A dial IP needs the address",
		{Add: u, Dial: "mbp.example.ts.net"}:                "A dial IP is one IPv4 address",
		{Add: u, Dial: "100.64.0.1:443"}:                    "A dial IP is one IPv4 address",
		{Add: u, Dial: "fe80::1%en0"}:                       "A dial IP is one IPv4 address",
		{Add: "ws://127.0.0.1:7777", Dial: "127.0.0.1"}:     "Only a wss:// address can have a dial IP.",
		{Add: "wss://bad.example/path", Dial: "100.64.0.1"}: "An address is wss://host",
	} {
		_, err := svc.MachineAddress(ctx, Owner, m.PairingID, in)
		var se *Error
		if !errors.As(err, &se) || se.Code != InvalidArgument || !strings.Contains(se.Message, want) || !strings.Contains(se.Message, "Nothing was changed.") {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, err := svc.MachineAddress(ctx, Agent, m.PairingID, MachineAddressRequest{Add: u, Dial: "100.64.0.1"}); CodeOf(err) != PermissionDenied {
		t.Fatalf("an agent set a pin: %v", err)
	}
	// A full list: a pin change is allowed, a ninth address is not.
	for i := range 7 {
		call(MachineAddressRequest{Add: fmt.Sprintf("wss://h%d.example", i)})
	}
	if got = call(MachineAddressRequest{Add: "wss://h3.example", Dial: "100.64.0.3"}); len(got.Typed) != 8 || got.Typed[4].Dial != "100.64.0.3" {
		t.Fatalf("a pin on a full list: %+v", got.Typed)
	}
	if _, err := svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Add: "wss://ninth.example", Dial: "100.64.0.1"}); CodeOf(err) != Conflict {
		t.Fatalf("a ninth pinned address: %v", err)
	}
	if got, err := s.MachineByRef(ctx, m.PairingID); err != nil || len(got.Typed) != 8 || got.Typed[0] != (task.TypedAddress{URL: u}) {
		t.Fatalf("stored: %+v %v", got.Typed, err)
	}
}

func TestMachineAddressOneHost(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	m := pairedB(t, s, true)
	ctx := context.Background()
	if _, err := svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Add: "ws://127.0.0.1:7777"}); err != nil {
		t.Fatal(err)
	}
	_, err := svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Add: "wss://127.0.0.1:7777", Dial: "127.0.0.2"})
	var se *Error
	if !errors.As(err, &se) || se.Code != Conflict || !strings.Contains(se.Message, "has ws://127.0.0.1:7777 for this host") || !strings.Contains(se.Message, "Nothing was changed.") {
		t.Fatalf("a second URL of one host: %v", err)
	}
	got, err := svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Remove: "ws://127.0.0.1:7777", Add: "wss://127.0.0.1:7777", Dial: "127.0.0.2"})
	if err != nil || !slices.Equal(got.Typed, []federation.TypedAddress{{URL: "wss://127.0.0.1:7777", Dial: "127.0.0.2"}}) {
		t.Fatalf("remove and add: %+v %v", got, err)
	}
	if got, err = svc.MachineAddress(ctx, Owner, m.PairingID, MachineAddressRequest{Add: "wss://127.0.0.1:7777", Dial: "127.0.0.3"}); err != nil || got.PinChange == nil {
		t.Fatalf("a pin change of the same URL: %+v %v", got, err)
	}
}
