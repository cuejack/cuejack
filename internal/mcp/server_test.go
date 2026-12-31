package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

// serve runs Serve over pipes and returns the client's writer, a reader of
// the server's lines and Serve's result.
func serve(t *testing.T) (io.WriteCloser, *bufio.Reader, chan error) {
	return serveWith(t, Server{Info: acp.Implementation{Name: "t", Version: "0"}})
}

func serveWith(t *testing.T, s Server) (io.WriteCloser, *bufio.Reader, chan error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), inR, outW, s)
		outW.Close()
	}()
	t.Cleanup(func() { inW.Close() })
	return inW, bufio.NewReaderSize(outR, 1<<20), done
}

type reply struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result"`
	Error  *acp.RPCError   `json:"error"`
}

func next(t *testing.T, r *bufio.Reader) reply {
	t.Helper()
	line, err := r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var out reply
	if err := json.Unmarshal(line, &out); err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	return out
}

func result(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return")
		return nil
	}
}

// A line that is not JSON gets a parse error and one that is not JSON-RPC an
// invalid-request error, with its id when it has one; serving goes on, and
// the end of input ends Serve without an error.
func TestMalformedFramesAreAnswered(t *testing.T) {
	t.Parallel()
	w, r, done := serve(t)
	io.WriteString(w, "not json\n")
	if got := next(t, r); got.Error == nil || got.Error.Code != acp.CodeParseError || string(got.ID) != "null" {
		t.Fatalf("not json: %+v", got)
	}
	io.WriteString(w, `{"id":5,"method":"ping"}`+"\n")
	if got := next(t, r); got.Error == nil || got.Error.Code != acp.CodeInvalidRequest || string(got.ID) != "5" {
		t.Fatalf("no jsonrpc: %+v", got)
	}
	io.WriteString(w, `{"jsonrpc":"2.0","id":6,"method":"ping"}`+"\n")
	if got := next(t, r); got.Error != nil || string(got.ID) != "6" {
		t.Fatalf("ping after malformed lines: %+v", got)
	}
	w.Close()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
}

// An oversized frame is answered with an error and ends Serve with it.
func TestOversizedFrameFails(t *testing.T) {
	t.Parallel()
	w, r, done := serve(t)
	go func() {
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"`+strings.Repeat("x", acp.MaxFrame)+`"}}`+"\n")
	}()
	if got := next(t, r); got.Error == nil || got.Error.Code != acp.CodeInvalidRequest || !strings.Contains(got.Error.Message, "exceeds") {
		t.Fatalf("oversized: %+v", got)
	}
	if err := result(t, done); !errors.Is(err, acp.ErrFrameTooLarge) {
		t.Fatalf("Serve = %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("stdin broke") }

// A read error other than the end of input is Serve's error.
func TestReadErrorsPropagate(t *testing.T) {
	t.Parallel()
	err := Serve(context.Background(), failingReader{}, io.Discard, Server{})
	if err == nil || !strings.Contains(err.Error(), "stdin broke") {
		t.Fatalf("Serve = %v", err)
	}
}
