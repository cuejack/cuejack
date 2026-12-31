package rc_test

import (
	"context"
	"crypto/ecdh"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
)

func hexKey(k *ecdh.PrivateKey) string { return hex.EncodeToString(k.PublicKey().Bytes()) }

func TestChannelRelayKey(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	p, old := r.device("phone")
	_, tablet := r.device("tablet")
	next := genKey(t)
	var first, again service.RelayKeyRegistration
	json.Unmarshal([]byte(p.expect("register", "relay.key", `{"key":"`+hexKey(next)+`"}`, 200)), &first)
	json.Unmarshal([]byte(p.expect("repeat", "relay.key", `{"key":"`+hexKey(next)+`"}`, 200)), &again)
	if first.State != "pending" || first.RequestID == "" || first.Fingerprint != relay.Fingerprint(next.PublicKey().Bytes()) || again.RequestID != first.RequestID {
		t.Fatalf("register = %+v, repeat %+v", first, again)
	}
	var own service.RelayKeyRegistration
	if json.Unmarshal([]byte(p.expect("own key", "relay.key", `{"key":"`+hexKey(old)+`"}`, 200)), &own) != nil || own.State != "confirmed" {
		t.Fatalf("own key = %+v", own)
	}
	p.expect("another device's key", "relay.key", `{"key":"`+hexKey(tablet)+`"}`, 409)
	p.expect("bad key", "relay.key", `{"key":"zz"}`, 400)
	if err := r.server.AuthorizeRelayKey(ctx, next.PublicKey().Bytes()); err == nil {
		t.Fatal("an unconfirmed key was admitted")
	}
	if _, err := r.svc.ConfirmRelayKey(ctx, service.Owner, service.ConfirmRelayKeyRequest{ID: first.RequestID, Key: hexKey(next)}); err != nil {
		t.Fatal(err)
	}
	var v struct {
		Device string `json:"device"`
	}
	if body := r.connect(next).expect("status", "status.read", ``, 200); json.Unmarshal([]byte(body), &v) != nil || v.Device != "phone" {
		t.Fatalf("status = %s", body)
	}
	if _, err := direct(r.url, "", old, r.mac); !isReject(err, relay.RejectUnknownKey) {
		t.Fatalf("the old key: %v", err)
	}
}
