package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/task"
)

// compactMarker is the file that says a start compact began and did not end.
const compactMarker = "compact.started"

// StartCompactLimit bounds the compact at the daemon's start: the longest
// the daemon stays without its sockets for it. A 313 MB ledger with half
// of it free took 0.7 s.
const StartCompactLimit = 60 * time.Second

// compactDue is task.LedgerSpace.Compactable and compactLimit
// StartCompactLimit; a test replaces them.
var (
	compactDue   = task.LedgerSpace.Compactable
	compactLimit = StartCompactLimit
)

// compactAtStart compacts the ledger once, before the daemon serves, when a
// compact is due. No error of this step stops the daemon.
func compactAtStart(ctx context.Context, store *task.Store, dir string, log io.Writer) {
	marker := filepath.Join(dir, compactMarker)
	space, err := store.Space(ctx)
	if err != nil {
		fmt.Fprintf(log, "cuejack start compact: cannot read the ledger's size: %v\n", err)
		return
	}
	_, statErr := os.Stat(marker)
	pending := statErr == nil
	if !compactDue(space) {
		if pending {
			_ = os.Remove(marker)
		}
		return
	}
	free := fmt.Sprintf("%.1f MB of its %.1f MB are free", float64(space.Free)/(1<<20), float64(space.Size)/(1<<20))
	if pending || !errors.Is(statErr, fs.ErrNotExist) {
		fmt.Fprintf(log, "cuejack start compact: not tried: the compact of an earlier start did not end (%s). Run cuejack admin compact\n", free)
		return
	}
	if err := atomicfile.Write(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		fmt.Fprintf(log, "cuejack start compact: not tried: cannot write %s: %v\n", marker, err)
		return
	}
	began := time.Now()
	cctx, cancel := context.WithTimeout(ctx, compactLimit)
	before, after, err := store.Compact(cctx)
	cancel()
	if err != nil {
		fmt.Fprintf(log, "cuejack start compact: failed after %s, the ledger is as it was (%s): %v. It is not tried again at a start; run cuejack admin compact\n",
			time.Since(began).Round(time.Millisecond), free, err)
		return
	}
	if err := os.Remove(marker); err != nil {
		fmt.Fprintf(log, "cuejack start compact: cannot remove %s: %v\n", marker, err)
	}
	fmt.Fprintf(log, "cuejack start compact: the ledger went from %.1f MB to %.1f MB in %s\n",
		float64(before)/(1<<20), float64(after)/(1<<20), time.Since(began).Round(time.Millisecond))
}
