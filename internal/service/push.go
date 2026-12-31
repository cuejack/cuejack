package service

import (
	"context"
	"strings"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
)

// Push notifications to the owner's paired devices (docs/modules/push.md).
// The service keeps a device's registration and reads the push worker's
// health; the worker (internal/push) decides and sends.

// Push sender states (PushHealth.State, PushState.Sender).
const (
	// PushReady: the Mac has a key and Apple has not refused it.
	PushReady = "ready"
	// PushNoKey: no key was imported on this Mac.
	PushNoKey = "no key"
	// PushKeyRefused: Apple refused the key's provider token.
	PushKeyRefused = "key refused"
	// PushKeyUnreadable: the key file fails its checks.
	PushKeyUnreadable = "key unreadable"
	// PushOff: this daemon runs no push worker.
	PushOff = "off"
)

// PushHealth is the push worker's health. No field holds the key, a provider
// token or a device token.
type PushHealth struct {
	State string `json:"state"`
	// KeyID is the imported key's id; it is not a secret.
	KeyID string `json:"keyId,omitempty"`
	// Reason says why the state is not ready: Apple's reason word for a
	// refused key, fixed words for an unreadable one.
	Reason string `json:"reason,omitempty"`
	// Devices counts the devices that take pushes now.
	Devices int `json:"devices"`
	// LastSentAt is when Apple last took a push since the daemon started;
	// LastError the last send that did not pass, in fixed words and
	// codes, and LastErrorAt its time.
	LastSentAt  string `json:"lastSentAt,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	LastErrorAt string `json:"lastErrorAt,omitempty"`
	// Activities counts the Live Activities this Mac updates now.
	Activities int `json:"activities,omitempty"`
}

// PushRuntime is the push worker as the service uses it.
type PushRuntime interface {
	// Health is the worker's health now.
	Health() PushHealth
	// Kick makes the worker look again now: a registration changed.
	Kick()
	// Reload makes the worker read the key file again and reports
	// whether it has read it when the call returns.
	Reload() bool
	// Activity is what a Live Activity shows now, built from a status read for
	// this call.
	Activity(ctx context.Context) (ActivityContent, error)
}

// SetPush gives the service the push worker; without one, registrations
// are still kept and the health says off.
func (s *Service) SetPush(p PushRuntime) { s.pusher = p }

func (s *Service) pushHealth() PushHealth {
	if s.pusher == nil {
		return PushHealth{State: PushOff}
	}
	return s.pusher.Health()
}

// PushRegistration is a device's push write "this token": the device token of
// its app, in hex, the APNs environment of its build, and the write's number.
type PushRegistration struct {
	// Token is a secret by type: no format or encoding shows it.
	Token       redact.Secret `json:"token"`
	Environment string        `json:"environment"`
	// Seq orders the device's push writes. It is required.
	Seq *int64 `json:"seq"`
}

// PushUnregistration is a device's push write "no token".
type PushUnregistration struct {
	Seq *int64 `json:"seq"`
}

// Outcomes of a push write (PushState.Outcome).
const (
	// PushApplied: the Mac holds this write: its number, and the state
	// it asked for. It applied the write now, or this is an exact
	// repeat of the write it holds.
	PushApplied = "applied"
	// PushSuperseded: this write changed nothing and is not what the Mac
	// holds: the Mac has a greater number, or it has this number for
	// another write (another token or environment, or the other call),
	// or Apple ended the token since.
	PushSuperseded = "superseded"
)

// PushState is a device's push state on this Mac. It never holds the token.
// Every answer is built from one read of the device's row.
type PushState struct {
	// Registered: the Mac holds a push token of the device.
	Registered  bool   `json:"registered"`
	Environment string `json:"environment,omitempty"`
	// RegisteredAt is when the token it holds was first registered.
	RegisteredAt string `json:"registeredAt,omitempty"`
	// LastSentAt is when Apple last took a push for the device.
	LastSentAt string `json:"lastSentAt,omitempty"`
	// Sender is the Mac's sender state (PushReady and the rest): a
	// registered device gets pushes only while it is ready.
	Sender string `json:"sender"`
	// Machine is this Mac's machine id as its payloads name it (cj.machine):
	// the app keeps it to find the pairing a notification belongs to.
	Machine string `json:"machine"`
	// Seq is the number of the device's last applied push write; 0 before any.
	Seq int64 `json:"seq"`
	// Outcome is a write's own: PushApplied or PushSuperseded. A read
	// (push.state) has none.
	Outcome string `json:"outcome,omitempty"`
	// Activity is the device's Live Activity on this Mac
	// (push-activity.md); a read also has its content.
	Activity PushActivity `json:"activity"`
}

var pushMessages = messages{
	invalid:  "The token is 64 to 400 hex characters, the environment is production or sandbox, and seq is a whole number from 0 to 2^53.",
	notFound: "This device is not paired, or it was revoked.",
}

func (s *Service) pushState(ctx context.Context, d task.PushDevice) (PushState, error) {
	self, err := s.store.Identity(ctx)
	if err != nil {
		return PushState{}, translate(err, pushMessages)
	}
	return PushState{Registered: !d.Token.Empty(), Environment: d.Env, RegisteredAt: d.At, LastSentAt: d.SentAt, Sender: s.pushHealth().State, Machine: self.MachineID, Seq: d.Seq, Activity: activityOf(d.Activity)}, nil
}

// pushWritten is the answer of a push write with number seq that asked for
// token and env ("" and "": no token): the state that holds, and whether that
// write is what the Mac holds. The comparison is with the state, not with a
// stored copy of the write: the answer says what the Mac has now.
func (s *Service) pushWritten(ctx context.Context, d task.PushDevice, seq int64, token redact.Secret, env string) (PushState, error) {
	st, err := s.pushState(ctx, d)
	if err != nil {
		return PushState{}, err
	}
	st.Outcome = PushSuperseded
	if d.Seq == seq && d.Token.Equal(token) && d.Env == env {
		st.Outcome = PushApplied
	}
	return st, nil
}

// RegisterPush is the device's write "this token". The device id is the
// caller's own, from its channel key, never a request field. Owner only.
func (s *Service) RegisterPush(ctx context.Context, role Role, deviceID string, in PushRegistration) (PushState, error) {
	if err := require(role, Owner, "registering for push"); err != nil {
		return PushState{}, err
	}
	if in.Seq == nil {
		return PushState{}, translate(task.ErrInvalid, pushMessages)
	}
	token := redact.NewSecret(strings.ToLower(in.Token.Reveal()))
	d, err := s.store.RegisterPush(ctx, deviceID, token, in.Environment, *in.Seq)
	if err != nil {
		return PushState{}, translate(err, pushMessages)
	}
	if s.pusher != nil {
		s.pusher.Kick()
	}
	return s.pushWritten(ctx, d, *in.Seq, token, in.Environment)
}

// UnregisterPush is the device's write "no token", under the same rule.
// Owner only.
func (s *Service) UnregisterPush(ctx context.Context, role Role, deviceID string, in PushUnregistration) (PushState, error) {
	if err := require(role, Owner, "unregistering from push"); err != nil {
		return PushState{}, err
	}
	if in.Seq == nil {
		return PushState{}, translate(task.ErrInvalid, pushMessages)
	}
	d, err := s.store.UnregisterPush(ctx, deviceID, *in.Seq)
	if err != nil {
		return PushState{}, translate(err, pushMessages)
	}
	return s.pushWritten(ctx, d, *in.Seq, redact.Secret{}, "")
}

// PushState reads the push state of device deviceID. Owner only.
func (s *Service) PushState(ctx context.Context, role Role, deviceID string) (PushState, error) {
	if err := require(role, Owner, "reading the push state"); err != nil {
		return PushState{}, err
	}
	d, err := s.store.PushOf(ctx, deviceID)
	if err != nil {
		return PushState{}, translate(err, pushMessages)
	}
	st, err := s.pushState(ctx, d)
	if err != nil {
		return PushState{}, err
	}
	if s.pusher != nil {
		// Without a content the app starts no activity; the rest of the
		// state stands.
		if content, err := s.pusher.Activity(ctx); err == nil {
			st.Activity.Content = &content
		}
	}
	return st, nil
}

// PushReload is the worker's answer to a reload. Loaded says whether the worker
// read the key file after the call began; while it is false, KeyID and State
// are what the worker still holds, not what the file has.
type PushReload struct {
	Loaded bool `json:"loaded"`
	// KeyID is the id of the key the worker holds now, "" for none; State
	// its sender state.
	KeyID string `json:"keyId,omitempty"`
	State string `json:"state"`
}

// ReloadPush makes the push worker read the key file again, after an
// import, and says whether it has (PushReload): the worker reads the file
// in its own loop, after a send that is in flight. Owner only.
func (s *Service) ReloadPush(ctx context.Context, role Role) (PushReload, error) {
	if err := require(role, Owner, "reloading the push key"); err != nil {
		return PushReload{}, err
	}
	if s.pusher == nil {
		return PushReload{State: PushOff}, nil
	}
	loaded := s.pusher.Reload()
	h := s.pusher.Health()
	return PushReload{Loaded: loaded, KeyID: h.KeyID, State: h.State}, nil
}

// PushMachine is this machine as a push names it: its machine id and its
// display name.
func (s *Service) PushMachine(ctx context.Context) (id, name string, _ error) {
	self, err := s.store.Identity(ctx)
	if err != nil {
		return "", "", translate(err, messages{})
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return "", "", translate(err, messages{})
	}
	return self.MachineID, DisplayName(settings.MachineNames, self.MachineID, HostName()), nil
}
