package harness

import "syscall"

// LOCAL_PEERPID at level SOL_LOCAL (0), from <sys/un.h>.
const localPeerPID = 0x002

func socketPeerPID(fd uintptr) int {
	pid, err := syscall.GetsockoptInt(int(fd), 0, localPeerPID)
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}
