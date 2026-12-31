package events

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// A cursor is a position in the ledger's digests, for one originator in one
// ledger history: a tag of the originator, the history epoch (a declared
// restore mints a new one), and the sequence of the newest digest the
// client was given. A cursor of another caller or another history is a
// gap, not a position. It is opaque to the client.

// Cursor is the wire form of position seq of history epoch for originator.
func Cursor(originator, epoch string, seq int64) string {
	return tag(originator) + "." + epoch + "." + strconv.FormatInt(seq, 10)
}

// ParseCursor reads a cursor of originator: its history epoch, its
// sequence, and ok. A cursor that does not parse, has a negative or
// non-canonical position, or names another originator is not ok: the
// caller starts from now and says truncated. Whether the epoch is the
// ledger's own is the ledger's to say.
func ParseCursor(originator, cursor string) (epoch string, seq int64, ok bool) {
	parts := strings.Split(cursor, ".")
	if len(parts) != 3 || parts[0] != tag(originator) || parts[1] == "" || len(parts[1]) > 64 {
		return "", 0, false
	}
	seq, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || seq < 0 || strconv.FormatInt(seq, 10) != parts[2] {
		return "", 0, false
	}
	return parts[1], seq, true
}

// tag is 64 bits of the SHA-256 of the originator, in hex.
func tag(originator string) string {
	h := sha256.Sum256([]byte("cuejack events cursor\n" + originator))
	return hex.EncodeToString(h[:8])
}
