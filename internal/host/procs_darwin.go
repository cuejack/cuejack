package host

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// watchedTable is the process table of observeProcesses, which looks each
// second while an adapter runs and once at a report. It is read in this
// process: a ps started for each look cost ten times what the host itself uses,
// for every idle session. It is the kernel's list that ps prints, so each start
// is the one ps gives; it has no program names.
func watchedTable() (map[int]psRow, error) {
	list, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, fmt.Errorf("kern.proc.all: %w", err)
	}
	rows := make(map[int]psRow, len(list))
	for _, k := range list {
		pid := int(k.Proc.P_pid)
		rows[pid] = psRow{ppid: int(k.Eproc.Ppid), Proc: Proc{PID: pid, PGID: int(k.Eproc.Pgid),
			Start: time.Unix(k.Proc.P_starttime.Unix()).UTC().Format(time.RFC3339)}}
	}
	return rows, nil
}

// processArgs reads pid's argument list from the kernel, which gives
// it as a count, the program's path, NULs, then each argument and a NUL. The
// environment that follows is not looked at.
func processArgs(pid int) ([]string, error) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, fmt.Errorf("kern.procargs2 of %d: %w", pid, err)
	}
	if len(b) < 4 {
		return nil, fmt.Errorf("kern.procargs2 of %d: %d bytes", pid, len(b))
	}
	n := int(binary.NativeEndian.Uint32(b))
	_, rest, ok := bytes.Cut(b[4:], []byte{0})
	rest = bytes.TrimLeft(rest, "\x00")
	var args []string
	for ok && len(args) < n {
		var arg []byte
		if arg, rest, ok = bytes.Cut(rest, []byte{0}); ok {
			args = append(args, string(arg))
		}
	}
	if len(args) == 0 || len(args) != n {
		return nil, fmt.Errorf("kern.procargs2 of %d: %d of %d arguments", pid, len(args), n)
	}
	return args, nil
}
