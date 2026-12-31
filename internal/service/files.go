package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/task"
)

// UploadTTL is how long an upload token is good: its caller sends the
// request that names it right after the upload.
const UploadTTL = 10 * time.Minute

// UploadPrefix starts every upload token.
const UploadPrefix = "upload_"

// Upload is a stored upload as its caller gets it back: the token it
// names the file by in its request, and what the file is.
type Upload struct {
	Token  string `json:"token"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Media  string `json:"media"`
}

// heldFiles are the files the daemon holds in memory for a request that
// comes next (files.md): an upload, by its token, and an object another
// machine pushed or asked about, by receivedKey. A restart costs a new
// upload or push, never a wrong answer. A key is no part of a request's
// identity.
type heldFiles struct {
	mu sync.Mutex
	by map[string]heldFile
}

type heldFile struct {
	file task.File
	hold *files.Hold
	// at is when it was stored, on the monotonic clock.
	at time.Time
}

// receivedKey is the key of an object another machine pushed: never a
// token (UploadPrefix).
func receivedKey(sha string) string { return "received_" + sha }

// keep holds a file under key for UploadTTL from now, in place of an older
// one.
func (h *heldFiles) keep(key string, f task.File, hold *files.Hold) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweepLocked()
	if h.by == nil {
		h.by = map[string]heldFile{}
	}
	h.by[key].hold.Release()
	h.by[key] = heldFile{file: f, hold: hold, at: time.Now()}
}

// sweep releases the files past UploadTTL.
func (h *heldFiles) sweep() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweepLocked()
}

func (h *heldFiles) sweepLocked() {
	for k, v := range h.by {
		if time.Since(v.at) > UploadTTL {
			v.hold.Release()
			delete(h.by, k)
		}
	}
}

// Upload stores one file a caller-side reader read (the MCP relay, the
// CLI) and returns its token. The daemon never opens the caller's path
// (I10): it gets the bytes.
func (s *Service) Upload(ctx context.Context, role Role, name string, r io.Reader) (Upload, error) {
	if err := require(role, Agent, "uploading a file"); err != nil {
		return Upload{}, err
	}
	fs := s.store.Files()
	if fs == nil {
		return Upload{}, fail(Unavailable, "This Cuejack keeps no files. Nothing was sent.")
	}
	if err := files.CheckName(name); err != nil {
		return Upload{}, fail(InvalidArgument, fmt.Sprintf("%v. Nothing was sent.", err))
	}
	// Expired tokens release their objects before this one is charged.
	s.held.sweep()
	o, hold, err := fs.Ingest(ctx, name, r)
	if err != nil {
		return Upload{}, filesErr(err)
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		hold.Release()
		return Upload{}, err
	}
	token := UploadPrefix + hex.EncodeToString(b)
	s.held.keep(token, storedFile(name, o), hold)
	return Upload{Token: token, Name: name, SHA256: o.SHA256, Size: o.Size, Media: o.Media}, nil
}

// storedFile is an object as a request carries it under name.
func storedFile(name string, o files.Object) task.File {
	return task.File{Name: name, SHA256: o.SHA256, Size: o.Size, Media: o.Media, Path: o.Path}
}

// filesErr is a files folder refusal as the caller sees it: nothing was
// sent.
func filesErr(err error) error {
	// The sentinel's own text: a wrapped cause may name private paths.
	for _, e := range []error{files.ErrTooLarge, files.ErrQuota, files.ErrSizeDiffers} {
		if errors.Is(err, e) {
			return fail(InvalidArgument, e.Error()+".")
		}
	}
	for _, e := range []error{files.ErrUsage, files.ErrBusy, files.ErrNoLinks} {
		if errors.Is(err, e) {
			return fail(Unavailable, e.Error()+".")
		}
	}
	return err
}

// filesIn resolves a request's upload tokens to its files, in order, held
// until release, and checks the caps again; every refusal says that
// nothing was sent. A path in place of a token is refused: only a
// caller-side reader reads files (I10).
func (s *Service) filesIn(tokens []string) ([]task.File, func(), error) {
	if len(tokens) == 0 {
		return nil, func() {}, nil
	}
	if len(tokens) > files.MaxFiles {
		return nil, nil, fail(InvalidArgument, fmt.Sprintf("Give at most %d files. Nothing was sent.", files.MaxFiles))
	}
	fs := s.store.Files()
	if fs == nil {
		return nil, nil, fail(Unavailable, "This Cuejack keeps no files. Nothing was sent.")
	}
	u := &s.held
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sweepLocked()
	out := make([]task.File, len(tokens))
	shas := make([]string, len(tokens))
	var total int64
	for i, t := range tokens {
		upload := strings.HasPrefix(t, UploadPrefix)
		v, ok := u.by[t]
		switch {
		case ok && upload:
		case upload:
			return nil, nil, fail(InvalidArgument, fmt.Sprintf("File %d was uploaded more than %d minutes ago or before a restart. Give the file again. Nothing was sent.", i+1, int(UploadTTL.Minutes())))
		default:
			return nil, nil, fail(InvalidArgument, "files are paths that Cuejack's local MCP server or CLI reads; this client sent none it read. "+
				"Use the cuejack MCP server on this computer, or the CLI with --file. Nothing was sent.")
		}
		out[i], shas[i] = v.file, v.file.SHA256
		total += v.file.Size
	}
	if total > files.MaxMessageBytes {
		return nil, nil, fail(InvalidArgument, fmt.Sprintf("The files are over %d MiB together. Nothing was sent.", files.MaxMessageBytes>>20))
	}
	// The tokens hold these objects already, so no Collect is removing one:
	// this hold does not wait.
	hold, err := fs.Hold(context.Background(), shas...)
	if err != nil {
		return nil, nil, filesErr(err)
	}
	return out, hold.Release, nil
}

// requestFiles is filesIn of a request's tokens, or, for a request another
// machine sent, its files as this machine holds them (linkFiles holds
// them for the whole call).
func (s *Service) requestFiles(tokens []string, linked []task.File) ([]task.File, func(), error) {
	if linked != nil {
		return linked, func() {}, nil
	}
	return s.filesIn(tokens)
}

// RunFileSweep refuses the push inputs that nothing gave in a minute, ends the file
// uses whose end came and removes the bytes no live use keeps, at the start and
// every interval until ctx ends.
func (s *Service) RunFileSweep(ctx context.Context, interval time.Duration, report func(error)) {
	for {
		err := errors.Join(s.refuseNotGiven(ctx, time.Now().Add(-time.Minute)), s.SweepFiles(ctx))
		if err != nil && ctx.Err() == nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// SweepFiles is one pass of RunFileSweep.
func (s *Service) SweepFiles(ctx context.Context) error {
	fs := s.store.Files()
	if fs == nil {
		return nil
	}
	// An abandoned upload's token releases its object, so the collection
	// below can remove it; so does a pushed file no request named.
	s.held.sweep()
	if _, err := s.store.EndFileUses(ctx, time.Now()); err != nil {
		return fmt.Errorf("end file uses: %w", err)
	}
	_, err := fs.Collect(func() (map[string]bool, error) { return s.store.LiveFiles(ctx) })
	return err
}

// File is an attached file in a view: for a recipient its
// read-only path, or why it was removed; for the sender name, type
// and size only.
type File struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Size    int64  `json:"size"`
	Path    string `json:"path,omitempty"`
	Removed string `json:"removed,omitempty"`
}

// FileList is an item's files in a view, with when they go.
type FileList struct {
	Note  string `json:"note,omitempty"`
	Items []File `json:"items"`
}

func wireFiles(uses []task.FileUse, paths bool) []File {
	out := make([]File, 0, len(uses))
	for _, u := range uses {
		f := File{Name: u.Name, Type: u.Media, Size: u.Size}
		if paths {
			if u.Live() && u.Path != "" {
				f.Path = u.Path
			} else {
				f.Removed = task.EndedText(u.EndedWhy)
			}
		}
		out = append(out, f)
	}
	return out
}

// wireFileList is an item's files, nil for none: the note says, to a
// recipient, that the files are read-only and how long they stay.
func wireFileList(uses []task.FileUse, paths bool) *FileList {
	if len(uses) == 0 {
		return nil
	}
	l := &FileList{Items: wireFiles(uses, paths)}
	if paths {
		l.Note = task.FilesNote(uses)
	}
	return l
}

// fileURI is a stored file's URI, "" for none.
func fileURI(path string) string {
	if path == "" {
		return ""
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// taskFiles adds the files of a task view's brief, messages and reports:
// with paths for items the reader received (received for the brief and
// messages, reports for the reports), else names only.
func taskFiles(ctx context.Context, r task.TaskReader, out *TaskDetail, received, reports bool) error {
	brief, err := r.Uses(ctx, task.OwnerBrief, out.ID)
	if err != nil {
		return err
	}
	out.BriefFiles = wireFileList(brief[out.ID], received)
	ids := make([]string, len(out.Messages))
	for i, m := range out.Messages {
		ids[i] = m.ID
	}
	msgs, err := r.Uses(ctx, task.OwnerMessage, ids...)
	if err != nil {
		return err
	}
	for i := range out.Messages {
		out.Messages[i].Files = wireFileList(msgs[out.Messages[i].ID], received)
	}
	var attempts []string
	if out.Report != nil {
		attempts = append(attempts, out.Report.attempt)
	}
	for _, a := range out.Attempts {
		if a.Report != nil {
			attempts = append(attempts, a.Report.attempt)
		}
	}
	rep, err := r.Uses(ctx, task.OwnerReport, attempts...)
	if err != nil {
		return err
	}
	if out.Report != nil {
		out.Report.Files = wireFileList(rep[out.Report.attempt], reports)
	}
	for i := range out.Attempts {
		if a := out.Attempts[i].Report; a != nil {
			a.Files = wireFileList(rep[a.attempt], reports)
		}
	}
	return nil
}
