package local

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire"
)

type Client struct {
	http *http.Client
	// owner says the owner socket: its calls carry this build's wire version
	// and read only answers of it.
	owner bool
	// dir is the state directory, which the agent socket's start hint
	// names.
	dir string
}

// NewClient connects to the socket of role in the state directory dir. The
// daemon, not the client, decides what that socket may do.
func NewClient(dir string, role service.Role) *Client {
	socket := SocketPath(dir, role)
	return NewClientOver(&http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}, dir, role)
}

// NewClientOver is NewClient with its calls over transport: a test sees each
// request with the deadline it carries, and needs no socket.
func NewClientOver(transport http.RoundTripper, dir string, role service.Role) *Client {
	return &Client{http: &http.Client{Transport: transport, Timeout: 15 * time.Second}, owner: role == service.Owner, dir: dir}
}

// A WireError is an answer of a daemon of another wire version: nothing of it
// was read.
type WireError struct {
	// Daemon is the daemon's version as its answer named it, "" for none.
	Daemon string
}

// DaemonOlder says whether the daemon is the older side.
func (e *WireError) DaemonOlder() bool { return wire.Older(e.Daemon) }

func (e *WireError) Error() string {
	if e.DaemonOlder() {
		return fmt.Sprintf("the Cuejack daemon is older than this cuejack (wire version %s, this cuejack %s): restart the daemon with cuejack service restart",
			cmp.Or(e.Daemon, "none"), wire.Text)
	}
	return fmt.Sprintf("the Cuejack daemon is newer than this cuejack (wire version %s, this cuejack %s): use the cuejack that is installed now, and restart the menu bar",
		e.Daemon, wire.Text)
}

// ErrSlow marks a call that timed out: the daemon may run and be slow to
// answer, so the caller retries rather than starts it.
var ErrSlow = errors.New("the local daemon is slow to answer")

// transportError says what a call that got no reply means: only a refused
// connection or a missing socket says to start the daemon. On the agent
// socket the reader is an agent: it gives its user the start command with
// this state directory.
func (c *Client) transportError(err error) error {
	switch {
	case NoDaemon(err):
		return fmt.Errorf("cannot reach the local daemon (%w); %s", err, StartHint(c.dir, !c.owner))
	case timedOut(err):
		return fmt.Errorf("%w: %w", ErrSlow, err)
	}
	return fmt.Errorf("the local daemon did not answer: %w", err)
}

// NoDaemon reports a call that found no daemon: a missing socket or a
// refused connection. A timeout or any other failure is not proof of that.
func NoDaemon(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT)
}

// timedOut reports a deadline that ended a call, before or after the
// response headers.
func timedOut(err error) bool {
	var timeout net.Error
	return errors.As(err, &timeout) && timeout.Timeout()
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

// Notices reads the originator's pending notices, acknowledging ack first and
// waiting up to wait for the first notice.
func (c *Client) Notices(ctx context.Context, in service.NoticesRequest, wait time.Duration) (service.Notices, error) {
	var out service.Notices
	err := c.long(max(wait+5*time.Second, c.http.Timeout)).Call(ctx, "POST", "/v1/notices?wait="+url.QueryEscape(wait.String()), in, &out)
	return out, err
}

// PromptLink is the agent socket as a hook's link to the daemon
// (harness.PromptLink).
func (c *Client) PromptLink() harness.PromptLink { return promptLink{c} }

type promptLink struct{ c *Client }

// TakeNotices takes a session's waiting notices at a turn's start, for a hook
// command (harness.TakeNotices).
func (c *Client) TakeNotices(ctx context.Context, session string) (string, error) {
	var out service.HookAnswer
	err := c.Call(ctx, "POST", "/v1/hooks/turn", service.HookRequest{Originator: session, Event: harness.HookPromptSubmit}, &out)
	return out.Text, err
}

func (l promptLink) Open(ctx context.Context, session string, p harness.Prompt) (string, error) {
	var out service.PromptOpened
	if err := l.c.Call(ctx, "POST", "/v1/prompts", service.PromptOpenRequest{Originator: session, Prompt: p}, &out); err != nil {
		return "", err
	}
	if out.Originator == "" {
		return "", errors.New("the daemon did not name the role of the prompt's session")
	}
	return out.Originator, nil
}

func (l promptLink) Wait(ctx context.Context, originator, id string, wait time.Duration) (harness.PromptChoice, bool, error) {
	var out service.PromptWait
	err := l.c.long(max(wait+5*time.Second, l.c.http.Timeout)).Call(ctx, "POST", "/v1/prompts/wait?wait="+url.QueryEscape(wait.String()),
		service.PromptRef{Originator: originator, PromptID: id}, &out)
	if err != nil || !out.Answered || out.Choice == nil {
		return harness.PromptChoice{}, false, err
	}
	return *out.Choice, true, nil
}

func (l promptLink) Close(ctx context.Context, originator, id, outcome string) error {
	var out map[string]bool
	return l.c.Call(ctx, "POST", "/v1/prompts/close", service.PromptClose{PromptRef: service.PromptRef{Originator: originator, PromptID: id},
		Outcome: outcome}, &out)
}

func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://cuejack"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.owner {
		req.Header.Set(wire.Header, wire.Text)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return c.transportError(err)
	}
	defer resp.Body.Close()
	if v := resp.Header.Get(wire.Header); c.owner && v != wire.Text {
		return &WireError{Daemon: v}
	}
	if resp.StatusCode != http.StatusOK {
		// Errors arrive as a service error body; return it so callers can branch
		// on its code.
		var e service.Error
		if err := json.NewDecoder(io.LimitReader(resp.Body, service.MaxErrorBody)).Decode(&e); timedOut(err) {
			return fmt.Errorf("%w: %w", ErrSlow, err)
		} else if err != nil || e.Code == "" {
			return fmt.Errorf("daemon returned HTTP %d", resp.StatusCode)
		}
		return &e
	}
	// A body that stalls after the headers is as slow as no headers.
	err = json.NewDecoder(resp.Body).Decode(out)
	if timedOut(err) {
		return fmt.Errorf("%w: %w", ErrSlow, err)
	}
	return err
}

// StartHint says how the daemon of state directory dir starts. An agent
// (agent) reads it as the command to give its user, with this state
// directory; the owner reads it as the command to run.
func StartHint(dir string, agent bool) string {
	if agent {
		return "to start it, give your user this command: cuejack --state-dir " + shellQuote(dir) + " daemon serve"
	}
	return "start it with cuejack daemon serve and the same state directory"
}

// shellQuote quotes s for a POSIX shell when it needs it.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./:@%+=,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
