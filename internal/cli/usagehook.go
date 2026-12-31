package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io"
	"os"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usagespool"
)

// usageHookTime bounds one run of the usage hook, the read and the
// publication, well under the
// hook's own timeout.
const usageHookTime = 2 * time.Second

// usageHookProcess is `cuejack __usage-hook --client NAME`: the hook
// command of a harness whose sessions report token usage through the
// spool.
func usageHookProcess(ctx context.Context, e *env, args []string) error {
	fs := flag.NewFlagSet(harness.UsageHookCommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	client := fs.String("client", "", "the harness whose hook runs")
	if fs.Parse(args) != nil || fs.NArg() != 0 || os.Getenv(harness.EnvRole) == harness.RoleExecutor {
		return nil
	}
	p, _ := e.plugins.Get(*client)
	hook, ok := p.(harness.UsageHook)
	if !ok {
		return nil
	}
	_ = runUsageHook(ctx, usagespool.Dir(e.dir), hook, os.Stdin, time.Now())
	return nil
}

// runUsageHook reads one event from in and publishes what the plugin
// reads of it as one spool report. Its error is for tests: the command
// drops it. It returns when its time ends, whatever the read or the
// publication is doing; the process then exits.
func runUsageHook(ctx context.Context, dir string, hook harness.UsageHook, in io.Reader, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, usageHookTime)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- publishUsageHook(dir, hook, in, at) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// errNothing says that the event gave nothing to publish.
var errNothing = io.EOF

func publishUsageHook(dir string, hook harness.UsageHook, in io.Reader, at time.Time) error {
	input, err := io.ReadAll(io.LimitReader(in, harness.MaxHookInput+1))
	if err != nil {
		return err
	}
	over := len(input) > harness.MaxHookInput
	if over {
		input = input[:harness.MaxHookInput]
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	r, ok := hook.ReadUsageHook(input, over, hex.EncodeToString(b), at)
	if !ok {
		return errNothing
	}
	if err := usagespool.Prepare(dir); err != nil {
		return err
	}
	if r.LostAny {
		return usagespool.PublishLostAny(dir)
	}
	tokens := service.TokensReport{Session: r.Session, Integration: r.Integration, HarnessVersion: r.HarnessVersion,
		Projection: hook.ReportProjection().ID, Home: r.Home, Items: []json.RawMessage{}}
	if r.Cut {
		tokens.Cut = 1
	} else {
		tokens.Items = append(tokens.Items, r.Item)
	}
	var body bytes.Buffer
	if err := service.EncodeJSON(&body, service.SpoolReport{Waiter: r.Waiter, Tokens: tokens}); err != nil {
		return err
	}
	return usagespool.Publish(dir, r.Session, bytes.TrimSuffix(body.Bytes(), []byte("\n")))
}
