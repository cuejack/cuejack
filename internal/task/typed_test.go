package task

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// urls is typed entries without dial IPs.
func urls(us ...string) []TypedAddress {
	var out []TypedAddress
	for _, u := range us {
		out = append(out, TypedAddress{URL: u})
	}
	return out
}

func typedMachine(t *testing.T, s *Store) Machine {
	t.Helper()
	m, _, err := s.AddMachine(context.Background(), Machine{PairingID: "pai_00001", Name: "b", MachineID: "mch_" + strings.Repeat("b", 32),
		Address: "127.0.0.1:7443", Pin: strings.Repeat("c", 64), Fingerprint: strings.Repeat("d", 64)}, strings.Repeat("e", 64))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTypeAddress(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m := typedMachine(t, s)
	if m.Typed == nil || len(m.Typed) != 0 {
		t.Fatalf("a new pairing: %#v", m.Typed)
	}
	type_ := func(add, remove string) Machine {
		t.Helper()
		got, err := s.TypeAddress(ctx, m.PairingID, TypedAddress{URL: add}, remove)
		if err != nil {
			t.Fatalf("add %q remove %q: %v", add, remove, err)
		}
		return got
	}
	type_("wss://b.example", "")
	got := type_("wss://a.example:8443", "")
	if !slices.Equal(got.Typed, urls("wss://b.example", "wss://a.example:8443")) {
		t.Fatalf("two adds: %v", got.Typed)
	}
	if again := type_("wss://b.example", "wss://not.typed"); !slices.Equal(again.Typed, got.Typed) || again.UpdatedAt != got.UpdatedAt {
		t.Fatalf("a repeat changed the pairing: %+v", again)
	}
	// Remove and add in one call: the added one goes to the end.
	if got = type_("wss://b.example", "wss://b.example"); !slices.Equal(got.Typed, urls("wss://a.example:8443", "wss://b.example")) {
		t.Fatalf("remove and add: %v", got.Typed)
	}
	// A remove can name two texts (an entry's stored text and an
	// address's normalized form): each one that is there leaves.
	if two, err := s.TypeAddress(ctx, m.PairingID, TypedAddress{URL: "wss://c.example"}, "wss://a.example:8443", "wss://b.example"); err != nil ||
		!slices.Equal(two.Typed, urls("wss://c.example")) {
		t.Fatalf("two removes and an add: %v %v", two.Typed, err)
	}
	if _, err := s.TypeAddress(ctx, m.PairingID, TypedAddress{}, "a", "b", "c"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("three removes: %v", err)
	}
	got = type_("wss://b.example", "wss://c.example")
	got = type_("wss://a.example:8443", "")
	for i := len(got.Typed); i < MaxTyped; i++ {
		got = type_(fmt.Sprintf("wss://h%d.example", i), "")
	}
	if _, err := s.TypeAddress(ctx, m.PairingID, TypedAddress{URL: "wss://ninth.example"}, ""); !errors.Is(err, ErrTypedFull) {
		t.Fatalf("a ninth address: %v", err)
	}
	if again := type_("", ""); !slices.Equal(again.Typed, got.Typed) || len(again.Typed) != MaxTyped {
		t.Fatalf("after the refused ninth: %v", again.Typed)
	}
	if _, err := s.TypeAddress(ctx, "pai_none", TypedAddress{URL: "wss://a.example"}, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no pairing: %v", err)
	}
	// The bound holds in the ledger too.
	if _, err := s.write(`UPDATE machines SET typed_addresses='["1","2","3","4","5","6","7","8","9"]'`); err == nil {
		t.Fatal("the ledger stored nine typed addresses")
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if after, err := s.MachineByRef(ctx, "b"); err != nil || !slices.Equal(after.Typed, got.Typed) {
		t.Fatalf("after a reopen: %v %v", after.Typed, err)
	}
}

// An object of 8 long addresses with IPv6 dial IPs fits the column's bound.
func TestTypedAddressPin(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	m := typedMachine(t, s)
	type_ := func(add TypedAddress, remove ...string) Machine {
		t.Helper()
		got, err := s.TypeAddress(ctx, m.PairingID, add, remove...)
		if err != nil {
			t.Fatalf("add %+v remove %q: %v", add, remove, err)
		}
		return got
	}
	type_(TypedAddress{URL: "wss://a.example"})
	got := type_(TypedAddress{URL: "wss://b.example", Dial: "100.64.57.30"})
	want := []TypedAddress{{URL: "wss://a.example"}, {URL: "wss://b.example", Dial: "100.64.57.30"}}
	if !slices.Equal(got.Typed, want) {
		t.Fatalf("an add with a pin: %+v", got.Typed)
	}
	if again := type_(want[1]); again.UpdatedAt != got.UpdatedAt || !slices.Equal(again.Typed, want) {
		t.Fatalf("an exact repeat changed the pairing: %+v", again)
	}
	// Replace in place: the order stays.
	got = type_(TypedAddress{URL: "wss://a.example", Dial: "fd7a::1"})
	if want[0].Dial = "fd7a::1"; !slices.Equal(got.Typed, want) {
		t.Fatalf("a pin added to a typed address: %+v", got.Typed)
	}
	got = type_(TypedAddress{URL: "wss://a.example", Dial: "100.64.0.1"})
	if want[0].Dial = "100.64.0.1"; !slices.Equal(got.Typed, want) {
		t.Fatalf("a replaced pin: %+v", got.Typed)
	}
	got = type_(TypedAddress{URL: "wss://a.example"})
	if want[0].Dial = ""; !slices.Equal(got.Typed, want) {
		t.Fatalf("a removed pin: %+v", got.Typed)
	}
	var stored string
	if err := s.db.QueryRow(`SELECT typed_addresses FROM machines`).Scan(&stored); err != nil ||
		stored != `[{"url":"wss://a.example"},{"url":"wss://b.example","dial":"100.64.57.30"}]` {
		t.Fatalf("stored %s %v", stored, err)
	}
	if got = type_(TypedAddress{}, "wss://b.example"); !slices.Equal(got.Typed, want[:1]) {
		t.Fatalf("a remove of a pinned entry: %+v", got.Typed)
	}
	if _, err := s.TypeAddress(ctx, m.PairingID, TypedAddress{Dial: "100.64.0.1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a pin without an address: %v", err)
	}
	if _, err := s.TypeAddress(ctx, m.PairingID, TypedAddress{URL: "wss://c.example", Dial: strings.Repeat("1", 46)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a long pin: %v", err)
	}
	// 8 entries of 200 bytes, each with a long IPv6 dial IP, then a
	// ninth: refused.
	got = type_(TypedAddress{}, "wss://a.example")
	for i := range MaxTyped {
		u := fmt.Sprintf("wss://h%d.", i)
		got = type_(TypedAddress{URL: u + strings.Repeat("x", 200-len(u)), Dial: "fd7a:115c:a1e0:ab12:4843:cd96:6258:b240"})
	}
	if _, err := s.TypeAddress(ctx, m.PairingID, TypedAddress{URL: "wss://ninth.example", Dial: "100.64.0.1"}); !errors.Is(err, ErrTypedFull) {
		t.Fatalf("a ninth address: %v", err)
	}
	// A pin on a full list changes an entry, not the count.
	if got = type_(TypedAddress{URL: got.Typed[0].URL}); got.Typed[0].Dial != "" || len(got.Typed) != MaxTyped {
		t.Fatalf("a pin removed on a full list: %+v", got.Typed[0])
	}
}
