//go:build !darwin && !linux

package harness

func socketPeerPID(uintptr) int { return 0 }
