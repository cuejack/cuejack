package host

import (
	"io/fs"
	"net"
	"os"
	"time"
)

// SetCrashHook lets the external test harness crash the host after a record
// type becomes durable.
func SetCrashHook(f func(recordType string)) { crashHook = f }

// SetListenHook wraps the link's listener.
func SetListenHook(f func(net.Listener) net.Listener) { listenHook = f }

// SetWriteDelay slows every journal append, standing in for a slow disk.
func SetWriteDelay(d time.Duration) { writeDelay = d }

// SetSleepCheckHook runs f between a sleep's two checks.
func SetSleepCheckHook(f func()) { sleepCheckHook = f }

// SetSleepWriteHook runs f before a sleep's first write.
func SetSleepWriteHook(f func()) { sleepWriteHook = f }

// SetPermissionHook runs f as a permission request reaches the sink.
func SetPermissionHook(f func()) { permissionHook = f }

// SetReaderWait sets a stop's bound on the wait for an adapter's reader.
func SetReaderWait(d time.Duration) { readerWait = d }

// SetSetupTimeout sets the bound on each adapter setup.
func SetSetupTimeout(d time.Duration) { setupTimeout = d }

// SetPSTimeout sets the bound on one process listing.
func SetPSTimeout(d time.Duration) { psTimeout = d }

// SetWriteChecked replaces the profiles file's atomic write.
func SetWriteChecked(f func(path string, data []byte, mode fs.FileMode, check func() error) error) {
	writeChecked = f
}

// LogLimit and LogCutMarker are the bound and first line of a cut log.
const (
	LogLimit     = logLimit
	LogCutMarker = logCutMarker
)

// CutLog runs the in-place cut of a log.
func CutLog(path string) error { return cutLog(path) }

// CutLogExitAfterWrite runs a cut that exits the process with status 77
// between its write and its truncate.
func CutLogExitAfterWrite(path string) error {
	cutWrittenHook = func() { os.Exit(77) }
	return cutLog(path)
}

// SetPowerCutHook lets the test harness end the host as a power cut does,
// after a record of a type is written and before any sync of it: the
// journal loses every byte after its last sync (kept in journal.jsonl.lost).
func SetPowerCutHook(f func(recordType string) bool) { powerCutHook = f }

// SetTimelineSync sets the sync tick of timeline records.
func SetTimelineSync(d time.Duration) { timelineSync = d }
