package cli

import (
	"context"
	"flag"
	"io"
	"os"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// turnHookTime bounds one run of the turn hook, well under the hook's own
// timeout: an answer the harness no longer waits for would lose its notices.
const turnHookTime = 5 * time.Second

// turnHookProcess is `cuejack __turn-hook --client NAME`: the hook command that
// a TurnHook's integrate installs. It never fails its harness's turn.
func turnHookProcess(ctx context.Context, e *env, args []string) error {
	fs := flag.NewFlagSet(harness.TurnHookCommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	client := fs.String("client", "", "the harness whose hook runs")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return nil
	}
	p, _ := e.plugins.Get(*client)
	hook, ok := p.(harness.TurnHook)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, turnHookTime)
	defer cancel()
	c := local.NewClient(e.dir, service.Agent)
	defer c.Close()
	_ = hook.RunTurnHook(ctx, harness.HookIO{In: os.Stdin, Out: e.stdout, Getenv: os.Getenv, StateDir: e.dir}, c.TakeNotices)
	return nil
}
