package relay

import "context"

// Handler serves the Mac's channels: the contract of both acceptors,
// the relay connector and the direct listener.
type Handler interface {
	// AuthorizeRelay runs in the handshake on the peer key that Noise
	// authenticated (32 raw bytes). An error refuses the hello (ErrBusy
	// gives RejectBusy) and leaves nothing reserved: the acceptor never
	// runs a release returned with an error. A non-nil release runs
	// exactly once, after the handshake and the handler have returned and
	// the transport has ended, whichever way it ended: a failed or
	// unconfirmed handshake, the handler's end or the peer's close.
	// Context cancellation alone does not release the reservation.
	AuthorizeRelay(ctx context.Context, key []byte) (release func(), err error)
	// ServeChannel serves one channel after its handshake, for its whole
	// life: its calls, streams, liveness and end. The acceptor only
	// carries its frames. It returns when the channel ended; life ends
	// with the channel or its transport, or, on the relay, with the cause
	// ErrOverload: the handler then closes with CloseLimit.
	ServeChannel(life context.Context, conn *Conn)
}
