package harness

import "net"

// PeerPID is the pid of the process at the other end of a Unix socket
// connection, as the kernel recorded it; 0 when it cannot tell (not a Unix
// socket, an unsupported system, a failed read). It is evidence of which
// process answers, never authority.
func PeerPID(conn net.Conn) int {
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	if raw.Control(func(fd uintptr) { pid = socketPeerPID(fd) }) != nil {
		return 0
	}
	return pid
}
