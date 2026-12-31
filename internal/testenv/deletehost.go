package testenv

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// DeleteHostArgs reads a delete-only host's `__host --dir DIR --delete
// [--auto] [--confirm-stopped]` from os.Args; ok is false for any other role.
func DeleteHostArgs() (dir string, opt host.DeleteOptions, ok bool) {
	for i, a := range os.Args {
		switch a {
		case "--dir":
			if i+1 < len(os.Args) {
				dir = os.Args[i+1]
			}
		case "--delete":
			ok = true
		case "--auto":
			opt.Auto = true
		case "--confirm-stopped":
			opt.ConfirmStopped = true
		}
	}
	return dir, opt, ok
}

// DeleteHostContext is a delete-only host's lifetime in a test: it ends on
// SIGTERM, as `cuejack __host --delete` does, and with the test binary.
func DeleteHostContext() context.Context {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	StopWithParent(stop, 20*time.Second)
	return ctx
}
