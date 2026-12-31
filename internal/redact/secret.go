package redact

import (
	"encoding/json"
	"fmt"
)

// Secret is a text that no output may show: a device token, a provider
// token. Its type is its defense. Every way to format or encode a Secret,
// or a value that holds one, gives SecretText or an address, never the
// text: where fmt cannot call its methods (an unexported field of a
// formatted struct) it finds only a pointer. Only Reveal gives the text,
// so each place that puts a secret on a wire or in the ledger says so in
// its source. A Secret is not comparable with ==: use Equal.
type Secret struct {
	text *string
	_    [0]func() // not comparable: == would compare addresses
}

// SecretText is what a Secret shows.
const SecretText = "[secret]"

// NewSecret holds text as a secret.
func NewSecret(text string) Secret {
	if text == "" {
		return Secret{}
	}
	return Secret{text: &text}
}

// Reveal is the secret's text, for the one place that must send or
// store it.
func (s Secret) Reveal() string {
	if s.text == nil {
		return ""
	}
	return *s.text
}

// Empty reports whether the secret holds no text.
func (s Secret) Empty() bool { return s.text == nil }

// Equal reports whether both hold the same text.
func (s Secret) Equal(other Secret) bool { return s.Reveal() == other.Reveal() }

func (s Secret) String() string   { return SecretText }
func (s Secret) GoString() string { return SecretText }

// Format answers every verb with SecretText.
func (s Secret) Format(f fmt.State, _ rune) { fmt.Fprint(f, SecretText) }

// MarshalJSON and MarshalText keep the text out of every encoding.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + SecretText + `"`), nil }
func (s Secret) MarshalText() ([]byte, error) { return []byte(SecretText), nil }

// UnmarshalJSON reads a secret that came in as a JSON string.
func (s *Secret) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return Fixed("a secret must be a JSON string")
	}
	*s = NewSecret(text)
	return nil
}

// Scan reads a secret from a database column (database/sql.Scanner).
func (s *Secret) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*s = Secret{}
	case string:
		*s = NewSecret(v)
	case []byte:
		*s = NewSecret(string(v))
	default:
		return Fixed("a secret column must be text")
	}
	return nil
}
