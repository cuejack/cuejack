//go:build !darwin

package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

// loadAverage reads the 1-minute load average from /proc/loadavg, a read
// of a kernel file without a child process.
func loadAverage() (float64, error) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("no load average")
	}
	return strconv.ParseFloat(fields[0], 64)
}
