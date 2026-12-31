package connector

import (
	"time"

	"github.com/coder/websocket"
)

// Helpers of the Cloudflare tests for the external test package
// (federation_cloudflare_test.go).
var StartWrangler = startWrangler

// KeepAlivePlayer is DialRoom's socket with KeepAlive over ws, its write
// bound set to bound.
func KeepAlivePlayer(ws *websocket.Conn, bound time.Duration) *PlayerSocket {
	s := newPlayerSocket(ws, true)
	s.live.writeBound = bound
	return s
}
