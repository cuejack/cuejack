package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
)

// A Diagnosis is why a federation call or channel failed, for the daemon's
// log only. It holds typed fields taken from the error, never the error's
// text: a response body or a refusal's message can carry what the request
// carried.
type Diagnosis struct {
	// Kind is the class of cause: version (Class: peer older or peer newer),
	// deadline, canceled, relay close, relay refusal, direct refusal,
	// unconfirmed, peer close, status, decode, redirect, envelope, closed,
	// resolve (Class: not-found, timeout, temporary or failed), network or
	// other.
	Kind string
	// Code is the WebSocket close code (relay close), the HTTP status
	// (relay refusal, status) or the peer's close code (peer close).
	Code int
	// Reason is the relay's reason when it is one the relays give, else
	// "other" (connector.ReasonClass): a relay's text is untrusted. Class
	// is a status's error code, when it has a code's form ("unread" for a
	// refusal not read whole); for other, the error's Go type; for a
	// socket end, the rule of the socket that ended it.
	Reason, Class string
	// Quiet is how long a socket that its silence rule ended had
	// received nothing.
	Quiet time.Duration
}

// Diagnose classifies err.
func Diagnose(err error) Diagnosis {
	var (
		re  *connector.RoomError
		ce  *relay.CloseError
		se  *StatusError
		ae  *AnswerError
		ve  *VersionError
		je  *json.SyntaxError
		te  *json.UnmarshalTypeError
		oe  *net.OpError
		de  *DirectError
		dns *net.DNSError
		end *connector.EndError
		wce websocket.CloseError
	)
	switch {
	case err == nil:
		return Diagnosis{}
	case errors.As(err, &ve) && ve.PeerOlder():
		return Diagnosis{Kind: "version", Class: "peer older"}
	case errors.As(err, &ve):
		return Diagnosis{Kind: "version", Class: "peer newer"}
	case errors.As(err, &se):
		return Diagnosis{Kind: "status", Code: se.Status, Class: codeForm(se.Code)}
	case errors.As(err, &ae):
		// A refusal not read whole: its status, and no code.
		return Diagnosis{Kind: "status", Code: ae.Status, Class: "unread"}
	case errors.As(err, &re) && re.Status != 0:
		return Diagnosis{Kind: "relay refusal", Code: re.Status, Reason: connector.ReasonClass(re.Reason)}
	case errors.As(err, &re):
		return Diagnosis{Kind: "relay close", Code: re.Code, Reason: connector.ReasonClass(re.Reason)}
	case errors.As(err, &ce):
		return Diagnosis{Kind: "peer close", Code: int(ce.Code)}
	case errors.As(err, &de):
		return Diagnosis{Kind: "direct refusal", Code: de.Status}
	// How a socket under a channel ended: the socket's own rule, the other
	// end's WebSocket close, a reset, an EOF.
	case errors.As(err, &end) && end.Kind == connector.EndWriteBound:
		// A deadline, with the rule that set it.
		return Diagnosis{Kind: "deadline", Class: end.Kind.String()}
	case errors.As(err, &end):
		return Diagnosis{Kind: "socket end", Class: end.Kind.String(), Quiet: end.Quiet}
	case errors.As(err, &wce):
		return Diagnosis{Kind: "socket close", Code: int(wce.Code)}
	case errors.Is(err, syscall.ECONNRESET):
		return Diagnosis{Kind: "reset"}
	case errors.Is(err, io.EOF):
		return Diagnosis{Kind: "eof"}
	case errors.Is(err, relay.ErrUnconfirmed):
		return Diagnosis{Kind: "unconfirmed"}
	case errors.As(err, &dns):
		// A name that did not resolve: before the deadline, because Go's
		// resolver wraps a context's end in its DNSError (a lookup that timed
		// out is resolve class=timeout), and before the dial's OpError that
		// wraps it.
		return Diagnosis{Kind: "resolve", Class: resolveClass(dns)}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return Diagnosis{Kind: "deadline"}
	case errors.Is(err, context.Canceled):
		return Diagnosis{Kind: "canceled"}
	case errors.Is(err, ErrRedirect):
		return Diagnosis{Kind: "redirect"}
	case errors.Is(err, ErrEnvelope):
		return Diagnosis{Kind: "envelope"}
	case errors.As(err, &je), errors.As(err, &te), errors.Is(err, io.ErrUnexpectedEOF):
		return Diagnosis{Kind: "decode"}
	case errors.Is(err, net.ErrClosed), errors.Is(err, relay.ErrClosed):
		return Diagnosis{Kind: "closed"}
	case errors.As(err, &oe):
		return Diagnosis{Kind: "network", Class: oe.Op}
	}
	return Diagnosis{Kind: "other", Class: fmt.Sprintf("%T", innermost(err))}
}

// resolveClass names why a name did not resolve, from the error's fields.
func resolveClass(e *net.DNSError) string {
	switch {
	case e.IsNotFound:
		return "not-found"
	case e.IsTimeout:
		return "timeout"
	case errors.Is(e, context.Canceled):
		return "canceled"
	case e.IsTemporary:
		return "temporary"
	}
	return "failed"
}

// String is the diagnosis as one log field list.
func (d Diagnosis) String() string {
	var b strings.Builder
	b.WriteString(d.Kind)
	if d.Code != 0 || d.Kind == "peer close" {
		fmt.Fprintf(&b, " code=%d", d.Code)
	}
	if d.Reason != "" {
		fmt.Fprintf(&b, " reason=%q", d.Reason)
	}
	if d.Class != "" {
		fmt.Fprintf(&b, " class=%s", d.Class)
	}
	if d.Quiet != 0 {
		fmt.Fprintf(&b, " after=%s", d.Quiet.Round(time.Second))
	}
	return b.String()
}

// innermost is the last error of err's single-wrap chain.
func innermost(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

// RefusalCodes are the codes a Cuejack machine's refusal can carry: the
// service's codes (service.Code; a service test keeps the two in step)
// and the federation listener's own. Any other code came from the peer
// alone.
var RefusalCodes = []string{"invalid_argument", "not_found", "conflict", "permission_denied", "unavailable", "internal",
	"unauthenticated", "too_many_requests"}

// codeForm is a refusal's code when it is one of RefusalCodes, else
// "other": a peer's own code is never copied.
func codeForm(code string) string {
	if slices.Contains(RefusalCodes, code) {
		return code
	}
	return "other"
}
