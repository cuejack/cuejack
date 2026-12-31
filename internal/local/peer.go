package local

import (
	"context"
	"net"
	"net/http"

	"github.com/cuejack/cuejack/internal/harness"
)

type connKey struct{}

// withConn keeps a socket connection in its requests' context, so a
// handler can ask the kernel who is at the other end (peerPID).
func withConn(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

// peerPID is the pid of the process at the other end of the request's Unix
// socket connection (harness.PeerPID). It routes a display fact only, never
// authority.
func peerPID(r *http.Request) int {
	c, _ := r.Context().Value(connKey{}).(net.Conn)
	return harness.PeerPID(c)
}
