//go:build !darwin

package harness

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func processStart(ctx context.Context, pid int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	out, err := cmd.Output()
	if err == nil {
		err = ctx.Err()
	}
	start := strings.TrimSpace(string(out))
	if err == nil && start == "" {
		err = errors.New("ps printed no start time")
	}
	return start, err
}
