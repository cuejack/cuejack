// Package redact keeps secret values of an answer out of what Cuejack
// stores and shows: it replaces them with a mark, puts them back for the
// one write that needs them, and names a whole answer by a salted digest
// so a changed secret is told apart from a repeat without keeping it.
package redact

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Mark replaces a secret value wherever an answer is kept or shown.
const Mark = "[secret]"

// Fields returns content with the named fields' values replaced by
// Mark, and the removed values. Content that is not an object is
// returned as it is.
func Fields(content json.RawMessage, secret []string) (redacted, removed json.RawMessage) {
	if len(secret) == 0 || len(content) == 0 {
		return content, nil
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(content, &values) != nil || values == nil {
		return content, nil
	}
	gone := map[string]json.RawMessage{}
	mark, _ := json.Marshal(Mark)
	for _, name := range secret {
		if v, ok := values[name]; ok {
			gone[name] = v
			values[name] = mark
		}
	}
	if len(gone) == 0 {
		return content, nil
	}
	redacted, _ = json.Marshal(values)
	removed, _ = json.Marshal(gone)
	return redacted, removed
}

// Digest is a safe identity of an answer's full content, secret
// values included: "salt:mac", HMAC-SHA256 of the canonical JSON keyed by
// a random salt. It keeps the value itself out of storage; someone who can
// read the digest can still test guesses against it.
func Digest(content json.RawMessage) string {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return ""
	}
	return hex.EncodeToString(salt) + ":" + mac(salt, content)
}

// Same reports whether content is the answer the digest names.
func Same(digest string, content json.RawMessage) bool {
	s, m, ok := strings.Cut(digest, ":")
	salt, err := hex.DecodeString(s)
	if !ok || err != nil {
		return false
	}
	return hmac.Equal([]byte(m), []byte(mac(salt, content)))
}

func mac(salt []byte, content json.RawMessage) string {
	h := hmac.New(sha256.New, salt)
	h.Write(canonical(content))
	return hex.EncodeToString(h.Sum(nil))
}

// canonical is content re-encoded with sorted keys and every number as
// written (json.Number), so two numbers are the same only when their text
// is (2^53 and 2^53+1 differ); no content is null.
func canonical(content json.RawMessage) []byte {
	var v any
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.UseNumber()
	if len(bytes.TrimSpace(content)) == 0 || dec.Decode(&v) != nil {
		return []byte("null")
	}
	b, _ := json.Marshal(v)
	return b
}

// Restore puts removed secret values back into redacted content.
func Restore(redacted, removed json.RawMessage) json.RawMessage {
	if len(removed) == 0 {
		return redacted
	}
	var values, gone map[string]json.RawMessage
	if json.Unmarshal(redacted, &values) != nil || json.Unmarshal(removed, &gone) != nil {
		return redacted
	}
	for k, v := range gone {
		values[k] = v
	}
	out, _ := json.Marshal(values)
	return out
}
