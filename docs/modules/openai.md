# OpenAI channel plugin

## Purpose

The channel plugin (remote-channels.md) of OpenAI's connected agents:
ChatGPT Work chats and dots subscribe over the remote endpoint with the
MCP Events extension by webhook. The extension is the core's since
2026-12-18 (events.md: its methods, webhook delivery, signing, retries and
`terminated`); its earlier rules openai.R1–R7, R9 and R10 are now
events.R1, R2, R8 to R10, R12 and R13. This plugin keeps only
what ChatGPT needs beside the standard: the draft capability key, and its
place in the capability map.

## Rules

- openai.R8: The draft key. Beside the extension key the remote
  endpoint's capabilities have the draft's top-level `events: {}`, which
  this plugin adds (`MCPCapabilities`), because ChatGPT's page documents
  only that key (https://developers.openai.com/plugins/build/mcp-events,
  fetched 2026-12-11; the owner, 2026-12-11). It never replaces a core key,
  and the local stdio server has no plugin keys. It goes when that page
  moves to the extension key. Tests: `TestRemoteEvents`,
  `TestLocalEventsPoll`.

## Code map

- `internal/harness/openai/plugin.go`: the plugin, its draft key, title
  and surface.
