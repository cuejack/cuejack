package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/harness/skills"
)

// publish makes files the whole marketplace directory of a state directory, in one
// step: they are written beside it, then the two directories change places. Claude
// Code loads the plugins from there, so a stop or a failure leaves the ones before.
// The caller holds skills.Lock of the directory.
func publish(dir string, files map[string][]byte) error {
	next := dir + ".next"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	defer os.RemoveAll(next) // after the change, the ones before
	for rel, b := range files {
		if err := writeFile(filepath.Join(next, rel), b); err != nil {
			return err
		}
	}
	if !exists(dir) {
		return os.Rename(next, dir)
	}
	return swap(next, dir)
}

// RefreshFiles is integration.OwnFiles: the marketplace directory of the state
// directory, with the choices that stand in it. Claude Code needs no call for it: a
// new session loads what stands there, an open one keeps what it loaded.
func (Plugin) RefreshFiles(env integration.Env) (string, error) {
	dir := Dir(env.StateDir)
	if !exists(dir) && !exists(dir+".next") {
		return skill.Absent, nil
	}
	unlock, err := skills.Lock(dir, false)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := os.RemoveAll(dir + ".next"); err != nil { // a stopped one
		return "", err
	}
	if !exists(dir) {
		return skill.Absent, nil
	}
	had, err := installedPreapproval(preapprovalPath(env.StateDir))
	if err != nil {
		return "", err
	}
	configDir, ok := InstalledConfigDir(env.StateDir)
	home := InstalledSkillHome(env.StateDir)
	if !ok || home == "" {
		return "", errors.New("the choices in " + preapprovalPath(env.StateDir) + " cannot be read")
	}
	s, err := setupFor(env, "", nil, configDir)
	if err != nil {
		return "", err
	}
	s.Home = home
	if len(had) > 0 {
		s.Preapprove = env.ToolNames
	}
	if c := installedCommand(env.StateDir); c != "" { // --command, or a link to this binary
		s.Command = c
	}
	files, err := s.files()
	switch {
	case err != nil:
		return "", err
	case filesCurrent(dir, files, ""):
		return skill.Current, nil
	}
	return integration.Updated, publish(dir, files)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
