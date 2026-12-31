package service

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
)

// PairingPrefix starts the versioned pairing text: the prefix names the
// version. A field that earlier readers would misread is a new prefix.
const PairingPrefix = "cjp2."

// PhoneRoomLabel is the label of the secret of the room that this machine
// hosts for its phones.
const PhoneRoomLabel = "cuejack-phone-room/v1"

// Phones is how the running daemon serves its paired devices, given at its
// start.
type Phones struct {
	// Direct is the address of the owner web listener that a phone can reach;
	// "" without one.
	Direct string
	// Key gives the Mac key that a device pins, made at the first use; nil
	// while RC does not serve.
	Key func(context.Context) (*relay.MacKey, error)
	// Open has the phones' room open at the relay and waits for it; the room
	// stays needed until done is called. nil: this daemon hosts no room.
	Open func(context.Context) (url string, done func(), err error)
	// Hosting tells the room's keeper that a device, a code or the relay
	// setting changed.
	Hosting func()
}

// SetPhones gives the service what the running daemon serves devices with.
func (s *Service) SetPhones(p Phones) { s.phones = p }

// phonesChanged wakes the keeper of the phones' room.
func (s *Service) phonesChanged() {
	if s.phones.Hosting != nil {
		s.phones.Hosting()
	}
}

// Pairing is the content of the pairing text that the iOS app reads (and
// that the menu bar draws as a QR code): the code with what the device
// needs to reach the Mac and pin its key.
type Pairing struct {
	Code      string `json:"c"`
	MachineID string `json:"m"`
	Name      string `json:"n"`
	Direct    string `json:"d,omitempty"`
	MacKey    string `json:"k,omitempty"`
	RelayURL  string `json:"u,omitempty"`
	Room      string `json:"r,omitempty"`
}

func (p Pairing) String() string {
	b, _ := json.Marshal(p)
	return PairingPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// PhoneRelay is where a paired device reaches this machine at the relay, as
// an authenticated answer names it.
type PhoneRelay struct {
	MacKey string `json:"macKey"`
	URL    string `json:"url"`
	Room   string `json:"room"`
}

// PhoneRelay is the phones' room at the relay setting's relay; nil when this
// daemon hosts none.
func (s *Service) PhoneRelay(ctx context.Context) (*PhoneRelay, error) {
	if s.phones.Key == nil || s.phones.Open == nil {
		return nil, nil
	}
	key, err := s.phones.Key(ctx)
	if err != nil {
		return nil, macKeyFailed(err)
	}
	st, err := s.store.Settings(ctx)
	if err != nil {
		return nil, translate(err, messages{})
	}
	return &PhoneRelay{MacKey: hex.EncodeToString(key.Public().Bytes()), URL: st.Relay(),
		Room: connector.RoomID(connector.RoomSecret(key, PhoneRoomLabel))}, nil
}

func macKeyFailed(err error) error {
	return fail(Unavailable, "This machine's Mac key cannot be used: "+err.Error())
}

// openPhoneRoom has the phones' room open before a code is made. It gives the
// routes for the pairing text and what to call once the code is stored. A Mac
// with a direct address that a phone can reach needs no relay.
func (s *Service) openPhoneRoom(ctx context.Context, p *Pairing) (done func(), err error) {
	done = func() {}
	r := s.phones
	p.Direct = r.Direct
	if r.Key == nil {
		return done, nil
	}
	key, err := r.Key(ctx)
	if err != nil {
		return nil, macKeyFailed(err)
	}
	p.MacKey = hex.EncodeToString(key.Public().Bytes())
	if r.Open == nil {
		return done, nil
	}
	base, release, err := r.Open(ctx)
	switch {
	case err == nil:
		p.RelayURL, p.Room = base, connector.RoomID(connector.RoomSecret(key, PhoneRoomLabel))
		return release, nil
	case r.Direct != "":
		return done, nil
	}
	return nil, fail(Unavailable, relayFailed(base, err))
}

// relayHost is the host of the relay at base, for the owner to read.
func relayHost(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Host
}

// relayFailed says in one line why the relay at base has no room. A relay's
// text is untrusted: only a known reason is shown.
func relayFailed(base string, err error) string {
	where := "The relay"
	if host := relayHost(base); host != "" {
		where += " " + host
	}
	var re *connector.RoomError
	if errors.As(err, &re) {
		return fmt.Sprintf("%s refused this computer: %s (HTTP %d). No code was made.", where, connector.ReasonClass(re.Reason), re.Status)
	}
	return where + " does not answer. No code was made."
}
