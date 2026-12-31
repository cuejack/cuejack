package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
)

// These observations distinguish the relay's channel end from loss of the
// shared Mac socket. They are diagnostic only, never returned by Conn I/O.
var (
	ErrRelayEnd       = errors.New("relay: the relay ended the device channel")
	ErrRelaySocketEnd = errors.New("relay: the Mac relay socket ended")
)

// DiagnosticEndCause reads the sticky error and optional transport evidence.
// The connector's I/O intentionally returns ErrClosed; its diagnostic accessor
// retains which routing layer ended without changing that I/O contract.
func (c *Conn) DiagnosticEndCause() string {
	err := c.failed()
	if errors.Is(err, ErrClosed) {
		if t, ok := c.t.(interface{ DiagnosticError() error }); ok {
			if observed := t.DiagnosticError(); observed != nil {
				err = observed
			}
		}
	}
	return EndCause(err)
}

// EndCause returns a fixed diagnostic class, never an error's text.
// A transport that erased its underlying error cannot identify TLS or timeout.
// This observation does not change the channel's failure or close behavior.
func EndCause(err error) string {
	var closed *CloseError
	var record tls.RecordHeaderError
	var certificate *tls.CertificateVerificationError
	var alert tls.AlertError
	var network net.Error
	switch {
	case errors.Is(err, ErrRelayEnd):
		return "relay_channel_end"
	case errors.Is(err, ErrRelaySocketEnd):
		return "relay_socket_end"
	case errors.As(err, &closed):
		return "peer_close"
	case errors.Is(err, ErrAuth):
		return "noise_auth"
	case errors.Is(err, ErrSequence):
		return "sequence"
	case errors.Is(err, ErrTooLarge):
		return "size_limit"
	case errors.Is(err, ErrMalformed), errors.Is(err, ErrVersion), errors.Is(err, ErrEnvelope):
		return "protocol"
	case errors.As(err, &record), errors.As(err, &certificate), errors.As(err, &alert):
		return "transport_tls"
	case errors.Is(err, context.DeadlineExceeded):
		return "transport_timeout"
	case errors.Is(err, context.Canceled):
		return "transport_canceled"
	case errors.Is(err, ErrClosed), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed):
		return "transport_closed"
	case errors.As(err, &network) && network.Timeout():
		return "transport_timeout"
	default:
		return "transport_other"
	}
}
