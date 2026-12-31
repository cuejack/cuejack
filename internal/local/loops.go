package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/cuejack/cuejack/internal/awake"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/discovery"
	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/push"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A loop is one of the daemon's background loops (daemonLoops). start sets
// it up before the sockets serve and starts its work, which runs until ctx
// ends; wait returns once that work has stopped. Every loop writes its
// failures to the daemon's log as "cuejack <loop> ...: <error>" lines.
type loop struct {
	start func(ctx context.Context, log io.Writer) (wait func())
}

// background is a loop start for work that runs in one call until ctx
// ends.
func background(run func(ctx context.Context, log io.Writer)) func(context.Context, io.Writer) func() {
	return func(ctx context.Context, log io.Writer) func() {
		done := make(chan struct{})
		go func() { defer close(done); run(ctx, log) }()
		return func() { <-done }
	}
}

// startLoops starts each loop in order, with its own context under ctx.
// stop cancels them in the reverse order, waiting for each; the daemon
// calls it after the sockets stop and before the store closes.
func startLoops(ctx context.Context, log io.Writer, loops []loop) (stop func()) {
	if log == nil {
		log = io.Discard
	}
	type running struct {
		cancel context.CancelFunc
		wait   func()
	}
	started := make([]running, len(loops))
	for i, l := range loops {
		loopCtx, cancel := context.WithCancel(ctx)
		started[i] = running{cancel, l.start(loopCtx, log)}
	}
	return func() {
		for i := len(started) - 1; i >= 0; i-- {
			started[i].cancel()
			started[i].wait()
		}
	}
}

// FileSweepInterval is how often the file sweep runs.
const FileSweepInterval = time.Minute

// daemonLoops are the loops of a daemon: the executor driver and provider
// discovery when it drives sessions, the send resolver, the push
// dispatcher when it has harness plugins.
func daemonLoops(store *task.Store, svc *service.Service, dir string, options Options) []loop {
	var loops []loop
	if options.Executor != nil {
		opt := *options.Executor
		opt.Root, opt.Plugins = dir, options.Harnesses
		if opt.Usage == nil {
			opt.Usage = svc.ExecutorUsage
		}
		if opt.Tier == nil {
			opt.Tier = svc.ExecutorTier
		}
		if opt.Sessions == nil {
			opt.Sessions = svc.OpenSessions
		}
		svc.SetPurger(executor.NewPurger(store, opt))
		svc.SetFollowUpHolder(executor.NewHolder(store, dir))
		if opt.Sleepers == nil {
			opt.Sleepers = executor.NewSleepers()
		}
		svc.SetSleepers(opt.Sleepers)
		if opt.Hosts == nil {
			opt.Hosts = executor.NewHosts(dir)
		}
		svc.SetHosts(opt.Hosts)
		// Hosts keep running; only the daemon's driver stops.
		loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
			if opt.Log == nil {
				opt.Log = log
			}
			executor.Run(ctx, store, opt)
		})})
		// A daemon that drives sessions also reads each provider's catalog,
		// in the background from its start (internal/discovery).
		loops = append(loops, loop{func(ctx context.Context, log io.Writer) func() {
			catalogs := discovery.New(ctx, store, options.Harnesses, svc.Config, log)
			svc.SetCatalogs(catalogs)
			catalogs.Start()
			return catalogs.Wait
		}})
	}
	// File uses end with their context or after 7 days; their bytes go.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		last := ""
		svc.RunFileSweep(ctx, FileSweepInterval, func(err error) {
			if err.Error() != last {
				fmt.Fprintf(log, "cuejack files: %v\n", err)
			}
			last = err.Error()
		})
	})})
	// Executor sends to originators, stored unresolved at import.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		last := ""
		svc.RunSendResolver(ctx, 200*time.Millisecond, func(err error) {
			if err.Error() != last {
				fmt.Fprintf(log, "cuejack send resolver: %v\n", err)
			}
			last = err.Error()
		})
	})})
	// Pairings in progress and pair-back requests, in the background: the
	// start never waits for another machine.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		svc.RunPairings(ctx, func(pairingID string, err error) {
			fmt.Fprintf(log, "cuejack pairing %s: %s\n", pairingID, federation.Diagnose(err))
		})
	})})
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		// Forwards without a definite answer settle by their keys.
		left, err := svc.SettleForwards(ctx)
		if err != nil {
			fmt.Fprintf(log, "cuejack settle: %v\n", err)
		}
		// A count only: each forward's cause was logged at its send, and its
		// reason can hold what the other machine answered.
		if len(left) > 0 {
			fmt.Fprintf(log, "cuejack settle: %d forwards stay unknown\n", len(left))
		}
	})})
	// The outbox drains, one per pairing.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		svc.RunOutbox(ctx, func(err error) { fmt.Fprintf(log, "cuejack outbox: %v\n", err) })
	})})
	// The notice import of each active pairing.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		svc.RunImports(ctx, func(pairingID string, err error) {
			// A wait for room is typed: its byte count, not a diagnosis.
			if w := (*service.FilesWait)(nil); errors.As(err, &w) {
				fmt.Fprintf(log, "cuejack notices %s: %v\n", pairingID, w)
				return
			}
			fmt.Fprintf(log, "cuejack notices %s: %s\n", pairingID, federation.Diagnose(err))
		})
	})})
	// The owner's view of each paired machine.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		svc.RunViews(ctx, func(pairingID string, err error) {
			fmt.Fprintf(log, "cuejack machine view %s: %s\n", pairingID, federation.Diagnose(err))
		})
	})})
	// Unused devices are purged.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		svc.RunDevicePurge(ctx, func(gone []service.Device, err error) {
			if err != nil && ctx.Err() == nil {
				fmt.Fprintf(log, "cuejack device purge: %v\n", err)
			}
			for _, d := range gone {
				fmt.Fprintf(log, "cuejack device purge: deleted device %s, last used %s\n", d.ID, d.UsedAt)
			}
		})
	})})
	// The activity of closed contexts is deleted, in short batches.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		svc.RunActivityRetention(ctx, func(run service.RetentionRun, err error) {
			if err != nil && ctx.Err() == nil {
				fmt.Fprintf(log, "cuejack activity retention: %v\n", err)
			}
			if line := service.RetentionLine(run); line != "" {
				fmt.Fprintf(log, "cuejack activity retention: %s\n", line)
			}
		})
	})})
	// Idle connected agents' handles hide, then end.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		svc.RunHiddenSweep(ctx, func(hidden, ended []string, err error) {
			if err != nil && ctx.Err() == nil {
				fmt.Fprintf(log, "cuejack hidden sweep: %v\n", err)
			}
			for _, h := range hidden {
				fmt.Fprintf(log, "cuejack hidden sweep: hid %s: no request for 7 days\n", h)
			}
			for _, h := range ended {
				fmt.Fprintf(log, "cuejack hidden sweep: ended %s: hidden for 30 days\n", h)
			}
		})
	})})
	// The schedule timer.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		last := ""
		svc.RunSchedules(ctx, service.SystemClock{}, func(err error) {
			if err.Error() != last {
				fmt.Fprintf(log, "cuejack schedules: %v\n", err)
			}
			last = err.Error()
		})
	})})
	// The keep-awake keeper.
	if options.KeepAwake != nil {
		keeper := awake.New(func(ctx context.Context) (bool, error) {
			s, err := store.Settings(ctx)
			return s.KeepsAwake(), err
		}, *options.KeepAwake)
		svc.SetKeepAwake(keeper.View)
		loops = append(loops, loop{background(keeper.Run)})
	}
	// The push worker.
	loops = append(loops, loop{func(ctx context.Context, log io.Writer) func() {
		worker := push.New(store, svc, push.Options{StateDir: dir, Log: log})
		svc.SetPush(worker)
		done := make(chan struct{})
		go func() { defer close(done); worker.Run(ctx) }()
		return func() { <-done }
	}})
	if options.Harnesses != nil {
		loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
			opt := delivery.Options{Log: log, Push: options.Push}
			if options.Webhook != nil {
				opt.Webhook = options.Webhook
			}
			delivery.Run(ctx, store, options.Harnesses, opt)
		})})
	}
	return loops
}
