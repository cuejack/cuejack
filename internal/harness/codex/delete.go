package codex

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// NoSuchThread is the note of a delete that found nothing: Codex answered
// thread/delete with "thread not found" (a thread deleted before, or never
// written), so it holds nothing of the thread.
const NoSuchThread = "Codex has no such thread"

// DeleteSession deletes a Codex executor thread with Codex's own stable
// app-server request thread/delete (app-server-protocol common.rs:575;
// codex-rs thread_delete.rs): it removes the thread's rollouts, live or
// archived (also one codex-acp archived), its history, name entries and
// state rows, and its spawned subtree. It starts a short-lived stdio
// `<path> -c ... app-server` with the session's launch config and the
// adapter's environment (so its CODEX_HOME and PATH), never the shared
// app-server, and ends it before it returns (harness.SessionDeleter).
func (Plugin) DeleteSession(ctx context.Context, l harness.Launch, env []string, id string) (string, error) {
	if l.Path == "" {
		return "", errors.New("the profile names no codex binary")
	}
	args, err := flags(l.Config)
	if err != nil {
		return "", err
	}
	c, err := stdioServer(ctx, l.Path, append(args, "app-server"), env, nil)
	if err != nil {
		return "", fmt.Errorf("start the codex app-server: %w", err)
	}
	defer c.Close()
	var out struct{}
	err = c.Call(ctx, "thread/delete", map[string]string{"threadId": id}, &out)
	var ce *callError
	switch {
	case err == nil:
		return "", nil
	case errors.As(err, &ce) && ce.rejected() && strings.HasPrefix(ce.message, "thread not found"):
		return NoSuchThread, nil
	case errors.As(err, &ce):
		// The message is Codex's own text: only its code is kept.
		return "", fmt.Errorf("Codex thread/delete failed (%d)", ce.code)
	}
	return "", err
}
