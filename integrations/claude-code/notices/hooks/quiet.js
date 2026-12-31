// The quiet turns of the terminal (claude-code-quiet-turns.md): a turn that began with a
// digest and ended with a good no_reply_needed, and nothing else in it for the
// owner, is drawn small once it has ended. All that its rows need is one value
// (`quiet`, one of TURNS places), so they change together or not at all, and a
// restart brings back whole turns. A row finds the place of its turn by its id.
import { atom, memberOf, read, update } from 'claude-code'
import { rowsOf } from './notices.jsx'

export const NO_REPLY = 'mcp__plugin_cuejack_cuejack__no_reply_needed'

// Claude Code keeps at most 256 values of a plugin with a conversation. A
// quiet turn takes the place of one at least TURNS digests older, which is then drawn in full again.
export const TURNS = 200
const QUIET = atom({ plugin: 'cuejack-notices', key: 'quiet' }, null)
const placeOf = n => ({ requestId: String(n % TURNS) })

// BACK changes once when values of this conversation came back. A row whose turn is
// not known reads it: Claude Code draws a resumed history before it gives them back.
const BACK = atom({ plugin: 'cuejack-notices', key: 'back' }, 0)

// numbers has the turn of each row: of the kept turns, and of one that runs or
// is not settled yet: its rows read the place that it would take, so that the
// one write draws them again.
const numbers = new Map() // row id -> the number of its turn
let count = 0 // the number of the next digest's turn
let life = {}
let turn = null // the running turn: { n, row, digest, life, baked, isSmall }, or {} when no digest alone began it
let last = null // the turn that ended last
let returned = null // the values that came back and are not in numbers yet: place -> value

const drop = test => { for (const [id, n] of numbers) if (test(n)) numbers.delete(id) }

// forget is the end of a session: the next one has other rows.
export function forget() {
  numbers.clear()
  count = 0
  life = {}
  turn = last = returned = null
}

// restored takes the value of a place that a restart, a resume or a rewind
// brought back. They come one by one: all of them count at once, a moment later, and
// the rows that were drawn before are drawn again.
const SOON_MS = 30
export function restored($, place, value) {
  if (value) count = Math.max(count, value.n + 1)
  if (returned) return void returned.set(place, value)
  returned = new Map([[place, value]])
  void (async () => {
    const mine = life
    await $.clock.sleep(SOON_MS)
    if (mine !== life) return
    for (const [at, v] of returned) kept(at, v)
    returned = null
    await written($, mine, () => update($, BACK, n => n + 1))
  })().catch(() => {})
}

// written says whether write landed in the session that is mine. Claude Code refuses a
// write while a drawing is dispatched, so it is tried again for 25 s.
const TRIES = 30
async function written($, mine, write) {
  for (let i = 0; i < TRIES && mine === life; i++) {
    if (await write().then(() => true, () => false)) return mine === life
    await $.clock.sleep(Math.min(SOON_MS * 2 ** i, 1000))
  }
  return false
}

// kept makes value the one of its place.
function kept(place, value) {
  drop(n => n % TURNS === place)
  if (!value) return
  for (const id of value.ids) numbers.set(id, value.n)
  count = Math.max(count, value.n + 1)
}

// asked is a prompt's row, right before the turn that begins with it; digest
// is '' for any other prompt. A turn with two prompts is none of ours.
export function asked(row, digest) {
  if (turn?.digest) drop(n => n === turn.n)
  if (turn || !digest) return void (turn = {})
  turn = { n: count++, row, digest, life, baked: null, isSmall: false }
  numbers.set(row, turn.n)
}

// ended is the end of the main turn: the turn when a digest alone began it.
export function ended() {
  last = turn?.digest ? turn : null
  turn = null
  return last
}

// timed is the row of "Baked for". Claude Code writes it at the end of the turn,
// before the next prompt, and does not wait for the hooks of that end: the turn
// can still run for this module. A turn that is small by then takes the row in
// before it is drawn, or, when the write has to wait, soon after.
const HOLD_MS = 300
export async function timed($, row) {
  const t = turn ?? last
  if (!t?.digest) return
  t.baked = row
  numbers.set(row, t.n)
  if (t.isSmall) await Promise.race([withBaked($, t), $.clock.sleep(HOLD_MS)])
}

function withBaked($, t) {
  const add = v => v?.n === t.n && !v.ids.includes(t.baked) ? { ...v, ids: [...v.ids, t.baked] } : v
  return written($, t.life, () => update($, memberOf(QUIET, placeOf(t.n)), add, { lasts: 'transcript' }))
}

// quietEnd reads the rows after the prompt: the ids of all calls and the
// note, or null when the turn holds any text (the agent's or a person's), a
// call has no id, or the last one is not a no_reply_needed that went well.
export function quietEnd(rows) {
  if (!Array.isArray(rows) || rows.length >= 4096) return null
  if (rows.some(r => r.text.trim() && !r.toolResults?.length)) return null
  const calls = rows.flatMap(r => r.toolUses)
  const end = calls.at(-1)
  if (end?.tool !== NO_REPLY || end.isError || end.text === undefined || !calls.every(c => c.tool_use_id)) return null
  return { ids: calls.map(c => c.tool_use_id), note: typeof end.input?.note === 'string' ? end.input.note : '' }
}

// settle makes turn t small when its rows say that it ended quiet, and returns
// what it did for the debug log. view reads the digest anew; opened says
// that the owner has opened a notice of it. What waits for somebody, or could
// (a notice that was not read or is of no known kind), stays in full. Every
// digest's turn comes here at its end, rows null when it was no answer: what it
// noted of its rows goes unless it gets small.
export async function settle($, t, rows, view, opened) {
  const why = await settled($, t, quietEnd(rows), view, opened).catch(() => 'failed')
  if (why && t.life === life) {
    drop(n => n === t.n)
    if (last === t) last = null
  }
  return why || 'small'
}

async function settled($, t, end, view, opened) {
  if (!end) return 'no quiet end'
  const shown = rowsOf(await view(), 0, true)
  if (!shown || shown.missing) return 'digest not read whole'
  if (shown.notices.some(m => !m.known)) return 'a notice is not known'
  if (shown.notices.some(m => m.waits)) return 'a request waits'
  const small = { n: t.n, note: end.note, ids: [t.row, ...end.ids], open: await opened() }
  // One write for all rows that are there: two would be seen one after the other.
  const first = t.baked ? { ...small, ids: [...small.ids, t.baked] } : small
  if (!await written($, t.life, () => update($, memberOf(QUIET, placeOf(t.n)), () => first, { lasts: 'transcript' }))) return 'not written'
  t.isSmall = true
  kept(t.n % TURNS, first)
  if (t.baked && first === small) {
    numbers.set(t.baked, t.n)
    await withBaked($, t)
  }
  return ''
}

// quietOf is the quiet turn of a row with these ids (one, or the calls of a
// group), with toggle, which opens and closes it, or null: draw the row as ever.
export async function quietOf($, e, ids) {
  // On the main screen a changed row is printed again, so nothing changes there.
  if (e.surface !== 'terminal' || e.viewport?.isFullscreen !== true || e.props.isExpanded) return null
  if (turn?.digest) for (const id of ids) if (!numbers.has(id)) numbers.set(id, turn.n)
  const n = numbers.get(ids[0])
  if (n === undefined) {
    await read($, BACK)
    return null
  }
  const value = await read($, memberOf(QUIET, placeOf(n)))
  if (!value || !ids.every(id => value.ids.includes(id))) return null
  return { ...value, toggle: () => update($, memberOf(QUIET, placeOf(n)), v => v && { ...v, open: !v.open }, { lasts: 'transcript' }) }
}
