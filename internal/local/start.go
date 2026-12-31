package local

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// state is what a start opens in its state directory before it serves.
type state struct {
	store    *task.Store
	svc      *service.Service
	keys     *macKeys
	settings task.Settings
}

// openState is a start's work on the state directory dir, up to the sockets: the
// ledger with its migrations, the files, the start gate and the Mac key, which
// it reads in keys. A migration keeps the ledger from before in backups. The daemon
// runs it on its own directory, and Rehearse on a copy.
func openState(ctx context.Context, dir, backups, keys string, options Options) (_ *state, err error) {
	log := cmp.Or[io.Writer](options.Log, io.Discard)
	path := filepath.Join(dir, "tasks.db")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(file.Chmod(0600), file.Close()); err != nil {
		return nil, err
	}
	store, err := task.OpenKeeping(path, backups)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			store.Close()
		}
	}()
	store.SetDefaultRelay(options.DefaultRelay)
	// Files of messages (files.md): their folder holds the bytes the
	// ledger's file uses grant.
	fileStore, err := files.Open(dir)
	if err != nil {
		return nil, err
	}
	fileStore.SetLog(func(format string, args ...any) { fmt.Fprintf(log, format+"\n", args...) })
	store.SetFiles(fileStore)
	for _, note := range store.MigrationNotes() {
		fmt.Fprintf(log, "%s\n", note)
	}
	identity, err := countStart(ctx, store, dir)
	if err != nil {
		return nil, err
	}
	// Before the sockets: a compact holds the ledger.
	compactAtStart(ctx, store, dir, log)
	if identity.Restored() {
		fmt.Fprintf(log, "federation: the ledger was restored at %s; its links are in quarantine until cuejack machine release\n", identity.RestoredAt)
	}
	out := &state{store: store, svc: service.New(store, options.Config, options.Harnesses), keys: &macKeys{store: store, dir: keys}}
	if err = out.svc.RekeyLimits(ctx); err != nil {
		return nil, err
	}
	if out.settings, err = store.Settings(ctx); err != nil {
		return nil, err
	}
	// A Mac key that federation recorded must be there before anything
	// else can make one.
	if err = out.keys.check(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// Rehearse makes this build's start on a private copy of dir's state and says
// why it fails. dir stays as it is, also beside the daemon that serves it.
func Rehearse(ctx context.Context, dir string, options Options) error {
	if err := files.CheckFolders(dir); err != nil {
		return err
	}
	at, err := os.MkdirTemp("", "cuejack-start-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(at)
	// The start file before the ledger, as a start counts in the ledger first: a
	// daemon that starts between the two reads never makes the copy look older.
	started, err := readStartFile(dir)
	if err == nil && started > 0 {
		err = writeStartFile(at, started)
	}
	if err != nil {
		return err
	}
	ledger := filepath.Join(dir, "tasks.db")
	if _, err := os.Lstat(ledger); err == nil {
		if err := task.Copy(ledger, filepath.Join(at, "tasks.db")); err != nil {
			return fmt.Errorf("%s cannot be read: %w", ledger, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The backup of a migration goes where the real one will, and away again.
	backups := filepath.Join(dir, "backups", filepath.Base(at))
	defer os.RemoveAll(backups)
	s, err := openState(ctx, at, backups, dir, options)
	if err != nil {
		return err
	}
	return s.store.Close()
}
