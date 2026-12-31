// Package awake keeps the Mac awake on power while the daemon runs:
// one child `caffeinate -s -w <daemon pid>`, started and
// stopped as the owner's keepAwake setting says. caffeinate -s holds a
// system sleep assertion only on AC power; the display still sleeps, and
// a closed lid without an external display still sleeps.
package awake

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// Caffeinate is the macOS command the keeper runs, by absolute path.
const Caffeinate = "/usr/bin/caffeinate"

// CommandEnv names the variable that replaces Caffeinate for the daemon;
// tests point it at a stub (internal/testenv, scripts/smoke.py).
const CommandEnv = "CUEJACK_CAFFEINATE"

// The keeper's states.
const (
	Holding     = "holding"
	Off         = "off"
	Unsupported = "not supported on this system"
	NotRead     = "setting not read yet"
)

// The keepAwake setting's values as the status shows them (task.Settings
// validates the setting).
const (
	OnPower    = "onPower"
	SettingOff = "off"
)

// Options configure a keeper. Zero values are the daemon's.
type Options struct {
	// Command replaces Caffeinate; tests give a fake one.
	Command string
	// Supported replaces the check for macOS; tests give it.
	Supported *bool
	// Poll is how often the keeper reads the setting and retries; zero is
	// 2 s.
	Poll time.Duration
	// Backoff is the first wait before a failed child is started again;
	// it doubles to MaxBackoff and starts again after a child that held
	// for MaxBackoff. Zero values are 1 s and 1 minute.
	Backoff, MaxBackoff time.Duration
}

// View is what the status shows: the setting and whether it
// is in effect now. Setting is "" until the keeper has read the setting
// once (NotRead, or a failed read).
type View struct {
	Setting string `json:"setting"`
	State   string `json:"state"`
}

// Keeper holds at most one child.
type Keeper struct {
	opt     Options
	setting func(context.Context) (bool, error)

	mu   sync.Mutex
	view View
}

// New makes a keeper that reads with setting whether the owner's
// keepAwake setting is on.
func New(setting func(context.Context) (bool, error), opt Options) *Keeper {
	if opt.Command == "" {
		opt.Command = Caffeinate
	}
	if opt.Supported == nil {
		on := runtime.GOOS == "darwin"
		opt.Supported = &on
	}
	if opt.Poll == 0 {
		opt.Poll = 2 * time.Second
	}
	if opt.Backoff == 0 {
		opt.Backoff = time.Second
	}
	if opt.MaxBackoff == 0 {
		opt.MaxBackoff = time.Minute
	}
	return &Keeper{opt: opt, setting: setting, view: View{State: NotRead}}
}

// View reports the setting last read and the state now.
func (k *Keeper) View() View {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.view
}

func (k *Keeper) set(setting, state string) {
	k.mu.Lock()
	k.view = View{setting, state}
	k.mu.Unlock()
}

// Run applies the setting until ctx ends, then stops the child. The
// first read and start happen before Run's first wait. Nothing starts
// before the first successful read; a later failed read keeps the last
// value read.
func (k *Keeper) Run(ctx context.Context, log io.Writer) {
	var (
		child   *exec.Cmd
		exited  chan error
		started time.Time
		retryAt time.Time
		backoff = k.opt.Backoff
		setting string // "" until a read succeeds
		logged  string
	)
	logOnce := func(msg string) {
		if msg != logged {
			fmt.Fprintf(log, "cuejack keep awake: %s\n", msg)
		}
		logged = msg
	}
	stop := func() {
		if child != nil {
			_ = child.Process.Kill()
			<-exited
			child = nil
		}
	}
	defer stop()
	for {
		if on, err := k.setting(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			logOnce("cannot read the setting: " + err.Error())
			if setting == "" {
				k.set("", "failed: cannot read the setting: "+err.Error())
			}
		} else if on {
			setting = OnPower
		} else {
			setting = SettingOff
		}
		switch {
		case setting == "":
		case !*k.opt.Supported:
			k.set(setting, Unsupported)
		case setting == SettingOff:
			stop()
			// Turning off clears the failures; staying off keeps them, so
			// a read that keeps failing is logged once.
			if k.View().State != Off {
				backoff, retryAt, logged = k.opt.Backoff, time.Time{}, ""
			}
			k.set(setting, Off)
		case child == nil && !time.Now().Before(retryAt):
			cmd := exec.Command(k.opt.Command, "-s", "-w", strconv.Itoa(os.Getpid()))
			if err := cmd.Start(); err != nil {
				retryAt, backoff = time.Now().Add(backoff), min(2*backoff, k.opt.MaxBackoff)
				k.set(setting, "failed: "+err.Error())
				logOnce("cannot start caffeinate: " + err.Error())
				break
			}
			child, exited, started = cmd, make(chan error, 1), time.Now()
			go func(done chan<- error) { done <- cmd.Wait() }(exited)
			k.set(setting, Holding)
		}
		select {
		case <-ctx.Done():
			return
		case err := <-exited:
			child = nil
			// A child that held a while recovered: its failure is new.
			if time.Since(started) >= k.opt.MaxBackoff {
				backoff, logged = k.opt.Backoff, ""
			}
			reason := "caffeinate ended"
			if err != nil {
				reason += ": " + err.Error()
			}
			retryAt, backoff = time.Now().Add(backoff), min(2*backoff, k.opt.MaxBackoff)
			k.set(setting, "failed: "+reason)
			logOnce(reason)
		case <-time.After(k.opt.Poll):
		}
	}
}
