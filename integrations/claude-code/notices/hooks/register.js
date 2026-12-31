// Cuejack's notice rows for Claude Code (docs/modules/claude-code-notice-rows.md):
// the transcript row of a digest the cuejack plugin submitted is drawn from
// the digest's typed data. Its own plugin cannot draw it: Claude Code skips a
// plugin's ui.render hooks for a prompt that plugin's own code raised, so this second
// plugin holds the drawing. Display only: the stored message is unchanged.
import { agentSocket } from './config.js'
import { atom, memberOf, read, update } from 'claude-code'
import { ASK, askPictures, dropQuestion, probe } from './ask.js'
import { colorsOf } from './look.jsx'
import { UNREAD, digestShape, noReplyLine, noRow, noticeRow, ownerRow, quietRow, rowsOf, withLine } from './notices.jsx'
import { NO_REPLY, asked, ended, forget, quietOf, restored, settle, timed } from './quiet.js'

const BASE = 'http://cuejack'

// digestOf is the digest id the text ends with, or '': the same rule as the
// cuejack plugin's own (its logic.js); the plugins load from separate folders,
// so neither imports the other's files.
export function digestOf(text) {
  const all = [...String(text ?? '').matchAll(/\(digest (dgt_[0-9a-f]+)\)/g)]
  return all.length ? all[all.length - 1][1] : ''
}

// fileBlock is the list of files that Cuejack puts at the very end of an owner
// input (task.FileLines): paths of the files folder, each with its size. Only
// the count on the marker line says that the list is Cuejack's: the owner can
// paste the same words. tests/fixtures/input-files.js pins the form for Go too.
const fileBlock = /(?:^|\n\n)Files \(read-only, kept until \d{4}-\d\d-\d\d\):((?:\n- \/[^\n]*\/files\/in\/[0-9a-f]{64}\/[^/\n]+ \(\d+(?:\.\d)? (?:bytes|KB|MB)\))+)$/

// ownerInputOf is an owner input's device ('' for this Mac), its text
// without the marker line, the phone's note and the file block, and its files
// (`name · size`; none unless the block has as many as the marker line says),
// or null: the rule of harness.OwnerInputIn, both forms.
export function ownerInputOf(text) {
  const old = /^\[From the user(?: on device ("(?:[^"\\]|\\.)*"))?, through Cuejack(?: · inp_[0-9a-f]{32})?\]\n\n/.exec(text)
  const m = old ?? /^\[From the user(?:, ([^[\]·\n]+?))?(?: · (\d+) files?)?(?: · [0-9a-f]{8})?\]\n(?:\[The user's phone shows ```mermaid blocks as diagrams\.\]\n)?\n/.exec(text)
  if (!m) return null
  let device = m[1] ?? ''
  if (old && device) try { device = JSON.parse(device) } catch {} // Go's quoting: the same for a usual name
  const own = text.slice(m[0].length)
  const count = old ? 0 : Number(m[2] ?? 0)
  const block = count ? fileBlock.exec(own) : null
  const lines = block?.[1].slice(1).split('\n') ?? []
  if (!block || lines.length !== count) return { device, text: own, files: [] }
  const files = lines.map(l => l.replace(/^[^\n]*\/([^/]+) \(([^(]+)\)$/, '$1 · $2'))
  return { device, text: own.slice(0, block.index), files }
}

const PICTURES = atom({ plugin: 'cuejack-notices', key: 'pictures' }, false)
// One value per digest id: a click draws one row again.
const OPEN = atom({ plugin: 'cuejack-notices', key: 'open' }, [])
// The live list: the followed digests, { id, owner }. Only those whose owner
// is true are gold.
const LIVE = atom({ plugin: 'cuejack-notices', key: 'live' }, [])

export function register(on) {
  // A digest's transcript row: notice rows from the digest's typed data.
  // The text only names the digest; anything unread draws the engine's row.
  on('ui.render', { component: 'UserMessage' }, async ($, e, next) => {
    const { text, origin, isExpanded, onScreen } = e.props
    if (origin?.kind !== 'plugin' || origin.name !== 'cuejack') return next(e)
    // The owner's message: the engine's own row without the marker line,
    // under the device it came from, its files in one line below.
    const own = ownerInputOf(String(text ?? ''))
    if (own) {
      const files = own.files.length > 0
      const row = own.text || !files ? await next({ ...e, props: { ...e.props, text: own.text } }) : null
      if (!own.device && !files) return row
      return ownerRow($.ui.resolve(e), own, row, e.surface === 'terminal' ? e.viewport?.columns : undefined, files && isExpanded ? text : undefined)
    }
    const id = digestOf(text)
    if (!id) return next(e)
    // Each drawing says in the debug log what it drew and how long it took;
    // the log waits for nothing the answer needs.
    const began = $.clock.now()
    began.catch(() => {})
    const said = what => void Promise.all([began, $.clock.now()]).then(([a, b]) =>
      $.ui.log('cuejack-notices: row ' + id + ': ' + what + ' in ' + (b - a) + ' ms', { to: 'debug' })).catch(() => {})
    const engine = why => {
      said("the engine's row (" + why + ')')
      return next(e)
    }
    // The session the drawing is for: the read names its key, and the tree
    // is returned only while it is still that session.
    const mine = lifeOf(await $.session.id())
    const view = digests.get(id) ?? await digestView($, mine, id)
    const quiet = await quietOf($, e, [e.requestId])
    const small = quiet && !quiet.open
    if (!view && !small) return engine('not read')
    const live = await read($, LIVE)
    const rows = rowsOf(view, await $.clock.now(), live.some(f => f.id === id && f.owner)) ?? (small ? UNREAD : null)
    if (!rows) return engine('no item')
    const c = colorsOf((await $.config.list().catch(() => [])).find(r => r.key === 'theme')?.value)
    const E = $.ui.resolve(e)
    const terminal = e.surface === 'terminal'
    const pictures = terminal && await read($, PICTURES)
    const open = await read($, memberOf(OPEN, { requestId: id }))
    if (lifeOf(await $.session.id()) !== mine) return engine('stale')
    // A row drawn outside the screen is not mounted, so it cannot be asked.
    if (terminal && !pictures && onScreen !== null) askPictures({
      sleep: ms => $.clock.sleep(ms),
      ask: () => $.ui.blit({ requestId: e.requestId, key: ASK, source: probe }),
      current: async () => lifeOf(await $.session.id()) === mine,
      yes: () => update($, PICTURES, () => true),
    })
    const form = !terminal ? 'mark' : pictures ? 'picture' : 'tile'
    said((small ? 'a quiet turn, ' : 'notice rows, ') + form)
    const d = { form, columns: terminal ? e.viewport?.columns : undefined, open, ask: terminal && !pictures, raw: isExpanded ? text : undefined }
    if (small) return quietRow(E, rows, quiet.note, c, { ...d, onOpen: quiet.toggle })
    return noticeRow(E, rows, c, {
      ...d, onOpen: quiet ? quiet.toggle : terminal ? at => update($, memberOf(OPEN, { requestId: id }), list => list.includes(at) ? list.filter(x => x !== at) : [...list, at]) : undefined,
    })
  })

  // no_reply_needed: one dim line with its note. Claude Code folds the call
  // into a group ("Called cuejack"); a group that holds more keeps its line,
  // and ctrl+o shows every call.
  on('ui.render', { component: 'ToolGroup' }, async ($, e, next) => {
    const { calls, isExpanded, isCallsOnly } = e.props
    if (await isHidden($, e, calls.map(c => c.tool_use_id))) return noRow($.ui.resolve(e))
    const own = calls.filter(c => c.tool === NO_REPLY && !c.isRunning && !c.isErrored && !c.isInterrupted)
    if (isExpanded || !own.length) return next(e)
    const line = noReplyLine($.ui.resolve(e), own[own.length - 1].input?.note)
    return isCallsOnly && own.length === calls.length ? line : withLine($.ui.resolve(e), await next(e), line)
  }).catch(($, e, next) => next(e))

  // The other rows of a quiet turn: calls that stand alone, and "Baked for". A
  // line that says what still runs in the background stays.
  for (const component of ['ToolUse', 'ToolResult', 'TurnDuration']) {
    on('ui.render', { component }, async ($, e, next) => !e.props.waitingFor && await isHidden($, e, [e.requestId]) ? noRow($.ui.resolve(e)) : next(e)).catch(($, e, next) => next(e))
  }

  on('session.append', async ($, e, next) => {
    if (e.agentId === undefined) {
      if (e.door === 'prompt') asked(e.uuid, e.origin.kind === 'plugin' && e.origin.name === 'cuejack' ? digestOf(e.message.content.map(b => b.text ?? '').join('\n')) : '')
      else if (e.message.name === 'turn_duration') await timed($, e.uuid)
    }
    return next(e)
  }).catch(($, e, next) => next(e))

  // The rows are read before the next turn can add its own; the rest waits for
  // nothing that Claude Code waits for.
  on('turn.complete', async ($, e, next) => {
    const t = e.agentId === undefined ? ended() : null
    if (t) {
      const rows = e.reason === 'answer' ? await $.session.messages({ after: t.row }).catch(() => null) : null
      void settle($, t, rows, async () => digestView($, lifeOf(await $.session.id()), t.digest), async () => (await read($, memberOf(OPEN, { requestId: t.digest }))).length > 0)
        .then(did => $.ui.log('cuejack-notices: turn of ' + t.digest + ': ' + did, { to: 'debug' })).catch(() => {})
    }
    return next(e)
  }).catch(($, e, next) => next(e))

  // A restart, --resume or a rewind brings the quiet turns back.
  on('state.set', { plugin: 'cuejack-notices', key: 'quiet' }, async ($, e, next) => {
    const r = await next(e)
    if (next.origin.plugin === 'engine') restored($, Number(e.id), e.value)
    return r
  })

  on('session.start', ($, e, next) => {
    void write($)
    void reread($)
    return next(e)
  })

  // The process may go on under another session, or under this one again.
  on('session.end', ($, e, next) => {
    begin(null)
    forget()
    return next(e)
  })
}

// isHidden says that a row belongs to a quiet turn that is small.
const isHidden = async ($, e, ids) => await quietOf($, e, ids).then(q => q !== null && !q.open)

// life is the session as this module knows it, one object from its first
// drawing to its end: what began in one life is worth nothing in the next,
// also when that has the same session id.
let life = { sid: null }
function lifeOf(sid) {
  if (life.sid !== sid) begin(sid)
  return life
}

function begin(sid) {
  life = { sid }
  digests.clear()
  digestReads.clear()
  followed.clear()
  dropQuestion()
  tell()
  // The reads that waited end at once: they ask for nobody.
  for (const start of digestWaiting.splice(0)) start()
}

// followed are the at most FOLLOWED newest digests whose last answer had a
// request that waits, for whomever; owner says that one waits for the owner,
// false while the newest read failed or came too late.
const FOLLOWED = 8
const followed = new Map() // digest id -> { made, owner }
let wake = () => {}

function follow(id, view) {
  const before = followed.get(id)?.owner
  const waits = view.items.map(i => i.request?.wait).filter(Boolean)
  followed.delete(id)
  if (waits.length) followed.set(id, { made: String(view.createdAt), owner: waits.includes('owner') })
  if (followed.size > FOLLOWED) followed.delete([...followed].reduce((a, b) => b[1].made < a[1].made ? b : a)[0])
  if (followed.get(id)?.owner === before) return
  tell()
  wake()
}

// write keeps the live list as followed has it. Like reread it runs from
// session.start on: the engine ends the calls of a drawing it replaces, not
// those of a hook that returned. It refuses a write while a drawing is
// dispatched, so a write comes a moment after its cause, and again while it
// is refused. Each write draws the rows again; an empty list over an empty one
// is none.
const SOON_MS = 30
let tell = () => {}
let writing = false
async function write($) {
  if (writing) return
  writing = true
  try {
    for (let ms = SOON_MS; ;) {
      const told = new Promise(resolve => { tell = resolve })
      await $.clock.sleep(ms)
      const list = () => [...followed].map(([id, f]) => ({ id, owner: f.owner }))
      const ok = !list().length && !(await read($, LIVE)).length || await update($, LIVE, list).then(() => true, () => false)
      ms = ok ? SOON_MS : Math.min(ms * 2, ROUND_MS)
      if (ok) await told
    }
  } catch {
    writing = false // this copy of the module is gone
  }
}

// reread asks for the followed digests every ROUND_MS, and waits without a
// timer while there is none. Each round writes the whole list anew: a digest
// with no answer within ANSWER_MS is the owner's no more.
const ROUND_MS = 10_000
const ANSWER_MS = 5000
let rereading = false
async function reread($) {
  if (rereading) return
  rereading = true
  try {
    for (;;) {
      if (followed.size === 0) await new Promise(resolve => { wake = resolve })
      await $.clock.sleep(ROUND_MS)
      const mine = life
      const late = $.clock.sleep(ANSWER_MS).then(() => null)
      const ids = [...followed.keys()]
      const views = await Promise.all(ids.map(id => Promise.race([digestView($, mine, id), late])))
      if (life !== mine) continue
      ids.forEach((id, i) => { if (!views[i] && followed.has(id)) followed.get(id).owner = false })
      tell()
    }
  } catch (err) {
    $.ui.log('cuejack-notices: rereading ended: ' + String(err?.message ?? err).slice(0, 200), { to: 'debug' })
  } finally {
    rereading = false
  }
}

// digestView asks the daemon for digest id and answers its view, or null when
// there is none (daemon down, unknown digest, another role's, an answer of
// the wrong shape, a life that ended). The daemon resolves the role the
// session serves.
//
// All reads go this way, one at a time for each digest, so answers come in
// the order they were asked in: a drawing or a reread joins the one in
// flight or waiting. A read ends with the drawing that started it when the
// engine drops that drawing for a newer one, so a drawing that joined a
// failed read reads once itself. A read is bounded in time, and at most
// DIGEST_READS run at once: a read past them waits for one to settle, oldest
// first, at most DIGEST_WAITING of them (another drawing draws the engine's
// row). A resumed history draws all its rows at once, and the engine draws a
// row once, so a row that drew the engine's row only for the bound would
// keep it. At most DIGESTS views are kept, the oldest dropped first; a drawing
// reads none again that is kept.
const DIGESTS = 64
const DIGEST_READS = 16
const DIGEST_READ_MS = 2000
// Seven waves of reads that time out take 14 s, within the 30 s the
// engine gives a render hook's calls.
const DIGEST_WAITING = 96
const digests = new Map() // digest id -> its newest view, of this life
const digestReads = new Map() // digest id -> its read in flight or waiting: the view or null
const digestWaiting = [] // the starts of the reads that wait, oldest first
let digestRunning = 0

async function digestView($, mine, id, joined = false) {
  if (life !== mine) return null
  let reading = digestReads.get(id)
  const own = !reading
  if (own) {
    if (digestRunning >= DIGEST_READS && digestWaiting.length >= DIGEST_WAITING) return null
    reading = new Promise(resolve => {
      const start = () => {
        digestRunning++
        resolve(readDigest($, mine, id).finally(() => {
          digestRunning--
          if (digestReads.get(id) === reading) digestReads.delete(id)
          digestWaiting.shift()?.()
        }))
      }
      if (digestRunning < DIGEST_READS) start()
      else digestWaiting.push(start)
    })
    digestReads.set(id, reading)
  }
  const view = await reading
  if (life !== mine) return null
  return view || own || joined ? view : digestView($, mine, id, true)
}

// readDigest keeps the answer. 403, 404 and 410 say the session has no such
// digest: what was kept goes. Any other failure leaves the last view, which
// the row then draws without gold.
async function readDigest($, mine, id) {
  if (life !== mine) return null
  const who = 'claude:' + mine.sid
  let why = '' // what the debug log says of a read that failed
  let gone = false
  let view = null
  let sid = null
  try {
    const res = await $.http.fetch(BASE + '/v1/digests/' + encodeURIComponent(id) + '?originator=' + encodeURIComponent(who), {
      method: 'GET', socketPath: agentSocket, timeoutMs: DIGEST_READ_MS,
    })
    why = 'HTTP ' + res.status
    gone = res.status === 403 || res.status === 404 || res.status === 410
    if (res.ok) {
      view = JSON.parse(res.text)
      if (!digestShape(view, id)) [view, why] = [null, 'an answer of the wrong shape']
    }
    sid = await $.session.id()
  } catch (err) {
    why = String(err?.message ?? err).slice(0, 200)
    view = null
  }
  // Nothing awaits from here to the commit.
  if (life !== mine) return null
  if (view && sid === mine.sid) {
    digests.delete(id)
    digests.set(id, view)
    while (digests.size > DIGESTS) digests.delete(digests.keys().next().value)
    follow(id, view)
    return view
  }
  $.ui.log('cuejack-notices: digest ' + id + ' as ' + who + ': read failed: ' + why, { to: 'debug' })
  if (gone) {
    digests.delete(id)
    followed.delete(id)
  }
  return null
}
