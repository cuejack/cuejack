# Claude Code models

## Purpose

What the Claude plugin declares about how claude-agent-acp chooses a
session's model, behind the neutral `harness.Hosted` interface (host.R80).

## Rules

- claude.R88: The plugin declares that its adapter resolves model values
  (`ResolvesModels` is true). Evidence, claude-agent-acp 0.107.0:
  `configOptionValue` (dist/session-config-options.js:128-162) resolves a
  model value the session does not list with `resolveModelPreference`
  (dist/session-model.js:123-162): an exact or canonical id, a display
  name, a resolved model id, or the family words (`fable` names
  `claude-fable-5-2`); a value that names no entry is refused with invalid
  params. A loaded session's list is not always the resolved id:
  `aliasResumedModelRow` (dist/session-model.js:270-312, called at
  dist/v1/acp-agent.js:7713) turns the newest resumed family row back into
  its alias when its conditions hold; a pinned configuration or an older
  version of the family keeps the concrete id. The session's list comes from
  the CLI's `initializationResult.models`, rebuilt from the owner's
  `availableModels` allowlist when one is set (dist/v1/acp-agent.js:7702-7721,
  `applyAvailableModelsAllowlist`), and its current model follows
  `ANTHROPIC_MODEL` (from claude-agent-acp 0.117.0 the settings files' `env`
  value first, then the launch environment), then the owner's `settings.model`
  (dist/session-model.js:632-652). From 0.119.2 a resumed session's model
  comes before `settings.model`, so a profile without a model normally does
  not change models when the owner's setting changes between two turns;
  `ANTHROPIC_MODEL` still wins over both. The adapter reports the model that
  Claude Code says it applied (a managed policy can deny the transcript's);
  behind a gateway that does not list the running model it switches to
  `settings.model`, else to the first listed one
  (dist/session-model.js:648-731; source only, not run). The `default` entry
  is the CLI's own default row, shown with the model it resolves to
  (dist/session-model.js:203-212), and setting it calls `setModel("default")`
  (dist/v1/acp-agent.js:5754-5756). It can be another model than the owner's
  `settings.model`. So a delegation without a model runs the owner's default;
  `default` is that row, not the owner's choice. Test:
  `TestAdapterResolvesModels`.

## Code map

- `internal/harness/claude/models.go`: `ResolvesModels`, and
  `LimitModel`, the family key of limits.R11.
