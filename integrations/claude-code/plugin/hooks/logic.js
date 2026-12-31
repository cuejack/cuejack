// Pure parts of the Cuejack Mod, kept apart so `claude plugin test` can check
// them without a session. See register.js for how they are used.

// $.http.fetch aborts a request with no complete answer after 30 s, so a poll
// waits at most 20 s.
export const WAIT_SECONDS = 20
// A headless session (`claude -p`, stream-json, the SDK) ends only after
// every $.http.fetch in flight returns; a $.clock.sleep does not hold it.
// Its polls wait 0 s, this far apart.
export const HEADLESS_PACE_MS = 1000
// While the Mod holds a digest for the turn to end it heartbeats this often,
// so the daemon keeps the session live (task.WaiterTimeout is 90 s).
export const HEARTBEAT_MS = 15_000
// After a turn ends, let input the human queued during it (a prompt, /clear)
// go first.
export const SETTLE_MS = 500
// A fork re-checks claim offers for this long after it starts: the session it
// was forked from may release its waiter late, and a silent one stops being
// live only after 90 s; ten minutes also covers a daemon restart.
export const OFFER_WINDOW_MS = 10 * 60_000

// Cuejack's tools: the plugin's own MCP server, or one added by hand as
// "cuejack".
const TOOL = /^mcp__(plugin_cuejack_)?cuejack__/

export function isCuejackTool(name) {
  return typeof name === 'string' && TOOL.test(name)
}

// The plugin's own MCP server, exactly as Claude Code names its tools.
const PLUGIN_TOOLS = 'mcp__plugin_cuejack_cuejack__'

// pluginTool reports whether tool is one of the plugin's own MCP tools named
// in names (from config.js: the pre-approved ones, or every originator tool),
// by exact identity. A server added by hand as "cuejack", another plugin's
// server or any other tool never matches.
export function pluginTool(tool, names) {
  return typeof tool === 'string' && tool.startsWith(PLUGIN_TOOLS) && Array.isArray(names) &&
    names.includes(tool.slice(PLUGIN_TOOLS.length))
}

// NO_REPLY is the plugin's own tool that ends a notice's turn with nothing for
// the user.
export const NO_REPLY = PLUGIN_TOOLS + 'no_reply_needed'

// maybeUser says whether a prompt can hold the user's own words, from the origin
// Claude Code gives it: also one that a host program sent, or that has no
// known source.
const USER_ORIGINS = ['composer', 'bridge', 'slack-ping', 'sdk', 'unclassified', 'auto-continuation']
export function maybeUser(origin) {
  return !origin || USER_ORIGINS.includes(origin.kind) || (origin.kind === 'plugin' && origin.asUser === true)
}

// isStop reads a drop of $.prompt.submit: a person stopped the session. Claude Code
// gives no code for it (2.1.358: "the session was stopped and nobody has sent
// input since").
export const isStop = drop => /\bsession was stopped\b/.test(String(drop))

// waitLine is the terminal's line for n notices that wait for that person.
export const waitLine = n => n === 1 ? '1 message waits until you write' : n + ' messages wait until you write'

// The quiet end's record of the main loop. submitted is the digest this Mod
// submitted and no turn has begun with yet, { sid, text, row } (promptRow).
// unanswered says that the user may wait for an answer; a new record does not
// know, so it says so.
// turn is the running main turn: its id; sid, the session of the own digest that
// is its whole text, else null; wrote, whether the user wrote since it began;
// step, a promise of the calls of its newest reply. No text of the user is kept
// or compared.
export const mainLoop = () => ({ submitted: null, unanswered: true, turn: null })

export function userWrote(loop) {
  loop.unanswered = true
  if (loop.turn) loop.turn.wrote = true
}

// promptRow takes the row that Claude Code writes for each prompt, right before
// the turn that begins with it. A turn's text is only its last prompt's, so the
// row alone shows a person's prompt that joined another one. The digest's row
// has its text as Claude Code framed it.
export function promptRow(loop, origin, content) {
  const own = loop.submitted
  if (maybeUser(origin) || content.some(b => b.type !== 'text')) userWrote(loop)
  else if (own && origin.kind === 'plugin' && origin.name === 'cuejack' && content.length === 1 && content[0].text.includes(own.text)) own.row = content[0].text
}

export function turnBegan(loop, id, text) {
  const own = loop.submitted?.row === text ? loop.submitted : null
  if (own) loop.submitted = null
  loop.turn = { id, sid: own ? own.sid : null, wrote: false, step: null }
}

// turnEnded: only a turn that the model ended, with no word of the user since it
// began, has answered all. A quiet end changes nothing here: it is given only when
// nobody waits.
export function turnEnded(loop, id, reason) {
  if (loop.turn?.id !== id) return
  if (reason === 'answer' && !loop.turn.wrote) loop.unanswered = false
  loop.turn = null
}

// endable says whether the running turn may end quietly, and asked whether
// a no_reply_needed in it is refused.
const endable = loop => loop.turn !== null && loop.turn.sid !== null && !loop.unanswered
export const asked = loop => loop.turn !== null && !endable(loop)

// stepOf opens a reply of turn id and returns what settles it, once: its
// calls, or null.
export function stepOf(loop, id) {
  if (loop.turn?.id !== id) return () => {}
  let settle
  loop.turn.step = new Promise(resolve => { settle = resolve })
  return calls => settle(calls ?? null)
}

// CALL_ALONE refuses a no_reply_needed that stands beside other calls: the
// model reads their results first.
export const CALL_ALONE = 'Not ended. If your other calls went well, call it again, alone.'

// besideOthers and quietEnd judge a no_reply_needed in the running turn by
// calls, those of its newest reply, which this call is one of: no other reply
// begins before it has its result. They have a name and no id. quietEnd: the call
// was the only one and was not refused.
export function besideOthers(loop, calls) {
  return endable(loop) && calls?.length > 1 && calls.some(c => c.name === NO_REPLY)
}
export function quietEnd(loop, calls, r) {
  return endable(loop) && calls?.length === 1 && calls[0].name === NO_REPLY && r.deny === undefined && !r.isError
}

// preapprove answers tool.check for a pre-approved tool given the engine's
// verdict: only a plain ask (the mode's default for an MCP tool) becomes
// allow. Everything else stands: an allow, every deny, an ask from a settings
// rule or a classic hook, and any verdict under an organization's ceiling.
export function preapprove(verdict, ceiling) {
  if (!verdict || verdict.decision !== 'ask' || verdict.rule || verdict.hook || ceiling) return verdict
  return { decision: 'allow', reason: 'Cuejack tool pre-approved by the Cuejack integration' }
}

// NESTED_REFUSAL is the reason the model reads when the Mod refuses an
// originator tool in an executor session; the MCP server's own refusal
// begins the same way.
export const NESTED_REFUSAL = 'nested delegation is disabled: this Claude Code session is a Cuejack executor ' +
  '(CUEJACK_ROLE=executor), and nested delegation is off for executors. Report your result with task_done; ' +
  'if the work needs delegation, say so in the report, so your originator or the owner decides.'

// nested answers tool.check for an originator tool in an executor session:
// the engine's verdict when the owner allows nested delegation, else a deny,
// so the call fails at once instead of asking for permission.
export function nested(verdict, allowed) {
  return allowed ? verdict : { decision: 'deny', reason: NESTED_REFUSAL }
}

export function originatorOf(sessionId) {
  return 'claude:' + sessionId
}

// The wait before the next try after failures consecutive errors: 0.5 s
// doubling, at most 30 s.
export function backoff(failures) {
  return Math.min(30_000, 500 * 2 ** Math.min(failures, 6))
}

// Diagnostic output is selected from fixed text, never copied from an error.
// Codes are internal/service/errors.go; exact texts are daemon-owned messages.
const DAEMON_REASONS = new Map([
  ['invalid_argument', 'Invalid request.'],
  ['not_found', 'Not found.'],
  ['conflict', 'Request conflicts with current state.'],
  ['permission_denied', 'Permission denied.'],
  ['unavailable', 'Daemon unavailable.'],
  ['internal', 'Internal service error.'],
  ['The cwd must be an absolute, clean path.', 'The cwd must be an absolute, clean path.'],
  ['internal service error', 'Internal service error.'],
])
const DAEMON_REASON_TEXTS = new Set(DAEMON_REASONS.values())

// CONTINUED_REFUSAL starts the daemon's refusal of a retired session
// (service.sessionRole).
export const CONTINUED_REFUSAL = 'This conversation continued in session '

export function httpFailure(res) {
  let reason = ''
  let continued = false
  try {
    const body = JSON.parse(res.text)
    reason = DAEMON_REASONS.get(body.code) ?? DAEMON_REASONS.get(body.message) ?? ''
    // The daemon's refusal of a session that continued in another one;
    // its text is never shown.
    continued = body.code === 'permission_denied' && String(body.message ?? '').startsWith(CONTINUED_REFUSAL)
  } catch {}
  const error = new Error(reason)
  error.cuejackHTTP = res.status
  error.continued = continued
  return error
}

export function failureStatus(error) {
  if (Number.isInteger(error?.cuejackHTTP)) {
    const reason = DAEMON_REASON_TEXTS.has(error.message) ? ' ' + error.message : ''
    return 'Cuejack daemon refused the request (HTTP ' + error.cuejackHTTP + ').' + reason
  }
  const message = String(error?.message ?? error ?? '')
  if (/OAuth token revoked|Please run \/login|not logged in/i.test(message)) {
    return 'Claude Code refused the request; check its login.'
  }
  // Claude Code got no policy verdict (a revoked or stale login, or a network
  // or proxy fault); this is not a policy that forbids the request.
  if (/Couldn't (?:verify|load) your organization's policy/i.test(message)) {
    return 'Claude Code could not check its policy; check its login and network.'
  }
  if (/disabled by your organization's policy|nonessential network traffic is disabled/i.test(message)) {
    return 'Claude Code refused the request; check its policy.'
  }
  if (/\brefused:/i.test(message)) return 'Claude Code refused the request.'
  const text = String(error?.code ?? '') + ' ' + message
  // A timeout comes from a daemon that runs but answers late (for example
  // under heavy load); only a missing or refused socket means it is not there.
  if (/\bETIMEDOUT\b/.test(text) || /\$\.http\.fetch\([^)]*\).* aborted:|no complete answer within|timed? out/i.test(message)) {
    return 'Cuejack daemon is slow to answer.'
  }
  if (/\b(ENOENT|ECONNREFUSED|ECONNRESET|EACCES|EPERM|ENOTSOCK|EPIPE|ENOTFOUND|EAI_AGAIN)\b/.test(text) ||
    /\$\.http\.fetch\([^)]*\).* failed:|failed to connect|unable to connect|fetch failed/i.test(message)) {
    return 'Cuejack daemon is not reachable.'
  }
  return 'Claude Code refused the request.'
}

// marker is the line the daemon's digest text ends with; finding it in the
// transcript proves the digest was shown.
export function marker(digest) {
  return '(digest ' + digest + ')'
}

// split separates the notices of a poll into those this session already
// showed (a 'presented' claim, or a 'submitting' claim whose digest the
// transcript holds: the ack was lost) and fresh ones. claims maps notice ids
// to {digest, state}; transcript is the session's messages as text.
export function split(notices, claims, transcript) {
  const shown = []
  const fresh = []
  const unknown = []
  for (const n of notices) {
    const c = claims[n.id]
    const presented = c && (c.state === 'presented' || (c.state === 'submitting' && transcript.includes(marker(c.digest))))
    if (presented) shown.push(n)
    // A task another agent assigned is never shown twice: a submit that may
    // have happened (a claim) but that the transcript cannot prove is
    // unknown, for the daemon to hold for the owner.
    else if (c && n.kind === 'assigned') unknown.push(n)
    else fresh.push(n)
  }
  return { shown, fresh, unknown }
}

// digestOf is the digest id a turn's prompt ends with, or ''.
export function digestOf(text) {
  const all = [...String(text ?? '').matchAll(/\(digest (dgt_[0-9a-f]+)\)/g)]
  return all.length ? all[all.length - 1][1] : ''
}

export function refs(notices) {
  return notices.map(n => ({ id: n.id, routeVersion: n.routeVersion }))
}

// offerText is the turn a fork's Mod submits for the tasks it may claim. It
// names task ids only, never another session.
export function offerText(tasks) {
  const lines = tasks.map(t => '- ' + t.taskId + ' (' + t.state + (t.reason ? ', ' + t.reason : '') + ')')
  return 'Cuejack: this session was forked (/bg or a branch). These tasks were delegated by a Claude Code session ' +
    'that is no longer running and may be yours:\n' + lines.join('\n') + '\n' +
    'If you delegated any of them earlier in this conversation, call the Cuejack claim tool with their task ids, ' +
    'so their notices and control come to this session. Ignore ids you do not recognize.'
}

// The roster's surface for where a session draws at start: the terminal (or
// nowhere, a -p run) is cli; desktop, vscode and mobile keep their names.
export function surfaceOf(surface) {
  return typeof surface === 'string' && /^[a-z0-9][a-z0-9-]{0,31}$/.test(surface) && surface !== 'terminal' ? surface : 'cli'
}

// Bounds of the activity ring the Mod keeps and reports (the daemon bounds
// it again).
export const MAX_PROMPT = 1024
export const MAX_TEXT = 4096
export const MAX_STEPS = 10
export const MAX_RESULT = 200

function bound(text, n) {
  const s = typeof text === 'string' ? text : ''
  return s.length > n ? s.slice(0, n) + '…' : s
}

// startTurn is the ring of a main-loop turn that starts: its prompt. The
// session's state (idle or working) is reported beside the ring.
export function startTurn(turnId, prompt, at) {
  return { turnId, running: true, prompt: bound(prompt, MAX_PROMPT), steps: [], stepSeq: 0, at }
}

// step adds a tool call and its result to the ring, keeping the latest
// MAX_STEPS. The sequence distinguishes new steps when the ring repeats.
// res is what tool.call's next(e) resolved to.
export function step(turn, tool, res) {
  if (!turn || typeof tool !== 'string') return turn
  const s = { tool: tool.slice(0, 160), result: bound(res?.text ?? res?.deny ?? '', MAX_RESULT) }
  if (res?.isError || res?.deny) s.error = true
  return { ...turn, steps: [...turn.steps, s].slice(-MAX_STEPS), stepSeq: (turn.stepSeq ?? 0) + 1 }
}

// endTurn is the ring when the turn ends: how it ended and its answer.
export function endTurn(turn, reason, answer, at) {
  return { ...turn, running: false, ended: String(reason ?? ''), text: bound(answer, MAX_TEXT), at }
}

// rebuildTurn rebuilds the ring once after a Mod reload from the session's
// messages ($.session.messages()): the last typed prompt, the tool calls
// after it with their results, and the last assistant text. The messages
// carry no times and do not tell whether a turn runs, so the rebuilt ring
// has no time and no state: it never implies that the session is idle.
export function rebuildTurn(messages) {
  if (!Array.isArray(messages)) return null
  let start = -1
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i]
    if (m?.role === 'user' && typeof m.text === 'string' && m.text.trim() && !(m.toolResults?.length)) {
      start = i
      break
    }
  }
  if (start < 0) return null
  let turn = { turnId: '', prompt: bound(messages[start].text, MAX_PROMPT), steps: [], rebuilt: true }
  let text = ''
  for (const m of messages.slice(start + 1)) {
    if (m?.role !== 'assistant') continue
    if (typeof m.text === 'string' && m.text.trim()) text = m.text
    for (const u of m.toolUses ?? []) turn = step(turn, u.tool, { text: u.text, isError: u.isError })
  }
  return { ...turn, text: bound(text, MAX_TEXT) }
}

// MAX_REPORT_BYTES bounds a report's JSON in UTF-8 bytes, below the daemon's
// 16 KiB limit with room for the request around it.
export const MAX_REPORT_BYTES = 12 * 1024

export function byteLength(s) {
  return new TextEncoder().encode(s).length
}

// cutBytes keeps whole code points of s up to n UTF-8 bytes, marking a cut.
export function cutBytes(s, n) {
  if (typeof s !== 'string') return s
  if (byteLength(s) <= n) return s
  let out = ''
  let used = 0
  for (const ch of s) {
    const size = byteLength(ch)
    if (used + size + 3 > n) break // 3: the mark
    out += ch
    used += size
  }
  return n >= 3 ? out + '…' : ''
}

// statusOnly is the part of a report that always fits: the state, the turn,
// its time and how it ended, its tool sequence and the name with its source.
export function statusOnly(r) {
  const out = { timedInputs: r.timedInputs, state: r.state, stopped: r.stopped, turnId: cutBytes(r.turnId, 128), running: r.running, ended: cutBytes(r.ended, 64), at: r.at, stepSeq: r.stepSeq,
    asked: r.asked, name: typeof r.name === 'string' ? cutBytes(r.name, 512) : null, nameSource: r.nameSource === 'auto' || r.nameSource === 'user' ? r.nameSource : null }
  if (r.rebuilt) out.rebuilt = true
  return out
}

// fitReport bounds a report to max bytes of JSON: it shortens the text, the
// prompt and the step results step by step, and in the end keeps only the
// status fields.
export function fitReport(report, max = MAX_REPORT_BYTES) {
  const fits = r => byteLength(JSON.stringify(r)) <= max
  if (fits(report)) return report
  for (const n of [2048, 512, 128, 0]) {
    const r = {
      ...report, text: cutBytes(report.text, n), prompt: cutBytes(report.prompt, n),
      steps: (report.steps ?? []).map(s => ({ ...s, tool: cutBytes(s.tool, 64), result: cutBytes(s.result, Math.min(n, 128)) })),
    }
    if (fits(r)) return r
  }
  return statusOnly(report)
}

// titleOf reads a session's custom title from a classic hook input: null
// until the session was renamed (the automatic title never shows there;
// titlesOf reads it from the transcript).
export function titleOf(e) {
  return typeof e?.session_title === 'string' && e.session_title.trim() ? e.session_title.trim().slice(0, 128) : null
}

// TAIL_BYTES is how much of the end of a session's transcript the Mod reads
// for its titles. Claude Code appends its title rows again as the session
// grows (they sat within the last 40 KiB of every transcript checked), and
// transcripts reach tens of MiB, so the Mod never reads a whole one.
export const TAIL_BYTES = 256 * 1024

// continuedOf reads the end of session sessionId's transcript:
// the session id its last own conversation row names when that row is a
// continued-in row, false when it is a user or assistant row (the
// conversation went on here), null when the text has neither or the last
// own row is a continued-in row that names no valid successor. Metadata
// rows after the marker are neutral; rows of other sessions are skipped.
// With cut, the first line is a partial row and is skipped.
export function continuedOf(text, sessionId, cut) {
  const lines = String(text ?? '').split('\n')
  for (let i = lines.length - 1; i >= (cut ? 1 : 0); i--) {
    let row
    try { row = JSON.parse(lines[i]) } catch { continue }
    if (row?.sessionId && row.sessionId !== sessionId) continue
    if (row?.type === 'user' || row?.type === 'assistant') return false
    // A marker that is not positively another session's and cannot name
    // its own session and a valid successor classifies nothing (unknown),
    // as the Go reader's lastRow (tests/fixtures/end-cases.json).
    if (row?.type === 'continued-in') {
      const next = row.continuedInSessionId
      return row.sessionId === sessionId && nativeId(next) && next !== sessionId ? next : null
    }
  }
  return null
}

// nativeId is a session id that can name a transcript file.
export function nativeId(id) {
  return typeof id === 'string' && /^[A-Za-z0-9][A-Za-z0-9_-]{0,199}$/.test(id)
}


function oneTitle(s) {
  return typeof s === 'string' && s.trim() ? s.replace(/\s+/g, ' ').trim().slice(0, 128) : null
}

// titlesOf finds the last custom title (/rename) and the last automatic
// title of the session in text, the end of its transcript (one JSON row a
// line): {"type":"custom-title","customTitle":…} and
// {"type":"ai-title","aiTitle":…}. With cut, text starts inside a row, so
// its first line is skipped; a last line still being written does not
// parse and is skipped too. Rows of another session are ignored. Either
// title is null when the text holds none.
export function titlesOf(text, sessionId, cut) {
  const lines = String(text ?? '').split('\n')
  let custom = null
  let auto = null
  for (let i = lines.length - 1; i >= (cut ? 1 : 0) && (custom === null || auto === null); i--) {
    const line = lines[i]
    if (!line.includes('-title"')) continue
    let row
    try {
      row = JSON.parse(line)
    } catch {
      continue
    }
    if (typeof row?.sessionId === 'string' && sessionId && row.sessionId !== sessionId) continue
    if (custom === null && row?.type === 'custom-title') custom = oneTitle(row.customTitle)
    if (auto === null && row?.type === 'ai-title') auto = oneTitle(row.aiTitle)
  }
  return { custom, auto }
}

// nameOf is the session's name for the roster and its source: the custom
// title is the user's and wins; else Claude Code's own title; else none.
export function nameOf(custom, auto) {
  if (custom) return { name: custom, nameSource: 'user' }
  if (auto) return { name: auto, nameSource: 'auto' }
  return { name: null, nameSource: null }
}

// registration is the body of POST /v1/waiters: the session, this load's
// waiter, cwd and surface, and the session's transcript as its address
// when the hook inputs named it for this session id.
export function registration(originator, waiter, cwd, surface, transcript) {
  const out = { originator, waiter, cwd, surface }
  const sid = originator.replace(/^claude:/, '')
  if (typeof transcript === 'string' && transcript.endsWith('/' + sid + '.jsonl')) out.address = { transcriptPath: transcript }
  return out
}

// Usage reports of session.measure's rate-limit windows: the least time
// between reports, and the age after which unchanged windows confirm.
export const USAGE_EVERY_MS = 60_000
export const USAGE_CONFIRM_MS = 5 * USAGE_EVERY_MS
const MAX_WINDOWS = 8

// usageWindows keeps the windows a report carries: a plain kind and a
// finite percent each, the reset time when it is a short string; at most
// MAX_WINDOWS. Nothing else of the measurement (context, cost) is sent.
export function usageWindows(rateLimits) {
  if (!Array.isArray(rateLimits)) return []
  const out = []
  for (const w of rateLimits) {
    if (out.length >= MAX_WINDOWS) break
    if (!w || typeof w.kind !== 'string' || !/^[a-z0-9_]{1,64}$/.test(w.kind)) continue
    if (typeof w.percentUsed !== 'number' || !Number.isFinite(w.percentUsed)) continue
    const keep = { kind: w.kind, percentUsed: w.percentUsed }
    if (typeof w.resetsAt === 'string' && w.resetsAt.length <= 64) keep.resetsAt = w.resetsAt
    out.push(keep)
  }
  return out
}

// usageStatusChanged reports whether windows differ from the last sent in
// what the limit status shows: a window appeared or left, or one reached
// its limit or left it.
export function usageStatusChanged(last, windows) {
  if (last.length !== windows.length) return true
  const before = new Map(last.map(w => [w.kind, w.percentUsed >= 100]))
  return windows.some(w => !before.has(w.kind) || before.get(w.kind) !== (w.percentUsed >= 100))
}

// usageWanted decides at dispatch from the last accepted report, not the
// host's changed list: an unchanged rateLimits array still confirms it.
// Before the confirm interval, discard unchanged measurements rather than
// scheduling a later send of an old observation.
export function usageWanted(windows, sent, now) {
  return windows.length > 0 && (!sent || now - sent.at >= USAGE_CONFIRM_MS ||
    JSON.stringify(windows) !== JSON.stringify(sent.windows))
}

// usageWait is how long the pending windows wait at now before they are
// sent: 0 for the first report or a status change, else until a minute
// after the last send's start (sent: { windows, at }, or null); never
// before retryAt, a minute after a failed send.
export function usageWait(sent, windows, retryAt, now) {
  const retry = Math.max(0, retryAt - now)
  if (!sent || usageStatusChanged(sent.windows, windows)) return retry
  return Math.max(retry, sent.at + USAGE_EVERY_MS - now)
}

// Previews are hints, never receipts. Twenty short lines fit below 4 KiB;
// the turn's id set has the same bound, with one overflow line.
export const NOTICE_WINDOW_MS = 3000
export const MAX_PREVIEW_NOTICES = 20
export function previewOf(notices, seen, moreShown) {
  const fresh = notices.filter(n => !seen.has(n.id))
  const selected = fresh.slice(0, MAX_PREVIEW_NOTICES - seen.size)
  const more = !moreShown && fresh.length > selected.length
  if (!selected.length && !more) return { text: '', ids: [], more: false }
  const lines = selected.map(previewLine)
  if (more) lines.push('and more')
  return {
    text: 'Cuejack early preview during this turn. These notices will be delivered again after the turn. No action is needed now unless you choose to act early.\n' + lines.join('\n'),
    ids: selected.map(n => n.id), more,
  }
}

// previewLine is a notice's line in a preview.
function previewLine(n) {
  return cutBytes('- ' + n.kind + ' ' + n.id + (n.taskId ? ', task ' + n.taskId : '') +
    (n.summary ? ': ' + n.summary.replace(/\s+/g, ' ') : ''), 160)
}

// The notices a preview appended, by id, with the session id and the
// time, are kept for later polls; the newest MAX_PREVIEWED are kept (the
// daemon takes no more). The caller records only for the incarnation that
// appended (register.js: the epoch it took).
export const MAX_PREVIEWED = 100

// notePreviewed records the ids that a preview appended in session sid at
// at (ms), the newest last, at most MAX_PREVIEWED.
export function notePreviewed(previewed, ids, sid, at) {
  for (const id of ids) {
    previewed.delete(id)
    previewed.set(id, { sid, at })
  }
  while (previewed.size > MAX_PREVIEWED) previewed.delete(previewed.keys().next().value)
}

// previewMarks is what a poll of session sid tells the daemon:
// the notices a preview of that session showed, with when.
export function previewMarks(previewed, sid) {
  const out = []
  for (const [id, r] of previewed) if (r.sid === sid) out.push({ id, at: new Date(r.at).toISOString() })
  return out
}

// Token usage items: the Mod forwards each observation's
// fields; the hook command reads them again field by field and the
// daemon's Claude plugin decodes them (internal/harness/claude).
const TOKEN_COUNTS = ['input_tokens', 'output_tokens', 'cache_read_input_tokens', 'cache_creation_input_tokens']

// usageFields copies the counts (and the model, when asked) of an event's
// usage, value for value: no other member, and nothing is checked here.
function usageFields(usage, model) {
  const out = {}
  for (const k of TOKEN_COUNTS) if (k in usage) out[k] = usage[k]
  if (model && 'model' in usage) out.model = usage.model
  return out
}

// turnItem is the item of a turn.complete (a main or a subagent turn), or
// null when the turn has no usage (nothing counted: an interrupt, an API
// error). rec is the turn's open record, when this load saw it start:
// its per-model sums go as models (modelsOf) when it has them, and a
// step that used a nested call marks the item partial.
// capture "checked" states that this Mod sends models only after the
// checks of every step: a Mod without it sent sums without them, and the
// decoder uses those only when they equal the turn's counts.
export function turnItem(e, at, rec) {
  if (!e.usage || typeof e.usage !== 'object') return null
  const item = { event: 'turn.complete', turnId: e.turnId }
  if (e.agentId !== undefined) item.agentId = e.agentId
  const models = modelsOf(rec)
  return { ...item, at, capture: 'checked', usage: usageFields(e.usage, true), ...(models ? { models } : {}), ...(rec?.nested ? { partial: 'nested_calls' } : {}) }
}

// compactItem is the item of a compaction's result, or null when it has no
// usage (a hook answered, or core reused a summary). id is the Mod's: the
// event has none.
export function compactItem(id, agentId, usage, at) {
  if (!usage || typeof usage !== 'object') return null
  const item = { event: 'session.compact', id }
  if (agentId !== undefined) item.agentId = agentId
  return { ...item, at, usage: usageFields(usage, false) }
}

// Turns this load saw start: the session each began in and
// the per-model sums of its steps. A turn's key is its turnId with its
// agentId. The newest TOKENS_OPEN_TURNS keep their sums; an older one
// keeps only its session and its nested mark (its end then names no
// model), up to TOKENS_OWNED_TURNS in all; past that the oldest goes, and
// its end has no owner.
export const TOKENS_OPEN_TURNS = 256
export const TOKENS_OWNED_TURNS = 4096
const TOKENS_MODELS = 4

// Server tool uses whose model work the API reports apart from the
// step's usage (usage.iterations only), so no item holds their tokens.
// A live probe saw it for the advisor; web search was not
// seen to bring another model's tokens.
const NESTED_TOOLS = new Set(['advisor'])

export function turnKey(turnId, agentId) {
  return JSON.stringify([turnId, agentId ?? ''])
}

export function openTurn(turns, key, sid, agentId) {
  turns.delete(key)
  turns.set(key, { sid, agentId, complete: true, models: new Map(), next: 0, open: false, nested: false })
  if (turns.size > TOKENS_OWNED_TURNS) turns.delete(turns.keys().next().value)
  if (turns.size > TOKENS_OPEN_TURNS) {
    // The newest TOKENS_OPEN_TURNS keep their sums: the one just past them
    // keeps its session only.
    let i = turns.size - TOKENS_OPEN_TURNS
    for (const t of turns.values()) {
      if (--i === 0) {
        t.complete = false
        t.models = new Map()
        break
      }
    }
  }
}

// stepStarted notes a turn.step of the turn; a step out of order leaves
// the turn without sums.
export function stepStarted(rec, index) {
  if (!rec) return
  if (rec.open || index !== rec.next) rec.complete = false
  rec.open = true
}

// noteStep takes one turn.step result: its usage adds to the turn's sums
// by the model that answered, and a server tool use of NESTED_TOOLS marks
// the turn (only that fact is kept). A step with no usage spent nothing
// the turn counts. The sums are exact: a count or a sum outside the
// safe-integer range, a model name that is not a short string, a missing
// count or a fifth model leaves the turn without sums (complete false),
// never a rounded one.
export function noteStep(rec, result) {
  if (!rec) return
  rec.open = false
  rec.next++
  const uses = result?.serverToolUses
  if (Array.isArray(uses) && uses.some(u => NESTED_TOOLS.has(u?.name))) rec.nested = true
  const usage = result?.usage
  if (!rec.complete || usage == null) return
  const model = usage.model
  if (typeof model !== 'string' || model === '' || model.length > 128) {
    rec.complete = false
    return
  }
  const was = rec.models.get(model) ?? [0, 0, 0, 0]
  if (!rec.models.has(model) && rec.models.size >= TOKENS_MODELS) {
    rec.complete = false
    return
  }
  const next = []
  for (let i = 0; i < TOKEN_COUNTS.length; i++) {
    const v = usage[TOKEN_COUNTS[i]]
    const sum = was[i] + v
    if (!Number.isSafeInteger(v) || v < 0 || !Number.isSafeInteger(sum)) {
      rec.complete = false
      return
    }
    next.push(sum)
  }
  rec.models.set(model, next)
}

// modelsOf is a turn's per-model sums as the item forwards them, or
// undefined when the turn has none to give: a step without a result, a
// gap, a fault, or no step with usage.
export function modelsOf(rec) {
  if (!rec?.complete || rec.open || rec.models.size === 0) return undefined
  return [...rec.models].map(([model, c]) => {
    const out = { model }
    TOKEN_COUNTS.forEach((k, i) => { out[k] = c[i] })
    return out
  })
}
