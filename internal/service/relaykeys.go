package service

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/task"
)

// RelayKeyTTL is how long a device's relay key waits for the owner's
// confirmation, as long as a pairing code works.
const RelayKeyTTL = EnrollmentTTL

// RelayKeyRequest is a paired device's relay key that waits for the owner's
// confirmation on the Mac. Key is the full key, which a confirmation must name.
type RelayKeyRequest struct {
	ID          string `json:"id"`
	DeviceID    string `json:"deviceId,omitempty"`
	Name        string `json:"name"`
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	CreatedAt   string `json:"createdAt"`
	ExpiresAt   string `json:"expiresAt"`
	ConfirmedAt string `json:"confirmedAt,omitempty"`
}

// RelayKeyRegistration answers a device's key registration: "pending"
// with the request the owner confirms, or "confirmed" when the key is
// already the device's.
type RelayKeyRegistration struct {
	State       string `json:"state"`
	Fingerprint string `json:"fingerprint"`
	RequestID   string `json:"requestId,omitempty"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
	// Relay is where the device reaches this machine at the relay.
	Relay *PhoneRelay `json:"relay,omitempty"`
}

// ConfirmRelayKeyRequest confirms request ID, which must still ask for
// Key (the full key the owner was shown).
type ConfirmRelayKeyRequest struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

// RelayPeer is what a relay channel's device key may do: a registered
// key names its active Device; a key of no active device, while a pairing
// code is live, may only pair (Device is nil).
type RelayPeer struct {
	Device *Device
}

var relayKeyMessages = messages{
	invalid:  "A relay key is 64 lower-case hex characters: the X25519 public key of the device.",
	notFound: "No relay key request has this id, or it expired. The device must register its key again.",
	conflict: "Another device or request has this key or code, or the request asks for another key.",
	denied:   "The device was revoked.",
}

func fingerprint(key string) string {
	b, err := hex.DecodeString(key)
	if err != nil || len(b) != 32 {
		return ""
	}
	return relay.Fingerprint(b)
}

func wireRelayKeyRequest(r task.RelayKeyRequest) RelayKeyRequest {
	return RelayKeyRequest{ID: r.ID, DeviceID: r.DeviceID, Name: r.Name, Key: r.Key, Fingerprint: fingerprint(r.Key),
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, ConfirmedAt: r.ConfirmedAt}
}

// RegisterRelayKey records key as the relay key that the paired device deviceID
// asks for. The owner web listener calls it with the device of the request's
// session. Owner only.
func (s *Service) RegisterRelayKey(ctx context.Context, role Role, deviceID, key string) (RelayKeyRegistration, error) {
	if err := require(role, Owner, "registering a relay key"); err != nil {
		return RelayKeyRegistration{}, err
	}
	if !task.RelayKey(key) {
		return RelayKeyRegistration{}, fail(InvalidArgument, relayKeyMessages.invalid)
	}
	r, confirmed, err := s.store.RegisterRelayKey(ctx, deviceID, key, time.Now().Add(RelayKeyTTL))
	if err != nil {
		return RelayKeyRegistration{}, translate(err, relayKeyMessages)
	}
	if confirmed {
		return RelayKeyRegistration{State: "confirmed", Fingerprint: fingerprint(key)}, nil
	}
	return RelayKeyRegistration{State: "pending", Fingerprint: fingerprint(key), RequestID: r.ID, ExpiresAt: r.ExpiresAt}, nil
}

// ConfirmRelayKey is the owner's confirmation of a waiting relay key
// (menu bar, cuejack device confirm-key). Owner only.
func (s *Service) ConfirmRelayKey(ctx context.Context, role Role, in ConfirmRelayKeyRequest) (RelayKeyRequest, error) {
	if err := require(role, Owner, "confirming a relay key"); err != nil {
		return RelayKeyRequest{}, err
	}
	if !task.RelayKey(in.Key) {
		return RelayKeyRequest{}, fail(InvalidArgument, relayKeyMessages.invalid)
	}
	r, err := s.store.ConfirmRelayKey(ctx, in.ID, in.Key)
	if err != nil {
		return RelayKeyRequest{}, translate(err, relayKeyMessages)
	}
	return wireRelayKeyRequest(r), nil
}

// RelayKeyRequests lists the keys that wait for the owner. Owner only.
func (s *Service) RelayKeyRequests(ctx context.Context, role Role) ([]RelayKeyRequest, error) {
	if err := require(role, Owner, "listing relay keys"); err != nil {
		return nil, err
	}
	list, err := s.store.RelayKeyRequests(ctx)
	if err != nil {
		return nil, translate(err, relayKeyMessages)
	}
	out := make([]RelayKeyRequest, 0, len(list))
	for _, r := range list {
		out = append(out, wireRelayKeyRequest(r))
	}
	return out, nil
}

// RelayPeer decides what the native channel of device key key may do. A refusal
// is ErrDeviceUnknown. The key of a revoked or expired device is worth no more
// than a new one: with a live code it may pair again. Owner only.
func (s *Service) RelayPeer(ctx context.Context, role Role, key string) (RelayPeer, error) {
	if err := require(role, Owner, "checking a relay key"); err != nil {
		return RelayPeer{}, err
	}
	// A relay use is a use.
	d, err := s.store.DeviceByRelayKey(ctx, key, DeviceIdle)
	switch {
	case err == nil:
		w := wireDevice(d, time.Now())
		return RelayPeer{Device: &w}, nil
	case !errors.Is(err, task.ErrNotFound) && !errors.Is(err, task.ErrDeviceRevoked) && !errors.Is(err, task.ErrDeviceIdle):
		return RelayPeer{}, translate(err, relayKeyMessages)
	}
	open, err := s.store.EnrollmentOpen(ctx)
	if err != nil {
		return RelayPeer{}, translate(err, relayKeyMessages)
	}
	if !open {
		return RelayPeer{}, ErrDeviceUnknown
	}
	return RelayPeer{}, nil
}
