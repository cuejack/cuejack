# MCP: the skills extension

## Purpose

The originator servers serve the Cuejack skill (integrations/skill/SKILL.md,
the one embedded source) through the MCP skills extension
`io.modelcontextprotocol/skills` (SEP-2640, Final; normative text in
modelcontextprotocol/ext-skills `specification/beta/skills.mdx`), so an
MCP client that supports the extension gets the skill with no install.
The extension is protocol, not harness: no harness-specific code. Part
of the mcp module; its purpose, other rules and code map are in mcp.md.

## Rules

- mcp.R125: The entry. The skill has one file, `skill://cuejack/SKILL.md`
  (`skill://<name>/SKILL.md`, the name the frontmatter gives). Its
  `skills/list` and `skills/get` entry is `{uri, frontmatter, resources}`:
  `frontmatter` is the YAML frontmatter as JSON, all fields as written.
  skill.Frontmatter reads one defined form and refuses every other: the
  lines `name: ` and `description: `, in that order; the name an Agent
  Skills name, the description starting with a letter and holding only
  letters, digits, spaces and `, . ( ) ' -`, neither a YAML boolean or
  null word. YAML reads each as the same string, so an edit outside the
  form fails a test and never serves a changed value; the test compares
  with `integrations/skill/testdata/frontmatter.json`, kept by hand. `resources` is the manifest of the bytes
  served, one item `{uri, digest: "sha256:<hex>", size}`. The text has
  no second copy: the entry, the digest and `resources/read` all come
  from `skill.Text`. Tests: `TestSkillsOverMCP`, `TestFrontmatter`.
- mcp.R126: Where. Every originator server offers it in the modern era
  (spec 2026-07-28; the extension is defined there, and Claude Code
  2.1.353 sends `skills/list` only to a 2026-07-28 connection whose
  `server/discover` declares it): the local relayed connections (join,
  explicit, harness binders) and the remote endpoint.
  `server/discover` adds `resources: {}` and
  `extensions["io.modelcontextprotocol/skills"]: {}` (no
  `directoryRead`: there are no directories), merged beside events
  (mcp.R72). The legacy handshake declares neither and serves no
  extension method (-32601), as for events. An executor bridge has no
  skill, and neither has an originator server whose tools are hidden
  (an executor session with nested delegation off): the skill teaches
  those tools. Tests: `TestSkillsOverMCP`, `TestHiddenToolsHideTheSkill`,
  `TestRemoteSkills`.
- mcp.R127: Methods. `skills/list` (one entry), `skills/get`
  (`uri`), `resources/list` (the one file, `text/markdown`, with its
  name, description and size; the lists issue no cursor: params absent
  or without `cursor` are the first page, any `cursor`, null too, and
  params that are not an object are -32602) and `resources/read` (`uri`; the exact
  bytes as `text`, `text/markdown`). Each result has `resultType`,
  `ttlMs` 0 and `cacheScope` `private`, as every list of a relayed or
  remote server (mcp.R18): a daemon update changes the text under the
  same connection, and the client checks digest and size. The request
  is unambiguous: its frame is read strictly as an events frame is
  (`strictFrame`: nothing named twice at any depth, only the four
  envelope members), and `uri` is read under its exact name
  (`mirroredParams`, whose case variants are refused before dispatch).
  A missing `uri`, one that is not a string or one not served is
  -32602 (the extension's unknown skill or file). On the remote endpoint
  `resources/read` carries the URI in `Mcp-Name` (remote.md): there a
  header mismatch or a case variant stays -32020 with 400, a strict-frame
  refusal is -32602 with 400, and a handler's -32602 is 200. Tests:
  `TestSkillsOverMCP`, `TestRemoteSkills`,
  `TestSkillsRequestsAreUnambiguous`.

## Code map

`internal/mcp/skills.go` (the methods, the entry, `Server.extend`, which
merges extension methods and capabilities); `integrations/skill/frontmatter.go`
(the strict frontmatter reader); `internal/mcp/originator.go` and
`internal/mcp/remote.go` add it to the servers.
