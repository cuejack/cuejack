# Host: logs

## Purpose

Keep the two files a session directory gives to processes' stderr near a
bound: `adapter.stderr`, the adapter's stderr, and `host.log`, the host's
own. Their reader is the owner (and a test's failure dump), who needs the
newest lines, for example the last words of an adapter that failed to
start. Part of the host module; its purpose, other rules and code map are
in host.md.

## Rules

- host.R100: For a provider whose plugin is an `AdapterLogger`
  (harness.R107), each adapter start passes the plugin's log arguments
  with `harness.log` in the host directory, cut before the start as
  `adapter.stderr` is (host.R77). The file is the session's: it goes with
  the host directory when the session is deleted. Test:
  `TestAdapterLogInTheHostDirectory`.
- host.R77: The adapter gets `adapter.stderr`, opened for append, as its
  stderr, and writes it itself: every process that inherits it keeps a
  working stderr, whether or not a host is alive. At each adapter start,
  before the adapter gets the file, the host cuts it when it is above
  64 KiB (measured in bytes from the file's size). The cut is in place:
  same inode, never a rename, so an older writer still appending (a
  process an earlier adapter left behind) goes on writing to the file at
  the path. The cut keeps one marker line, `[cuejack: older output was
  cut; this log keeps its newest bytes]`, then the newest bytes that start
  at a line, at most 32 KiB (half the bound) in all; a line longer than
  that is dropped whole, so the marker may stand alone. The kept bytes
  are written over the file's start, then the file is truncated to them.
  Since a cut runs only above 64 KiB, the destination `[0, 32 KiB)` never
  overlaps the source, the last 32 KiB: a crash between the write and the
  truncate leaves the newest bytes intact at the end, and the next cut
  keeps them once, in order. Half the bound also makes cuts half as
  frequent. Within one adapter run the file
  grows by that run's output; an adapter starts again at a prompt after a
  sleep, after a crash, after a host restart, and for the delete of a
  closed session. Residuals: what an
  older writer adds between the cut's read and its truncate is lost; a
  failed cut is written to host.log and the adapter starts with the file
  as it is. The stderr file is opened before any pipe, and the stdin and
  stdout pipes are made after the host's stopping check, so a failed open
  or a stopping host leaves no descriptor open. Not covered: when
  `StdoutPipe` fails after `StdinPipe` (only when descriptors run out),
  the stdin pipe stays open, since only exec's Start closes its child
  end. Tests: `TestAdapterStderrCutAtNextStart`,
  `TestFailedAdapterStartKeepsItsLastLines`,
  `TestAdapterStderrSurvivorKeepsWriting`, `TestCutLogKeepsWholeLines`,
  `TestInterruptedCutKeepsNewestLines`, `TestFailedLogOpenLeaksNoFd`,
  `TestMain`.
- host.R78: A host cuts `host.log` the same way, in place, at the start of
  `Run` once it holds `host.lock`; `Launch` only opens it for append. A
  host keeps `host.lock` until its process exits (host.R1), after its
  last write to its stderr (the report of `Run`'s error, a panic), and no
  process a host starts inherits its stderr. So the lock excludes every
  earlier owner: none can still write host.log during the cut. Residual,
  accepted: a host that `Launch` started but that loses the lock writes
  its one-line refusal to host.log through the stderr it was given; if
  that line comes during the winner's cut, it may be lost. The winner
  serves normally. Within one host's life the log is not cut; the host writes
  there only failures (a failed title, a failed cut, a panic). Test:
  `TestHostLogCutAtHostStart`.

## Code map

`internal/host/logcut.go` (the in-place cut); the cut of adapter.stderr is
in `startAdapter` (host.go), the cut of host.log in `Run` (host.go), the
lock held until exit in `lockUntilExit` (spec.go).
