// Package procrun runs a bounded child command: its output is read within
// the command's own deadline (StartDrained), and RunGroup runs it in its own
// process group, which it kills on every end, so nothing the command started
// in that group can still write once RunGroup returns.
package procrun
