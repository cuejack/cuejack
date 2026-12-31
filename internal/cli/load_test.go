package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRelaySaysWhatItsProcessIs(t *testing.T) {
	t.Parallel()
	p := selfProcess(context.Background())
	cwd, _ := os.Getwd()
	if p.Pid != os.Getpid() || p.Host != os.Getppid() || p.Cwd != filepath.Clean(cwd) {
		t.Fatalf("%+v", p)
	}
}
