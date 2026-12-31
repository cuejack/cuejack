package antigravity

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/cuejack/cuejack/internal/procrun"
)

// lsof is the system's own; tests replace it.
var lsof = "/usr/sbin/lsof"

// maxFiles bounds what lsof may print.
const maxFiles = 8 << 20

// processFiles reads the open files of the processes in one lsof run.
func processFiles(ctx context.Context, pids []int) (map[int]openFiles, error) {
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	out := capped{max: maxFiles}
	cmd := exec.CommandContext(ctx, lsof, "-nPw", "-a", "-p", strings.Join(list, ","), "-d", "cwd,0-9999", "-Fpfn")
	cmd.Env, cmd.Stdout, cmd.Stderr = []string{"LC_ALL=C"}, &out, io.Discard
	// lsof exits 1 also when one of the processes ended meanwhile: what it
	// says of the others is whole, and a process it does not name has none.
	if err := procrun.RunGroup(ctx, cmd); err != nil && (ctx.Err() != nil || cmd.ProcessState == nil || out.over || out.buf.Len() == 0) {
		return nil, err
	}
	files := map[int]openFiles{}
	pid, fd := 0, ""
	for line := range strings.Lines(out.buf.String()) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		switch f := files[pid]; line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
		case 'f':
			fd = line[1:]
		case 'n':
			if fd == "cwd" {
				f.cwd = line[1:]
			} else {
				f.paths = append(f.paths, line[1:])
			}
			files[pid] = f
		}
	}
	return files, nil
}

// lockFree reports that no process holds the lock file. It asks the kernel and
// takes no lock itself, so it never stands in agy's way.
func lockFree(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	l := unix.Flock_t{Type: unix.F_WRLCK}
	return unix.FcntlFlock(f.Fd(), unix.F_GETLK, &l) == nil && l.Type == unix.F_UNLCK
}
