package integration

import (
	"os"
	"regexp"

	"github.com/cuejack/cuejack/internal/harness"
)

// keg is a path that Homebrew gives to one version of a formula.
var keg = regexp.MustCompile(`^(.+)/Cellar/([^/]+)/[^/]+/(.+)$`)

// Self is the path of this binary that a unit or a harness's configuration
// or a session's spec may keep. Linux gives a process the path with links
// resolved. For a Homebrew formula that is the keg of one version, which the
// next upgrade deletes, so Self is the path through Homebrew's opt link, which
// always leads to the installed version.
func Self() (string, error) {
	self, err := os.Executable()
	return throughOpt(self), err
}

// Kept is the command an update writes in place of written: written itself when
// it names the same binary as command, so nothing changes without need, but never
// a path inside a keg, which the next upgrade deletes.
func Kept(written, command string) string {
	if harness.SameBinary(written, command) && !keg.MatchString(written) {
		return written
	}
	return command
}

// Rack is the folder that Homebrew keeps for the formula of the program at path,
// a path with links resolved; "" when path is in no keg.
func Rack(path string) string {
	m := keg.FindStringSubmatch(path)
	if m == nil {
		return ""
	}
	return m[1] + "/Cellar/" + m[2]
}

// throughOpt is a keg's path through the opt link, when that link leads to
// the same file or the keg is gone (this process is older than the upgrade);
// else path.
func throughOpt(path string) string {
	opt := keg.ReplaceAllString(path, "$1/opt/$2/$3")
	b, err := os.Stat(opt)
	if err != nil {
		return path
	}
	if a, err := os.Stat(path); err == nil && !os.SameFile(a, b) {
		return path
	}
	return opt
}
