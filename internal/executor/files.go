package executor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/task"
)

// spooledFiles is what a journal record names of its files, as the import
// takes them: the spool file each comes from, to be read before the
// import (takeSpool).
func spooledFiles(fs []files.Spooled) []task.File {
	if len(fs) == 0 {
		return nil
	}
	out := make([]task.File, len(fs))
	for i, f := range fs {
		out[i] = task.File{Name: f.Name, SHA256: f.SHA256, Size: f.Size, Media: f.Media, Spool: f.ID}
	}
	return out
}

// takeSpool stores, before a page's import, each spool file its reports and
// sends name as an object and holds it until the import ends (release). A
// file that is gone or not the bytes its record names is imported as a use
// ended "missing"; the page is never blocked by it. Any other failure (a
// write that fails, no files folder) says nothing about the bytes: the
// page waits, its spool and cursor kept, and is tried again. It returns
// the spool files to remove once the page's import committed (I4): only
// the driver removes a file a record names, and only after that commit.
func takeSpool(ctx context.Context, fs *files.Store, dir string, obs []task.Observation) (spool []string, release func(), _ error) {
	var holds []*files.Hold
	release = func() {
		for _, h := range holds {
			h.Release()
		}
	}
	for _, o := range obs {
		var list []task.File
		switch {
		case o.Report != nil:
			list = o.Report.Files
		case o.Send != nil:
			list = o.Send.Files
		}
		for i := range list {
			f := &list[i]
			spool = append(spool, f.Spool)
			if fs == nil {
				// No folder says nothing about the bytes: the page waits,
				// spool and cursor kept.
				release()
				return nil, func() {}, task.ErrNoFiles
			}
			obj, hold, err := fs.IngestSpool(ctx, dir, files.Spooled{ID: f.Spool, Name: f.Name, SHA256: f.SHA256, Size: f.Size})
			switch {
			case errors.Is(err, files.ErrSpoolLost), errors.Is(err, files.ErrNoLinks):
				// No hard links between the spool and the files folder: the
				// host refuses such a state folder first (WriteSpool); a files
				// folder on another volume shows only here, where the report
				// is accepted already.
				f.Ended = task.EndedMissing
			case err != nil:
				release()
				return nil, func() {}, err
			default:
				holds = append(holds, hold)
				f.Media, f.Path = obj.Media, obj.Path
			}
		}
	}
	return spool, release, nil
}

// importPage imports one journal page with its spool files (takeSpool),
// then removes the spool files it imported.
func importPage(ctx context.Context, store *task.Store, dir, sessionID string, cursor, next int64, obs []task.Observation) error {
	spool, release, err := takeSpool(ctx, store.Files(), dir, obs)
	if err != nil {
		return fmt.Errorf("import files: %w", err)
	}
	err = store.Import(ctx, sessionID, cursor, next, obs)
	release()
	if err != nil {
		return fmt.Errorf("import: %w", err)
	}
	if crashAfterImport != nil {
		crashAfterImport(spool)
	}
	// A failed removal leaves the file for the next hello (dropImported)
	// or, for a stopped host, the last pass of importFile (ClearStoppedSpool).
	_ = files.RemoveImported(ctx, stateOf(dir), dir, spool...)
	return nil
}

// crashAfterImport, set only by tests, runs between an import's commit and
// its spool removal.
var crashAfterImport func(spool []string)

// dropImported removes the spool files a host's hello names whose records
// the ledger imported (seq at or below its cursor): an import that committed and
// stopped before its removal left them.
func dropImported(ctx context.Context, dir string, spooled map[string]int64, cursor int64) error {
	var ids []string
	for id, seq := range spooled {
		if seq <= cursor {
			ids = append(ids, id)
		}
	}
	return files.RemoveImported(ctx, stateOf(dir), dir, ids...)
}

// stateOf is the state folder of a host session folder
// (<state>/hosts/<session>).
func stateOf(dir string) string { return filepath.Dir(filepath.Dir(dir)) }
