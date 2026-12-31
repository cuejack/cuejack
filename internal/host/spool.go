package host

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/files"
)

// MethodSpool stores one file an executor attaches to a report or a send in
// the session's spool, before the call that names it.
const MethodSpool = "_cuejack/spool"

// CodeSpoolLost refuses a report or send that names a spool file this host
// does not hold: the bridge stores the files again and calls again.
const CodeSpoolLost = -32020

// spoolStale is how old a spool file that no record names must be before a
// later spool call removes it: its call never came (the bridge stopped).
const spoolStale = 10 * time.Minute

// spoolWait bounds a spool write's wait for the Mac's budget.
const spoolWait = 5 * time.Second

// SpoolParams is one file of an executor's call. Data is the file's bytes,
// which the bridge read with the OS account's rights; the host
// never opens a path an agent gives.
type SpoolParams struct {
	Incarnation string `json:"incarnation"`
	Name        string `json:"name"`
	Data        []byte `json:"data"`
}

// spool writes a file to the session's spool, synced with its folder before
// it answers: the journal record that names it comes later.
func (h *Host) spool(p SpoolParams) (any, *acp.RPCError) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.Incarnation != h.spec.Incarnation {
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	if err := files.CheckName(p.Name); err != nil {
		return nil, rpcErr(CodeRejected, "%v. Nothing was sent", err)
	}
	h.sweepSpoolLocked(spoolStale)
	// The file is admitted under the Mac's one budget before the host
	// answers. Its import links it as the object: no new bytes.
	quota := h.quota
	if quota == 0 {
		quota = files.Quota
	}
	ctx, cancel := context.WithTimeout(context.Background(), spoolWait)
	defer cancel()
	sp, err := files.WriteSpool(ctx, filepath.Dir(filepath.Dir(h.dir)), quota, h.dir, p.Name, p.Data)
	if err != nil {
		return nil, rpcErr(CodeRejected, "%v", err)
	}
	if h.spools == nil {
		h.spools = map[string]files.Spooled{}
	}
	h.spools[sp.ID] = sp
	if crashHook != nil {
		crashHook("spool") // synced, not yet answered or named by a record
	}
	return sp, nil
}

// checkSpooledLocked refuses a call's files unless each is a spool file this
// host wrote and still holds, as it described it, within the caps.
func (h *Host) checkSpooledLocked(fs []files.Spooled) *acp.RPCError {
	if len(fs) > files.MaxFiles {
		return rpcErr(CodeRejected, "at most %d files. Nothing was sent", files.MaxFiles)
	}
	var total int64
	for _, f := range fs {
		if held, ok := h.spools[f.ID]; !ok || held != f {
			return rpcErr(CodeSpoolLost, "file %s was not stored in this session. Nothing was sent", f.Name)
		}
		if _, referenced := h.st.Spooled[f.ID]; referenced {
			return rpcErr(CodeRejected, "file %s is named by another call. Nothing was sent", f.Name)
		}
		total += f.Size
	}
	if total > files.MaxMessageBytes {
		return rpcErr(CodeRejected, "the files are over %d MiB together. Nothing was sent", files.MaxMessageBytes>>20)
	}
	return nil
}

// dropUnrecordedLocked removes the spool files of a call that recorded
// nothing: no record names them. A file a record names stays
// for the daemon's import.
func (h *Host) dropUnrecordedLocked(fs []files.Spooled) {
	var ids []string
	for _, f := range fs {
		if _, referenced := h.st.Spooled[f.ID]; referenced {
			continue
		}
		if _, ok := h.spools[f.ID]; ok {
			delete(h.spools, f.ID)
			ids = append(ids, f.ID)
		}
	}
	if err := files.RemoveSpool(h.dir, ids...); err != nil {
		h.logf("spool: %v", err)
	}
}

// sweepSpoolLocked removes the spool files no record names that are older
// than age (0: all of them, at the host's start, when no call is open), and
// every write temporary: writes run under h.mu, so none is open now.
func (h *Host) sweepSpoolLocked(age time.Duration) {
	if err := files.RemoveSpoolTemps(h.dir); err != nil {
		h.logf("spool: %v", err)
	}
	var ids []string
	for id, at := range files.SpoolIDs(h.dir) {
		if _, referenced := h.st.Spooled[id]; referenced || time.Since(at) < age {
			continue
		}
		delete(h.spools, id)
		ids = append(ids, id)
	}
	if err := files.RemoveSpool(h.dir, ids...); err != nil {
		h.logf("spool: %v", err)
	}
}

// spoolReapEvery is how often a host removes stale spool files when no
// spool call comes to do it.
const spoolReapEvery = spoolStale / 2

// reapSpool removes stale spool files every period until the host ends: a
// bridge that stopped between its spool and its call leaves files no
// record names.
func (h *Host) reapSpool(every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-tick.C:
		}
		h.mu.Lock()
		h.sweepSpoolLocked(spoolStale)
		h.mu.Unlock()
	}
}

// spooledLocked is what hello tells the daemon of the spool: each file on
// disk that a record names, with the record's seq. The daemon removes those
// it imported (seq at or below its cursor) that an import left.
func (h *Host) spooledLocked() map[string]int64 {
	on := files.SpoolIDs(h.dir)
	out := map[string]int64{}
	for id, seq := range h.st.Spooled {
		if _, ok := on[id]; ok {
			out[id] = seq
		}
	}
	if len(out) == 0 {
		return nil
	}
	return maps.Clone(out)
}

func (h *Host) logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "cuejack host: "+format+"\n", args...)
}

// imageBlocks reads the images among a prompt's files that an adapter takes
// natively: png, jpeg, gif or webp of at
// most files.MaxImageBytes, in order, until files.MaxImagesBytes in all.
// The text names every file by path, so one it cannot read is left to the
// path, as is one whose bytes are not those Cuejack stored. It reads only
// the daemon's files, under <state>/files/in, never a
// path an agent gave. images names those it gives.
func (h *Host) imageBlocks(fs []PromptFile) (blocks []acp.ContentBlock, images []string) {
	in := filepath.Join(filepath.Dir(filepath.Dir(h.dir)), files.Dir, "in") + string(filepath.Separator)
	var total int64
	for _, f := range fs {
		if !files.NativeImage(f.Media) || f.Size > files.MaxImageBytes || total+f.Size > files.MaxImagesBytes {
			continue
		}
		path := filepath.Clean(f.Path)
		if !strings.HasPrefix(path, in) {
			continue
		}
		data, err := files.ReadWhole(path, f.SHA256, files.MaxImageBytes)
		if err != nil || files.Sniff(data[:min(len(data), 512)]) != f.Media {
			continue
		}
		total += int64(len(data))
		blocks = append(blocks, acp.ImageBlock(data, f.Media))
		images = append(images, f.Name)
	}
	return blocks, images
}

// ClearStoppedSpool removes everything in the spool of a stopped host whose
// journal the daemon imported through imported (its record count): the
// spool files of those records, spool files no record names (a bridge
// that stopped before its call) and write temporaries. It holds the host's
// lock, so no host writes meanwhile, and reads the journal again under it.
// It removes only on full evidence: a journal that reads complete, whole
// record by whole record, with exactly the records imported. A journal
// that is missing, empty, cut or unreadable, or that holds more or fewer
// records, may name a file whose import did not commit: nothing is
// removed and the answer is ErrSpoolKept. The imported files' bytes live
// on as objects, so the removal holds the Mac's budget lock too.
func ClearStoppedSpool(ctx context.Context, dir string, imported int64) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	held, err := lock(dir)
	if err != nil {
		return err
	}
	defer held.Close()
	entries, err := os.ReadDir(filepath.Join(dir, files.SpoolDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	f, err := os.Open(filepath.Join(dir, JournalFile))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSpoolKept, err)
	}
	records, state, err := parseRecords(f)
	f.Close()
	switch {
	case err != nil:
		return fmt.Errorf("%w: %v", ErrSpoolKept, err)
	case state != JournalComplete:
		return fmt.Errorf("%w: the journal is %s", ErrSpoolKept, state)
	case int64(len(records)) != imported:
		return fmt.Errorf("%w: the journal holds %d records, %d imported", ErrSpoolKept, len(records), imported)
	}
	return files.WithLock(ctx, filepath.Dir(filepath.Dir(dir)), func() error {
		var errs []error
		for _, e := range entries {
			if err := os.Remove(filepath.Join(dir, files.SpoolDir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		errs = append(errs, files.SyncDir(filepath.Join(dir, files.SpoolDir)))
		return errors.Join(errs...)
	})
}

// ErrSpoolKept is a stopped host's spool kept whole: its journal does not
// prove that every record naming a file was imported.
var ErrSpoolKept = errors.New("the spool is kept: the journal does not prove every import")
