package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"errors"

	"github.com/cuejack/cuejack/internal/acp/acptest"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

const roleEnv = "CUEJACK_CLI_TEST_ROLE"

// TestMain keeps these tests away from the owner's harnesses: temporary
// HOME, CLAUDE_CONFIG_DIR and CODEX_HOME, and failing claude and codex stubs
// first on PATH. The test binary re-executes itself as the cuejack command
// (the cli role, with its arguments as JSON) where a test needs its own
// stdout and stderr.
func TestMain(m *testing.M) {
	referencePrices.Fetch = func(ctx context.Context) (safehttp.Response, error) {
		if p, ok := ctx.Value(priceProbeKey{}).(*priceLoopProbe); ok {
			p.calls.Add(1)
			close(p.entered)
			<-ctx.Done()
			close(p.exited)
			return safehttp.Response{}, ctx.Err()
		}
		return safehttp.Response{}, errors.New("offline fixture")
	}
	// No test starts itself for the grants of this Mac, or asks for one.
	readGrants = func(context.Context, string) map[string]bool { return nil }
	// No test reaches the public relay, the default.
	task.DefaultRelayURL = "ws://127.0.0.1:1"
	if os.Getenv(roleEnv) == "agent" {
		// The fake ACP adapter that setup and adapter upgrade check.
		if err := testenv.Record("agent", os.Getpid()); err != nil {
			os.Exit(3)
		}
		acptest.Main()
	}
	if os.Getenv(roleEnv) == "cli" {
		if err := testenv.Record("cli", os.Getpid()); err != nil {
			os.Exit(3)
		}
		followLook = 20 * time.Millisecond
		var args []string
		if err := json.Unmarshal([]byte(os.Getenv("CUEJACK_CLI_TEST_ARGS")), &args); err != nil {
			os.Exit(4)
		}
		if err := Run(context.Background(), args, os.Stdout, os.Stderr, "test-version"); err != nil {
			fmt.Fprintln(os.Stderr, "cuejack:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	testenv.Main(m)
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}
