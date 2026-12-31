package rc_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/service"
)

// While another code is live, a key that waits for the owner's confirmation
// may open a channel only to pair; a read on it closes with 3, and the
// device's confirmed key still reads. A pending key taken as its device's key
// fails this test (the read gets 200). The first-call gate of a pairing
// channel (pairFirst) and the per-call key check both end such a read with
// close 3; without the gate the reader would only read on while the call's
// check runs, which no probe here sees without a race.
func TestPendingRelayKeyMayOnlyPair(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	key := genKey(t)
	if body := p.expect("register", "relay.key", `{"key":"`+hexKey(key)+`"}`, 200); !strings.Contains(body, `"pending"`) {
		t.Fatalf("registration %s", body)
	}
	r.enroll("another-phone")
	if err := r.server.AuthorizeRelayKey(context.Background(), key.PublicKey().Bytes()); err != nil {
		t.Fatal(err)
	}
	pending := r.connect(key)
	pending.callID("status.read", ``)
	pending.closed(relay.CloseRevoked)
	p.expect("the confirmed key", "status.read", ``, 200)
}

// The authenticated answers name where the phones' room is now, whatever a
// device paired with: a pairing, a key request and relay.room, on either
// route. A daemon that hosts no room names none.
func TestRelayIdentityInAnswers(t *testing.T) {
	t.Parallel()
	l := newLoopWith(t, rigOptions{defaultRelay: "wss://relay.example.dev"})
	r := l.r
	relayOf := func(body string) *service.PhoneRelay {
		t.Helper()
		var a struct {
			Relay *service.PhoneRelay `json:"relay"`
		}
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			t.Fatal(err)
		}
		return a.Relay
	}
	code := r.enroll("off")
	off := r.connect(genKey(t))
	if got := relayOf(off.expect("no room", "pair", `{"code":"`+code+`"}`, 200)); got != nil {
		t.Fatalf("no room: %+v", got)
	}
	off.expect("no room", "relay.room", ``, 404)

	r.svc.SetPhones(service.Phones{Key: func(context.Context) (*relay.MacKey, error) { return l.mac, nil },
		Open: func(context.Context) (string, func(), error) { return "wss://relay.example.dev", func() {}, nil }})
	want := service.PhoneRelay{MacKey: hex.EncodeToString(l.mac.Public().Bytes()), URL: "wss://relay.example.dev",
		Room: connector.RoomID(connector.RoomSecret(l.mac, service.PhoneRoomLabel))}
	code = r.enroll("phone")
	key := genKey(t)
	direct := r.connect(key)
	check := func(what string, p *peer, op, args string) {
		t.Helper()
		if got := relayOf(p.expect(what, op, args, 200)); got == nil || *got != want {
			t.Fatalf("%s: %+v, want %+v", what, got, want)
		}
	}
	check("pair", direct, "pair", `{"code":"`+code+`"}`)
	check("direct", direct, "relay.room", ``)
	check("own key", direct, "relay.key", `{"key":"`+hexKey(key)+`"}`)
	// The owner moves to another relay: the next answer names it.
	st, err := r.svc.Settings(context.Background(), service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	want.URL = "wss://own.example.dev"
	if _, err := r.svc.UpdateSettings(context.Background(), service.Owner, service.SettingsPatch{Revision: &st.Revision, RelayURL: &want.URL}); err != nil {
		t.Fatal(err)
	}
	check("direct, moved", direct, "relay.room", ``)
	conn, err := l.open(key)
	if err != nil {
		t.Fatal(err)
	}
	check("relayed, moved", newPeer(t, conn), "relay.room", ``)
}

func newMacKey(t *testing.T) *relay.MacKey {
	t.Helper()
	k, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return k
}
