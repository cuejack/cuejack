// Package ledgerdb owns the connection policy shared by the store and
// raw ledger connections in tests.
package ledgerdb

import (
	"fmt"
	"strings"
)

// WALLimit bounds the write-ahead log file: after a checkpoint, the next
// write cuts a log that grew past it (a compact, a table rebuild) back to
// this size. Without it the file keeps its largest size.
const WALLimit = 16 << 20

// Every pooled connection gets these settings from the DSN. Immediate
// transactions take the write lock at BEGIN. secure_delete overwrites
// deleted content in the database file, but not in an uncheckpointed WAL.
const options = "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)" +
	"&_pragma=secure_delete(1)&_pragma=journal_size_limit(16777216)"

// DSN applies the ledger's connection policy to a filesystem path.
func DSN(path string) (string, error) {
	// SQLite splits at the first '?'; accepting one would lose the policy.
	if strings.ContainsRune(path, '?') {
		return "", fmt.Errorf("database path must not contain '?'")
	}
	return path + options, nil
}
