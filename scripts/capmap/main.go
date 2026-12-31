// Command capmap writes or checks the generated capability map
// (docs/capabilities.md). Run it from the repository root: -write rewrites
// the file; -check fails when it differs from the code.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"

	"github.com/cuejack/cuejack/internal/cli"
	"github.com/cuejack/cuejack/internal/harness/capability"
)

func hasRecords() bool {
	for _, dir := range capability.RecordDirs {
		if _, err := os.Stat(dir); err == nil {
			return true
		}
	}
	return false
}

func main() {
	write := flag.Bool("write", false, "rewrite the map")
	check := flag.Bool("check", false, "fail when the map differs from the code")
	flag.Parse()
	if !hasRecords() {
		// Without them each confirmed cell would lose its date.
		fmt.Fprintln(os.Stderr, "this source tree has no acceptance records, so it cannot make or check the capability map")
		os.Exit(1)
	}
	text, err := cli.CapabilityMap(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "the capability declarations are refused:", err)
		os.Exit(1)
	}
	want := []byte(text)
	switch {
	case *write:
		if err := os.WriteFile(capability.MapPath, want, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case *check:
		got, err := os.ReadFile(capability.MapPath)
		if err != nil || !bytes.Equal(got, want) {
			fmt.Fprintf(os.Stderr, "%s is not the generated map: run go run ./scripts/capmap -write\n", capability.MapPath)
			os.Exit(1)
		}
	default:
		os.Stdout.Write(want)
	}
}
