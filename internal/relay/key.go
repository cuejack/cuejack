package relay

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	// MacKeyDir is the directory of the Mac's static key under the state
	// directory: mode 0700, owned by the user, not a symbolic link.
	MacKeyDir = "relay"
	// macKeyName is the key file in it: the 32 raw bytes of the X25519
	// private key, a regular file of mode 0600.
	macKeyName = "mac.key"
)

// MacKey is the Mac's static key. Its formatting shows only a
// fingerprint of the public key, so the private key reaches no log.
type MacKey struct{ priv *ecdh.PrivateKey }

func newMacKey(raw []byte) (*MacKey, error) {
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, err
	}
	return &MacKey{priv: priv}, nil
}

// Public is the key that devices pin at pairing.
func (k MacKey) Public() *ecdh.PublicKey { return k.priv.PublicKey() }

// Private is the private key, for a ClientConfig of the same owner (a
// table player dials with its owner key). Never format it.
func (k MacKey) Private() *ecdh.PrivateKey { return k.priv }

// Fingerprint is the first 8 bytes of SHA-256 of the public key, in hex.
func (k MacKey) Fingerprint() string { return Fingerprint(k.priv.PublicKey().Bytes()) }

// Fingerprint formats a static public key (a Mac's or a device's) for
// people: the first 8 bytes of its SHA-256, in hex.
func Fingerprint(public []byte) string {
	sum := sha256.Sum256(public)
	return hex.EncodeToString(sum[:8])
}

// CredentialHash is the id that a secret proves at a relay: its SHA-256
// in hex.
func CredentialHash(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

func (k MacKey) String() string   { return "relay.MacKey(" + k.Fingerprint() + ")" }
func (k MacKey) GoString() string { return k.String() }

// private reports whether info is owned by this user and has no group
// or other permission bits.
func private(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid() && info.Mode().Perm()&0o077 == 0
}

// openKeyDir opens <stateDir>/relay, creating it with mode 0700 when it
// does not exist, and checks the opened directory: private, and the
// same directory as the path's own entry, which is not a symbolic link.
// Every later operation goes through the returned Root, so a path
// changed after the check is not followed.
func openKeyDir(stateDir, name string) (*os.Root, error) {
	dir := filepath.Join(stateDir, name)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("relay: create key directory: %w", err)
	}
	return openCheckedKeyDir(dir)
}

// openCheckedKeyDir opens and checks an existing directory without creating
// it. A key read after a pairing's removal must leave the directory absent.
func openCheckedKeyDir(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("relay: open key directory: %w", err)
	}
	opened, err := root.Stat(".")
	if err == nil {
		var entry fs.FileInfo
		entry, err = os.Lstat(dir)
		if err == nil && (entry.Mode()&fs.ModeSymlink != 0 || !entry.IsDir() || !os.SameFile(entry, opened) || !private(opened)) {
			err = fmt.Errorf("relay: key directory %s must be a directory of mode 0700 owned by this user, not a symbolic link", dir)
		}
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

// LoadOrCreateMacKey reads the Mac key from stateDir, or creates it when
// the file does not exist. A key directory or key file that fails its
// checks is an error and is never replaced: a new Mac key means
// re-pairing every device.
func LoadOrCreateMacKey(stateDir string) (*MacKey, error) {
	return LoadOrCreateKey(stateDir, MacKeyDir, macKeyName)
}

// LoadOrCreateKey is LoadOrCreateMacKey for another static key: the
// file name in the directory dir under stateDir, with the same checks.
// The table owner key uses it.
func LoadOrCreateKey(stateDir, dir, name string) (*MacKey, error) {
	root, err := openKeyDir(stateDir, dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	key, err := loadMacKey(root, name)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	raw := make([]byte, dhLen)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return nil, fmt.Errorf("relay: generate Mac key: %w", err)
	}
	if err := writeNew(root, name, raw); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return loadMacKey(root, name) // another process made it first
		}
		return nil, err
	}
	return newMacKey(raw)
}

// LoadMacKey reads the Mac key from stateDir with LoadOrCreateMacKey's
// checks; a missing file is an error, never a new key.
func LoadMacKey(stateDir string) (*MacKey, error) { return LoadKey(stateDir, MacKeyDir, macKeyName) }

// LoadKey reads a static key that LoadOrCreateKey made, with the same
// checks; a missing file or directory is fs.ErrNotExist. It creates neither.
func LoadKey(stateDir, dir, name string) (*MacKey, error) {
	root, err := openCheckedKeyDir(filepath.Join(stateDir, dir))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return loadMacKey(root, name)
}

// loadMacKey reads the key with readPrivate's checks: a regular, private
// file of exactly 32 bytes that is the entry's own file.
func loadMacKey(root *os.Root, name string) (*MacKey, error) {
	raw, err := readPrivate(root, name, dhLen)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, err
	case errors.Is(err, errNotPrivate) || (err == nil && len(raw) != dhLen):
		return nil, fmt.Errorf("relay: Mac key %s must be a regular 32-byte file of mode 0600", filepath.Join(root.Name(), name))
	case err != nil:
		return nil, fmt.Errorf("relay: read Mac key: %w", err)
	}
	return newMacKey(raw)
}

// errNotPrivate: a key file failed readPrivate's checks.
var errNotPrivate = errors.New("the file must be a regular file of mode 0600 owned by this user, not a link, within its size")

// readPrivate opens name in root without blocking on a special file,
// then checks the opened descriptor before it reads: a regular, private
// file of at most max bytes that is the entry's own file (errNotPrivate
// otherwise). The entry check is what refuses a link: os.Root refuses one
// that leaves the directory but follows a relative one inside it, even
// with O_NOFOLLOW. A missing file is fs.ErrNotExist.
func readPrivate(root *os.Root, name string, max int64) ([]byte, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fs.ErrNotExist
		}
		// A link at the name fails the open under O_NOFOLLOW.
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, errNotPrivate
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, entry) || !private(info) || info.Size() > max {
		return nil, errNotPrivate
	}
	raw := make([]byte, info.Size())
	if _, err := io.ReadFull(f, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// KeyDir is the directory dir under stateDir as every key directory is
// opened: created with mode 0700 when it does not exist, then
// checked as a private directory that is not a symbolic link. Read and
// Replace go through its Root, so a path changed after the check is not
// followed. Another package's key file uses it with the same custody.
type KeyDir struct{ root *os.Root }

// OpenKeyDir opens the key directory dir under stateDir.
func OpenKeyDir(stateDir, dir string) (*KeyDir, error) {
	root, err := openKeyDir(stateDir, dir)
	if err != nil {
		return nil, err
	}
	return &KeyDir{root}, nil
}

func (d *KeyDir) Close() error { return d.root.Close() }

// Read reads the file name with the Mac key's checks: a regular file of
// mode 0600 owned by this user, the entry's own file and no link, of at
// most max bytes. A missing file is fs.ErrNotExist. The error never
// holds the file's content.
func (d *KeyDir) Read(name string, max int64) ([]byte, error) {
	raw, err := readPrivate(d.root, name, max)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, err
	case errors.Is(err, errNotPrivate):
		return nil, fmt.Errorf("key file %s: %w", filepath.Join(d.root.Name(), name), err)
	case err != nil:
		return nil, fmt.Errorf("read key file %s: %w", filepath.Join(d.root.Name(), name), err)
	}
	return raw, nil
}

// Replace writes raw to a private temporary file in the directory,
// syncs it and renames it over name, so a reader sees the old file or
// the new one, never part of one. A name that is not a regular file (a
// link, a directory) is refused and stays.
func (d *KeyDir) Replace(name string, raw []byte) error {
	if entry, err := d.root.Lstat(name); err == nil && !entry.Mode().IsRegular() {
		return fmt.Errorf("key file %s: %w", filepath.Join(d.root.Name(), name), errNotPrivate)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("write key file: %w", err)
	}
	tmp, err := writeTemp(d.root, name, raw)
	if err != nil {
		return fmt.Errorf("write key file: %w", err)
	}
	defer d.root.Remove(tmp)
	if err := d.root.Rename(tmp, name); err != nil {
		return fmt.Errorf("write key file: %w", err)
	}
	return nil
}

// writeTemp writes raw to a new private file in root, synced, and
// returns its name; the caller removes it.
func writeTemp(root *os.Root, name string, raw []byte) (string, error) {
	suffix, err := randomBytes(rand.Reader, 8)
	if err != nil {
		return "", err
	}
	tmp := "." + name + "-" + hex.EncodeToString(suffix)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		root.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// writeNew writes raw to a private temporary file in root and links it
// to the key's name, which fails with fs.ErrExist rather than replace a
// key.
func writeNew(root *os.Root, name string, raw []byte) error {
	tmp, err := writeTemp(root, name, raw)
	if err != nil {
		return fmt.Errorf("relay: write Mac key: %w", err)
	}
	defer root.Remove(tmp)
	if err := root.Link(tmp, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return err
		}
		return fmt.Errorf("relay: write Mac key: %w", err)
	}
	return nil
}
