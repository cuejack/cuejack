package task

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func relayKeyOf(c byte) string { return strings.Repeat(string(c), 64) }

var testKeys atomic.Uint64

// testKey is a relay key of no other test device: digits only, so never
// a relayKeyOf key.
func testKey() string { return fmt.Sprintf("%064d", testKeys.Add(1)) }

func TestRegisterRelayKey(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	pair := func(code string) Device {
		if _, err := s.EnrollDevice(ctx, "phone-"+code, hashOf(code), time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		d, _, err := s.PairDevice(ctx, hashOf(code), "", testKey())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a, b := pair("ca"), pair("cb")
	later := time.Now().Add(time.Minute)
	r1, confirmed, err := s.RegisterRelayKey(ctx, a.ID, relayKeyOf('a'), later)
	if err != nil || confirmed || r1.DeviceID != a.ID || r1.Name != a.Name {
		t.Fatalf("register = %+v %v %v", r1, confirmed, err)
	}
	if again, _, err := s.RegisterRelayKey(ctx, a.ID, relayKeyOf('a'), later); err != nil || again.ID != r1.ID {
		t.Fatalf("repeat = %+v %v", again, err)
	}
	if _, _, err := s.RegisterRelayKey(ctx, b.ID, relayKeyOf('a'), later); !errors.Is(err, ErrConflict) {
		t.Fatalf("same key for another device: %v", err)
	}
	r2, _, err := s.RegisterRelayKey(ctx, a.ID, relayKeyOf('b'), later)
	if err != nil || r2.ID == r1.ID {
		t.Fatalf("replace = %+v %v", r2, err)
	}
	if list, err := s.RelayKeyRequests(ctx); err != nil || len(list) != 1 || list[0].ID != r2.ID {
		t.Fatalf("pending = %+v %v", list, err)
	}
	if _, err := s.ConfirmRelayKey(ctx, r1.ID, relayKeyOf('a')); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replaced request: %v", err)
	}
	if _, err := s.ConfirmRelayKey(ctx, r2.ID, relayKeyOf('a')); !errors.Is(err, ErrConflict) {
		t.Fatalf("other key: %v", err)
	}
	if c, err := s.ConfirmRelayKey(ctx, r2.ID, relayKeyOf('b')); err != nil || c.ConfirmedAt == "" {
		t.Fatalf("confirm = %+v %v", c, err)
	}
	if d, err := s.DeviceByRelayKey(ctx, relayKeyOf('b'), time.Hour); err != nil || d.ID != a.ID || d.RelayKey != relayKeyOf('b') {
		t.Fatalf("by key = %+v %v", d, err)
	}
	if _, confirmed, err := s.RegisterRelayKey(ctx, a.ID, relayKeyOf('b'), later); err != nil || !confirmed {
		t.Fatalf("registered key = %v %v", confirmed, err)
	}
	if list, err := s.RelayKeyRequests(ctx); err != nil || len(list) != 0 {
		t.Fatalf("pending after = %+v %v", list, err)
	}
	if _, _, err := s.RegisterRelayKey(ctx, b.ID, relayKeyOf('b'), later); !errors.Is(err, ErrConflict) {
		t.Fatalf("a device's key: %v", err)
	}
	// An expired request is gone; a revoked device registers nothing.
	if _, _, err := s.RegisterRelayKey(ctx, b.ID, relayKeyOf('c'), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if list, err := s.RelayKeyRequests(ctx); err != nil || len(list) != 0 {
		t.Fatalf("expired listed = %+v %v", list, err)
	}
	r3, _, err := s.RegisterRelayKey(ctx, b.ID, relayKeyOf('d'), later)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeDevice(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := s.RelayKeyRequests(ctx); err != nil || len(list) != 0 {
		t.Fatalf("revoked listed = %+v %v", list, err)
	}
	if _, err := s.ConfirmRelayKey(ctx, r3.ID, relayKeyOf('d')); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("confirm revoked: %v", err)
	}
	if _, _, err := s.RegisterRelayKey(ctx, b.ID, relayKeyOf('e'), later); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("register revoked: %v", err)
	}
	for _, bad := range []string{"", strings.Repeat("A", 64), strings.Repeat("a", 62), strings.Repeat("g", 64)} {
		if _, _, err := s.RegisterRelayKey(ctx, a.ID, bad, later); !errors.Is(err, ErrInvalid) {
			t.Fatalf("key %q: %v", bad, err)
		}
	}
}

func TestPairWithKey(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if open, err := s.EnrollmentOpen(ctx); err != nil || open {
		t.Fatalf("open before = %v %v", open, err)
	}
	enroll := func(code string) {
		if _, err := s.EnrollDevice(ctx, "enrolled", hashOf(code), time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	enroll("c1")
	if open, err := s.EnrollmentOpen(ctx); err != nil || !open {
		t.Fatalf("open = %v %v", open, err)
	}
	d, ended, err := s.PairDevice(ctx, hashOf("c1"), "Robin's iPhone", relayKeyOf('a'))
	if err != nil || ended != "" || d.Name != "Robin's iPhone" || d.RelayKey != relayKeyOf('a') {
		t.Fatalf("paired = %+v %v", d, err)
	}
	if got, err := s.DeviceByRelayKey(ctx, relayKeyOf('a'), time.Hour); err != nil || got.ID != d.ID {
		t.Fatalf("by key = %+v %v", got, err)
	}
	if list, err := s.RelayKeyRequests(ctx); err != nil || len(list) != 0 {
		t.Fatalf("nothing waits = %+v %v", list, err)
	}
	// The same phone pairs again, active or revoked: a new device, and the
	// earlier one ends without its key.
	for _, revoke := range []bool{false, true} {
		if revoke {
			if _, err := s.RevokeDevice(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
		}
		code := fmt.Sprintf("again-%v", revoke)
		enroll(code)
		next, ended, err := s.PairDevice(ctx, hashOf(code), "phone", relayKeyOf('a'))
		if err != nil || next.ID == d.ID || ended != d.ID {
			t.Fatalf("revoked %v: pairs again = %+v %v", revoke, next, err)
		}
		if got, err := s.DeviceByRelayKey(ctx, relayKeyOf('a'), time.Hour); err != nil || got.ID != next.ID {
			t.Fatalf("revoked %v: by key = %+v %v", revoke, got, err)
		}
		list, err := s.Devices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range list {
			if o.ID == d.ID && (o.RevokedAt == "" || o.RelayKey != "") {
				t.Fatalf("revoked %v: the earlier device = %+v", revoke, o)
			}
		}
		d = next
	}
	enroll("c2")
	// Nor a key another device waits to have confirmed.
	old, _, err := s.PairDevice(ctx, hashOf("c2"), "", testKey())
	if err != nil || old.Name != "enrolled" {
		t.Fatalf("enrollment's name = %+v %v", old, err)
	}
	if _, _, err := s.RegisterRelayKey(ctx, old.ID, relayKeyOf('b'), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	enroll("c3")
	if _, _, err := s.PairDevice(ctx, hashOf("c3"), "", relayKeyOf('b')); !errors.Is(err, ErrConflict) {
		t.Fatalf("waiting key pairs: %v", err)
	}
	if _, _, err := s.PairDevice(ctx, hashOf("c3"), "tablet", relayKeyOf('c')); err != nil {
		t.Fatalf("unspent after conflict: %v", err)
	}
	for _, bad := range [][2]string{{"", "A"}, {"", ""}, {"two\nlines", relayKeyOf('e')}, {strings.Repeat("n", 129), relayKeyOf('e')}} {
		if _, _, err := s.PairDevice(ctx, hashOf("c9"), bad[0], bad[1]); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestRelaySettings(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if cur, err := s.Settings(ctx); err != nil || cur.RelayURL != "" || cur.Relay() != DefaultRelayURL {
		t.Fatalf("default = %+v %v", cur, err)
	}
	patch := func(u string) (Settings, error) {
		cur, err := s.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s.UpdateSettings(ctx, SettingsPatch{Revision: &cur.Revision, RelayURL: &u})
	}
	for _, good := range []string{"wss://relay.example.dev", "wss://relay.example.dev:8443/base", "ws://127.0.0.1:8787", "ws://localhost:1", "ws://[::1]:9"} {
		if got, err := patch(good); err != nil || got.RelayURL != good || got.Relay() != good {
			t.Fatalf("%s = %+v %v", good, got, err)
		}
	}
	for _, bad := range []string{"https://relay.example.dev", "ws://relay.example.dev", "wss://u:p@relay.example.dev", "wss://relay.example.dev/?q=1",
		"wss://relay.example.dev/#f", "wss://", "wss://relay.example.dev:0", "wss://relay example", "wss://relay.example.dev/" + strings.Repeat("a", 512)} {
		if _, err := patch(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("URL %q: %v", bad, err)
		}
	}
	// "" restores the default relay.
	if got, err := patch(""); err != nil || got.RelayURL != "" || got.Relay() != DefaultRelayURL {
		t.Fatalf("default again = %+v %v", got, err)
	}
}

// A ledger at the floor loses the registered relay route and its ticket
// generation; its other settings stay. A key that this build does not know
// (the removed pause) is ignored: the settings read, and new turns start.
func TestRelayRouteStep(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	if _, err := db.Exec(`INSERT INTO settings(id,revision,body) VALUES(1,4,'{"relayURL":"wss://relay.example.dev","relayRoute":"mini","relayTicketGeneration":2,"paused":true}')
		ON CONFLICT(id) DO UPDATE SET revision=excluded.revision, body=excluded.body`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var body string
	if err := s.db.QueryRow(`SELECT body FROM settings`).Scan(&body); err != nil || body != `{"relayURL":"wss://relay.example.dev","paused":true}` {
		t.Fatalf("body %s, %v", body, err)
	}
	if got, err := s.Settings(context.Background()); err != nil || !got.Enabled("fake") || got.Revision != 4 {
		t.Fatalf("settings %+v, %v", got, err)
	}
}
