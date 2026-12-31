//go:build !darwin

package connector

import "context"

// watchNetwork watches no network change outside macOS; a wake still
// shows by the clocks.
func watchNetwork(context.Context, chan<- event) error { return nil }
