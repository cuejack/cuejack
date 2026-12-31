package cli

import (
	"context"
	"flag"
	"io"
	"os"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// promptHookProcess is `cuejack __prompt-hook --client NAME`: a harness's
// own permission hook, which the plugin's integrate installs.
func promptHookProcess(ctx context.Context, e *env, args []string) error {
	fs := flag.NewFlagSet("__prompt-hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	client := fs.String("client", "", "the harness whose hook runs")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return nil
	}
	p, ok := e.plugins.Get(*client)
	hook, can := p.(harness.PromptHook)
	if !ok || !can {
		return nil
	}
	c := local.NewClient(e.dir, service.Agent)
	defer c.Close()
	_ = hook.RunPromptHook(ctx, harness.HookIO{In: os.Stdin, Out: e.stdout, Getenv: os.Getenv, StateDir: e.dir}, c.PromptLink())
	return nil
}
