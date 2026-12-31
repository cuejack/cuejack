package oauth_test

import (
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// TestMain isolates the tests and builds the ledger template before the
// first test starts, so no test's own clock pays for it.
func TestMain(m *testing.M) { testenv.Main(m) }
