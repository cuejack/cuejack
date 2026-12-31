//go:build !darwin

package main

// yielding is the command prefix that makes a check yield to everything
// else on the machine; its children inherit it.
func yielding() []string { return []string{"nice", "-n", "10"} }
