package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SpoolDir is a host session's spool folder, under its session folder: the
// files an executor attached to a report or a send, kept by the host until
// the daemon imports the record that names them.
const SpoolDir = "spool"

// ErrSpoolFull refuses a spool write over SpoolBytes.
var ErrSpoolFull = errors.New("this session holds 64 MiB of files not yet taken by Cuejack. Nothing was sent. Try again later")

// Spooled describes a spool file: what a journal record carries of a file
// (never its bytes).
type Spooled struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Media  string `json:"media"`
}

// NewSpoolID makes a spool id.
func NewSpoolID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "sp_" + hex.EncodeToString(b[:]), nil
}

// ValidSpoolID reports whether id has the form NewSpoolID makes.
func ValidSpoolID(id string) bool {
	if len(id) != 27 || !strings.HasPrefix(id, "sp_") {
		return false
	}
	_, err := hex.DecodeString(id[3:])
	return err == nil
}

// SpoolPath is a spool file's path in a session folder.
func SpoolPath(session, id string) string { return filepath.Join(session, SpoolDir, id) }

// WriteSpool writes data as a new spool file of the session folder, synced
// with its folder before it returns, admitted under the Mac's budget of
// state (Admit, under quota). Its name is a hard link, as its object and its
// recipients' paths will be: a state folder that has none refuses here
// (ErrNoLinks), before the host acknowledges, not at the import.
func WriteSpool(ctx context.Context, state string, quota int64, session, name string, data []byte) (Spooled, error) {
	if err := CheckName(name); err != nil {
		return Spooled{}, err
	}
	if len(data) > MaxFileBytes {
		return Spooled{}, ErrTooLarge
	}
	dir := filepath.Join(session, SpoolDir)
	if err := mkdirSynced(dir); err != nil {
		return Spooled{}, err
	}
	if SpoolUsage(session)+int64(len(data)) > SpoolBytes {
		return Spooled{}, ErrSpoolFull
	}
	id, err := NewSpoolID()
	if err != nil {
		return Spooled{}, err
	}
	err = Admit(ctx, state, quota, int64(len(data)), func() error {
		f, err := os.CreateTemp(dir, ".w-*")
		if err != nil {
			return err
		}
		tmp := f.Name()
		defer os.Remove(tmp)
		_, err = f.Write(data)
		if err == nil {
			err = f.Chmod(0o400)
		}
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = hardLink(tmp, filepath.Join(dir, id))
		}
		if err == nil {
			err = os.Remove(tmp)
		}
		if err == nil {
			err = syncDir(dir)
		}
		return err
	})
	if err != nil {
		return Spooled{}, err
	}
	sum := sha256.Sum256(data)
	return Spooled{ID: id, Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)), Media: Sniff(data[:min(len(data), 512)])}, nil
}

// SpoolUsage is the bytes a session's spool holds.
func SpoolUsage(session string) int64 {
	var n int64
	entries, _ := os.ReadDir(filepath.Join(session, SpoolDir))
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			n += info.Size()
		}
	}
	return n
}

// SpoolIDs lists a session's spool files, with their ages.
func SpoolIDs(session string) map[string]time.Time {
	out := map[string]time.Time{}
	entries, _ := os.ReadDir(filepath.Join(session, SpoolDir))
	for _, e := range entries {
		if ValidSpoolID(e.Name()) {
			if info, err := e.Info(); err == nil {
				out[e.Name()] = info.ModTime()
			}
		}
	}
	return out
}

// RemoveSpoolTemps removes the write temporaries of a session's spool: a
// write that stopped before its rename (the host died in WriteSpool). The
// caller holds the spool alone, with no write open.
func RemoveSpoolTemps(session string) error {
	dir := filepath.Join(session, SpoolDir)
	entries, _ := os.ReadDir(dir)
	var errs []error
	removed := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".w-") {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			removed = true
		}
	}
	if removed {
		errs = append(errs, syncDir(dir))
	}
	return errors.Join(errs...)
}

// RemoveSpool removes spool files and syncs the folder; a file already
// gone is not an error.
func RemoveSpool(session string, ids ...string) error {
	var errs []error
	for _, id := range ids {
		if !ValidSpoolID(id) {
			continue
		}
		if err := os.Remove(SpoolPath(session, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if len(ids) > 0 {
		if err := syncDir(filepath.Join(session, SpoolDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// IngestSpool stores a spool file as an object with its shared path and
// holds it, taking no room: the spool file is linked as the object (one
// inode; the driver unlinks the spool name after the import, under the
// budget's lock, RemoveImported), or the object is there whole already. All
// is synced before it returns (I1). A file that is gone, or whose bytes do
// not hash to the record's sha, is ErrSpoolLost: its use is recorded ended,
// "missing".
func (s *Store) IngestSpool(ctx context.Context, session string, sp Spooled) (Object, *Hold, error) {
	if !ValidSpoolID(sp.ID) || !validSHA(sp.SHA256) || CheckName(sp.Name) != nil {
		return Object{}, nil, ErrSpoolLost
	}
	path := SpoolPath(session, sp.ID)
	head, n, err := readStored(path, sp.SHA256, MaxFileBytes, 0, headBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, ErrChanged), err == nil && n != sp.Size:
		return Object{}, nil, ErrSpoolLost
	case err != nil:
		return Object{}, nil, err
	}
	o := Object{SHA256: sp.SHA256, Size: n, Media: Sniff(head)}
	hold, err := s.Hold(ctx, o.SHA256)
	if err != nil {
		return Object{}, nil, err
	}
	whole, err := s.whole(o.SHA256)
	if err == nil && !whole {
		err = s.publish(ctx, o.SHA256, func() error { return s.place(path, s.ObjectPath(o.SHA256)) })
	}
	if err == nil {
		o.Path, err = s.share(ctx, o.SHA256, sp.Name)
	}
	if err != nil {
		hold.Release()
		return Object{}, nil, err
	}
	return o, hold, nil
}

// RemoveImported removes spool files whose import committed, under the
// budget's lock of state: their bytes live on as objects, and a measure
// must never miss both names.
func RemoveImported(ctx context.Context, state, session string, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	return WithLock(ctx, state, func() error { return RemoveSpool(session, ids...) })
}

// ErrSpoolLost is a spool file that is gone or not the bytes recorded.
var ErrSpoolLost = errors.New("the file was lost before Cuejack took it")
