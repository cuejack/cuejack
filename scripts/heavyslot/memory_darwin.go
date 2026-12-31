package main

import (
	"encoding/binary"
	"errors"
	"syscall"
)

// memoryBytes reads the machine's memory (sysctl hw.memsize): 64 bits;
// syscall.Sysctl drops one trailing zero byte.
func memoryBytes() (uint64, error) {
	text, err := syscall.Sysctl("hw.memsize")
	if err != nil {
		return 0, err
	}
	b := []byte(text)
	if len(b) < 7 || len(b) > 8 {
		return 0, errors.New("hw.memsize: unexpected size")
	}
	return binary.LittleEndian.Uint64(append(b, make([]byte, 8-len(b))...)), nil
}
