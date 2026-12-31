package host

import (
	"bytes"
	"errors"
	"fmt"
	"os"
)

// logLimit bounds adapter.stderr and host.log in bytes at the points where
// the host owns them.
const logLimit = 64 << 10

// logCutMarker is the first line of a log whose oldest bytes were cut.
const logCutMarker = "[cuejack: older output was cut; this log keeps its newest bytes]\n"

// cutWrittenHook, when set by a test, runs between a cut's write and its
// truncate.
var cutWrittenHook func()

// cutLog cuts the log at path in place when it is above logLimit: the
// marker, then the newest bytes from the first line start in them, at most
// logLimit/2 in all. A line longer than that is dropped whole, so a cut log
// holds only whole lines after the marker. The file keeps its inode, so a
// process that still holds it open for append goes on writing to it; what
// such a writer adds between the read and the truncate is lost.
//
// The kept bytes are written over the file's start before it is
// truncated. They take [0, logLimit/2) and come from the last logLimit/2
// bytes of a file longer than logLimit, so the write never touches its
// source: a crash between the write and the truncate leaves the newest
// bytes as they were at the file's end, and the next cut keeps them again.
// A missing file is no error.
func cutLog(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() <= logLimit {
		return nil
	}
	// One byte more than is kept: a newline there makes the kept part
	// start at a line.
	keep := int64(logLimit/2 - len(logCutMarker))
	tail := make([]byte, keep+1)
	if _, err := f.ReadAt(tail, st.Size()-keep-1); err != nil {
		return err
	}
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	} else {
		tail = nil
	}
	out := append([]byte(logCutMarker), tail...)
	if _, err := f.WriteAt(out, 0); err != nil {
		return err
	}
	if cutWrittenHook != nil {
		cutWrittenHook()
	}
	return f.Truncate(int64(len(out)))
}

// cutOwnLog cuts a log the host owns at this point; a failure is written
// to the host's stderr (host.log) and the log stays as it is.
func cutOwnLog(path string) {
	if err := cutLog(path); err != nil {
		fmt.Fprintf(os.Stderr, "cuejack host: cannot cut %s to its bound: %v\n", path, err)
	}
}
