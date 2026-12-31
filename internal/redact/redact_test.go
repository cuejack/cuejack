package redact_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/redact"
)

func TestFieldsAndRestore(t *testing.T) {
	kept, removed := redact.Fields(json.RawMessage(`{"token":"s3cr3t","color":"red"}`), []string{"token"})
	if strings.Contains(string(kept), "s3cr3t") || !strings.Contains(string(kept), redact.Mark) || !strings.Contains(string(kept), "red") {
		t.Fatalf("redacted = %s", kept)
	}
	if back := redact.Restore(kept, removed); !strings.Contains(string(back), `"token":"s3cr3t"`) {
		t.Fatalf("restored = %s", back)
	}
}

// A digest tells a changed secret from a repeat, without the value.
func TestDigest(t *testing.T) {
	d := redact.Digest(json.RawMessage(`{"token":"first","note":"n"}`))
	if strings.Contains(d, "first") || !redact.Same(d, json.RawMessage(`{ "note":"n", "token":"first" }`)) ||
		redact.Same(d, json.RawMessage(`{"token":"different","note":"n"}`)) {
		t.Fatalf("digest %s", d)
	}
	if redact.Digest(json.RawMessage(`{"a":1}`)) == redact.Digest(json.RawMessage(`{"a":1}`)) {
		t.Fatal("digests are not salted")
	}
	if !redact.Same(redact.Digest(nil), nil) || redact.Same(redact.Digest(nil), json.RawMessage(`{}`)) {
		t.Fatal("an empty answer")
	}
}

// Numbers keep their exact value: 2^53 and 2^53+1 are different answers,
// which float64 would make one.
func TestDigestKeepsLargeIntegers(t *testing.T) {
	d := redact.Digest(json.RawMessage(`{"token":9007199254740992}`))
	if redact.Same(d, json.RawMessage(`{"token":9007199254740993}`)) || !redact.Same(d, json.RawMessage(`{ "token": 9007199254740992 }`)) {
		t.Fatal("large integers")
	}
}
