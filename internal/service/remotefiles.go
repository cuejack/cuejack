package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/task"
)

// Files between paired machines (docs/modules/federation-files.md). The
// sending machine pushes a request's files before the request (have,
// then chunks from what arrived); the receiving machine's receipt gate
// takes the request only when it holds every file, and else refuses it
// files_missing, writing nothing. Report files come back the other way:
// the delegating machine pulls what it lacks of a page before it imports
// the page.

// ErrFilesMissing refuses a request that names a file this machine does
// not hold: nothing of it was written (reason files_missing).
var ErrFilesMissing = fail(Conflict, "This machine does not hold every file of the request. Nothing was written: send the files, then the request again.")

// ErrFileGone refuses a pull of a file that no live use of a report of the
// link's task has (reason files_missing): it was removed, or never given.
var ErrFileGone = fail(NotFound, "No report of that task of yours has this file now: it was removed, or changed after Cuejack stored it.")

// sendReserve is the part of a call's bound kept for the request after
// its files.
const sendReserve = 2 * time.Second

// drainFilesWait bounds the files push of one forward the drain sends:
// longer than a call's, since nobody waits for it. A cut keeps what
// arrived, and the next pass goes on from there.
const drainFilesWait = 2 * time.Minute

// pullWait bounds the pulls of one page's report files; a cut keeps what
// arrived, the import fails and its next pass goes on from there.
const pullWait = 2 * time.Minute

// partPeer is the part prefix of a machine grant's pushes.
func partPeer(g MachineGrant) string { return g.ID }

// checkRefs refuses a request's files beyond the caps, or not of the
// form a file has.
func checkRefs(refs []federation.FileRef, names bool) error {
	if len(refs) > files.MaxFiles {
		return fail(InvalidArgument, fmt.Sprintf("Give at most %d files.", files.MaxFiles))
	}
	var total int64
	for _, f := range refs {
		if !files.ValidSHA(f.SHA256) || f.Size < 0 || f.Size > files.MaxFileBytes || (names && files.CheckName(f.Name) != nil) {
			return fail(InvalidArgument, "Each file needs a name, its SHA-256 in lower-case hex and a size of at most 8 MiB.")
		}
		total += f.Size
	}
	if total > files.MaxMessageBytes {
		return fail(InvalidArgument, fmt.Sprintf("The files are over %d MiB together.", files.MaxMessageBytes>>20))
	}
	return nil
}

func (s *Service) filesFolder() (*files.Store, error) {
	fs := s.store.Files()
	if fs == nil {
		return nil, fail(Unavailable, "This Cuejack keeps no files.")
	}
	return fs, nil
}

// LinkFilesHave is the have route: how much this machine holds of each
// file. An object here is held for the request that names it.
func (s *Service) LinkFilesHave(ctx context.Context, g MachineGrant, in federation.FilesHave) (federation.FilesHeld, error) {
	out, err := s.filesHave(ctx, partPeer(g), in, func(f federation.FileRef, h *files.Hold) { s.held.keep(receivedKey(f.SHA256), task.File{}, h) })
	return out, filesErr(err)
}

// filesHave says how much this machine holds of each file that peer sends; keep
// takes the hold of each whole one. A refusal of the files folder is its own error.
func (s *Service) filesHave(ctx context.Context, peer string, in federation.FilesHave, keep func(federation.FileRef, *files.Hold)) (federation.FilesHeld, error) {
	if len(in.Files) == 0 {
		return federation.FilesHeld{}, fail(InvalidArgument, "Give 1 to 8 files.")
	}
	if err := checkRefs(in.Files, false); err != nil {
		return federation.FilesHeld{}, err
	}
	fs, err := s.filesFolder()
	if err != nil {
		return federation.FilesHeld{}, err
	}
	out := federation.FilesHeld{Files: make([]federation.FileHeld, len(in.Files))}
	for i, f := range in.Files {
		// Held first: an object found here then stays for the request.
		hold, err := fs.Hold(ctx, f.SHA256)
		if err != nil {
			return federation.FilesHeld{}, err
		}
		r, err := fs.Have(peer, f.SHA256, f.Size)
		if err != nil {
			hold.Release()
			return federation.FilesHeld{}, err
		}
		if r.Complete {
			keep(f, hold)
		} else {
			hold.Release()
		}
		out.Files[i] = federation.FileHeld{SHA256: f.SHA256, Offset: r.Offset, Complete: r.Complete}
	}
	return out, nil
}

// LinkFilesPush is the push route: one chunk of a file at offset, appended
// only at the part's length (files.Append); the last one makes it the
// object, held for the request that names it.
func (s *Service) LinkFilesPush(ctx context.Context, g MachineGrant, f federation.FileRef, offset int64, chunk []byte) (federation.FileHeld, error) {
	out, err := s.filesPush(ctx, partPeer(g), f, offset, chunk, func(h *files.Hold) { s.held.keep(receivedKey(f.SHA256), task.File{}, h) })
	return out, filesErr(err)
}

// filesPush takes one chunk of a file that peer sends; keep takes the hold of the
// object that the last one makes. A refusal of the files folder is its own error.
func (s *Service) filesPush(ctx context.Context, peer string, f federation.FileRef, offset int64, chunk []byte, keep func(*files.Hold)) (federation.FileHeld, error) {
	if err := checkRefs([]federation.FileRef{f}, false); err != nil {
		return federation.FileHeld{}, err
	}
	if offset < 0 || len(chunk) > files.Chunk || offset > f.Size-int64(len(chunk)) {
		return federation.FileHeld{}, fail(InvalidArgument, fmt.Sprintf("A chunk is at most %d KiB and ends within the file.", files.Chunk>>10))
	}
	fs, err := s.filesFolder()
	if err != nil {
		return federation.FileHeld{}, err
	}
	hold, err := fs.Hold(ctx, f.SHA256)
	if err != nil {
		return federation.FileHeld{}, err
	}
	r, err := fs.Append(ctx, peer, f.SHA256, f.Size, offset, chunk)
	switch {
	case errors.Is(err, files.ErrPartBad):
		hold.Release()
		return federation.FileHeld{}, fail(InvalidArgument, files.ErrPartBad.Error()+".")
	case err != nil:
		hold.Release()
		return federation.FileHeld{}, err
	case r.Complete:
		keep(hold)
	default:
		hold.Release()
	}
	return federation.FileHeld{SHA256: f.SHA256, Offset: r.Offset, Complete: r.Complete}, nil
}

// LinkFilesPull is the pull route: at most files.Chunk bytes from offset
// of a file that a report of one of the link's tasks has a live use of. A
// hash alone grants nothing.
func (s *Service) LinkFilesPull(ctx context.Context, g MachineGrant, taskID, sha string, offset int64) ([]byte, error) {
	if !files.ValidSHA(sha) || offset < 0 || taskID == "" || len(taskID) > 64 {
		return nil, fail(InvalidArgument, "Give the task, the file's SHA-256 and an offset.")
	}
	fs, err := s.filesFolder()
	if err != nil {
		return nil, err
	}
	hold, err := fs.Hold(ctx, sha)
	if err != nil {
		return nil, filesErr(err)
	}
	defer hold.Release()
	// Checked under the hold: a use that ends now lets the bytes go only
	// after this read.
	live, err := s.store.ReportFileLive(ctx, task.LinkOriginator(g.ID), taskID, sha)
	if err != nil {
		return nil, translate(err, messages{})
	}
	if !live {
		return nil, ErrFileGone
	}
	b, err := fs.ReadAt(sha, offset)
	if errors.Is(err, files.ErrNoObject) || errors.Is(err, files.ErrChanged) {
		if errors.Is(err, files.ErrChanged) {
			s.logf("files: a report file of task %s was changed after Cuejack stored it: not sent", taskID)
		}
		return nil, ErrFileGone
	}
	return b, translate(err, messages{})
}

// linkFiles is a request's files as this machine holds them, each object
// held until release, with the type sniffed from its bytes: a file it does
// not hold is ErrFilesMissing, and nothing of the request is written. It
// runs after the receipt gate: an exact repeat answers its recorded result
// whatever this machine holds now.
func (s *Service) linkFiles(ctx context.Context, refs []federation.FileRef) ([]task.File, func(), error) {
	if len(refs) == 0 {
		return nil, func() {}, nil
	}
	if err := checkRefs(refs, true); err != nil {
		return nil, nil, err
	}
	fs, err := s.filesFolder()
	if err != nil {
		return nil, nil, err
	}
	shas := make([]string, len(refs))
	for i, f := range refs {
		shas[i] = f.SHA256
	}
	hold, err := fs.Hold(ctx, shas...)
	if err != nil {
		return nil, nil, filesErr(err)
	}
	out := make([]task.File, len(refs))
	for i, f := range refs {
		o, err := fs.Take(ctx, f.SHA256, f.Size, f.Name)
		switch {
		case errors.Is(err, files.ErrNoObject):
			hold.Release()
			return nil, nil, ErrFilesMissing
		case err != nil:
			hold.Release()
			return nil, nil, translate(filesErr(err), messages{})
		}
		out[i] = storedFile(f.Name, o)
	}
	return out, hold.Release, nil
}

// fileRefs is what a request carries of its files.
func fileRefs(fs []task.File) []federation.FileRef {
	if len(fs) == 0 {
		return nil
	}
	out := make([]federation.FileRef, len(fs))
	for i, f := range fs {
		out[i] = federation.FileRef{Name: f.Name, SHA256: f.SHA256, Size: f.Size}
	}
	return out
}

// pushError is a push of a request's files that stopped: what the other
// machine confirmed it holds of them (held, of total), and whether the
// last chunk sent may have arrived beyond that (uncertain: its answer was
// lost and no later read confirmed the length). known is false when no
// answer said what it holds.
type pushError struct {
	held, total int64
	known       bool
	uncertain   bool
	err         error
}

// Error is typed: counts and the diagnosis, never the peer's text.
func (e *pushError) Error() string {
	return fmt.Sprintf("files pushed: %d of %d bytes confirmed (uncertain %v): %s", e.held, e.total, e.uncertain, federation.Diagnose(e.err))
}

func (e *pushError) Unwrap() error { return e.err }

// errFileLostHere: a file a forward names is no longer on this machine.
var errFileLostHere = errors.New("a file is no longer on this machine")

// errFileChangedHere: an agent changed a file a forward names, so it is not
// sent as if it were whole.
var errFileChangedHere = errors.New("a file was changed after Cuejack stored it")

// pushFiles sends the files the other machine does not hold yet: it asks
// what it holds of each, then sends each one's chunks from there, at most
// a bounded number of calls per file. Every answer must be for the file
// asked about, with a length it can have (federation.FileHeld.Fits), else
// nothing of it is used. A push that stops reads what the machine holds
// again within the bound left, so the error states only confirmed
// progress. This machine holds the objects (the caller's upload holds,
// its message's uses or its forward). An error is a *pushError,
// errFileLostHere or errFileChangedHere.
func (s *Service) pushFiles(ctx context.Context, client *federation.Client, runtime, epoch string, refs []federation.FileRef) error {
	if len(refs) == 0 {
		return nil
	}
	folder := s.store.Files()
	if folder == nil {
		return errFileLostHere
	}
	var total int64
	for _, f := range refs {
		total += f.Size
	}
	// have reads what the machine holds of each file: its length, and
	// whether it is complete.
	have := func() ([]int64, []bool, error) {
		held, err := client.FilesHave(ctx, runtime, epoch, federation.FilesHave{Files: refs})
		if err != nil {
			return nil, nil, err
		}
		at, done := make([]int64, len(refs)), make([]bool, len(refs))
		for i, h := range held.Files {
			at[i], done[i] = h.Offset, h.Complete
			if h.Complete {
				at[i] = refs[i].Size
			}
		}
		return at, done, nil
	}
	sum := func(at []int64) int64 {
		var n int64
		for _, v := range at {
			n += v
		}
		return n
	}
	at, done, err := have()
	if err != nil {
		return &pushError{total: total, err: err}
	}
	// stopped reads the lengths again: a chunk whose answer was lost may
	// have arrived.
	stopped := func(err error) error {
		if again, _, rerr := have(); rerr == nil {
			return &pushError{held: sum(again), total: total, known: true, err: err}
		}
		return &pushError{held: sum(at), total: total, known: true, uncertain: true, err: err}
	}
	for i, f := range refs {
		complete := done[i]
		for calls := 0; calls < int(f.Size/files.Chunk)+4 && !complete; calls++ {
			chunk, err := folder.ReadAt(f.SHA256, at[i])
			if errors.Is(err, files.ErrNoObject) {
				return errFileLostHere
			} else if errors.Is(err, files.ErrChanged) {
				return errFileChangedHere
			} else if err != nil {
				return &pushError{held: sum(at), total: total, known: true, err: err}
			}
			chunk = chunk[:min(int64(len(chunk)), f.Size-at[i])]
			r, err := client.FilesPush(ctx, runtime, epoch, f, at[i], chunk)
			if err != nil {
				return stopped(err)
			}
			complete = r.Complete
			at[i] = r.Offset
			if complete {
				at[i] = f.Size
			}
		}
		if !complete {
			return stopped(errors.New("the transfer made no progress"))
		}
	}
	return nil
}

// pushNote says what a call whose files did not all reach the machine is
// told: only the progress that machine confirmed.
func pushNote(machine string, err error) error {
	if errors.Is(err, errFileLostHere) {
		return fail(InvalidArgument, "A file is no longer on this machine. Give the files again. Nothing was sent.")
	}
	if errors.Is(err, errFileChangedHere) {
		return fail(InvalidArgument, "A file was changed after Cuejack stored it. Give the files again. Nothing was sent.")
	}
	var pe *pushError
	if errors.As(err, &pe) {
		var se *federation.StatusError
		switch {
		case errors.As(pe.err, &se) && se.Status < 500 && se.Message != "":
			return fail(Unavailable, fmt.Sprintf("Machine %s did not take the files: %s Nothing was sent.", machine, se.Message))
		case !pe.known:
			return fail(Unavailable, fmt.Sprintf("Machine %s did not say what it holds of the files. Nothing was sent: call again with the same arguments.", machine))
		case pe.uncertain:
			return fail(Unavailable, fmt.Sprintf("Machine %s holds at least %s of %s of the files; the last part sent may have arrived too. Nothing was sent: "+
				"call again with the same arguments to send the rest.", machine, task.FileSize(pe.held), task.FileSize(pe.total)))
		}
		return fail(Unavailable, fmt.Sprintf("Machine %s holds %s of %s of the files now. Nothing was sent: "+
			"call again with the same arguments to send the rest.", machine, task.FileSize(pe.held), task.FileSize(pe.total)))
	}
	return fail(Unavailable, "Machine "+machine+" did not take the files. Nothing was sent.")
}

// filesMissing says whether err is the other machine's whole refusal of a
// request whose files it does not hold (409 conflict): nothing was written.
func filesMissing(err error) bool {
	return federation.FilesMissing(err, http.StatusConflict, string(Conflict))
}

// withinReserve is ctx ending sendReserve before its deadline: the push
// leaves time for the request.
func withinReserve(ctx context.Context) (context.Context, context.CancelFunc) {
	if d, ok := ctx.Deadline(); ok {
		return context.WithDeadline(ctx, d.Add(-sendReserve))
	}
	return context.WithCancel(ctx)
}

// FilesWait is why a pairing's import waits: the report files of its next
// notice need room on this Mac that its budget does not have.
// The notices before it are imported; its cursor and the bytes that
// arrived stay. Only a pull that gets the files ends it: no health read
// does.
type FilesWait struct {
	// Machine is the pairing's name; Bytes what the notice's files still
	// need.
	Machine string `json:"machine"`
	Bytes   int64  `json:"bytes"`
	Text    string `json:"text"`
}

func (w *FilesWait) Error() string {
	return fmt.Sprintf("report files wait for room: %d bytes", w.Bytes)
}

func filesWait(machine string, need int64) *FilesWait {
	return &FilesWait{Machine: machine, Bytes: need, Text: fmt.Sprintf("Files from machine %s wait for room on this computer: they need %s more, and Cuejack holds 1 GiB of files, its limit. "+
		"Notices from %s wait behind them. Files go when their tasks' contexts close or 7 days pass; then they come.", machine, task.FileSize(need), machine)}
}

// waits are the pairings whose import waits for room, in memory: a start
// learns it again at its first pull.
type waits struct {
	mu sync.Mutex
	by map[string]*FilesWait
}

func (w *waits) set(pairingID string, v *FilesWait) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.by == nil {
		w.by = map[string]*FilesWait{}
	}
	if v == nil {
		delete(w.by, pairingID)
		return
	}
	w.by[pairingID] = v
}

func (w *waits) get(pairingID string) *FilesWait {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.by[pairingID]
}

// pullFiles gets the report files of a page's new notices that this
// machine lacks, before the page's import: each into its part, from what
// arrived, then as its object, held until release. A file the other
// machine no longer gives (its whole refusal files_missing, 404) is
// recorded ended, missing. The notices are checked first, whole: each
// file's hash, name and size, at most 8 and 16 MiB in all; a notice that
// is not is an error, and nothing is imported. When this Mac has no room
// for a notice's files, ready is the number of items before it, which the
// import takes, and wait says what they need; the notice, its part and
// the cursor wait. Any other failure fails the import; parts keep what
// arrived.
func (s *Service) pullFiles(ctx context.Context, client *federation.Client, runtime, machine, machineID string, cursor int64, items []task.Imported, page federation.NoticePage) (pulled, error) {
	var holds []*files.Hold
	out := pulled{ready: len(items)}
	out.release = func() {
		for _, h := range holds {
			h.Release()
		}
	}
	fail := func(err error) (pulled, error) {
		out.release()
		return pulled{release: func() {}}, err
	}
	notices := map[int64]federation.Notice{}
	for _, n := range page.Notices {
		notices[n.Sequence] = n
		if err := checkNoticeFiles(n); err != nil {
			return fail(err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, pullWait)
	defer cancel()
	folder := s.store.Files()
	for i := range items {
		n := notices[items[i].Sequence]
		if items[i].Sequence <= cursor || len(n.Files) == 0 {
			continue
		}
		if folder == nil {
			return fail(task.ErrNoFiles)
		}
		fs := make([]task.File, len(n.Files))
		for j, f := range n.Files {
			fs[j] = task.File{Name: f.Name, SHA256: f.SHA256, Size: f.Size, Media: f.Media}
			if f.Ended != "" {
				fs[j].Ended = task.EndedMissing
				continue
			}
			hold, err := folder.Hold(ctx, f.SHA256)
			if err != nil {
				return fail(err)
			}
			holds = append(holds, hold)
			gone, err := s.pullFile(ctx, client, runtime, machineID, n.TaskID, f)
			if errors.Is(err, files.ErrQuota) {
				// The notices before this one go in; it waits for room.
				out.ready, out.wait = i, filesWait(machine, need(folder, machineID, n.Files[j:]))
				return out, nil
			}
			if err != nil {
				return fail(err)
			}
			if !gone {
				var o files.Object
				if o, err = folder.Take(ctx, f.SHA256, f.Size, f.Name); err == nil {
					fs[j].Path = o.Path
				} else if !errors.Is(err, files.ErrNoLinks) {
					return fail(err)
				}
			}
			if fs[j].Path == "" {
				// Not given now, or no path can be made here: the report
				// still comes.
				fs[j].Ended = task.EndedMissing
			}
		}
		items[i].Files = fs
		out.any = true
	}
	return out, nil
}

// checkNoticeFiles refuses a notice whose files are not what a report can
// carry: a valid hash, name and size each, at most 8 and 16 MiB in all.
func checkNoticeFiles(n federation.Notice) error {
	if len(n.Files) > files.MaxFiles {
		return fmt.Errorf("notice %s carries more than %d files", n.ID, files.MaxFiles)
	}
	var total int64
	for _, f := range n.Files {
		if !files.ValidSHA(f.SHA256) || f.Size < 0 || f.Size > files.MaxFileBytes || files.CheckName(f.Name) != nil {
			return fmt.Errorf("notice %s carries a file that is not valid", n.ID)
		}
		total += f.Size
	}
	if total > files.MaxMessageBytes {
		return fmt.Errorf("notice %s carries files over %d MiB together", n.ID, files.MaxMessageBytes>>20)
	}
	return nil
}

// need is the bytes the files still need here: each object not held,
// once for each hash whatever names it has, less what its part holds.
func need(folder *files.Store, machineID string, fs []federation.NoticeFile) int64 {
	var n int64
	seen := map[string]bool{}
	for _, f := range fs {
		if f.Ended != "" || seen[f.SHA256] {
			continue
		}
		seen[f.SHA256] = true
		r, err := folder.Have(machineID, f.SHA256, f.Size)
		switch {
		case err != nil:
			n += f.Size
		case !r.Complete:
			n += max(f.Size-r.Offset, 0)
		}
	}
	return n
}

// pulled is what pullFiles holds: release ends the holds; any says a
// notice carried files; ready is the items the import takes (all but those
// from a notice that waits for room); wait, when set, says why.
type pulled struct {
	release func()
	any     bool
	ready   int
	wait    *FilesWait
}

// pullFile gets one file into this machine's objects, through its part;
// gone is the other machine's whole refusal that it gives the file no
// longer. The part's length and each answer are checked against the
// file's size before they are used: a part longer than the file, or an
// answer past its end, is an error and nothing advances.
func (s *Service) pullFile(ctx context.Context, client *federation.Client, runtime, machineID, taskID string, f federation.NoticeFile) (gone bool, _ error) {
	folder := s.store.Files()
	for calls := 0; calls < int(f.Size/files.Chunk)+4; calls++ {
		// The one evidence check (files.Have): an object or part of
		// another length than the notice's size fails the import.
		r, err := folder.Have(machineID, f.SHA256, f.Size)
		if err != nil {
			return false, fmt.Errorf("pull of a report file: %w", err)
		}
		if r.Complete {
			return false, nil
		}
		var b []byte
		if r.Offset < f.Size {
			b, err = client.FilesPull(ctx, runtime, taskID, f.SHA256, r.Offset, files.Chunk)
			if federation.FilesMissing(err, http.StatusNotFound, string(NotFound)) {
				return true, nil
			}
			if err != nil {
				return false, fmt.Errorf("pull of a report file: %w", err)
			}
			if len(b) == 0 || int64(len(b)) > f.Size-r.Offset {
				return false, fmt.Errorf("pull of a report file: the machine sent %d bytes at %d of %d", len(b), r.Offset, f.Size)
			}
		}
		if _, err := folder.Append(ctx, machineID, f.SHA256, f.Size, r.Offset, b); err != nil {
			return false, fmt.Errorf("pull of a report file: %w", err)
		}
	}
	return false, errors.New("pull of a report file: the transfer made no progress")
}

// noticeFiles is the files of a report, as a notice carries them to the
// other machine: never a path.
func noticeFilesOut(uses []task.FileUse) []federation.NoticeFile {
	if len(uses) == 0 {
		return nil
	}
	out := make([]federation.NoticeFile, len(uses))
	for i, u := range uses {
		out[i] = federation.NoticeFile{Name: u.Name, SHA256: u.SHA256, Size: u.Size, Media: u.Media, Ended: u.EndedWhy}
	}
	return out
}

// withoutPaths is d with each file list as a sender sees it: names, types
// and sizes, never this machine's paths, which mean nothing to another
// machine.
func withoutPaths(d TaskDetail) TaskDetail {
	strip := func(l *FileList) *FileList {
		if l == nil {
			return nil
		}
		c := &FileList{Items: make([]File, len(l.Items))}
		for i, f := range l.Items {
			c.Items[i] = File{Name: f.Name, Type: f.Type, Size: f.Size, Removed: f.Removed}
		}
		return c
	}
	d.BriefFiles = strip(d.BriefFiles)
	if d.Report != nil {
		r := *d.Report
		r.Files = strip(r.Files)
		d.Report = &r
	}
	d.Attempts = append([]Attempt(nil), d.Attempts...)
	for i := range d.Attempts {
		if a := d.Attempts[i].Report; a != nil {
			r := *a
			r.Files = strip(r.Files)
			d.Attempts[i].Report = &r
		}
	}
	d.Messages = append([]Message(nil), d.Messages...)
	for i := range d.Messages {
		d.Messages[i].Files = strip(d.Messages[i].Files)
	}
	return d
}

// localReportFiles shows, in another machine's task detail, this machine's
// own paths of each report's files that it imported (importReportFiles);
// a report whose files it has not imported keeps the names that machine
// gave.
func (s *Service) localReportFiles(ctx context.Context, d *TaskDetail) {
	var reports []*Report
	if d.Report != nil {
		reports = append(reports, d.Report)
	}
	for i := range d.Attempts {
		if d.Attempts[i].Report != nil {
			reports = append(reports, d.Attempts[i].Report)
		}
	}
	var ids []string
	for _, r := range reports {
		if r.AttemptID != "" {
			ids = append(ids, r.AttemptID)
		}
	}
	if len(ids) == 0 {
		return
	}
	uses, err := s.store.Uses(ctx, task.OwnerReport, ids...)
	if err != nil {
		return
	}
	for _, r := range reports {
		if u := uses[r.AttemptID]; len(u) > 0 {
			r.Files = wireFileList(u, true)
		}
	}
}

// pushWithin is pushFiles within a call's bound, leaving sendReserve for
// the request.
func (s *Service) pushWithin(ctx context.Context, client *federation.Client, h federation.Health, refs []federation.FileRef) error {
	if len(refs) == 0 {
		return nil
	}
	ctx, cancel := withinReserve(ctx)
	defer cancel()
	return s.pushFiles(ctx, client, h.RuntimeID, h.Epoch, refs)
}
