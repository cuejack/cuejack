package acp_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/redact"
)

func TestRPCErrorKeepsNoDataInText(t *testing.T) {
	const canary = "canary-Ap7m-token"
	e := &acp.RPCError{Code: -32603, Message: "Internal error: " + canary, Data: json.RawMessage(`{"stack":"` + canary + `"}`)}
	if got := e.Error(); got != "rpc error -32603: Internal error: "+canary {
		t.Fatal(got)
	}
	if got := redact.Cause(fmt.Errorf("prompt: %w", e)); got != "rpc error -32603" {
		t.Fatal(got)
	}
	d := &acp.DisconnectError{Cause: fmt.Errorf("read %s: %w", canary, io.ErrUnexpectedEOF)}
	if got := redact.Cause(d); got != "acp: peer disconnected: truncated" || !errors.Is(d, acp.ErrDisconnected) {
		t.Fatal(got)
	}
	if got := redact.Cause(&acp.DisconnectError{Cause: acp.ErrFrameTooLarge}); strings.Contains(got, canary) || got != "acp: peer disconnected: acp: inbound frame exceeds limit" {
		t.Fatal(got)
	}
}

func TestSessionNotFound(t *testing.T) {
	for _, c := range []struct {
		code int
		data string
		want bool
	}{
		{acp.CodeNotFound, `{"sessionId":"s1"}`, true},
		{acp.CodeNotFound, `{"sessionId":"s2"}`, false},
		{acp.CodeNotFound, `{"uri":"file:///x"}`, false},
		{acp.CodeNotFound, ``, false},
		{acp.CodeInternalError, `{"sessionId":"s1"}`, false},
	} {
		if got := (&acp.RPCError{Code: c.code, Data: json.RawMessage(c.data)}).SessionNotFound("s1"); got != c.want {
			t.Errorf("%d %s: %v", c.code, c.data, got)
		}
	}
}
