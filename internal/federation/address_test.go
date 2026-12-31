package federation

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestAddressParse(t *testing.T) {
	// The cases are shared with the phone's parser, so the two cannot
	// drift.
	raw, err := os.ReadFile("testdata/addresses.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Good []struct{ In, URL, Host string }
		Bad  []string
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Good) < 20 || len(vectors.Bad) < 40 {
		t.Fatalf("the vectors are short: %d good, %d bad", len(vectors.Good), len(vectors.Bad))
	}
	for _, v := range vectors.Good {
		if got, err := ParseAddress(v.In); err != nil || got.URL != v.URL || got.Host != v.Host || got.Dial.IsValid() || got.Hints != nil {
			t.Errorf("%q = %+v %v, want %s %s", v.In, got, err, v.URL, v.Host)
		}
	}
	for _, in := range vectors.Bad {
		if got, err := ParseAddress(in); err == nil {
			t.Errorf("%q was read as %+v", in, got)
		}
	}
	if len("wss://"+strings.Repeat("a", 194)) != MaxAddress {
		t.Fatal("the longest good vector is not MaxAddress bytes")
	}
}

func TestRoutesAdvertised(t *testing.T) {
	hosts := []string{"mini.example", "localhost:8443", "127.0.0.1", "MINI.example:443", "[::1]:9", "not a host", "h1", "h2:8443"}
	routes, cut := Routes(hosts)
	if want := []string{"wss://mini.example", "wss://h1", "wss://h2:8443"}; !slices.Equal(routes, want) || cut != 0 {
		t.Fatalf("routes = %v (cut %d), want %v", routes, cut, want)
	}
	var many []string
	for i := range 16 {
		many = append(many, "h"+string(rune('a'+i))+".example", "h"+string(rune('a'+i))+".example:443")
	}
	routes, cut = Routes(many)
	if len(routes) != MaxAddresses || cut != 8 || routes[0] != "wss://ha.example" || routes[7] != "wss://hh.example" {
		t.Fatalf("16 hosts, each twice: %v, cut %d", routes, cut)
	}
	if routes, cut := Routes(nil); routes != nil || cut != 0 {
		t.Fatalf("no host: %v %d", routes, cut)
	}
}

func TestHealthReplacesAddresses(t *testing.T) {
	urls := func(a *Addresses) []string {
		var out []string
		for _, c := range a.Candidates(nil) {
			out = append(out, c.URL)
		}
		return out
	}
	a := &Addresses{}
	if got := urls(a); got != nil {
		t.Fatalf("empty: %v", got)
	}
	a.Learn([]string{"wss://one.example", "https://not.an.address", "wss://two.example/path", "wss://two.example", "wss://one.example", "ws://lan.example"}, nil)
	if got := urls(a); !slices.Equal(got, []string{"wss://one.example", "wss://two.example"}) {
		t.Fatalf("learned: %v", got)
	}
	a.won("two.example")
	if got := urls(a); !slices.Equal(got, []string{"wss://two.example", "wss://one.example"}) {
		t.Fatalf("last success first: %v", got)
	}
	// The next answer replaces the set: an address it does not name is
	// gone, also the last success.
	a.Learn([]string{"wss://three.example", "wss://one.example"}, nil)
	if got := urls(a); !slices.Equal(got, []string{"wss://three.example", "wss://one.example"}) {
		t.Fatalf("replaced: %v", got)
	}
	a.Learn(nil, nil)
	if got := urls(a); len(got) != 0 {
		t.Fatalf("an empty answer kept %v", got)
	}
	var many []string
	for i := range 12 {
		many = append(many, "wss://h"+string(rune('a'+i))+".example")
	}
	a.Learn(many, nil)
	if got := urls(a); len(got) != MaxAddresses || got[7] != "wss://hh.example" {
		t.Fatalf("12 routes: %v", got)
	}
	var none *Addresses
	if none.Candidates(nil) != nil {
		t.Fatal("no address set has candidates")
	}
}

func TestTypedAddressesFirst(t *testing.T) {
	urls := func(a *Addresses, typed []TypedAddress) []string {
		var out []string
		for _, c := range a.Candidates(typed) {
			out = append(out, c.URL)
		}
		return out
	}
	typed := []TypedAddress{{URL: "wss://typed-b.example"}, {URL: "wss://typed-a.example:8443"}, {URL: "not an address"}, {URL: "wss://shared.example"}}
	var none *Addresses
	if got := urls(none, typed); !slices.Equal(got, []string{"wss://typed-b.example", "wss://typed-a.example:8443", "wss://shared.example"}) {
		t.Fatalf("typed only: %v", got)
	}
	a := &Addresses{}
	a.Learn([]string{"wss://one.example", "wss://shared.example", "wss://two.example"}, nil)
	a.won("two.example")
	want := []string{"wss://typed-b.example", "wss://typed-a.example:8443", "wss://shared.example", "wss://two.example", "wss://one.example"}
	if got := urls(a, typed); !slices.Equal(got, want) {
		t.Fatalf("typed, then learned:\n got %v\nwant %v", got, want)
	}
	// A typed address that won stays in the owner's place.
	a.won("typed-a.example:8443")
	want = []string{"wss://typed-b.example", "wss://typed-a.example:8443", "wss://shared.example", "wss://one.example", "wss://two.example"}
	if got := urls(a, typed); !slices.Equal(got, want) {
		t.Fatalf("a typed winner:\n got %v\nwant %v", got, want)
	}
	if got := a.Learned(); !slices.Equal(got, []string{"wss://one.example", "wss://shared.example", "wss://two.example"}) {
		t.Fatalf("learned: %v", got)
	}
}
