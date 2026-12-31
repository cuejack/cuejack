package local_test

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/acp/acptest"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/testenv"
)

// plugins are the harness plugins of the hosts and views these tests start.
var plugins, _ = harness.NewRegistry(claude.Plugin{}, codex.Plugin{})

// The test binary re-executes itself as the fake ACP agent, the executor
// bridge or the session host of a daemon that drives sessions
// (fedDaemon.execute), so real processes run without other binaries. It
// runs in init, before TestMain, in this external test package because
// the bridge (internal/mcp) imports internal/local.
func init() {
	role := os.Getenv(testRole)
	if role == "" {
		return
	}
	if role == "agent" || role == "host" {
		// Recorded while certainly the test's own; cleanup signals only those.
		if err := testenv.Record(role, os.Getpid()); err != nil {
			fmt.Fprintln(os.Stderr, "record:", err)
			os.Exit(1)
		}
	}
	switch role {
	case "agent":
		acptest.Main()
	case "bridge":
		if err := mcp.ServeExecutor(context.Background(), os.Stdin, os.Stdout, os.Getenv); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case "host":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		testenv.StopWithParent(stop, 20*time.Second) // never outlive the test binary
		err := host.Run(ctx, plugins, filepath.Clean(os.Args[len(os.Args)-1]))
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "host:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, "unknown test role", role)
	os.Exit(1)
}

// testRole is the environment variable that names the role
// (fedDaemon.execute sets it).
const testRole = "CUEJACK_LOCAL_TEST_ROLE"
