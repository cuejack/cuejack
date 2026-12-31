package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
)

// followLook is the time between two looks at the file; tests shorten it. A file
// that gives no version is asked followTries times, each pause twice the last.
var followLook = 10 * time.Second

const followTries = 5

// follow waits until path, the program that the service manager starts, is
// another build than version that can take over, and returns that build; ""
// when ctx ends. A file counts once two looks find it unchanged; while it is
// missing it is unknown and nothing happens. serves says whether a build can take
// over. held hears what is known of a build that cannot, or that gives no
// version, and "" when this build stands at path again. Each file is judged once.
func follow(ctx context.Context, path, version string, serves func(context.Context) bool, held func(what string)) string {
	var judged, last os.FileInfo
	tries := 0
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(followLook << tries):
		}
		now, err := os.Stat(path)
		if err != nil || !sameFile(now, last) {
			last, tries = now, 0
			continue
		}
		if sameFile(now, judged) {
			continue
		}
		build := buildAt(ctx, path)
		if tries++; build == "" && tries < followTries {
			continue
		}
		takes := build != "" && build != version && serves(ctx)
		if ctx.Err() != nil {
			return ""
		}
		tries = 0
		if again, err := os.Stat(path); err != nil || !sameFile(again, now) {
			continue // the answers can be of either file
		}
		judged = now
		switch {
		case takes:
			return build
		case build == version:
			held("")
		case build == "":
			held("The Cuejack that is installed now does not say its version")
		default:
			held("Cuejack " + build + " is installed, but it cannot start with your data")
		}
	}
}

func sameFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// buildAt is the version that the program at path answers, "" when it does not.
// Its bound is that of a first start, which macOS can hold for minutes.
func buildAt(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, firstStart)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// followService ends the service's daemon, through the context it returns, whose
// cause is then menubar.ErrReplaced, when a build that can serve its state stands
// at the unit's path. held is the line on a build that cannot.
func (e *env) followService(ctx context.Context) (_ context.Context, held func() string) {
	ctx, end := context.WithCancelCause(ctx)
	path := os.Args[0] // the unit's own word for it
	var line atomic.Value
	line.Store("")
	next := *e
	next.resident = true
	serves := func(ctx context.Context) bool { return next.preflight(ctx, path, e.dir) == nil }
	go func() {
		build := follow(ctx, path, e.version, serves, func(what string) {
			if what != "" {
				what = fmt.Sprintf("%s, so %s goes on. To try again and see the reason: cuejack service restart", what, e.version)
				fmt.Fprintln(e.stderr, what)
			}
			line.Store(what)
		})
		if build != "" {
			fmt.Fprintf(e.stderr, "Cuejack %s is installed at %s: this daemon ends and the service starts it\n", build, path)
			end(menubar.ErrReplaced)
		}
	}()
	go e.followUninstall(ctx, path, func() { end(nil) })
	return ctx, func() string { return line.Load().(string) }
}
