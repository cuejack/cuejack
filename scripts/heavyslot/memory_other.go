//go:build !darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// memoryBytes reads the machine's memory from /proc/meminfo, whose unit is
// always kB.
func memoryBytes() (uint64, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		var kib uint64
		if n, _ := fmt.Sscanf(line, "MemTotal: %d kB", &kib); n == 1 {
			return kib << 10, nil
		}
	}
	return 0, errors.New("/proc/meminfo: no MemTotal")
}
