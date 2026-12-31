package cli

import (
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/service"
)

// The JSON of `cuejack integrate status --json` and its parts, as a reader
// of the command sees them: each integration under its plugin's name.
// The plugins own the shapes; these decode them.
type integrationStatus struct {
	Codex  *codexStatus  `json:"codex,omitempty"`
	Claude *claudeStatus `json:"claude,omitempty"`
}

type codexStatus struct {
	CodexHome   string          `json:"codexHome"`
	Config      string          `json:"config"`
	Entry       codex.Installed `json:"entry"`
	Skill       string          `json:"skill"`
	AppServer   string          `json:"appServer"`
	Daemon      string          `json:"daemon"`
	Push        string          `json:"push,omitempty"`
	Threads     []codexThread   `json:"threads"`
	CuejackApps codex.AppCheck  `json:"cuejackApps"`
	ShellEnv    shellEnvCheck   `json:"shellEnv"`
	TokenHook   tokenHookCheck  `json:"tokenHook"`
}

type codexThread struct {
	service.Registration
	DispatcherStatus string `json:"dispatcherStatus,omitempty"`
}

type shellEnvCheck struct {
	State      string   `json:"state"`
	Names      []string `json:"names,omitempty"`
	Overridden []string `json:"overridden,omitempty"`
	Detail     string   `json:"detail"`
}

type tokenHookCheck struct {
	Version   string `json:"version,omitempty"`
	Supported bool   `json:"supported"`
	Detail    string `json:"detail"`
}

type claudeStatus struct {
	claude.Status
	Error    string                 `json:"error,omitempty"`
	Daemon   string                 `json:"daemon"`
	Sessions []service.Registration `json:"sessions"`
}
