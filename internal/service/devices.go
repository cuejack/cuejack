package service

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/task"
)

const (
	// EnrollmentTTL is how long a pairing code works.
	EnrollmentTTL = 10 * time.Minute
	// DeviceIdle refuses a device not used for this long.
	DeviceIdle = 30 * 24 * time.Hour
	// DeviceNew is how long a paired device is marked new: the menu bar
	// and device list show it, so a leaked code is noticed.
	DeviceNew = 24 * time.Hour
	// DeviceRetention: a device record whose last use is older than this
	// is deleted, active or revoked.
	DeviceRetention = 30 * 24 * time.Hour
	// DevicePurgeInterval is how often the daemon deletes them.
	DevicePurgeInterval = 24 * time.Hour
	// DefaultDeviceName names an enrollment made without a name; a device
	// that sends its own name is named by it.
	DefaultDeviceName = "Paired device"
)

// Device is a paired device as the owner sees it.
type Device struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	UsedAt    string `json:"usedAt"`
	RevokedAt string `json:"revokedAt,omitempty"`
	// Expired: not used within DeviceIdle; its next channel is refused.
	Expired bool `json:"expired,omitempty"`
	// New: paired within DeviceNew and not revoked.
	New bool `json:"new,omitempty"`
	// RelayKey is the device's confirmed relay key, 64 hex
	// characters of its X25519 public key; RelayKeyFingerprint names it
	// for people. Both are "" when the device has none.
	RelayKey            string `json:"relayKey,omitempty"`
	RelayKeyFingerprint string `json:"relayKeyFingerprint,omitempty"`
}

type DeviceList struct {
	Devices []Device `json:"devices"`
}

// EnrollRequest makes a pairing code. Name is optional: the device
// names itself when it pairs.
type EnrollRequest struct {
	Name string `json:"name,omitempty"`
}

// PairRequest spends a pairing code: Key is the device's relay
// key (64 hex), the native channel's authenticated key, and Name its own
// name, optional.
type PairRequest struct {
	Code string
	Key  string
	Name string
}

// Enrollment is a one-time pairing code, shown once.
type Enrollment struct {
	Name      string `json:"name"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expiresAt"`
	// Pairing is the versioned pairing text for the iOS app.
	Pairing string `json:"pairing"`
	// Relay is the host of the relay that the text names; "" without one.
	Relay string `json:"relay,omitempty"`
}

// StatusDevice is a device paired within DeviceNew: the pairing notice. It
// carries no last use, so a device's own reads do not change the snapshot
// it waits on.
type StatusDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PairedAt string `json:"pairedAt"`
}

var deviceMessages = messages{
	invalid:  "A device name is one line of 1 to 128 bytes.",
	notFound: "No device has this id. List the devices with cuejack device list.",
}

// ErrDeviceUnknown: a pairing code or a session secret that names no
// active enrollment or device. The reason is not told to the caller.
var ErrDeviceUnknown = errors.New("the code or session names no active device")

// codeEncoding writes pairing codes: base32, upper case, no padding.
var codeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// EnrollDevice issues a one-time pairing code, valid for EnrollmentTTL:
// 130 random bits, stored only as its SHA-256. The phones' room is open at the
// relay before there is a code; without it and without a direct address there
// is none. in.Name, when given, names a device that does not name itself.
// Owner only.
func (s *Service) EnrollDevice(ctx context.Context, role Role, in EnrollRequest) (Enrollment, error) {
	if err := require(role, Owner, "enrolling a device"); err != nil {
		return Enrollment{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = DefaultDeviceName
	}
	if !validDeviceName(name) {
		return Enrollment{}, fail(InvalidArgument, deviceMessages.invalid)
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return Enrollment{}, translate(err, deviceMessages)
	}
	p := Pairing{MachineID: id.MachineID, Name: HostName()}
	done, err := s.openPhoneRoom(ctx, &p)
	if err != nil {
		return Enrollment{}, err
	}
	// The code is stored then, or not: the room's keeper reads it.
	defer done()
	b := make([]byte, 17)
	if _, err := rand.Read(b); err != nil {
		return Enrollment{}, fail(Internal, "internal service error")
	}
	raw := codeEncoding.EncodeToString(b)[:26]
	expires := time.Now().Add(EnrollmentTTL)
	e, err := s.store.EnrollDevice(ctx, name, task.TokenHash(raw), expires)
	if err != nil {
		return Enrollment{}, translate(err, deviceMessages)
	}
	var groups []string
	for i := 0; i < len(raw); i += 5 {
		groups = append(groups, raw[i:min(i+5, len(raw))])
	}
	p.Code = strings.Join(groups, "-")
	return Enrollment{Name: e.Name, Code: p.Code, ExpiresAt: e.ExpiresAt, Pairing: p.String(), Relay: relayHost(p.RelayURL)}, nil
}

// normalCode is a typed code as issued: upper case, without the group
// separators and spaces.
func normalCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(code))
}

// validDeviceName: one line of 1 to 128 bytes without control characters.
func validDeviceName(name string) bool {
	return name != "" && len(name) <= 128 && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}

// PairDevice spends a pairing code and returns the new device with the
// key of the channel that paired it. The code is the owner's consent, so
// the key and the name are the device's in the same transaction, and an
// earlier device of the key ends.
// An unknown, spent or expired code is ErrDeviceUnknown; a bad key or name
// is InvalidArgument and a key that waits for its confirmation Conflict, both
// before the code is spent. Owner only: the native channel calls it with
// the owner role.
func (s *Service) PairDevice(ctx context.Context, role Role, in PairRequest) (Device, error) {
	if err := require(role, Owner, "pairing a device"); err != nil {
		return Device{}, err
	}
	code := normalCode(in.Code)
	if len(code) != 26 {
		return Device{}, ErrDeviceUnknown
	}
	name := strings.TrimSpace(in.Name)
	if in.Name != "" && !validDeviceName(name) {
		return Device{}, fail(InvalidArgument, deviceMessages.invalid)
	}
	if !task.RelayKey(in.Key) {
		return Device{}, fail(InvalidArgument, relayKeyMessages.invalid)
	}
	d, ended, err := s.store.PairDevice(ctx, task.TokenHash(code), name, in.Key)
	if errors.Is(err, task.ErrNotFound) {
		return Device{}, ErrDeviceUnknown
	}
	if err != nil {
		return Device{}, translate(err, relayKeyMessages)
	}
	if ended != "" {
		s.dropDeviceFiles(ctx, ended)
	}
	s.phonesChanged()
	return wireDevice(d, time.Now()), nil
}

// Devices lists every device, revoked ones included. Owner only.
func (s *Service) Devices(ctx context.Context, role Role) (DeviceList, error) {
	if err := require(role, Owner, "listing devices"); err != nil {
		return DeviceList{}, err
	}
	list, err := s.store.Devices(ctx)
	if err != nil {
		return DeviceList{}, translate(err, deviceMessages)
	}
	now := time.Now()
	out := DeviceList{Devices: make([]Device, 0, len(list))}
	for _, d := range list {
		out.Devices = append(out.Devices, wireDevice(d, now))
	}
	return out, nil
}

// RevokeDevice revokes a device for good: its live channel ends with the
// refusal, and its next one is refused. Owner only.
func (s *Service) RevokeDevice(ctx context.Context, role Role, id string) (Device, error) {
	if err := require(role, Owner, "revoking a device"); err != nil {
		return Device{}, err
	}
	d, err := s.store.RevokeDevice(ctx, id)
	if err != nil {
		return Device{}, translate(err, deviceMessages)
	}
	// The phone hears the refusal before the room of the last device closes.
	if s.deviceChannels != nil {
		s.deviceChannels.EndDevice(d.ID)
	}
	s.dropDeviceFiles(ctx, d.ID)
	s.phonesChanged()
	return wireDevice(d, time.Now()), nil
}

// PurgeDevices deletes every device whose last use is older than
// DeviceRetention at now, active or revoked, and returns them.
func (s *Service) PurgeDevices(ctx context.Context, now time.Time) ([]Device, error) {
	list, err := s.store.PurgeDevices(ctx, now.Add(-DeviceRetention))
	if err != nil {
		return nil, translate(err, deviceMessages)
	}
	s.phonesChanged()
	out := make([]Device, 0, len(list))
	for _, d := range list {
		out = append(out, wireDevice(d, now))
	}
	return out, nil
}

// RunDevicePurge purges the devices at once and then every
// DevicePurgeInterval until ctx ends, telling report each result.
func (s *Service) RunDevicePurge(ctx context.Context, report func([]Device, error)) {
	for {
		report(s.PurgeDevices(ctx, time.Now()))
		select {
		case <-ctx.Done():
			return
		case <-time.After(DevicePurgeInterval):
		}
	}
}

// pairedDevices is the pairing notice of a status snapshot: the devices
// paired within DeviceNew and not revoked.
func (s *Service) pairedDevices(ctx context.Context, now time.Time) ([]StatusDevice, error) {
	list, err := s.store.RecentDevices(ctx)
	if err != nil {
		return nil, translate(err, messages{})
	}
	var out []StatusDevice
	for _, d := range list {
		if wireDevice(d, now).New {
			out = append(out, StatusDevice{ID: d.ID, Name: d.Name, PairedAt: d.CreatedAt})
		}
	}
	return out, nil
}

func wireDevice(d task.Device, now time.Time) Device {
	out := Device{ID: d.ID, Name: d.Name, CreatedAt: d.CreatedAt, UsedAt: d.UsedAt, RevokedAt: d.RevokedAt, RelayKey: d.RelayKey,
		RelayKeyFingerprint: fingerprint(d.RelayKey)}
	if d.RevokedAt == "" {
		used, err := time.Parse(time.RFC3339Nano, d.UsedAt)
		out.Expired = err != nil || now.Sub(used) > DeviceIdle
		// An unreadable pairing time is new: a pairing is never hidden by doubt.
		created, err := time.Parse(time.RFC3339Nano, d.CreatedAt)
		out.New = err != nil || now.Sub(created) < DeviceNew
	}
	return out
}
