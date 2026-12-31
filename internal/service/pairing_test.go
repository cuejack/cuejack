package service

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// readPairing reads a pairing text as the iOS app does: the prefix, base64url
// without padding, one JSON object of known keys.
func readPairing(t *testing.T, text string) (Pairing, map[string]any) {
	t.Helper()
	body, ok := strings.CutPrefix(text, PairingPrefix)
	if !ok {
		t.Fatalf("no prefix: %q", text)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatal(err)
	}
	var p Pairing
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	_ = json.Unmarshal(raw, &keys)
	return p, keys
}

func TestPairingText(t *testing.T) {
	t.Parallel()
	path := freshPath(t, filepath.Join(t.TempDir(), "tasks.db"))
	st, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := New(st, host.Config{}, nil)
	ctx := context.Background()
	id, err := st.Identity(ctx)
	if err != nil {
		t.Fatal(err)
	}

	e, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	p, keys := readPairing(t, e.Pairing)
	if p.Code != e.Code || p.MachineID != id.MachineID || p.Name != HostName() || len(keys) != 3 {
		t.Fatalf("no routes: %+v %v", p, keys)
	}

	mac, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(mac.Public().Bytes())
	const direct, relayURL = "https://mac.example.ts.net/", "wss://relay.example.dev"
	phones := Phones{Direct: direct, Key: func(context.Context) (*relay.MacKey, error) { return mac, nil }}
	enroll := func() (Enrollment, error) {
		svc.SetPhones(phones)
		return svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
	}
	check := func(what string, want Pairing, fields int) {
		t.Helper()
		e, err := enroll()
		if err != nil {
			t.Fatal(what, err)
		}
		want.Code, want.MachineID, want.Name, want.MacKey = e.Code, id.MachineID, HostName(), key
		if e.Relay != relayHost(want.RelayURL) {
			t.Fatalf("%s: the owner reads relay %q", what, e.Relay)
		}
		if p, keys := readPairing(t, e.Pairing); p != want || len(keys) != fields {
			t.Fatalf("%s: %+v %v", what, p, keys)
		}
		// URL- and QR-safe: one line of base64url after the prefix.
		if !regexp.MustCompile(`^cjp2\.[A-Za-z0-9_-]+$`).MatchString(e.Pairing) {
			t.Fatalf("text = %q", e.Pairing)
		}
	}
	check("a daemon without a room", Pairing{Direct: direct}, 5)
	if r, err := svc.PhoneRelay(ctx); err != nil || r != nil {
		t.Fatalf("a relay without a room: %+v %v", r, err)
	}

	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	codes := func() (n int) {
		if err := db.QueryRow(`SELECT count(*) FROM enrollments`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The room is held open until this call's code is stored.
	held := 0
	phones.Open = func(context.Context) (string, func(), error) {
		held++
		before := codes()
		return relayURL, func() {
			if n := codes(); n != before+1 {
				t.Errorf("released with %d codes, %d before the call", n, before)
			}
			held--
		}, nil
	}
	room := connector.RoomID(connector.RoomSecret(mac, PhoneRoomLabel))
	check("both routes", Pairing{Direct: direct, RelayURL: relayURL, Room: room}, 7)
	phones.Direct = ""
	check("the room alone", Pairing{RelayURL: relayURL, Room: room}, 6)
	if held != 0 {
		t.Fatalf("%d holds left", held)
	}
	svc.SetPhones(phones)
	if r, err := svc.PhoneRelay(ctx); err != nil || r == nil || *r != (PhoneRelay{MacKey: key, URL: task.DefaultRelayURL, Room: room}) {
		t.Fatalf("the answer's relay: %+v %v", r, err)
	}

	// No room: a direct address that a phone can reach is enough for a code.
	phones.Open = func(context.Context) (string, func(), error) { return relayURL, nil, errors.New("SECRET") }
	phones.Direct = direct
	check("the relay away", Pairing{Direct: direct}, 5)
	before := codes()
	phones.Direct = ""
	for _, c := range []struct {
		err  error
		want string
	}{
		{errors.New("SECRET"), "The relay relay.example.dev does not answer. No code was made."},
		{&connector.RoomError{Status: 429, Reason: "too many room opens from this address"},
			"The relay relay.example.dev refused this computer: too many room opens from this address (HTTP 429). No code was made."},
		{&connector.RoomError{Status: 500, Reason: "SECRET"}, "The relay relay.example.dev refused this computer: other (HTTP 500). No code was made."},
	} {
		phones.Open = func(context.Context) (string, func(), error) { return relayURL, nil, c.err }
		var se *Error
		if _, err := enroll(); !errors.As(err, &se) || se.Code != Unavailable || se.Message != c.want {
			t.Fatalf("%v: %v", c.err, err)
		}
	}
	if n := codes(); n != before {
		t.Fatalf("%d codes without a route", n-before)
	}
}

// A pairing wakes the keeper of the phones' room once the device is stored.
func TestPairingWakesTheRoom(t *testing.T) {
	t.Parallel()
	st, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc, ctx := New(st, host.Config{}, nil), context.Background()
	e, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{})
	if err != nil {
		t.Fatal(err)
	}
	key, wakes := strings.Repeat("ab", 32), 0
	svc.SetPhones(Phones{Hosting: func() {
		wakes++
		if ds, err := st.Devices(ctx); err != nil || len(ds) != 1 || ds[0].RelayKey != key {
			t.Errorf("woken before the device: %+v %v", ds, err)
		}
	}})
	if _, err := svc.PairDevice(ctx, Owner, PairRequest{Code: e.Code, Key: key}); err != nil || wakes != 1 {
		t.Fatalf("%d wakes, %v", wakes, err)
	}
}
