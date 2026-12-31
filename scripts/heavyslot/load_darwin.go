package main

import (
	"encoding/binary"
	"errors"
	"math"
	"syscall"
)

// loadAverage reads the 1-minute load average from the kernel (sysctl
// vm.loadavg) without a child process, so a reading cannot delay a hold.
// The value is struct loadavg: three 32-bit fixed-point averages, padding,
// and the 64-bit scale; syscall.Sysctl drops one trailing zero byte.
func loadAverage() (float64, error) {
	text, err := syscall.Sysctl("vm.loadavg")
	if err != nil {
		return 0, err
	}
	b := []byte(text)
	if len(b) < 23 || len(b) > 24 {
		return 0, errors.New("vm.loadavg: unexpected size")
	}
	b = append(b, make([]byte, 24-len(b))...)
	scale := binary.LittleEndian.Uint64(b[16:24])
	if scale == 0 {
		return 0, errors.New("vm.loadavg: no scale")
	}
	value := float64(binary.LittleEndian.Uint32(b[0:4])) / float64(scale)
	// Two decimals, as the kernel's own text (sysctl -n vm.loadavg).
	return math.Round(value*100) / 100, nil
}
