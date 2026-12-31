package harness

import "context"

// SessionSizer is a hosted plugin that measures the files its harness keeps
// for executor sessions, for `cuejack session purge`. It only reads.
type SessionSizer interface {
	// SessionBytes returns, for each harness session id it finds, the
	// total size in bytes of the files the harness keeps for it under the
	// sessions' launch (l: its binary and config) and the adapter's
	// environment (getenv), which all the ids share. An id it does not find
	// is missing.
	SessionBytes(l Launch, getenv func(string) string, ids []string) map[string]int64
}

// SessionDeleter is a hosted plugin that deletes one of its harness's
// sessions itself instead of the adapter's ACP session/delete (codex-acp
// archives). The host calls it only for a session it created, once the
// session's adapter and its processes are gone.
type SessionDeleter interface {
	// DeleteSession deletes session id with the session's checked launch
	// (l: its binary and config) and the adapter's environment (env,
	// NAME=value: its home), within ctx. note, on success, says why
	// nothing was left to remove (the harness had no such session). An
	// error leaves the session as the harness says.
	DeleteSession(ctx context.Context, l Launch, env []string, id string) (note string, err error)
}
