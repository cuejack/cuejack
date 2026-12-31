//go:build !darwin && !linux

package menubar

import (
	"context"
	"errors"
)

var ErrInstanceRunning = errors.New("menu bar admission is unavailable on this platform")

type Instance struct{}

func AcquireInstance(context.Context, string, bool) (*Instance, error) {
	return nil, ErrInstanceRunning
}
func (*Instance) BeginHandoff() error                 { return ErrInstanceRunning }
func (*Instance) CommitHandoff(context.Context) error { return ErrInstanceRunning }
func (*Instance) CancelHandoff()                      {}
func (*Instance) Close()                              {}
