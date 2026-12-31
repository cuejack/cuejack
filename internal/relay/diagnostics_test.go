package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
)

// Typed classes survive wrappers. Unknown text cannot spoof a class or leak.
func TestEndCause(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want string
	}{
		{&CloseError{Code: 255}, "peer_close"},
		{ErrRelayEnd, "relay_channel_end"}, {ErrRelaySocketEnd, "relay_socket_end"},
		{ErrAuth, "noise_auth"}, {ErrSequence, "sequence"},
		{ErrTooLarge, "size_limit"}, {ErrMalformed, "protocol"},
		{ErrVersion, "protocol"}, {ErrEnvelope, "protocol"},
		{tls.RecordHeaderError{Msg: "SECRET"}, "transport_tls"},
		{&tls.CertificateVerificationError{Err: errors.New("SECRET")}, "transport_tls"},
		{tls.AlertError(42), "transport_tls"},
		{context.DeadlineExceeded, "transport_timeout"},
		{context.Canceled, "transport_canceled"},
		{io.EOF, "transport_closed"}, {io.ErrUnexpectedEOF, "transport_closed"},
		{net.ErrClosed, "transport_closed"}, {ErrClosed, "transport_closed"},
		{errors.New("TLS noise_auth sequence SECRET"), "transport_other"},
	} {
		if got := EndCause(fmt.Errorf("SECRET: %w", tt.err)); got != tt.want {
			t.Fatalf("%T: got %s, want %s", tt.err, got, tt.want)
		}
	}
}

type diagnosticTransport struct {
	Transport
	observed error
}

func (t diagnosticTransport) DiagnosticError() error { return t.observed }

func TestDiagnosticEndCause(t *testing.T) {
	for _, tt := range []struct {
		sticky, observed error
		want             string
	}{
		{ErrClosed, ErrRelayEnd, "relay_channel_end"},
		{ErrClosed, ErrRelaySocketEnd, "relay_socket_end"},
		{ErrClosed, nil, "transport_closed"},
		{ErrAuth, ErrRelayEnd, "noise_auth"},
		{ErrSequence, ErrRelaySocketEnd, "sequence"},
		{ErrClosed, errors.New("SECRET tls sequence"), "transport_other"},
	} {
		conn := &Conn{t: diagnosticTransport{observed: tt.observed}, err: tt.sticky}
		if got := conn.DiagnosticEndCause(); got != tt.want {
			t.Fatalf("got %s want %s", got, tt.want)
		}
		if conn.failed() != tt.sticky {
			t.Fatal("diagnostics changed sticky I/O error")
		}
	}
}
