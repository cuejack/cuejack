package harness

// Process is one process that runs under a session's adapter, outside the
// adapter's process group.
type Process struct {
	PID, PPID, PGID int
	// Direct: the parent is in the adapter's process group, so the harness
	// started it itself. A tool command's process has the command's shell
	// above it, which has a group of its own.
	Direct bool
	// Args is the whole argument list; nil when it could not be read.
	Args []string
}

// HelperStarter is a hosted plugin whose CLI runs helpers of its own outside
// the adapter's process group, where the host looks for the agent's background
// work.
type HelperStarter interface {
	// Helpers gives the pids of those processes in list that the CLI runs
	// for itself, whatever the agent does. The others count as the agent's
	// work, so a process that is not certain is left out of the answer.
	Helpers(list []Process) []int
}
