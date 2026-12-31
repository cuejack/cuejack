// Package skills installs the single shared Cuejack skill and tracks its users.
package skills

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

const Marker = ".cuejack-managed-files.json"

type managed struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
	Uses    map[string]bool   `json:"uses,omitempty"`
}

// Dir uses HOME, independently of the harness configuration directory.
func Dir(home string) (string, error) {
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Abs(filepath.Join(home, ".agents", "skills", skill.Name))
}

// open pins the real directory, so later writes cannot follow a swapped link.
func open(dir string) (*os.Root, string, managed, error) {
	var m managed
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, skill.Absent, m, nil
	}
	if err != nil {
		return nil, "", m, err
	}
	if !info.IsDir() {
		return nil, skill.Foreign, m, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", m, err
	}
	pinned, err := root.Stat(".")
	if err != nil || !os.SameFile(info, pinned) {
		root.Close()
		return nil, "", m, fmt.Errorf("%s changed while opening the skill", dir)
	}
	marker, err := root.Lstat(Marker)
	if errors.Is(err, os.ErrNotExist) || err == nil && !marker.Mode().IsRegular() {
		root.Close()
		return nil, skill.Foreign, m, nil
	}
	if err != nil {
		root.Close()
		return nil, "", m, err
	}
	b, err := readRegular(root, Marker)
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil || m.Files == nil || m.Version != 1 {
		root.Close()
		return nil, skill.Foreign, m, fmt.Errorf("%s: the Cuejack marker is damaged; remove the directory by hand", dir)
	}
	for name := range m.Files {
		if name != filepath.Base(name) || name == Marker || name == "." || name == ".." {
			root.Close()
			return nil, skill.Foreign, m, fmt.Errorf("%s: the Cuejack marker names %q; remove the directory by hand", dir, name)
		}
	}
	state := skill.Outdated
	if file, err := root.Lstat("SKILL.md"); err == nil && file.Mode().IsRegular() {
		if got, err := readRegular(root, "SKILL.md"); err == nil && string(got) == string(skill.Text) {
			state = skill.Current
		}
	}
	return root, state, m, nil
}

// A nonblocking, no-follow open also protects the gap after Lstat: a FIFO
// or symlink swapped in during a status read cannot block or redirect it.
func readRegular(root *os.Root, name string) ([]byte, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, fmt.Errorf("%s is not a regular skill file", name)
	}
	return io.ReadAll(f)
}

func Inspect(dir string) (string, error) {
	root, state, _, err := open(dir)
	if root != nil {
		root.Close()
	}
	return state, err
}

// ErrChanged: the skill is Cuejack's, and its text is not one that Cuejack wrote.
var ErrChanged = errors.New("someone changed the skill")

// Refresh brings a skill that Cuejack wrote and nobody changed to this build's text.
// A link or a folder without Cuejack's mark is somebody else's: skill.Absent.
func Refresh(dir string) (string, error) {
	if state, err := Inspect(dir); err == nil && (state == skill.Absent || state == skill.Foreign) {
		return skill.Absent, nil
	}
	unlock, err := Lock(dir, false)
	if err != nil {
		return "", err
	}
	defer unlock()
	root, state, m, err := open(dir)
	if root == nil || err != nil {
		return state, err
	}
	defer root.Close()
	if state == skill.Current {
		return state, nil
	}
	switch b, err := readRegular(root, "SKILL.md"); {
	case err != nil:
		return state, err
	case m.Files["SKILL.md"] != digest(b):
		return state, ErrChanged
	}
	if err := write(root, "SKILL.md", skill.Text); err != nil {
		return state, err
	}
	m.Files["SKILL.md"] = digest(skill.Text)
	return integration.Updated, writeMarker(root, m)
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// NeedsInstall includes a missing use receipt, even when the text is current.
func NeedsInstall(dir, use string) (bool, error) {
	root, state, m, err := open(dir)
	if root != nil {
		root.Close()
	}
	return state != skill.Foreign && (state != skill.Current || !m.Uses[use]), err
}

// PlanInstall says what Install(dir, use) would do, for a dry run.
func PlanInstall(dir, use string) ([]string, error) {
	root, state, m, err := open(dir)
	if root != nil {
		root.Close()
	}
	if err != nil {
		return nil, err
	}
	switch {
	case state == skill.Absent:
		return []string{"install the Cuejack skill in " + dir}, nil
	case state == skill.Outdated:
		return []string{"update the Cuejack skill in " + dir}, nil
	case state == skill.Foreign:
		return []string{"leave the foreign shared skill in " + dir + " alone"}, nil
	case !m.Uses[use]:
		return []string{"record this integration's use of the shared skill"}, nil
	}
	return nil, nil
}

func write(root *os.Root, name string, data []byte) error {
	token := make([]byte, 12)
	if _, err := rand.Read(token); err != nil {
		return err
	}
	tmp := ".cuejack-" + hex.EncodeToString(token)
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(tmp, name)
}

func writeMarker(root *os.Root, m managed) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return write(root, Marker, append(b, '\n'))
}

// Install writes the marker first and acquires a persistent integration use.
// Foreign paths are left alone. An incomplete install retains its use receipt.
func Install(dir, use string) (string, error) {
	unlock, err := Lock(dir, true)
	if err != nil {
		return "", err
	}
	defer unlock()
	root, state, m, err := open(dir)
	if err != nil || state == skill.Foreign {
		return state, err
	}
	if state == skill.Absent {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return state, err
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			return state, err
		}
		created, err := os.Lstat(dir)
		if err != nil {
			return state, err
		}
		if !created.IsDir() {
			return state, fmt.Errorf("%s changed while creating the skill", dir)
		}
		root, err = os.OpenRoot(dir)
		if err != nil {
			return state, err
		}
		pinned, err := root.Stat(".")
		if err != nil || !os.SameFile(created, pinned) {
			root.Close()
			return state, fmt.Errorf("%s changed while creating the skill", dir)
		}
		m = managed{Version: 1, Files: map[string]string{}}
	}
	defer root.Close()
	if state == skill.Current && m.Uses[use] {
		return state, nil
	}
	if m.Uses == nil {
		m.Uses = map[string]bool{}
	}
	m.Uses[use] = true
	m.Files["SKILL.md"] = digest(skill.Text)
	if err := writeMarker(root, m); err != nil {
		return state, err
	}
	if state != skill.Current {
		err = write(root, "SKILL.md", skill.Text)
	}
	return state, err
}

// Remove releases one integration's use; the last use removes the managed
// files.
func Remove(dir, use string) (string, error) {
	unlock, err := Lock(dir, false)
	if err != nil {
		return "", err
	}
	defer unlock()
	root, state, m, err := open(dir)
	if err != nil || root == nil {
		return state, err
	}
	defer root.Close()
	delete(m.Uses, use)
	if len(m.Uses) != 0 {
		return state, writeMarker(root, m)
	}
	return state, removeFiles(root, dir, m)
}

// removeFiles is used only after the last use is released.
func removeFiles(root *os.Root, dir string, m managed) error {
	for name := range m.Files {
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := root.Remove(Marker); err != nil {
		return err
	}
	pinned, err := root.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Lstat(dir)
	if err != nil || !os.SameFile(pinned, current) {
		return fmt.Errorf("%s changed while removing the skill", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return os.Remove(dir)
	}
	return nil
}

// LinkState owns only a symlink with this exact absolute target. A dangling
// owned link is outdated; its target never changes its ownership.
func LinkState(link, target string) (string, error) {
	info, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return skill.Absent, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return skill.Foreign, nil
	}
	got, err := os.Readlink(link)
	if err != nil {
		return "", err
	}
	if got != target {
		return skill.Foreign, nil
	}
	state, err := Inspect(target)
	if err != nil {
		return "", err
	}
	if state != skill.Current {
		return skill.Outdated, nil
	}
	return skill.Current, nil
}

func InstallLink(link, target string) error {
	state, err := LinkState(link, target)
	if err != nil {
		return err
	}
	if state == skill.Foreign {
		return fmt.Errorf("skill link: left %s alone; it is not a link to %s", link, target)
	}
	if state != skill.Absent {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	return os.Symlink(target, link)
}

func RemoveLink(link, target string) (string, error) {
	// Ownership is the literal link target, independent of target readability.
	info, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return skill.Absent, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return skill.Foreign, nil
	}
	got, err := os.Readlink(link)
	if err != nil {
		return "", err
	}
	if got != target {
		return skill.Foreign, nil
	}
	return skill.Current, os.Remove(link)
}
