package table

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
)

// CodePrefix starts every table invitation code. Codes of the Funnel
// transport (cjt1.) are refused.
const CodePrefix = "cjt2."

// maxRelayURL bounds a code's relay URL, so that the room's URL fits a
// player's copy of the table (300 bytes).
const maxRelayURL = 200

// maxCode bounds a code's encoded body.
const maxCode = 1024

// A Code is a table invitation: the relay's URL and the table's room id, the
// host's owner key, the invitation's secret and its end. It is a password
// until it expires or the host closes the table.
type Code struct {
	Relay   string `json:"r"`
	Room    string `json:"m"`
	Key     string `json:"k"`
	Secret  string `json:"s"`
	Expires string `json:"e"`
}

// RoomURL is the URL players dial to reach the room.
func (c Code) RoomURL() string { return connector.RoomURL(c.Relay, c.Room) }

var (
	hexKey = regexp.MustCompile(`^[0-9a-f]{64}$`)
	secret = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

func (c Code) String() string {
	b, _ := json.Marshal(c)
	return CodePrefix + base64.RawURLEncoding.EncodeToString(b)
}

// ParseCode reads an invitation code and checks the form of every field.
func ParseCode(text string) (Code, error) {
	bad := func(why string) (Code, error) { return Code{}, fmt.Errorf("not a Cuejack table code: %s", why) }
	body, ok := strings.CutPrefix(strings.TrimSpace(text), CodePrefix)
	if !ok || len(body) > maxCode {
		return bad("it must start with " + CodePrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return bad("its body is not base64url")
	}
	var c Code
	if err := decodeStrict(raw, &c); err != nil {
		return bad(err.Error())
	}
	switch {
	case !task.RelayURLValid(c.Relay) || len(c.Relay) > maxRelayURL:
		return bad("relay")
	case !hexKey.MatchString(c.Room):
		return bad("room")
	case !hexKey.MatchString(c.Key):
		return bad("key")
	case !secret.MatchString(c.Secret):
		return bad("secret")
	}
	if _, err := time.Parse(time.RFC3339Nano, c.Expires); err != nil {
		return bad("expiry")
	}
	return c, nil
}

// ExpiresAt is the code's end.
func (c Code) ExpiresAt() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, c.Expires)
	return t
}

// newSecret is 32 random bytes, base64url without padding.
func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// roomLabel separates a table's room secret from every other use of the
// owner key.
const roomLabel = "cuejack-table-room/v1\x00"

// roomSecret is a hosted table's room secret: HMAC-SHA256 under the owner key
// of a fixed label and the table id, base64url. It is derived, never stored,
// and sent only to the relay to prove the room.
func roomSecret(k *relay.MacKey, table string) string {
	return connector.RoomSecret(k, roomLabel+table)
}

// secretHash is what the host keeps of a secret.
func secretHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// decodeStrict decodes exactly one JSON value without unknown fields.
func decodeStrict(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}
