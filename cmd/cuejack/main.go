package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/cuejack/cuejack/internal/cli"
	"github.com/cuejack/cuejack/internal/menubar"
)

// version is set at build time: make build passes
// -ldflags "-X main.version=$(scripts/version.sh)".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	info, _ := debug.ReadBuildInfo()
	args := os.Args[1:]
	binary, _ := os.Executable()
	binary, _ = filepath.EvalSymlinks(binary)
	if strings.HasSuffix(binary, "/Cuejack.app/Contents/MacOS/cuejack") && (len(args) == 0 || len(args) == 1 && strings.HasPrefix(args[0], "-psn_")) {
		args = []string{"menubar"}
	}
	if err := cli.Run(ctx, args, os.Stdout, os.Stderr, buildVersion(version, info)); err != nil {
		fmt.Fprintln(os.Stderr, "cuejack:", err)
		if errors.Is(err, menubar.ErrReplaced) {
			os.Exit(75) // EX_TEMPFAIL: started again, it is the new build
		}
		os.Exit(1)
	}
}

// buildVersion is the version a build was stamped with, or, for a plain go
// build, "dev" with the VCS revision Go recorded (12 hex digits, "-dirty"
// when the tree had changes). Without either it stays "dev".
func buildVersion(stamped string, info *debug.BuildInfo) string {
	if stamped != "dev" && stamped != "" {
		return stamped
	}
	if info == nil {
		return "dev"
	}
	var revision, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}
	if revision == "" {
		return "dev"
	}
	if len(revision) > 12 {
		revision = revision[:12]
	}
	if modified == "true" {
		revision += "-dirty"
	}
	return "dev+" + revision
}
