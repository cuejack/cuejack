// Pure parts of the Cuejack view (the band above the prompt and the
// /cuejack-ui pane; docs/modules/claude-code-view.md), kept apart so
// `claude plugin test` can check them without a session. register.js reads
// the daemon; draw.jsx builds the trees.
import { ASKS, findingCounts, first, last, plain, rank, timeOf } from './look.jsx'

// Bounds of what the view keeps of a task's transcript.
export const KEEP_ITEMS = 300 // items kept per task
export const MAX_ITEM_TEXT = 4000 // characters kept per message, thought or line
export const WATCH_LINES = 100 // service.MaxWatchLines, not the ledger's retention
export const BAND_AGENTS = 3 // agents the band names
const MAX_SUMMARY = 4000 // characters kept of a report's summary
const MAX_FINDINGS = 12 // findings kept of a report

// A card is what look.jsx draws and the word beside it, as in the notice
// rows: { face, harness, finalizer, mark, tone, word, needs, group }. word is
// '' for the common good end. group is where the task counts: needs (the
// owner), waiting (on anyone else), working, queued or done.
const say = (row, group, face, mark, tone, word, needs = false) => ({ face, harness: row.harness, finalizer: row.finalizer, mark, tone, word, needs, group })
export const GROUPS = ['needs', 'waiting', 'working', 'queued', 'done']

// askCard is the card of the open request a task is shown by. Gold is only
// the daemon's word that the task waits for the owner, in a read that did not
// fail (fresh).
const FACES = { approval: 'approval', question: 'question', uncertain: 'uncertain' }
export function askCard(row, fresh) {
  const ask = ASKS[FACES[row.request.kind] ?? 'question']
  return fresh && row.wait === 'owner' ? say(row, 'needs', ask.gold, ask.mark, 'needs', ask.word, true)
    : say(row, 'waiting', ask.calm, ask.mark, 'info', ask.word)
}

// stateCard is the card of a task by its own state and report.
export function stateCard(row) {
  switch (row.state) {
    case 'working': return say(row, 'working', 'working', '▸', 'live', 'working')
    case 'submitted': return say(row, 'queued', 'queued', '○', 't3', 'queued')
    case 'input-required': return row.reason === 'no-report' ? say(row, 'waiting', 'idle', '✱', 'caution', 'no report') : say(row, 'waiting', 'query', '?', 'info', cut(row.reason, 24) || 'waiting')
    case 'completed':
      if (row.verdict === 'NOGO') return say(row, 'done', 'nogo', '✕', 'fail', 'NOGO')
      if (row.verdict === 'GO') return say(row, 'done', 'go', '✓', 'live', 'GO')
      return row.verdict ? say(row, 'done', 'unreadable', '?', 't3', cut(row.verdict, 24)) : say(row, 'done', 'ok', '✓', 'live', '')
    case 'failed':
    case 'rejected': return say(row, 'done', 'fail', '✕', 'fail', row.state)
    case 'canceled': return say(row, 'done', 'canceled', '–', 't3', row.state)
    default: return say(row, 'waiting', 'unreadable', '?', 't3', cut(row.state, 24) || 'unknown')
  }
}

// cardOf is a task's card in the lists: its open request's, whatever the
// task's state, else its state's. A task whose only request is settled waits
// for nobody: its executor goes on with the answer.
export const cardOf = (row, fresh = true) => !row.request ? stateCard(row)
  : row.wait === 'settled' && !row.requestsMore ? say(row, 'working', 'working', '▸', 'live', 'settled') : askCard(row, fresh)

// markOf is the card mark: with the gold badge while a task waits for the
// owner. Unknown theme names use the dark mark; the Mod exposes the config
// theme, not resolved theme colours or the appearance of an attached remote
// client.
export function markOf(rows, theme, fresh = true) {
  const needs = rows.some(t => cardOf(t, fresh).group === 'needs')
  const light = typeof theme === 'string' && /^light(?:-|$)/.test(theme)
  return 'mark' + (needs ? '-needs-you' : '') + (light ? '' : '-dark')
}

// safe removes the control characters of executor output (escape sequences
// included), keeping newlines and tabs: a worker never drives the terminal.
export function safe(s) {
  // eslint-disable-next-line no-control-regex
  return String(s ?? '').replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, '').replace(/[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/g, '')
}

// cut is s on one line, at most n characters with a mark.
export const cut = (s, n) => first(safe(s).replace(/\s+/g, ' ').trim(), n)

export function age(from, now) {
  const at = timeOf(from)
  if (at === null) return ''
  const s = Math.max(0, Math.round((now - at) / 1000))
  if (s < 60) return s + 's'
  if (s < 3600) return Math.floor(s / 60) + 'm'
  if (s < 86400) return Math.floor(s / 3600) + 'h'
  return Math.floor(s / 86400) + 'd'
}

// catalogOf maps each provider of GET /v1/providers to its adapter's
// default model and models ({ id: { name, description } }).
export function catalogOf(page) {
  const out = {}
  for (const p of page?.providers ?? []) {
    const models = {}
    for (const m of p.adapter?.models ?? []) models[m.id] = { name: String(m.name ?? ''), description: String(m.description ?? '') }
    out[p.name] = { def: String(p.adapter?.defaultModel ?? ''), models }
  }
  return out
}

const hasDigit = s => /\d/.test(s)
const slug = name => name.trim().toLowerCase().replace(/\s+/g, '-')

// modelOf is the concrete model a task runs: `opus-5.5`,
// `gpt-6.1-sol`. A versioned id is itself. An alias is named by the name its
// session gave it when the turn ran (options.ran.modelName, which an alias
// that later points elsewhere does not change), else by the adapter's
// catalog now (older rows). The alias `default` is resolved through the
// catalog: the model whose name its description names ("Opus" -> "Opus
// 5.5"). Else the id as it is.
export function modelOf(task, catalog) {
  const o = task?.options ?? {}
  const ran = o.ran?.effective ?? {}
  const id = ran.model || o.context?.effective?.model || o.context?.resolved?.model || ''
  const known = catalog?.[task?.provider]
  if (!id) return ''
  if (hasDigit(id)) return id
  const name = (ran.model === id ? o.ran?.modelName : '') || known?.models?.[id]?.name || ''
  if (hasDigit(name)) return slug(name)
  if (id === 'default' && known) {
    const said = (known.models?.default?.description ?? '').trim()
    const named = Object.values(known.models ?? {}).find(m => said && hasDigit(m.name) && m.name.toLowerCase().startsWith(said.toLowerCase() + ' '))
    if (named) return slug(named.name)
  }
  return id
}

// effortOf is the effort a task runs with, '' for the adapter's default.
export function effortOf(task) {
  const o = task?.options ?? {}
  const e = o.ran?.effective?.effort || o.context?.effective?.effort || o.context?.resolved?.effort || ''
  return e === 'default' ? '' : e
}

// The pane uses the menu bar's compact model names, without role aliases.
export function shortModel(model) {
  const family = model.match(/(?:^|-)(sol|astra|luna|opus|sonnet|haiku)(?:-|$)/)?.[1]
  const version = model.match(/\d+(?:[.-]\d+)?/)?.[0].replace('-', '.')
  return family ? [family, version].filter(Boolean).join(' ') : model.replace(/^(gpt|claude)-/, '')
}

// whoOf is who does a task: the executor's nickname, as the notice rows and
// the menu bar show it; a swarm's finalizer, whose report the parent's is; a
// peer's handle; else the profile or harness (a task with no executor yet or
// on another machine).
function whoOf(t, finalizer) {
  return plain(t.executor || finalizer?.name || t.assignee || t.profile || { codex: 'Codex', claude: 'Claude Code' }[t.provider] || t.provider) || 'agent'
}

// reportOf is what the pane shows of a task's report.
function reportOf(r) {
  if (!r) return null
  const findings = [...r.findings ?? []].sort((a, b) => rank(a.severity) - rank(b.severity))
  return {
    summary: first(safe(r.summary).trim(), MAX_SUMMARY), at: String(r.createdAt ?? ''),
    counts: findingCounts(r), more: Math.max(0, findings.length - MAX_FINDINGS), signed: !!r.acceptedAt, commits: r.commits?.length ?? 0, head: cut(r.head, 12),
    findings: findings.slice(0, MAX_FINDINGS).map(f => ({ severity: cut(f.severity, 12), location: cut(f.location, 200), scenario: cut(f.scenario, 400) })),
  }
}

// requestOf is the open request a task is shown by, as the list names it, or
// one that is known only from the task's state, or, on a task with a signed
// report, only from its place on the list. null for none.
const REASONS = { approval: 'approval', question: 'question', 'owner-resolution': 'uncertain' }
function requestOf(t) {
  if (t.request) return { kind: String(t.request.kind), id: String(t.request.id ?? ''), at: String(t.request.createdAt ?? '') }
  const kind = (t.state === 'input-required' ? REASONS[t.reason] : undefined) ?? (t.report?.acceptedAt ? 'question' : undefined)
  return kind ? { kind, id: '', at: '' } : null
}

// rowOf is what the view keeps of one task of GET /v1/tasks. wait is whom it
// waits for by the list, 'unknown' also when nobody could read it. since is
// what its age counts from: its request's own time ('' when nobody knows it),
// else its report or end (updatedAt moves only with the state), else its
// creation.
export function rowOf(t, catalog) {
  const finalizer = (t.members ?? []).find(m => m.finalizer)
  const workspace = t.workspace?.title || t.workspace?.name || String(t.workspace?.path || t.cwd || '').replace(/\/$/, '').split('/').pop() || ''
  const title = cut(t.title || t.brief || t.taskId, 200)
  const moving = t.state === 'working' || t.state === 'submitted'
  const request = requestOf(t)
  return {
    id: String(t.taskId), contextId: String(t.contextId), state: String(t.state), reason: String(t.reason ?? ''), request, wait: String(t.wait ?? ''),
    requestsMore: Number(t.requestsMore) || 0, remote: !!(t.machine || t.confirmedAt), title, who: cut(whoOf(t, finalizer), 80), machine: cut(t.machine, 80),
    harness: String(t.provider || finalizer?.provider || ''), finalizer: !!finalizer && !!t.report, verdict: String(t.report?.verdict ?? ''),
    workspace: workspace === title ? '' : cut(workspace, 200),
    model: cut(shortModel(modelOf(t, catalog)), 80), effort: cut(effortOf(t), 40), profile: String(t.profile || t.provider || ''),
    createdAt: String(t.createdAt ?? ''), since: request ? request.at : String((!moving && (t.report?.createdAt || t.updatedAt)) || t.createdAt || ''),
    report: reportOf(t.report),
  }
}

// The order agents are named in: by the place of their card, a good end
// before a bad one, the newest first within each.
const ENDS = { completed: 0, failed: 1, rejected: 1, canceled: 2 }
function byRank(a, b) {
  return GROUPS.indexOf(cardOf(a).group) - GROUPS.indexOf(cardOf(b).group) || (ENDS[a.state] ?? 0) - (ENDS[b.state] ?? 0) || newestFirst(a, b)
}

// newestFirst orders by createdAt, newest first. A peer's times can have
// a fraction of any length, so each is padded to nine digits first: then
// text order is time order.
function newestFirst(a, b) {
  const x = timeKey(a.createdAt), y = timeKey(b.createdAt)
  return x < y ? 1 : x > y ? -1 : 0
}

function timeKey(at) {
  const m = /^(.*T\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?Z$/.exec(at)
  return m ? `${m[1]}.${(m[2] ?? '').padEnd(9, '0')}Z` : at
}

// agentsOf is one row per agent (context): its most urgent task, with the
// newest breaking ties.
export function agentsOf(rows) {
  const by = new Map()
  for (const t of rows) {
    const old = by.get(t.contextId)
    if (!old || byRank(t, old) < 0) by.set(t.contextId, t)
  }
  return [...by.values()].sort(byRank)
}

// Sub-rows are newest first; the representative still selects by urgency.
export function tasksOf(rows, contextId) {
  return rows.filter(t => t.contextId === contextId).sort(newestFirst)
}

// placeOf shares room rows between the agents in play, the ended ones and the
// selected agent's tasks, with one row for each list that leaves some out. A
// list shows a part from the place the owner paged to, brought back into what
// is there, and the selected one always, in the order of the list. What gives
// way first: agents who do not need the owner, then the ended (four at most,
// one in a low pane), then the owner's; two rows of a list stay, so each is
// reached by paging. sel are the selected places (-1: none), from the paged
// ones; a list of one row shows the selected one beside it. rest is how many
// follow the part and are not drawn.
export function placeOf({ room, live, needs, done, tasks, sel, from, low, most }) {
  // Three rows are shown rather than two and a line for the third.
  const least = total => (total === 3 ? 3 : 2)
  const part = (total, size, at, start) => {
    const from = window => Math.max(0, Math.min(start, total - window))
    let window = Math.min(size, total)
    if (at >= 0 && size > 1 && (at < from(window) || at >= from(window) + window)) window--
    const begin = from(window)
    const end = begin + window
    const places = Array.from({ length: window }, (_, i) => begin + i)
    if (at >= 0 && total > 0 && (at < begin || at >= end)) places.push(at)
    const rest = total - end - Number(at >= end)
    return { places: places.sort((a, b) => a - b), start: begin, end, total, rest, next: rest > 0 ? end : 0, more: places.length < total }
  }
  const size = { live: Math.min(live, most), done: Math.min(done, low ? 1 : 4), task: tasks > 1 ? Math.min(tasks, low ? least(tasks) : 6) : 0 }
  const shared = () => ({
    live: part(live, size.live, sel.live, from.live),
    done: part(done, size.done, sel.done, from.done),
    task: part(size.task && tasks, size.task, sel.task, from.task),
  })
  const rows = p => p.places.length + Number(p.more)
  for (;;) {
    const p = shared()
    const used = rows(p.live) + rows(p.done) + rows(p.task)
    if (used > room) {
      if (size.live > Math.max(least(live), needs + 1)) size.live--
      else if (size.done > 1) size.done--
      else if (size.live > least(live)) size.live--
      else if (size.task > least(tasks)) size.task--
      else return { ...p, used }
      continue
    }
    return { ...p, used }
  }
}

// countsOf counts agents by group. more says that the list goes on past the
// page that was read: a count is then "at least" (`60+`).
export function countsOf(agents, more) {
  const n = { needs: 0, waiting: 0, working: 0, queued: 0, done: 0 }
  for (const a of agents) n[cardOf(a).group]++
  return Object.fromEntries(Object.entries(n).map(([k, v]) => [k, v ? v + (more ? '+' : '') : '']))
}

// TOAST_STATES are the states a task of this session is toasted on reaching.
const TOAST_STATES = ['completed', 'input-required', 'failed']

// toasts is the line for each task whose state changed since before into
// one of TOAST_STATES. before maps task ids to states; null at the first
// read, which toasts nothing.
export function toasts(before, rows) {
  if (!before) return []
  return rows.filter(r => before[r.id] && before[r.id] !== r.state && TOAST_STATES.includes(r.state))
    .map(r => 'Cuejack: ' + [cut(r.who, 40), (r.state === 'input-required' ? cardOf(r) : stateCard(r)).word || 'done', cut(r.title, 80)].join(' · '))
}

// fold adds one transcript entry to the items: streamed text joins the
// message it continues, a tool call keeps one item with its latest status.
// Texts are cut to MAX_ITEM_TEXT (the end kept) and the items to KEEP_ITEMS.
export function fold(items, entry) {
  if (!entry || typeof entry !== 'object') return items
  const prev = items[items.length - 1]
  let out
  switch (entry.kind) {
    case 'message':
    case 'thought': {
      const text = String(entry.text ?? '')
      if (entry.cont && prev && prev.kind === entry.kind) out = [...items.slice(0, -1), { kind: entry.kind, text: last(safe(prev.text + text), MAX_ITEM_TEXT) }]
      else out = [...items, { kind: entry.kind, text: last(safe(text), MAX_ITEM_TEXT) }]
      break
    }
    case 'tool': {
      const t = entry.tool ?? {}
      const id = String(t.id ?? '')
      const at = id ? items.findIndex(i => i.kind === 'tool' && i.id === id) : -1
      if (at >= 0) {
        const old = items[at]
        const next = { kind: 'tool', id, title: t.title ? cut(t.title, 200) : old.title, status: String(t.status || old.status) }
        return [...items.slice(0, at), next, ...items.slice(at + 1)]
      }
      out = [...items, { kind: 'tool', id, title: cut(t.title || t.name || 'tool', 200), status: String(t.status ?? '') }]
      break
    }
    case 'plan':
      out = [...items, { kind: 'plan', items: (entry.plan ?? []).slice(0, 50).map(p => ({ content: cut(p.content, 200), status: String(p.status ?? '') })) }]
      break
    case 'turn':
      out = [...items, { kind: 'line', text: '› ' + cut(entry.text, 200) }]
      break
    case 'report': {
      const r = entry.report ?? {}
      out = [...items, { kind: 'line', text: 'report: ' + cut((r.outcome ?? '') + ' ' + (r.summary ?? entry.text ?? ''), 300) }]
      break
    }
    case 'activity_deleted':
      // The item at the place of a retention cut: its statement, whole.
      out = [...items, { kind: 'deleted', text: cut(entry.text, 400) }]
      break
    case 'permission':
    case 'decision':
    case 'turn_end':
    case 'idle':
    case 'stop':
    case 'note':
      out = [...items, { kind: 'line', text: entry.kind.replace('_', ' ') + (entry.text ? ': ' + cut(entry.text, 200) : '') }]
      break
    default:
      return items
  }
  return out.length > KEEP_ITEMS ? out.slice(-KEEP_ITEMS) : out
}

// feedOf folds a watch page's lines into items (from scratch on a snapshot
// or a reset).
export function feedOf(items, page) {
  const fresh = !!(page?.snapshot || page?.reset)
  const lines = [...(page?.snapshot?.lines ?? []), ...(page?.lines ?? [])]
  return lines.reduce((a, l) => fold(a, l?.entry), fresh ? [] : items)
}

// shape groups the items for drawing: a run of tool calls shows its last
// three and how many more; only the newest thought and the newest plan
// stay; empty messages go.
export function shape(items) {
  const lastPlan = items.map(i => i.kind).lastIndexOf('plan')
  const lastThought = items.map(i => i.kind).lastIndexOf('thought')
  const out = []
  items.forEach((it, i) => {
    const prev = out[out.length - 1]
    if (it.kind === 'tool') {
      if (prev && prev.kind === 'tools') {
        const all = [...prev.shown, it]
        out[out.length - 1] = { kind: 'tools', shown: all.slice(-3), hidden: prev.hidden + Math.max(0, all.length - 3) }
      } else out.push({ kind: 'tools', shown: [it], hidden: 0 })
    } else if (it.kind === 'thought') {
      if (i === lastThought && it.text.trim()) out.push(it)
    } else if (it.kind === 'plan') {
      if (i === lastPlan) out.push(it)
    } else if (it.kind === 'message') {
      if (it.text.trim()) out.push(it)
    } else out.push(it)
  })
  return out
}

// STALE ends a round or a press whose identity is no longer current.
export const STALE = new Error('the session changed; nothing was done')

// identityGate guards the effects of one identity { epoch, sid }.
// now() is the module's identity at this moment ({ epoch,
// sid, ended }), readId() reads the session id (an id change is seen
// there: seen(id) moves the module's epoch).
// - current() compares synchronously: the epoch unchanged, sid still the
//   session served, and not ended.
// - live() reads the id first, then compares.
// - effect(fn) starts fn only if, after live(), current() holds: current()
//   and fn() run in one continuation, so a session end cannot come between
//   them. A started request cannot be recalled; its result is dropped by
//   the next effect.
// - draw(build, empty) is effect for a drawing: the tree of an identity
//   that is no longer current is empty().
export function identityGate({ epoch, sid, now, readId, seen }) {
  const current = () => {
    const n = now()
    return epoch === n.epoch && sid === n.sid && sid !== n.ended
  }
  const live = async () => {
    if (!current()) return false
    seen(await readId())
    return current()
  }
  const effect = async fn => {
    if (!await live()) throw STALE
    if (!current()) throw STALE
    return fn()
  }
  const draw = (build, empty) => effect(build).catch(err => {
    if (err === STALE) return empty()
    throw err
  })
  return { current, live, effect, draw }
}

// OPEN_STATES are the states in which the pane's input messages a task.
export const OPEN_STATES = ['submitted', 'working', 'input-required']

// readOf is what the read of a request says (GET /v1/approvals/{id},
// /v1/questions/{id}): what it asks, whole, and whether it was escalated or
// settled since the list named it.
export function readOf({ kind, id }, a) {
  if ((kind === 'approval' ? a?.approvalId : a?.questionId) !== id) return { id, error: 'the answer is of another request' }
  const field = f => '· ' + (f.title || f.name) + (f.choices?.length ? ': ' + f.choices.map(c => c.title || c.value).join(', ') : '')
  const said = kind === 'approval' ? [a.toolCall?.title || a.toolCall?.kind || 'a tool call', a.toolCall?.detail] : [a.message, a.url, ...(a.fields ?? []).filter((f, _, all) => all.length > 1 || f.choices?.length).map(field)]
  const [text, ...detail] = said.filter(Boolean).map(t => safe(t).trim())
  return { id, text: text ?? '', detail: detail.join('\n'), mode: kind === 'question' ? String(a.mode ?? '') : '', escalated: a.escalated === true, settled: a.state !== 'pending' || !!(a.decision || a.action) }
}

// heed is row with what the newer read of its request says: one that was
// escalated waits for the owner, a settled one for nobody. When that was its
// only one, a task that ended is there for its report alone: null when that is
// signed.
export function heed(row, read) {
  if (!read || read.error || read.id !== row.request?.id) return row
  if (!read.settled) return read.escalated ? { ...row, wait: 'owner' } : row
  if (row.requestsMore || row.state === 'input-required') return { ...row, wait: 'settled', since: '' }
  return row.report?.signed ? null : { ...row, request: null, wait: '', since: row.report?.at || row.createdAt }
}

// placeToAct says where the owner acts on a request: in the menu bar, or in a
// terminal, since Linux has no menu bar. Of a kind that this build does not know,
// no place is named.
const LISTS = { approval: 'approval list', question: 'question list', uncertain: 'task list' }
export function placeToAct({ request, remote, machine }) {
  const at = LISTS[request.kind] ? 'Open it in the Cuejack menu bar, or run cuejack ' + LISTS[request.kind] + '.' : 'Open Cuejack to see it.'
  return remote ? 'On ' + (machine || 'another machine') + ': ' + at : at
}
