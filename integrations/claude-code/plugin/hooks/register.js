// Cuejack's Claude Code Mod: the whole Claude originator driver
// (docs/modules/claude-code.md).
//
// In a session that is not a Cuejack executor it:
// - registers the session id with the daemon's agent socket at load and when
//   the id changes (/clear), and releases the ending id in session.end;
// - long-polls notices, previews them in a running main turn at a safe
//   point (a local tool runs, no response streams), and delivers
//   the full digest as its own plugin turn at idle. Previews never ack.
//   The session identity check and API invocation share one continuation;
// - for an owner input (the owner's message from Cuejack, docs/modules/
//   inputs.md): at idle, submits it once as the user's own prompt and
//   reports whether Claude Code took it;
// - for a steer or interrupt message (a poll's control, bound to a turn id):
//   only while that turn is the main loop's running turn, appends the text
//   into it at a safe point ($.session.append) or ends it ($.turn.abort),
//   reporting the interrupt's outcome under its waiter; otherwise it
//   reports the message stale, and the daemon queues it;
// - for an owner stop (a poll's stop, bound to a turn id): ends that turn
//   ($.turn.abort) only while it is the main loop's running turn, and
//   reports the outcome under its waiter;
// - for the agent roster: reports its cwd and surface at registration, keeps
//   a small ring of the main loop's turn in memory (prompt, the last tool
//   calls with their results, the answer) from turn.start, tool.call and
//   turn.complete, never from the streaming events, and reports it under
//   its waiter at each turn's start and end, when the daemon asks, and with
//   the session's name when that changes: its custom title (/rename), else
//   the title Claude Code writes into the transcript, read from the
//   transcript's last 256 KiB after each turn, at a prompt and at start;
// - for the usage table: reports session.measure's rate-limit windows under
//   its waiter with the configuration directory integrate installed into, at
//   most once a minute unless a window's status changed;
// - tells the daemon which session makes each Cuejack MCP tool call;
// - allows the plugin's own MCP tools that integrate pre-approved where the
//   engine would only ask, leaving every other verdict as it is;
// - ends a turn that its own digest started once the model called
//   no_reply_needed alone in it: a silent model is else asked by Claude Code
//   to write. Not in a turn that the user wrote into;
// - in a fork (/bg or a branch), offers the tasks of sessions that are gone
//   for the model to claim, for a bounded window.
// It does not draw the transcript row of a digest it submitted: Claude Code
// skips a plugin's ui.render hooks for its own prompt, so the companion
// plugin cuejack-notices draws it (docs/modules/claude-code-notice-rows.md).
// It draws the view of the tasks this session delegated
// (docs/modules/claude-code-view.md): a band above the prompt naming its
// agents, and the /cuejack-ui pane with a task's open request, its report or
// transcript, and an input that messages it. It answers no request.
// With CUEJACK_ROLE=executor (set by Cuejack's executor host) it does only
// one thing: it refuses the plugin's originator tools, unless the owner
// allows nested delegation, so a worker's nested delegate fails at once
// instead of asking the orchestrator for permission.

import { atom, read, update } from 'claude-code'

// config.js is written with this code by the same integrate,
// so each of its members is there.
import { agentSocket, preapproved, originatorTools, configDir, usageHook } from './config.js'
import { ASK, askPictures, dropQuestion, probe } from './ask.js'
import { colorsOf } from './look.jsx'
import { band, pane } from './draw.jsx'
import {
  HEADLESS_PACE_MS, HEARTBEAT_MS, NOTICE_WINDOW_MS, OFFER_WINDOW_MS, SETTLE_MS, WAIT_SECONDS, notePreviewed, previewMarks, previewOf,
  backoff, failureStatus, httpFailure, digestOf, endTurn, fitReport, isCuejackTool, nested, offerText, originatorOf, pluginTool, preapprove, rebuildTurn, refs, split,
  TAIL_BYTES, continuedOf, nameOf, registration, startTurn, statusOnly, step, surfaceOf, titleOf, titlesOf,
  USAGE_EVERY_MS, usageWait, usageWanted, usageWindows,
  CALL_ALONE, NO_REPLY, asked, besideOthers, isStop, mainLoop, maybeUser, promptRow, quietEnd, stepOf, turnBegan, turnEnded, userWrote, waitLine, compactItem, noteStep, openTurn, stepStarted, turnItem, turnKey,
} from './logic.js'
import {
  STALE, WATCH_LINES, agentsOf, catalogOf, countsOf, cut, feedOf, heed, identityGate, markOf, readOf, rowOf, shape, toasts,
} from './view.js'

const BASE = 'http://cuejack'
const WAITER = crypto.randomUUID() // this load; the newest load of a session's waiter wins
let endedId = null // the id session.end last ended; wait for the next one
let fork = null // { id, until }: the session forked at start, offered tasks until `until`
let mainTurn = null
// main is what the quiet end knows of the main loop, one object per session
// epoch, so what a call held across a session's end is never the new one's.
let main = mainLoop()
// ownInputs holds claimed user prompts: { sid, epoch, id, text }.
// They wait for idle of that session. Controls can pass older queue input.
// A reload loses them; the ledger keeps those inputs unknown.
let ownInputs = []
const INPUT_WAIT_MS = 500 // how often the loop looks for idle while an input waits
const AWAY_WAIT_MS = 2000 // how often a session that continued elsewhere looks at its transcript again
const ABORT_RETRY_MS = 2000 // the pause before a peer interrupt whose abort outcome is unknown is tried again
const YIELD_WAIT_MS = 5000 // how often a load that yielded to a newer load polls again
let previewState = null // { turnId, seen: Set (at most 20), more }: this turn only
// previewed: the notices a preview appended, id -> { sid, at },
// which polls give the daemon for its note; cleared at
// session.end.
const previewed = new Map()
const running = new Set() // turns and compactions that started and have not completed
// The main loop's model requests that stream and its local tools that run,
// one { turnId, epoch } mark each, bound to its main turn and session, and
// cleared at that turn's end or the session's in case one never settles: a
// row appended while a response streams splits the assistant message.
const streaming = new Set()
const tools = new Set()
// shownIn maps a submitted digest to the turn that showed it (its prompt
// ends with the digest id): the turn a peer task's attempt is bound to.
// Each entry { turnId, epoch, sid } keeps the session identity the host
// reported at that turn's start: the epoch and the session id it read.
// Read it only through receipt.
const shownIn = new Map()
// receipt is the turn that showed digest in session sid during epoch taken
// (the identity a caller captured), or null. A receipt of another session
// or epoch is never returned; one of this identity stays valid after a
// later end.
function receipt(digest, sid, taken) {
  const r = shownIn.get(digest)
  return r && r.sid === sid && r.epoch === taken ? r.turnId : null
}
// startedTurns are the turns this load saw start: of those, and only those,
// it knows whether they still run (running).
const startedTurns = new Set()
// turnsSeen: this load saw a main turn start or end. Until then it does not
// know which turn runs: an earlier load may have seen it start.
let turnsSeen = false
const STEP_WAIT_MS = 3000 // how long no_reply_needed waits for the end of its reply
// Claude Code can take no prompt of this plugin (a drop). holdoff, or null, is the
// time without a try: { until }, set by the main loop, after which one try goes
// whatever this load believes. stopped is only what the row and the terminal say: a
// person's Stop holds. A sign of input ends both and counts in typed, so
// the drop of an earlier submit sets nothing after it.
let holdoff = null
let stopped = false
let typed = 0
let refused = 0 // the notices that wait for that input, as the last poll counted
let heldBy = '' // why the daemon hands nothing over, as the last poll said
let statusLine = ''
let unsent = false // the newest activity report did not reach the daemon
const PAUSE_WAIT_SECONDS = 5 // the longest poll in a pause, and so the wait after a sign that ends it
const PAUSE_MS = 60_000
const STOPPED = 'Not sent: this session was stopped by hand. Claude Code takes words from elsewhere only after someone types in its window.'
const TURN_WAIT_MS = 2000 // how long an ack waits for the turn that shows its digest
let surface = 'cli' // where the session draws, for the roster
let turn = null // the activity ring: the main loop's current or last turn
let title = null // the session's custom title (/rename); null until renamed
// The user gave the title to this session (claude --name, or /rename here).
// Another title, as one kept by /clear, is reported only beside a turn.
let named = false
let autoTitle = null // the title Claude Code wrote into the transcript; null until read
let transcriptPath = null // the session's transcript, from the classic hook inputs
let readSize = -1 // the transcript's size when its titles were last read
let reading = null // the titles read in flight
let readMtime = null // and its mtime: a same-size rewrite is read again
// Role binding. served is the role this load's session
// serves, from its registration: { sid, role }; every later request names
// that role. away is the session whose own transcript ends with its
// continuation in another session: { sid, to, settled }.
let served = null
let away = null
const transcripts = new Map() // bounded tail cache of this session's transcript
// What this load knows of the session: 'idle' after a session start or a
// main-loop turn's end, 'working' from a turn's start to its end, and
// undefined until it saw one of them (after a reload): the daemon then
// reports the session unverifiable.
let state
let driverStarted = false // one runner for this Mod load
// No person at the prompt (`-p`, stream-json, the SDK): its host ends the
// process only after every fetch in flight returns, so it never long-polls.
let headless = false
let sessionCwd
let registeredId = null // the session id this load's waiter registered
let epoch = 0 // counts session ends; a report taken before one belongs to the ended session
// The yield: { sid, epoch, seq } of the waiter request that was refused
// with a conflict (a newer load's waiter, or an ack's changed route), seq
// being its dispatch sequence. Only waiterFetch sets it, only the runner
// clears it (clearYield), and it counts only for that same session id and
// epoch: a new epoch (a same-id resume, a /clear) registers as usual.
let yielded = null
let dispatched = 0 // the dispatch sequence of waiter requests, taken when each is sent
let registrations = 0 // the generation of this load's successful registrations; the current one is the newest
// heldIn is { sid, epoch } of this load's newest registration that
// succeeded or got no answer (it may have committed): the session this load
// holds, held or may hold. Only a request sent while it names the request's
// session id and epoch can meet another load's waiter (waiterFetch), and
// a registration of that id and epoch is a reclaim.
let heldIn = null
let reportSeq = 0 // the newest report taken
let inertRead
// Usage reports: the newest measurement not yet sent (one slot:
// a newer one replaces it), the last report that went out ({ windows, at },
// at its send's start), the earliest time after a failed send, whether the
// one sender runs, and how to wake it from a wait.
let usagePending = null
let usageSent = null
let usageRetryAt = 0
let usageSending = false
let usageWake = null
let usageStopped = false // a newer load serves the session; cleared when this load registers again
// Token usage items: the turns this load saw start (their session and
// per-model sums), the harness version (read once), and the count that makes
// each compaction's id. The Mod sends nothing and keeps nothing to send: each
// item goes to the hook command as it is observed.
const openTurns = new Map()
let harnessVersion = null
let compactions = 0

// The view's state, held by the host for the session ($.state), so a
// redraw reads it and a reload keeps it: the open tasks of this session
// (rows, newest read; failed: the last read did not answer; more: the list
// goes on past them; asked: what the selected task's open request asks) with
// the last error, the selected task and its transcript items.
const NOTHING = { rows: [], asked: null, note: '', sid: '', failed: false, more: false, now: 0 }
// now is the time the band and the pane count ages to: one value for both,
// moved forward by each read of the list and of the transcript; a new
// session starts it again.
const viewState = atom({ plugin: 'cuejack', key: 'view' }, NOTHING)
const picturesState = atom({ plugin: 'cuejack', key: 'pictures' }, false)
const selectedTask = atom({ plugin: 'cuejack', key: 'selected' }, null)
// Retain the context even when its last open task vanishes.
const selectionOf = task => task ? { id: task.id, contextId: task.contextId, activity: false } : null
const feedState = atom({ plugin: 'cuejack', key: 'feed' }, null)
// Where the part of a list that is shown starts: the agents in play, the ones
// to sign, and the selected agent's tasks.
const FIRST = { live: 0, done: 0, task: 0 }
const pageState = atom({ plugin: 'cuejack', key: 'page' }, FIRST)
const PANE = 'cuejack'
const CATALOG_MS = 10 * 60_000 // how long the providers' model names are kept
// A transcript read waits at most this long: a new selection waits for the
// read in flight (it cannot be aborted), so it is shorter than the list's.
const WATCH_WAIT_SECONDS = 5
// The list waits at most this long for what the selected task's request asks.
const REQUEST_MS = 2000
let viewWake = null // ends the task list's wait: a read is due now
let watchWake = null // ends the transcript's wait: the pane opened or closed, or another task was selected
let viewStarted = false
// The view's session identity. viewSid is the session the
// view serves; viewEpoch counts the sessions it served: a session end
// (/clear) moves it, and so does a new session id, once, the first time
// anything sees it. A loop round, and a drawing with its presses, each take
// an identity once (bind) and act only through what bind returns.
let viewEpoch = 0
let viewSid = null
let clearedEpoch = 0 // the epoch whose start emptied the view

// seen moves the epoch when sid is not the session the view serves. It
// writes no state (a drawing may call it); the list loop empties the view.
function seen(sid) {
  if (sid === viewSid) return
  viewSid = sid
  viewEpoch++
  viewWake?.()
  watchWake?.()
}

// clearView empties the view for a new session: rows, selection,
// transcript and pages. It is the one write outside bind: a
// reset, from a session end, an epoch's first round, or a write a session
// end overtook.
async function clearView($) {
  await update($, viewState, () => NOTHING)
  await update($, selectedTask, () => null)
  await update($, feedState, () => null)
  await update($, pageState, () => FIRST)
}

// bind takes the session identity { sid, epoch } once and returns io, the
// only way a round or a press reaches the daemon or the view. Every effect
// checks, at the moment it starts, that the identity is still current (the
// epoch unchanged, the session id still sid and not ended) and is dropped
// with STALE otherwise: each request (get, post, which also writes the
// originator), each state write (view, note, select, feed,
// page) and each toast. A state write that a session end overtook empties
// the view again. The rest of io only reads.
async function bind($) {
  const sid = await $.session.id()
  seen(sid)
  const epoch = viewEpoch
  // The gate compares with the module's identity synchronously, right
  // before each effect (identityGate in view.js).
  const { current, live, effect, draw } = identityGate({
    epoch, sid, seen, now: () => ({ epoch: viewEpoch, sid: viewSid, ended: endedId }), readId: () => $.session.id(),
  })
  const write = async change => {
    await effect(change)
    if (current()) return
    await clearView($)
    throw STALE
  }
  return {
    sid, epoch, originator: roleOf(sid), live, draw,
    get: (path, timeoutMs) => effect(() => get($, path, timeoutMs)),
    post: (path, body) => effect(() => post($, path, { ...body, originator: roleOf(sid) })),
    toast: text => effect(() => $.ui.toast(text)),
    view: fn => write(() => update($, viewState, fn)),
    note: text => write(() => update($, viewState, v => ({ ...v, note: text }))),
    select: fn => write(() => update($, selectedTask, fn)),
    feed: fn => write(() => update($, feedState, fn)),
    page: fn => write(() => update($, pageState, fn)),
    selection: () => read($, selectedTask),
    selectedNow: async () => (await read($, selectedTask))?.id ?? null,
    paneOpen: async () => (await $.ui.panes()).some(p => p.id === PANE),
    now: () => $.clock.now(),
  }
}

function openPane($) {
  const opened = $.ui.open({ id: PANE, title: 'Cuejack', focus: true, closeOnEscape: true, columns: 72 })
  return opened.then(r => {
    watchWake?.()
    return r
  })
}

// roleOf is the originator session sid's requests name: the role its
// registration answered, else its own key before one.
function roleOf(sid) {
  return served?.sid === sid ? served.role : originatorOf(sid)
}

// inert reports whether this process is a Cuejack executor session.
function inert($) {
  inertRead ??= $.env.get('CUEJACK_ROLE').then(v => v === 'executor').catch(err => { inertRead = undefined; throw err })
  return inertRead
}

// look is what a drawing of either component needs besides the rows: the
// palette, the card mark and the form of its cards. The first drawings of a
// terminal also ask it whether it paints pictures (ask.js); a terminal that
// never says yes is asked by ASK_DRAWINGS of them.
const ASK_DRAWINGS = 6
let askedBy = 0
async function look($, e, io, rows, fresh) {
  const theme = (await $.config.list().catch(() => [])).find(r => r.key === 'theme')?.value
  const terminal = e.surface === 'terminal'
  const painted = terminal && await read($, picturesState)
  if (terminal && !painted && !e.props.isCollapsed && askedBy < ASK_DRAWINGS) {
    askedBy++
    askPictures({
      sleep: ms => $.clock.sleep(ms),
      ask: () => $.ui.blit({ requestId: e.requestId, key: ASK, source: probe }),
      current: io.live,
      yes: () => update($, picturesState, () => true),
    })
  }
  return { c: colorsOf(theme), mark: markOf(rows, theme, fresh), imageRoot: $.plugin.root + '/assets', surface: e.surface,
    form: !terminal ? 'mark' : painted ? 'picture' : 'tile', ask: terminal && !painted }
}

export function register(on) {
  // Config exposes the session's theme name, not per-surface colours.
  on('config.set', { key: 'theme' }, async ($, e, next) => {
    const result = await next(e)
    if (result.deny === undefined && !await inert($)) $.ui.invalidate('ui.render')
    return result
  })

  on('session.start', async ($, e, next) => {
    const starting = epoch
    const started = await next(e) // the host has established the resumed identity
    if (starting !== epoch) return started // session.end overtook this start
    surface = surfaceOf(e.surface)
    headless = e.isInteractive === false
    sessionCwd = e.cwd
    endedId = null // a same-id resume can follow session.end in this load
    if (!driverStarted) {
      driverStarted = true
      run($).catch(err => { $.ui.status(failureStatus(err)) })
    }
    // Optional UI setup never delays identity, registration or polling.
    void startView($).catch(() => {})
    return started
  })

  on('command.run', { command: 'cuejack-ui' }, async $ => {
    // An open pane can wait undrawn: say so and why.
    const opened = await openPane($)
    if (opened?.isPlaced !== false) return { text: 'Cuejack pane opened.' }
    return { text: 'The Cuejack pane is open but not shown. ' +
      (opened.reason?.trim() || 'If the window is narrow, widen it.') }
  })

  // A closed pane stops the transcript's reads.
  on('ui.close', ($, e, next) => {
    if (e.id === PANE) watchWake?.()
    return next(e)
  })

  // The band: nothing without open tasks, during a survey or
  // in an executor session.
  on('ui.render', { component: 'AbovePrompt' }, async ($, e, next) => {
    if (await inert($)) return next(e)
    // A drawing shows only its own session's rows: the identity
    // is taken before the state is read and checked again before the tree
    // is returned.
    const io = await bind($)
    const view = await read($, viewState)
    const rows = view.sid === io.sid ? view.rows : []
    if (rows.length === 0 || e.props.hasSurvey) return next(e)
    const agents = agentsOf(rows)
    const drawn = await look($, e, io, rows, !view.failed)
    return io.draw(() => band($.ui.resolve(e), {
      ...drawn, agents, counts: countsOf(agents, view.more), more: view.more, fresh: !view.failed, now: view.now, columns: e.props.bodyColumns ?? 80, maxRows: e.props.maxRows ?? 2,
      onOpen: async agent => {
        if (agent) await io.select(() => selectionOf(agent)).catch(() => {})
        viewWake?.()
        await openPane($)
      },
    }), () => next(e))
  })

  // The pane, sized to its body, never the terminal.
  on('ui.render', { component: 'Pane', requestId: PANE }, async ($, e, next) => {
    if (await inert($)) return next(e)
    // The drawing's identity, taken before the state is read: the tree
    // shows only that session's rows, and its presses act only through io.
    const io = await bind($)
    const view = await read($, viewState)
    const rows = view.sid === io.sid ? view.rows : []
    const note = view.note
    const selection = await read($, selectedTask)
    const selected = selection?.id ?? null
    const feed = await read($, feedState)
    const page = await read($, pageState)
    const task = rows.find(t => t.id === selected)
    // act runs a press's work, then its note and toast, all through io: a
    // press of an ended session sends nothing and shows nothing.
    const act = async (what, work) => {
      try {
        await work()
        await io.note('')
        await io.toast('cuejack: ' + what)
      } catch (err) {
        if (err !== STALE) await io.note('cuejack: ' + cut(String(err?.message ?? err), 160)).catch(() => {})
      }
      viewWake?.()
    }
    const quiet = p => p.catch(() => {}) // a dropped write needs no word
    const pick = async row => {
      const other = row.contextId !== selection?.contextId
      await io.select(() => selectionOf(row))
      if (other) await io.page(p => ({ ...p, task: 0 }))
      watchWake?.()
      viewWake?.()
    }
    const agents = agentsOf(rows)
    const fresh = !view.failed
    const drawn = await look($, e, io, rows, fresh)
    // A drawing of a session that ended while it read its state is empty.
    const empty = () => pane($.ui.resolve(e), { ...drawn, mark: markOf([], ''), rows: [], note: '', fresh: true, known: true, columns: e.props.bodyColumns ?? 72, bodyRows: e.props.scroll?.bodyRows ?? 24 })
    return io.draw(() => pane($.ui.resolve(e), {
      ...drawn, rows, agents, counts: countsOf(agents, view.more), more: view.more, fresh, known: view.sid === io.sid, asked: view.asked, selected, task, note, now: view.now, page, activity: selection?.activity,
      columns: e.props.bodyColumns ?? 72, bodyRows: e.props.scroll?.bodyRows ?? 24,
      blocks: shape(feed && feed.taskId === selected ? feed.items : []),
      watchError: feed && feed.taskId === selected ? feed.error ?? '' : '',
      onSelect: row => quiet(pick(row)),
      onAgent: row => quiet(pick(row)),
      onPage: to => quiet(io.page(() => to)),
      // Every press acts on the task it was drawn for.
      onActivity: (id, activity) => quiet(io.select(s => s?.id === id ? { ...s, activity } : s)),
      onSend: (id, text) => text.trim() && act('message sent', () => io.post('/v1/tasks/' + encodeURIComponent(id) + '/message', { text })),
    }), empty)
  })

  // The Mod's session.start carries no source; the classic event does.
  on('classic.SessionStart', async ($, e, next) => {
    if (e.source === 'fork' && !await inert($)) fork = { id: e.session_id, until: await $.clock.now() + OFFER_WINDOW_MS }
    title = titleOf(e)
    named = e.source === 'startup' && title !== null
    transcriptPath = typeof e.transcript_path === 'string' ? e.transcript_path : null
    readSize = -1
    void readTitles($)
    // A session that starts (or resumes, or forks) runs no turn yet. A
    // compaction can come mid-turn, so it tells nothing.
    if (e.source !== 'compact' && state === undefined && running.size === 0) {
      state = 'idle'
      if (registeredId === e.session_id) void report($)
    }
    return next(e)
  }).catch(($, e, next) => next(e))

  // The custom title arrives with each prompt; a /rename names it at once.
  on('classic.UserPromptSubmit', async ($, e, next) => {
    if (typeof e.transcript_path === 'string') transcriptPath = e.transcript_path
    rename($, titleOf(e))
    // Claude Code writes its title after a turn; the next prompt catches one
    // written after the previous turn's end.
    void readTitles($)
    return next(e)
  }).catch(($, e, next) => next(e))
  on('command.run', async ($, e, next) => {
    if (e.command === 'rename' && typeof e.args === 'string' && e.args.trim()) {
      title = e.args.trim().slice(0, 128)
      named = true
      void report($)
    }
    const r = await next(e)
    typedNow($)
    return r
  }).catch(($, e, next) => next(e))

  // /clear, exit or resume: stop serving the ending id. Its notices stay with
  // that id until a session with the same id registers (claude --resume <id>).
  on('session.end', async ($, e, next) => {
    streaming.clear() // marks of the ending session never count again
    tools.clear()
    if (!await inert($)) {
      const path = transcriptPath
      endedId = e.sessionId
      const ending = { sid: e.sessionId, epoch } // its conflicts no longer yield anything
      epoch++
      mainTurn = null
      main = mainLoop()
      previewState = null
      previewed.clear()
      running.clear()
      inputCame($) // a /clear, an exit or a resume
      turn = null // the ring, the titles and the state belong to the ending session
      title = null
      autoTitle = null
      transcriptPath = null
      readSize = -1
      readMtime = null
      state = undefined
      // The view drew the ending session's tasks: none from now on.
      viewEpoch++
      dropQuestion()
      try {
        await clearView($)
      } catch {}
      viewWake?.()
      watchWake?.()
      // /bg writes continued-in and exits: the role's records then wait for
      // the continuing session or for ordinary waiter expiry.
      if (agentSocket) {
        let end = 'unknown'
        try {
          end = await endedIn($, path, e.sessionId)
        } catch (err) {
          $.ui.log('Cuejack: the ending transcript could not be read; the waiter is not released (' + failureStatus(err) + ')', { to: 'debug' })
        }
        if (end === 'ordinary') {
          try {
            await post($, '/v1/waiters/release', { originator: roleOf(e.sessionId), waiter: WAITER })
          } catch {}
        } else if (end === 'continued') {
          try { await settleAway($, ending) } catch {}
        }
      }
    }
    return next(e)
  })

  // Who wrote each prompt. This plugin's own prompts raise no hook here:
  // input() says it for the owner's.
  on('prompt.submit', ($, e, next) => {
    if (maybeUser(e.origin)) {
      userWrote(main)
      typedNow($)
    }
    return next(e)
  }).catch(($, e, next) => next(e))
  // A person's Stop: Claude Code drops every prompt of a plugin from here on. It
  // raises no stop for this Mod's own $.turn.abort.
  on('session.stop', ($, e, next) => {
    if (e.isTurnRunning) personStopped($)
    return next(e)
  }).catch(($, e, next) => next(e))
  on('session.append', { door: 'prompt' }, ($, e, next) => {
    if (e.agentId === undefined) promptRow(main, e.origin, e.message.content)
    return next(e)
  }).catch(($, e, next) => next(e))

  // The engine asks a model that ends its turn without text to write some, so
  // the turn ends here, for the one call that quietEnd describes. The server's
  // answer reads the report.
  on('tool.run', { tool: NO_REPLY }, async ($, e, next) => {
    if (e.agentId !== undefined) return next(e)
    const loop = main
    const own = loop.turn
    // The call can run before its reply has ended.
    const calls = own && await Promise.race([own.step, $.clock.sleep(STEP_WAIT_MS).then(() => null)])
    if (loop === main && own === loop.turn && besideOthers(loop, calls)) return { deny: CALL_ALONE }
    await report($)
    const r = await next(e)
    const sid = await $.session.id()
    // Nothing awaits from here to the answer.
    const same = loop === main && own && own === loop.turn && own.sid === sid
    return same && quietEnd(loop, calls, r) ? { ...r, isEnd: true } : r
  })

  on('turn.start', async ($, e, next) => {
    // Before any wait: words that come meanwhile came after the turn began.
    if (e.agentId === undefined) turnBegan(main, e.turnId, e.text)
    await openTokens($, e)
    if (e.agentId !== undefined) return next(e)
    turnsSeen = true
    inputCame($) // also a `!` command, which raises no prompt; a drop sets it again
    mainTurn = e.turnId
    previewState = { turnId: e.turnId, seen: new Set(), more: false }
    running.add(e.turnId)
    startedTurns.add(e.turnId)
    if (startedTurns.size > 200) startedTurns.delete(startedTurns.values().next().value)
    const shownDigest = digestOf(e.text)
    if (shownDigest) {
      // The turn's own session, read from the host: a cached registration
      // is no proof of which session showed the digest. A session end
      // during the read leaves the turn without an identity.
      const at = epoch
      const owner = await $.session.id()
      if (at === epoch && owner !== endedId) {
        shownIn.set(shownDigest, { turnId: e.turnId, epoch: at, sid: owner })
        if (shownIn.size > 50) shownIn.delete(shownIn.keys().next().value)
      }
    }
    if (!await inert($)) {
      turn = startTurn(e.turnId, e.text, new Date(await $.clock.now()).toISOString())
      state = 'working'
      void report($)
    }
    return next(e)
  })
  on('turn.complete', async ($, e, next) => {
    // Every turn's usage, a subagent's too, is queued before anything
    // else; the hook's result is next(e)'s, unchanged.
    const key = turnKey(e.turnId, e.agentId)
    const opened = openTurns.get(key)
    openTurns.delete(key)
    if (e.usage) await captureTokens($, opened?.sid, at => turnItem(e, at, opened))
    if (e.agentId !== undefined) return next(e)
    turnsSeen = true
    running.delete(e.turnId)
    for (const set of [streaming, tools]) for (const t of set) if (t.turnId === e.turnId) set.delete(t)
    if (mainTurn === e.turnId) { mainTurn = null; previewState = null }
    turnEnded(main, e.turnId, e.reason)
    // A subagent's run carries agentId; only the main loop's turns are the
    // session's activity.
    if (e.agentId === undefined && turn && turn.turnId === e.turnId && !await inert($)) {
      turn = endTurn(turn, e.reason, e.answer, new Date(await $.clock.now()).toISOString())
      state = 'idle'
      void report($)
      void readTitles($)
    }
    return next(e)
  })
  // A compaction (/compact, or the threshold) holds the session like a turn:
  // no digest is submitted until it ends. A precompute installs nothing.
  // Its result's usage is the summarizer's request: queued as one item,
  // a precompute's too (a later compaction that reuses its
  // summary has none). The result is returned unchanged.
  // The compaction belongs to the session it started in: the subagent's
  // turn's session for a subagent's compaction, else the session read
  // before it runs.
  on('session.compact', async ($, e, next) => {
    const marker = {}
    if (e.trigger !== 'precompute') running.add(marker)
    try {
      const owner = await compactOwner($, e)
      const result = await next(e)
      if (result?.usage) await captureTokens($, owner, at => compactItem(WAITER + ':' + ++compactions, e.agentId, result.usage, at))
      return result
    } finally {
      running.delete(marker)
    }
  })

  // The engine measures at main-thread turn end when context, cost or limits
  // changed, and when a rate-limit window moves a whole point. Each event
  // carries the windows even when changed does not name rateLimits.
  // The hook only records, before anything is awaited: the newest
  // measurement replaces the pending one, and the sender decides when.
  on('session.measure', ($, e, next) => {
    measured($, e)
    return next(e)
  })

  // A main-loop model request streams from here until its last chunk: the
  // assistant message is not complete, and a server tool (advisor, web
  // search) runs inside it. Each step's result usage (that request's counts
  // and the model that answered) adds to its turn's per-model sums; a step
  // out of order, one that fails or one that gives no result leaves the turn
  // without sums. A nested call marks the turn. The result is returned
  // unchanged.
  on('turn.step', async function* ($, e, next) {
    const opened = openTurns.get(turnKey(e.turnId, e.agentId))
    stepStarted(opened, e.index)
    const token = { turnId: e.turnId, epoch }
    const mine = e.agentId === undefined
    if (mine) streaming.add(token)
    const calls = mine ? stepOf(main, e.turnId) : () => {}
    try {
      const result = yield* next(e)
      noteStep(opened, result)
      calls(result?.toolUses)
      return result
    } catch (err) {
      if (opened) opened.complete = false
      throw err
    } finally {
      calls(null) // a step that failed has no calls to go by
      if (mine) streaming.delete(token)
    }
  })

  // The daemon learns the call's session before the call comes, by the
  // tool-use id that Claude Code sends with it. The input stays as the model
  // wrote it: in auto mode a changed one refuses every other call of the
  // response. It grants nothing: the daemon serves only a session with a
  // live waiter.
  // It also records the main loop's tool calls and their results in the ring,
  // and marks a main-loop local tool as running until it ends.
  on('tool.call', async ($, e, next) => {
    const ring = turn?.running && e.agentId === undefined
    // Only a tool of a known main turn marks it; finally removes this mark
    // alone, so a late hook never removes a current one.
    const token = { turnId: mainTurn, epoch }
    if (e.agentId === undefined && mainTurn !== null) tools.add(token)
    try {
      if (isCuejackTool(e.tool) && !await inert($)) await nameCall($, e)
      const res = await next(e)
      if (ring && turn?.running) turn = step(turn, e.tool, res)
      if (isCuejackTool(e.tool)) viewWake?.() // a delegate, an accept or a cancel changes the view
      return res
    } finally {
      tools.delete(token)
    }
  }).catch(($, e, next) => {
    if (next.called || !isCuejackTool(e.tool)) return next(e)
    return { deny: 'Cuejack could not bind this call to the Claude Code session' }
  })

  // Pre-approval and, in an executor session, the nested delegation
  // refusal. A failing hook is skipped by the engine, leaving its verdict.
  on('tool.check', async ($, e, next) => {
    const verdict = await next(e)
    if (await inert($)) {
      if (!pluginTool(e.tool, originatorTools)) return verdict
      return nested(verdict, await nestedAllowed($))
    }
    if (!pluginTool(e.tool, preapproved)) return verdict
    return preapprove(verdict, e.ceiling)
  })
}

// nameCall tells the daemon which session makes the tool call. While no
// daemon answers (a restart) it tries again; NAME_WAIT_MS bounds it all. A
// session_id in the input is the model's own word, so the call is refused.
const NAME_WAIT_MS = 5000
async function nameCall($, e) {
  if ('session_id' in e) throw new Error('the call gives a session_id')
  const until = await $.clock.now() + NAME_WAIT_MS
  const body = JSON.stringify({ call: e.tool_use_id, session: originatorOf(await $.session.id()) })
  for (;;) {
    let res
    try {
      res = await $.http.fetch(BASE + '/v1/calls', {
        method: 'POST', socketPath: agentSocket, headers: { 'Content-Type': 'application/json' }, body,
        timeoutMs: Math.max(1, until - await $.clock.now()),
      })
    } catch (err) {
      const left = until - await $.clock.now()
      if (left <= 0) throw err
      await $.clock.sleep(Math.min(250, left))
      if (await $.clock.now() >= until) throw err
      continue
    }
    if (!res.ok) throw httpFailure(res)
    return
  }
}

// nestedAllowed reads the owner's nestedDelegation setting from the daemon at
// each check, as the MCP server does, so the owner's switch takes
// effect at once. An unset socket or an unreadable setting refuses.
async function nestedAllowed($) {
  if (!agentSocket) return false
  try {
    const res = await $.http.fetch(BASE + '/v1/settings', { method: 'GET', socketPath: agentSocket })
    return res.ok && JSON.parse(res.text).nestedDelegation === true
  } catch {
    return false
  }
}

async function startView($) {
  if (!agentSocket || await inert($) || viewStarted) return
  viewStarted = true
  try {
    await $.command.register({ name: 'cuejack-ui', description: 'Cuejack: show the tasks this session delegated, their transcripts, approvals and questions' })
  } catch (err) {
    $.ui.log('Cuejack: /cuejack-ui is not registered (' + failureStatus(err) + ')', { to: 'debug' })
  }
  listLoop($).catch(() => {})
  watchLoop($).catch(() => {})
}

async function rebuild($, sid, taken) {
  try {
    const messages = await $.session.messages()
    const current = await $.session.id()
    if (current !== sid || taken !== epoch || endedId === sid || registeredId !== sid || turn) return
    turn = rebuildTurn(messages)
    if (turn) void report($)
  } catch {} // optional history never delays or stops delivery
}

async function run($) {
  let registered = null
  let registeredPath = null // the transcript the registration named
  let failures = 0
  let registeredEpoch = -1
  let registeredCwd
  let hydrated = null // the session and epoch whose optional rebuild was scheduled
  // Only the first registration of a session id in an epoch replaces any
  // waiter (the newest load wins). Every later one of that id and epoch, while
  // this load holds or may hold the session (heldIn), is a reclaim: after a
  // not-found poll (an earlier read: another load may have registered
  // since), for a changed cwd or transcript (another load may have
  // registered since the last poll), and after a registration without an
  // answer (it may have committed). The daemon registers a reclaim only
  // while the session's waiter is this load's, released or none, in its
  // own transaction, and refuses it with a conflict otherwise.
  for (;;) {
    try {
      if (await inert($)) return
      if (!agentSocket) {
        $.ui.status('not set up: the Cuejack integration of Claude Code is missing')
        return
      }
      const taken = epoch
      const sid = await $.session.id()
      if (taken !== epoch || sid === endedId) {
        await $.clock.sleep(250)
        continue
      }
      // at is the identity every waiter request of this round is made
      // under; a conflict yields only while it is current (conflictNow).
      const at = { sid, epoch: taken }
      const originator = originatorOf(sid)
      // The transcript can be named after the first
      // registration: register again when it changes.
      const transcript = transcriptPath
      // A conversation that continued in another session takes no more
      // notices here and releases nothing: it settles its
      // claims once and waits; a later user row here lifts it. A conflict
      // while it settles yields like any other.
      if (await continuedHere($, at)) {
        await $.clock.sleep(AWAY_WAIT_MS)
        continue
      }
      // A load that yielded registers nothing and offers nothing for the
      // session: it polls only every YIELD_WAIT_MS, until the daemon answers
      // not found (the newer load released it: register again) or serves
      // the poll.
      if (!yieldedIn(at) && (sid !== registered || registeredEpoch !== taken || transcript !== registeredPath || sessionCwd !== registeredCwd)) {
        const fresh = sid !== registered
        const again = heldIn?.sid === sid && heldIn.epoch === taken
        let res
        try {
          res = await waiterFetch($, at, '/v1/waiters', { ...registration(originator, WAITER, sessionCwd, surface, transcript), ...(again ? { reclaim: true } : {}) })
        } catch (err) {
          // No answer (the connection closed, a timeout): the registration
          // may have committed, so this load may hold the session. Its
          // conflicts count from here, and its next registration reclaims.
          if (taken === epoch && sid !== endedId) heldIn = { sid, epoch: taken }
          throw err
        }
        if (res === SUPERSEDED) continue // another load registered first: never compete
        if (!res.ok) {
          const err = httpFailure(res)
          // A session that continued in another one is refused: it
          // still works as a Claude Code session, without Cuejack.
          if (err.continued) {
            $.ui.status('this conversation continued in another session; Cuejack works there')
            return
          }
          throw err
        }
        const out = JSON.parse(res.text)
        if (taken !== epoch || sid === endedId) continue
        served = { sid, role: typeof out?.originator === 'string' && out.originator ? out.originator : originator }
        // Linked: this session serves the parent's role, so its tasks are
        // this session's already; no claim offers.
        if (served.role !== originator && fork?.id === sid) fork = null
        registered = sid
        registeredId = sid
        registrations++
        heldIn = { sid, epoch: taken }
        clearYield(res.seq)
        usageStopped = false
        registeredPath = transcript
        registeredEpoch = taken
        registeredCwd = sessionCwd
        if (hydrated?.sid !== sid || hydrated?.epoch !== taken) {
          hydrated = { sid, epoch: taken }
          void rebuild($, sid, taken)
        }
        // The rebuilt ring, the title and the state of a resumed or
        // reloaded session.
        if (fresh && (turn || title || state)) void report($)
      }
      const now = await $.clock.now()
      if (holdoff) {
        holdoff.until ??= now + PAUSE_MS
        if (holdoff.until <= now) holdoff = null
      }
      // A linked session serves its parent's role: it claims nothing. Its
      // fork source can arrive after the registration linked it.
      if (!yieldedIn(at) && !holdoff && fork && fork.id === sid && roleOf(sid) === originator && await $.clock.now() < fork.until && await offer($, at) === SUPERSEDED) continue
      // A claimed input waits for idle without a poll handing it over:
      // poll briefly, so idle is seen soon. A headless session never holds
      // a poll: it paces with a sleep below.
      // A load that yielded asks the daemon again only after a pause: the
      // daemon's fence answers whether the newer load still holds the
      // session (409), released it (404), or this waiter serves (200).
      if (yieldedIn(at)) await $.clock.sleep(YIELD_WAIT_MS)
      const res = await poll($, at, headless ? 0 : ownInputs.length ? 1 : holdoff ? PAUSE_WAIT_SECONDS : WAIT_SECONDS)
      if (res === SUPERSEDED) continue // a newer load holds the session: never compete
      if (taken !== epoch || sid === endedId) continue
      if (res.status === 404) { // released, or the ledger does not know the session: register again
        registered = null
        clearYield(res.seq)
        continue
      }
      if (!res.ok) throw httpFailure(res)
      clearYield(res.seq)
      const recovering = failures >= 3
      failures = 0
      const p = JSON.parse(res.text)
      if (p.report || unsent) void report($)
      refused = p.waiting ?? p.notices.length
      heldBy = p.held ?? ''
      showLine($, recovering)
      // The owner's input goes before any notice, only at idle; while a
      // turn runs, it waits and the loop goes on with controls and
      // previews.
      let waiting = false
      if ((ownInputs.length || p.input) && sid !== endedId) {
        const step = await input($, at, p.input)
        if (step === SUPERSEDED || step === 'acted') continue
        waiting = true
      }
      if (!p.notices.length) {
        // The poll returns at once while an input waits, and always in a
        // headless session.
        if (waiting || headless) await $.clock.sleep(waiting ? INPUT_WAIT_MS : HEADLESS_PACE_MS)
        continue
      }
      viewWake?.() // a notice is a task's change of state: read the view now
      // A delivery given up for a session switch (/clear, exit) or a newer
      // waiter is settled by the next poll, at once, so a new id registers
      // without delay. A conflict on the way has set the yield already.
      if (sid !== endedId) {
        if (p.control) await control($, at, p)
        else if (!await preview($, at)) await deliver($, at, p)
      }
    } catch (err) {
      failures += 1
      if (failures >= 3) $.ui.status(failureStatus(err))
      await $.clock.sleep(backoff(failures))
    }
  }
}

// preview reads the poll without ack. A digest marker is deliberately absent:
// idle transcript recovery must never mistake this hint for a delivered digest.
// False leaves the pending digest to the original idle path; 'superseded'
// means a newer load serves the session.
async function preview($, at) {
  const { sid } = at
  if (!mainTurn) return false
  const taken = epoch
  const target = mainTurn
  const current = () => taken === epoch && registeredId === sid && endedId !== sid && mainTurn === target
  const moved = () => taken === epoch && registeredId === sid && endedId !== sid && mainTurn !== null
  let beat = await $.clock.now()
  let since = null
  for (;;) {
    if (await $.session.id() !== sid || !current()) return moved()
    const now = await $.clock.now()
    if (!current()) return moved()
    if (now - beat >= HEARTBEAT_MS) {
      const res = await poll($, at, 0)
      if (res === SUPERSEDED) return res
      if (!res.ok) return true
      const beatPoll = JSON.parse(res.text)
      if (beatPoll.report) void report($)
      // An explicit control goes to its own route at once: the main loop's
      // next poll hands it over, and the notices stay unseen for a later
      // preview or idle.
      if (beatPoll.control) return true
      beat = now
    }
    if (running.size !== 1 || !running.has(target)) since = null
    else {
      since ??= now
      if (now - since >= NOTICE_WINDOW_MS && safePoint(target)) break
    }
    await $.clock.sleep(200)
  }
  // Re-read after the window: include new notices and leave out handled ones.
  const res = await poll($, at, 0)
  if (res === SUPERSEDED) return res
  if (!res.ok) return true
  const p = JSON.parse(res.text)
  if (p.report) void report($)
  if (p.control) return true // explicit controls keep their separate route
  const id = await $.session.id()
  if (await continuedHere($, at)) return true
  // The last identity read, synchronous fences and append share one continuation.
  // A tool that ended during the re-read leaves the notices to the next round.
  if (id !== sid || !current() || !safePoint(target)) return moved()
  const frame = previewOf(p.notices, previewState.seen, previewState.more)
  if (!frame.text) return true
  // Attempt once even if append refuses or its answer is lost. No receipt is
  // needed: the daemon retains every notice for normal idle delivery.
  for (const notice of frame.ids) previewState.seen.add(notice)
  previewState.more ||= frame.more
  let answer
  try {
    answer = await $.session.append({ message: { type: 'user', isMeta: true, content: [{ type: 'text', text: frame.text }] } })
  } catch (err) {
    $.ui.log('Cuejack: preview append failed; notices wait for idle (' + failureStatus(err) + ')', { to: 'debug' })
  }
  // A later digest's note names these notices, also after a
  // lost answer (the row may be kept); a refused row is not shown.
  // Only for the incarnation that appended: a reply that returns after the
  // session ended (and its id resumed) records nothing.
  const when = await $.clock.now()
  if (answer?.deny === undefined && taken === epoch) notePreviewed(previewed, frame.ids, sid, when)
  return true
}

// deliver shows one digest if the session is idle and still has id sid, then
// acknowledges it. It reports whether it acknowledged anything, or
// 'superseded' when a conflict (a newer load, or an ack's changed route)
// makes this load yield.
async function deliver($, at, p) {
  const { sid } = at
  const taken = epoch
  const live = () => taken === epoch && registeredId === sid && quiet(sid)
  const idle = await idleFor($, at)
  if (idle !== true) return idle
  // Released: poll again and show that digest. What the originator handled
  // while this one waited (acked after a notices read, or accepted) is left
  // out; with nothing left, or another control, the main loop goes on.
  const res = await poll($, at, 0)
  if (res === SUPERSEDED) return res
  if (!res.ok) return false
  const now = JSON.parse(res.text)
  if (now.report) void report($)
  const control = c => c ? c.messageId + ' ' + c.state : ''
  if (!now.notices.length || control(now.control) !== control(p.control)) return false
  // The owner's input goes first at idle: the main loop takes it.
  if (now.input || ownInputs.length) return false
  // A turn, a compaction or a session end may have begun during the poll:
  // give this delivery up, and the main loop waits for the next idle.
  if (await $.session.id() !== sid || !live()) return false
  p = now
  const key = 'claims:' + sid
  const claims = (await $.store.get(key)) ?? {}
  const transcript = JSON.stringify(await $.session.messages())
  const { shown, fresh, unknown } = split(p.notices, claims, transcript)
  if (unknown.length) {
    // Never shown twice: the daemon holds these tasks for the owner. This
    // round ends here: p.text still holds them, so the rest is shown only
    // from the next poll, whose digest leaves them out.
    if (await waiterPost($, at, '/v1/waiters/unknown', { originator: roleOf(sid), waiter: WAITER, notices: unknown.map(n => n.id) }) === SUPERSEDED) return SUPERSEDED
    for (const n of unknown) delete claims[n.id]
    await save($, key, claims)
    return true
  }
  if (shown.length) {
    // Shown before and the ack was lost: ack again, never show again. The
    // fresh ones come back at once in a digest of their own.
    return ack($, at, taken, shown, claims, key)
  }
  for (const n of fresh) claims[n.id] = { digest: p.digest, state: 'submitting' }
  await save($, key, claims)
  // quiet() and the submit run in one synchronous step: nothing can start
  // between them. A transcript that continued elsewhere takes no digest.
  const giveBack = async () => {
    for (const n of fresh) delete claims[n.id]
    await save($, key, claims)
  }
  if (await $.session.id() !== sid) {
    await giveBack()
    return false
  }
  if (await continuedHere($, at, giveBack)) return false
  if (!live()) {
    await giveBack()
    return false
  }
  main.submitted = { sid, text: p.text }
  const before = typed
  const answer = await $.prompt.submit({ text: p.text })
  if (answer?.drop !== undefined) {
    // It did not enter: its notices are unclaimed again.
    main.submitted = null
    dropped($, answer.drop, before)
    await giveBack()
    return false
  }
  // Only proof (the receipt) moves a claim to presented. A session end at
  // any later await cannot undo a proof, so no identity check follows.
  // The turn may start after the submit returns: wait for it a little. Its
  // id stays in the claim until an ack is confirmed, so a retried ack
  // binds it too.
  const proof = () => receipt(p.digest, sid, taken)
  for (let waited = 0; !proof() && waited < TURN_WAIT_MS; waited += 100) await $.clock.sleep(100)
  const turnId = proof()
  if (!turnId) return false
  for (const n of fresh) claims[n.id] = { digest: p.digest, state: 'presented', turnId }
  await save($, key, claims)
  return ack($, at, taken, fresh, claims, key)
}

// input handles one owner input (inputs.md). Queue input waits for the same
// session to be idle, without blocking controls or reports. Timed controls
// act only on the named main turn. It reports sending before an action and
// checks identity again after that await. A claimed queue input stays in
// ownInputs until idle. A deny is refused; a throw stays unknown and is never
// tried again. A session switch refuses a retained input before submit. It
// returns acted, waiting or superseded (a newer load serves the session).
async function input($, at, offered) {
  const { sid } = at
  if (ownInputs.length && (ownInputs[0].sid !== sid || ownInputs[0].epoch !== epoch)) {
    const old = ownInputs.shift()
    try {
      await inputOutcome($, { sid: old.sid, epoch: old.epoch }, old.id, 'refused', 'Not sent: the session ended or changed before the message was submitted.')
    } catch {}
    return 'acted'
  }
  // Timed owner input is still the owner's user-role row, never a peer
  // digest. Claim once before append/abort; a lost answer stays unknown.
  const control = offered && (offered.timing === 'steer' || offered.timing === 'interrupt')
  if (control && !quiet(sid)) {
    const taken = epoch
    const bound = () => taken === epoch && registeredId === sid && endedId !== sid &&
      turn?.turnId === offered.turnId && running.has(offered.turnId)
    if (!bound()) {
      const claimed = await inputOutcome($, at, offered.id, 'sending')
      if (claimed !== 'sending') return claimed === SUPERSEDED ? claimed : 'acted'
      await inputOutcome($, at, offered.id, 'refused', 'The turn moved on. Nothing was sent.')
      return 'acted'
    }
    userWrote(main) // also while the words wait for a safe point
    if (offered.timing === 'steer' && !safePoint(offered.turnId)) return 'waiting'
    if (await $.session.id() !== sid || !bound()) return 'waiting'
    const claimed = await inputOutcome($, at, offered.id, 'sending')
    if (claimed === SUPERSEDED) return claimed
    if (claimed !== 'sending') return 'acted'
    const continued = () => inputOutcome($, at, offered.id, 'refused', 'Not sent: the conversation continued in another session. Send it there.')
    if (await continuedHere($, at, continued)) return 'acted'
    if (!bound() || (offered.timing === 'steer' && !safePoint(offered.turnId))) {
      await inputOutcome($, at, offered.id, 'refused', 'The turn moved on. Nothing was sent.')
      return 'acted'
    }
    try {
      if (offered.timing === 'steer') {
        const result = await $.session.append({ message: { type: 'user', content: [{ type: 'text', text: offered.text }] } })
        await inputOutcome($, at, offered.id, result?.deny === undefined ? 'delivered' : 'refused', result?.deny)
      } else {
        const ended = await abortTurn($, offered.turnId, 'an owner stop and send')
        if (ended === 'refused') {
          await inputOutcome($, at, offered.id, 'refused', 'The turn moved on. Nothing was sent.')
        } else if (ended === 'unknown') {
          // Not reported: it stays unknown and is never sent.
        } else if (taken !== epoch || registeredId !== sid || endedId === sid) {
          await inputOutcome($, at, offered.id, 'refused', 'The session changed before the message was submitted.')
        } else {
          ownInputs.unshift({ sid, epoch: taken, id: offered.id, text: offered.text })
        }
      }
    } catch (err) {
      $.ui.log('Cuejack: timed owner input failed; it stays unknown (' + failureStatus(err) + ')', { to: 'debug' })
    }
    return 'acted'
  }
  if (!quiet(sid)) return 'waiting'
  await $.clock.sleep(SETTLE_MS)
  const taken = epoch
  const live = () => taken === epoch && registeredId === sid && quiet(sid)
  if (await $.session.id() !== sid || !live()) return 'waiting'
  if (!ownInputs.length || control) {
    if (!offered) return 'waiting'
    const claimed = await inputOutcome($, at, offered.id, 'sending')
    if (claimed === SUPERSEDED) return claimed
    if (claimed !== 'sending') return 'acted'
    ownInputs.unshift({ sid, epoch: taken, id: offered.id, text: offered.text })
    // The claim is this load's: a turn that started meanwhile only makes
    // it wait for idle again.
    if (await $.session.id() !== sid || !live()) return 'waiting'
  }
  // A held input of a continued session is refused by the settlement.
  if (await continuedHere($, at) || !live()) return 'waiting'
  const inp = ownInputs.shift()
  let res
  const before = typed
  try {
    userWrote(main)
    res = await $.prompt.submit({ text: inp.text, asUser: true })
  } catch (err) {
    $.ui.log('Cuejack: an owner message submit failed; it stays unknown (' + failureStatus(err) + ')', { to: 'debug' })
    return 'acted'
  }
  if (res?.drop !== undefined) {
    dropped($, res.drop, before)
    await inputOutcome($, at, inp.id, 'refused', isStop(res.drop) ? STOPPED : 'Claude Code did not take the prompt: ' + res.drop)
  }
  else await inputOutcome($, at, inp.id, 'delivered')
  return 'acted'
}

// personStopped notes a person's Stop and tells the row.
function personStopped($) {
  holdoff = {}
  if (stopped) return
  stopped = true
  void report($)
}

// inputCame notes a sign of somebody's input, which ends a Stop. It returns whether one
// stood; the caller reports.
function inputCame($) {
  const was = stopped
  typed++
  holdoff = null
  stopped = false
  showLine($)
  return was
}

function typedNow($) {
  if (inputCame($)) void report($)
}

// dropped notes that Claude Code dropped a prompt submitted when typed was before.
// Input that came since outdates the answer. A load that did not see the Stop (a
// reload) learns of it here. It awaits nothing, and runs before anything is awaited.
function dropped($, drop, before) {
  $.ui.log('Cuejack: Claude Code dropped a prompt (' + (isStop(drop) ? 'stopped' : 'another reason') + ')', { to: 'debug' })
  if (typed !== before) return
  if (isStop(drop)) personStopped($)
  else holdoff = {}
}

// showLine is the terminal's status line: what holds the notices, or nothing.
function showLine($, again = false) {
  const line = heldBy ? 'delivery held: ' + heldBy : stopped && refused ? waitLine(refused) : ''
  if (line === statusLine && !again) return
  statusLine = line
  $.ui.status(line || undefined)
}

// inputOutcome reports what this load did with an owner input, under its
// waiter. It returns what was recorded, 'unchanged' when the daemon moved
// nothing, or 'superseded' when a newer load serves the session.
async function inputOutcome($, at, id, what, reason) {
  const res = await waiterFetch($, at, '/v1/waiters/input', { originator: roleOf(at.sid), waiter: WAITER, inputId: id, outcome: what, ...(reason ? { reason } : {}) })
  if (res === SUPERSEDED) return res
  if (!res.ok) throw new Error('input: HTTP ' + res.status)
  return JSON.parse(res.text)?.recorded ? what : 'unchanged'
}

// abortTurn ends the main loop's turn turnId and says what is known of it:
// 'ended', 'refused' (that turn is not the running one, so there is nothing
// to end) or 'unknown' (any other failure, a plugin's deny included: it says
// nothing about the turn, which may run on). Only this function reads Claude
// Code's text, since its rejection carries no code. what names the caller in
// the debug log.
async function abortTurn($, turnId, what) {
  try {
    await $.turn.abort({ turnId })
    return 'ended'
  } catch (err) {
    const message = String(err?.message ?? err)
    if (message.includes('is not the running turn') || message.includes('no turn is running')) return 'refused'
    $.ui.log('Cuejack: the turn abort for ' + what + ' failed; its outcome is unknown (' + failureStatus(err) + ')', { to: 'debug' })
    return 'unknown'
  }
}

// stop handles the owner's stop of turn s.turnId,
// with control's synchronous checks: only while that turn is the main
// loop's running turn of session sid, as this load saw it start (after a
// load the turn is not known until a turn starts, so a stop is refused).
// It reports sending and ends the turn only when the daemon recorded that,
// then reports ended. A refused abort is refused; an unknown one is not
// reported, so the stop stays unknown and is never tried again. It
// returns what was recorded, or 'superseded' when a newer load serves the
// session.
async function stop($, at, s) {
  const { sid } = at
  const taken = epoch
  const bound = () => taken === epoch && registeredId === sid && endedId !== sid &&
    turn?.turnId === s.turnId && running.has(s.turnId)
  const why = () => startedTurns.size ? 'The turn moved on.' : 'The running turn is not known yet: the Cuejack plugin loaded after it started.'
  if (!bound() || await $.session.id() !== sid || !bound()) return stopOutcome($, at, s, 'refused', why())
  const moved = await stopOutcome($, at, s, 'sending')
  if (moved !== 'sending') return moved // superseded, or not moved: nothing is stopped
  if (!bound()) return stopOutcome($, at, s, 'refused', why())
  const ended = await abortTurn($, s.turnId, 'an owner stop')
  if (ended === 'unknown') return ended
  if (ended === 'refused') return stopOutcome($, at, s, 'refused', 'The turn moved on.')
  return stopOutcome($, at, s, 'ended')
}

// stopOutcome reports an owner stop's outcome under this load's waiter. It
// returns what was recorded, 'unchanged' when the daemon moved nothing, or
// 'superseded' when a newer load serves the session.
async function stopOutcome($, at, s, what, reason) {
  const res = await waiterFetch($, at, '/v1/waiters/stop', { originator: roleOf(at.sid), waiter: WAITER, stopId: s.id, outcome: what, ...(reason ? { reason } : {}) })
  if (res === SUPERSEDED) return res
  if (!res.ok) throw new Error('stop: HTTP ' + res.status)
  return JSON.parse(res.text)?.recorded ? what : 'unchanged'
}

// control handles a steer or interrupt message bound to turn
// p.control.turnId, only if that turn runs in the main loop of session sid
// now. bound() checks that synchronously, from what this load saw: the
// session (no end since the check began, still the registered id) and the
// running turn; every action re-checks it right before it acts.
//
// A steer appends the text (the full digest, with its sender label: an
// appended row has no framing) into the turn and acknowledges it only if the
// turn and session are still the bound ones after the append; otherwise it
// reports stale and the message waits as queue (its claim and the digest id
// in the transcript keep it from being shown twice). An interrupt acts only
// when the daemon recorded its move to sending, ends the turn, then reports
// ended; the daemon then hands the message over again, alone, for a submit
// at idle. A turn that is not running is reported stale; an abort with an
// unknown outcome is not reported and is tried again for that same turn.
// An interrupt already sending that meets a load which saw no main turn yet
// (a reload) is tried too: Claude Code refuses an id that is not the running
// turn's, so the id alone decides. Only the model turn ends; a command it
// started may go on. It returns 'superseded' when a newer load serves the
// session.
async function control($, at, p) {
  const { sid } = at
  const c = p.control
  if (c.mode === 'interrupt' && c.state === 'ended') return deliver($, at, p)
  const taken = epoch
  const again = c.mode === 'interrupt' && c.state === 'sending'
  const bound = () => taken === epoch && registeredId === sid && endedId !== sid &&
    (turnsSeen ? turn?.turnId === c.turnId && running.has(c.turnId) : again)
  if (!bound() || await $.session.id() !== sid || !bound()) return outcome($, at, c, 'stale')
  if (c.mode === 'steer') {
    const key = 'claims:' + sid
    let claims, fresh
    for (;;) {
      // Only at a safe point of the bound turn; a turn that
      // ends first leaves the message stale, so it waits as queue.
      const safe = await safeIn($, at, c.turnId, bound)
      if (safe === SUPERSEDED) return safe
      if (!safe) return outcome($, at, c, 'stale')
      claims = (await $.store.get(key)) ?? {}
      const transcript = JSON.stringify(await $.session.messages())
      const parts = split(p.notices, claims, transcript)
      if (parts.shown.length) return ack($, at, taken, parts.shown, claims, key)
      fresh = parts.fresh
      for (const n of fresh) claims[n.id] = { digest: p.digest, state: 'submitting' }
      await save($, key, claims)
      // $.session.append takes no target: it writes into whatever is current.
      // Nothing may have moved since the last check, or it is not called; a
      // tool that ended or a compaction that began meanwhile sends it back
      // to wait for the next safe point.
      const giveBack = async () => {
        for (const n of fresh) delete claims[n.id]
        await save($, key, claims)
      }
      if (await continuedHere($, at, giveBack)) return outcome($, at, c, 'stale')
      if (bound() && safePoint(c.turnId)) break
      for (const n of fresh) delete claims[n.id]
      await save($, key, claims)
    }
    let refused
    try {
      // A plugin above may refuse the row: the call resolves { deny }. The
      // deny text is that plugin's own; the debug log says only that a
      // plugin refused it, or the failure's class.
      const answer = await $.session.append({ message: { type: 'user', content: [{ type: 'text', text: p.text }] } })
      if (answer?.deny !== undefined) refused = 'a plugin refused it'
    } catch (err) {
      refused = failureStatus(err)
    }
    if (refused !== undefined) {
      // Not kept: the message waits as queue.
      $.ui.log('Cuejack: a steer message could not be appended (' + refused + '); it waits for idle', { to: 'debug' })
      for (const n of fresh) delete claims[n.id]
      await save($, key, claims)
      return outcome($, at, c, 'stale')
    }
    if (!bound()) {
      // The turn or session moved while the row was kept: not acknowledged
      // for the bound turn. The claim stays, so the queue delivery finds
      // the digest id in the transcript and does not show it again.
      $.ui.log('Cuejack: the turn changed while a steer message was appended; it waits for idle', { to: 'debug' })
      return outcome($, at, c, 'stale')
    }
    for (const n of fresh) claims[n.id] = { digest: p.digest, state: 'presented' }
    await save($, key, claims)
    return ack($, at, taken, fresh, claims, key, c.turnId)
  }
  const moved = await outcome($, at, c, 'sending')
  if (moved !== 'sending') return moved // superseded, or not moved: the next poll reads it again
  if (await continuedHere($, at) || !bound()) return outcome($, at, c, 'stale')
  const ended = await abortTurn($, c.turnId, 'a peer interrupt')
  if (ended === 'unknown') {
    // Not reported: the message stays sending, and the next poll hands it
    // over again for the same turn, which is tried again or, once it no
    // longer runs, stale.
    await $.clock.sleep(ABORT_RETRY_MS)
    return ended
  }
  if (ended === 'refused') return outcome($, at, c, 'stale')
  return outcome($, at, c, 'ended')
}

// safePoint reports, synchronously, that a row appended now into main turn
// target cannot split an assistant message or miss a compaction:
// target runs alone (no compaction beside it), a local tool
// of target runs in this session, so the message that asked for it is
// complete, and no model request of target streams (a tool can start while
// the response that asked for it streams).
function safePoint(target) {
  if (running.size !== 1 || !running.has(target)) return false
  const mine = t => t.turnId === target && t.epoch === epoch
  for (const t of streaming) if (mine(t)) return false
  for (const t of tools) if (mine(t)) return true
  return false
}

// safeIn waits for a safe point of turn target while held() holds, with a
// preview's heartbeat. It returns true at a safe point, false when held()
// no longer holds, or 'superseded' when a newer load serves the session.
// The caller checks both again after its own awaits.
async function safeIn($, at, target, held) {
  let beat = await $.clock.now()
  for (;;) {
    if (!held()) return false
    if (safePoint(target)) return true
    await $.clock.sleep(200)
    if (await $.clock.now() - beat >= HEARTBEAT_MS) {
      const res = await poll($, at, 0)
      if (res === SUPERSEDED) return res
      if (!res.ok) throw new Error('poll: HTTP ' + res.status)
      if (JSON.parse(res.text).report) void report($)
      beat = await $.clock.now()
    }
  }
}

// outcome reports a control's outcome under this load's waiter. It returns
// what was recorded, 'unchanged' when the daemon moved nothing (the message
// was acknowledged or moved meanwhile), or 'superseded' when a newer load
// serves the session.
async function outcome($, at, c, what) {
  const res = await waiterFetch($, at, '/v1/waiters/delivery', { originator: roleOf(at.sid), waiter: WAITER, messageId: c.messageId, outcome: what })
  if (res === SUPERSEDED) return res
  if (!res.ok) throw new Error('delivery: HTTP ' + res.status)
  return JSON.parse(res.text)?.recorded ? what : 'unchanged'
}

// ack acknowledges notices the session showed, each with the turn that showed
// it: turnId, else the one its claim kept, else this load's receipt for its
// digest in session sid during epoch taken. With transcript proof and no such
// receipt, the ack names no turn. With it goes whether that turn still runs,
// as this load knows synchronously (only for a turn it saw start): an ack for
// a turn that already ended is the end evidence itself.
async function ack($, at, taken, notices, claims, key, turnId) {
  const { sid } = at
  const turnOf = id => turnId || claims[id]?.turnId || receipt(claims[id]?.digest, sid, taken)
  const withTurn = r => {
    const t = turnOf(r.id)
    if (!t) return r
    return startedTurns.has(t) ? { ...r, turnId: t, turnRunning: running.has(t) } : { ...r, turnId: t }
  }
  const res = await waiterFetch($, at, '/v1/notices/ack', { originator: roleOf(sid), refs: refs(notices).map(withTurn) })
  // A route-version conflict rolls back the whole ack: nothing was acked.
  // Keep every claim for recovery; this load yields, as superseded loads do.
  if (res === SUPERSEDED) return res
  if (!res.ok) throw new Error('ack: HTTP ' + res.status)
  for (const n of notices) {
    if (claims[n.id]?.digest) shownIn.delete(claims[n.id].digest)
    delete claims[n.id]
  }
  await save($, key, claims)
  return true
}

// save keeps a session's claims in the machine-wide store, removing the key
// once none is left.
async function save($, key, claims) {
  if (Object.keys(claims).length) await $.store.set(key, claims)
  else await $.store.delete(key)
}

// offer asks the daemon for tasks this fork may claim and shows them once.
// The submit is only for the session and epoch the round began under: an
// offer whose session ended meanwhile is dropped, a lost hint.
// It returns 'superseded' when a newer load serves the session.
async function offer($, at) {
  const out = await waiterPost($, at, '/v1/waiters/offers', { originator: roleOf(at.sid), waiter: WAITER })
  if (out === SUPERSEDED) return out
  if (!out.tasks.length) return
  const idle = await idleFor($, at)
  if (idle === SUPERSEDED) return idle
  if (idle && !await continuedHere($, at) && at.epoch === epoch && quiet(at.sid)) {
    const before = typed
    const answer = await $.prompt.submit({ text: offerText(out.tasks) })
    if (answer?.drop !== undefined) dropped($, answer.drop, before)
  }
}

// idleFor waits until no turn runs, then a settle delay, for a session that
// still has id sid; it heartbeats while it waits. It reports false when the
// session ended or switched ids, and 'superseded' when a newer waiter took
// over.
async function idleFor($, at) {
  const { sid } = at
  let beat = await $.clock.now()
  for (;;) {
    if (sid === endedId || sid !== await $.session.id()) return false
    if (await $.clock.now() - beat >= HEARTBEAT_MS) {
      const res = await poll($, at, 0)
      if (res === SUPERSEDED) return res
      if (!res.ok) return false
      try {
        if (JSON.parse(res.text).report) void report($)
      } catch {}
      beat = await $.clock.now()
    }
    if (running.size === 0) {
      await $.clock.sleep(SETTLE_MS)
      if (running.size === 0 && sid !== endedId && sid === await $.session.id()) return true
    } else {
      await $.clock.sleep(200)
    }
  }
}

// quiet reports, synchronously, that session sid has not ended and runs no
// turn or compaction.
function quiet(sid) {
  return sid !== endedId && running.size === 0
}

// poll is every poll of session sid: the main wait, nested heartbeats and
// re-reads. Owner stop and timed owner input act here, so no peer delivery or
// safe-point wait can hold them. After an input acts, re-read instead of
// returning stale peer work. A waiting steer leaves that work available; its
// safe point is still required. marks is the poll field of the preview
// record, left out when it is empty.
function marks(sid) {
  const list = previewMarks(previewed, sid)
  return list.length ? { previewed: list } : {}
}

async function poll($, at, wait) {
  const { sid } = at
  const taken = epoch
  const current = () => taken === epoch && registeredId === sid && endedId !== sid
  for (;;) {
    const res = await waiterFetch($, at, '/v1/waiters/poll?wait=' + wait + 's', { originator: roleOf(sid), waiter: WAITER, inputs: true, timedInputs: true, stops: true, ...(holdoff ? { refused: true, waiting: refused } : {}), ...marks(sid) })
    if (res === SUPERSEDED || !res.ok) return res
    let p
    try {
      p = JSON.parse(res.text)
    } catch {
      return res
    }
    if (p?.stop && current() && await stop($, at, p.stop) === SUPERSEDED) return SUPERSEDED
    const timed = p?.input?.timing === 'steer' || p?.input?.timing === 'interrupt'
    if (!timed || !current() || await $.session.id() !== sid || !current()) return res
    const step = await input($, at, p.input)
    if (step === SUPERSEDED) return step
    if (step !== 'acted' || !current()) return res
    if (p.report) void report($)
    wait = 0
  }
}

// report sends the state, the ring and the title to the roster under this
// load's waiter; the daemon keeps it only while this waiter is the
// session's newest. The report is bounded in bytes (fitReport). A refused
// report is logged to the debug log and sent again with the status only,
// so the daemon never keeps an old state because the ring did not fit.
//
// Each report is a snapshot with its own seq, bound to the session it was
// taken from. The daemon orders one waiter's reports by seq and answers
// `stale` to one that is not newer than the newest it recorded: that is
// final. The Mod checks too, synchronously after every await and right
// before each send, that the session did not end (a /clear) and that no
// newer report was taken; otherwise it drops the report, never sending it
// to another session.
async function report($) {
  const snapshot = { ...(turn ?? {}), asked: asked(main), state, stopped, timedInputs: true, ...nameOf(named || turn ? title : null, autoTitle) }
  const taken = epoch
  const seq = ++reportSeq
  unsent = false
  const current = () => taken === epoch && seq === reportSeq
  if (!agentSocket || await inert($)) return
  const sid = await $.session.id()
  const full = fitReport(snapshot)
  // send answers 'ok', 'stale', 'dropped' or the failure.
  const send = async activity => {
    if (!current()) return 'dropped'
    try {
      const out = await waiterPost($, { sid, epoch: taken }, '/v1/agents/observe', { originator: roleOf(sid), waiter: WAITER, seq, activity })
      if (out === SUPERSEDED) return 'dropped' // a newer load serves the session
      return out?.stale ? 'stale' : 'ok'
    } catch (err) {
      return failureStatus(err) // its class only, for the debug log
    }
  }
  const first = await send(full)
  if (first === 'ok' || first === 'stale' || first === 'dropped') return
  if (!current()) {
    $.ui.log('Cuejack: the daemon refused an activity report (' + first + '); a newer report or session replaced it, so it is not sent again', { to: 'debug' })
    return
  }
  $.ui.log('Cuejack: the daemon refused the activity report (' + first + '); sending the status only', { to: 'debug' })
  const again = await send(statusOnly(full))
  if (again !== 'ok' && again !== 'stale' && again !== 'dropped') {
    unsent = true // the next good poll sends the present state
    $.ui.log('Cuejack: the status-only activity report failed too (' + again + ')', { to: 'debug' })
  }
}

// measured records a measurement's windows as the pending report, if it is
// one to report, and nudges the sender. It is synchronous: no await decides
// which measurement is the newest.
function measured($, e) {
  if (!agentSocket || usageStopped) return
  const windows = usageWindows(e.rateLimits)
  if (!windows.length) return
  usagePending = windows
  if (usageSending) {
    usageWake?.()
    return
  }
  usageSending = true
  sendUsage($).catch(err => {
    $.ui.log('Cuejack: usage reports stopped (' + failureStatus(err) + ')', { to: 'debug' })
  })
}

// sendUsage is the one sender of this load. Each round first finishes its
// awaited preparation (the session id, which /clear changes, so it is read
// each round; then the time), and only then, with no await until the post,
// takes the newest pending measurement and decides from that measurement
// and that time (usageWait): send it now, or wait (a newer measurement
// wakes it) and start the round again. A snapshot read before an await
// never decides. The post's time is that dispatch time: it alone moves the
// minute (a report that went out) or the retry floor (a failed one, which
// stays pending unless a newer one replaced it). A newer load's conflict or
// an executor session drops it. The sender ends, synchronously, when
// nothing is pending, so a later measurement starts it again.
async function sendUsage($) {
  try {
    if (await inert($)) {
      usagePending = null
      return
    }
    while (usagePending) {
      const sid = await $.session.id()
      const now = await $.clock.now()
      // The dispatch boundary: from here to the post nothing is awaited.
      const windows = usagePending
      if (!windows) break
      if (!usageWanted(windows, usageSent, now)) {
        usagePending = null
        continue
      }
      const wait = usageWait(usageSent, windows, usageRetryAt, now)
      if (wait > 0) {
        const sleep = $.clock.sleep(wait).catch(() => {})
        await Promise.race([sleep, new Promise(resolve => { usageWake = resolve })])
        usageWake = null
        continue
      }
      usagePending = null
      let failed
      if (registeredId !== sid || endedId === sid) {
        failed = 'the session has no registered waiter yet'
      } else {
        try {
          // A conflict counts only for the registration this report was
          // sent under (waiterFetch): a late one from before a reclaim is
          // a failed report, retried, and stops nothing.
          if (await waiterPost($, { sid, epoch }, '/v1/agents/usage', { originator: roleOf(sid), waiter: WAITER, usage: { configDir, rateLimits: windows } }) === SUPERSEDED) {
            usageStopped = true
            usagePending = null
            $.ui.log('Cuejack: usage reports stopped; a newer load serves the session', { to: 'debug' })
            return // a newer load serves the session; never compete with it
          }
        } catch (err) {
          failed = failureStatus(err) // its class only
        }
      }
      if (failed === undefined) {
        usageSent = { windows, at: now }
        continue
      }
      $.ui.log('Cuejack: a usage report was not taken (' + failed + ')', { to: 'debug' })
      usagePending ??= windows
      usageRetryAt = now + USAGE_EVERY_MS
    }
  } finally {
    usageSending = false
    usageWake = null
  }
}

const TOKENS_LAST_SEND_MS = 1000

// The session a token item belongs to is the one its work started in:
// a turn's from its turn.start, a compaction's from its own
// start. ownerNow reads the current session, unless a session end moves
// the epoch during the read (then there is no owner); nothing in an
// executor session or without the hook command.
async function ownerNow($) {
  if (await inert($)) return undefined
  const taken = epoch
  const sid = await $.session.id()
  return taken === epoch && sid !== endedId ? sid : undefined
}

// openTokens notes a turn this load saw start, with its session.
async function openTokens($, e) {
  try {
    const sid = await ownerNow($)
    if (sid !== undefined) openTurn(openTurns, turnKey(e.turnId, e.agentId), sid, e.agentId)
  } catch {}
}

// compactOwner is the session a compaction belongs to: for a subagent's,
// the session of that agent's open turn; for the main loop's, the session
// now. undefined when it is not known.
async function compactOwner($, e) {
  try {
    if (e.agentId === undefined) return await ownerNow($)
    let sid
    for (const t of openTurns.values()) if (t.agentId === e.agentId) sid = t.sid
    return sid
  } catch {
    return undefined
  }
}

// USAGE_HOOK_MS bounds one run of the hook command: over the command's
// own 2 s, far under a hook's budget.
const USAGE_HOOK_MS = 3000

// captureTokens hands one observation to the hook command:
// the item make builds at the observation's time, under its owning
// session sid and this load's waiter, with the config dir integrate
// installed into. An observation with no owner (its
// start was not seen, or a session end came during the read) is put in
// no series: the document says a loss with no session. An item that
// cannot be built is a cut of its session. It never throws into the hook.
async function captureTokens($, sid, make) {
  try {
    if (await inert($)) return
    if (sid === undefined) {
      await handOver($, { loss: 'any' })
      return
    }
    // configDir names the account the turns ran on.
    const doc = { waiter: WAITER, session: sid, harnessVersion: await tokensVersion($), configDir }
    let item
    try {
      item = make(new Date(await $.clock.now()).toISOString())
    } catch {
      await handOver($, { ...doc, loss: 'cut' })
      return
    }
    if (item) await handOver($, { ...doc, item })
  } catch (err) {
    $.ui.log('Cuejack: a token usage item was not handed over (' + failureStatus(err) + ')', { to: 'debug' })
  }
}

// handOver runs the hook command once with doc on its standard input, and
// waits for it: the item is then in the usage spool, where the daemon
// takes it. The Mod keeps nothing and tries nothing again: a run that
// cannot start, passes its time or ends with an error writes one debug
// line (its class only).
async function handOver($, doc) {
  try {
    const out = await $.process.run(usageHook, { stdin: JSON.stringify(doc), timeoutMs: USAGE_HOOK_MS })
    if (out?.exitCode !== 0) $.ui.log('Cuejack: the usage hook command ended with an error; a token usage item was not handed over', { to: 'debug' })
  } catch (err) {
    $.ui.log('Cuejack: the usage hook command did not run; a token usage item was not handed over (' + failureStatus(err) + ')', { to: 'debug' })
  }
}

// tokensVersion is the harness version, read once; "" when the engine
// does not say.
async function tokensVersion($) {
  if (harnessVersion === null) {
    try {
      harnessVersion = String((await $.session.version())?.version ?? '')
    } catch {
      harnessVersion = ''
    }
  }
  return harnessVersion
}

// transcriptTail reads the last TAIL_BYTES of a transcript: the whole file
// with $.fs when it is at most that, else with tail ($.fs reads whole files
// only, up to 4 MiB, and transcripts grow far past that). It answers
// { size, mtimeMs, text }, or null while the file does not exist. Size and
// mtime cache the last read of up to 17 files (this session's and its
// earlier sessions of this load).
async function transcriptTail($, path) {
  if (!await $.fs.exists(path)) return null
  const { size, mtimeMs } = await $.fs.stat(path)
  const old = transcripts.get(path)
  if (old?.size === size && old.mtimeMs === mtimeMs) return old
  let text
  if (size <= TAIL_BYTES) text = await $.fs.read(path)
  else {
    const out = await $.process.run(['tail', '-c', String(TAIL_BYTES), path], { timeoutMs: 5000 })
    if (out.exitCode !== 0) throw new Error('tail: exit ' + out.exitCode)
    text = out.stdout
  }
  const sample = { size, mtimeMs, text }
  transcripts.delete(path)
  transcripts.set(path, sample)
  if (transcripts.size > 17) transcripts.delete(transcripts.keys().next().value)
  return sample
}

// endedIn classifies a session end from the ending session's
// own transcript: 'ordinary' when its last own conversation row is a user
// or assistant row, 'continued' when it is a continued-in row, and
// 'unknown' otherwise: no transcript path, no transcript, or no own
// conversation row in the bounded tail. A failed read throws. Only
// 'ordinary' releases.
async function endedIn($, path, sid) {
  if (!path) return 'unknown'
  const tail = await transcriptTail($, path)
  if (!tail) return 'unknown'
  const to = continuedOf(tail.text, sid, tail.size > TAIL_BYTES)
  if (to === false) return 'ordinary'
  return typeof to === 'string' ? 'continued' : 'unknown'
}

// continuedHere is the one continuation gate: it reads session
// sid's transcript tail and reports whether its conversation continued in
// another session. Every delivery and control action (digest submit,
// owner input, preview, steer or interrupt, offer) calls it as its last
// await before its synchronous checks, after any awaited preparation, and
// acts only when it answers false. When it trips, held first gives back
// what the action already claimed, then what this load holds for sid is
// settled once (settleAway).
async function continuedHere($, at, held) {
  const { sid } = at
  await readTitles($)
  if (away?.sid !== sid) return false
  const settling = away
  if (held) await held()
  if (!settling.settled) {
    settling.settled = true
    try {
      await settleAway($, at)
    } catch (err) {
      settling.settled = false
      $.ui.log('Cuejack: settling a continued session failed; it is tried again (' + failureStatus(err) + ')', { to: 'debug' })
    }
  }
  return true
}

// settleAway settles what this load holds for session sid once its own
// transcript says the conversation continued in another session.
// It takes no notice and releases nothing. Owner inputs
// it held are refused, so the owner sends them again. A read-only poll
// lists the pending notices it claimed: those the transcript proves shown
// are acknowledged, an assigned notice it may have submitted but cannot
// prove is reported unknown (never shown twice), and any other claim is
// dropped, so its notice stays pending for the role's next waiter (a
// duplicate is possible). It stops at a conflict (a newer waiter serves
// the role) and returns SUPERSEDED.
async function settleAway($, at) {
  const { sid } = at
  for (const inp of ownInputs.filter(i => i.sid === sid)) {
    ownInputs.splice(ownInputs.indexOf(inp), 1)
    if (await inputOutcome($, at, inp.id, 'refused', 'Not sent: the conversation continued in another session. Send it there.') === SUPERSEDED) return SUPERSEDED
  }
  const key = 'claims:' + sid
  const claims = (await $.store.get(key)) ?? {}
  if (!Object.keys(claims).length) return 'settled'
  const p = await waiterPost($, at, '/v1/waiters/poll?wait=0s', { originator: roleOf(sid), waiter: WAITER })
  if (p === SUPERSEDED) return p
  const transcript = JSON.stringify(await $.session.messages())
  const { shown, unknown } = split(p.notices.filter(n => claims[n.id]), claims, transcript)
  if (unknown.length && await waiterPost($, at, '/v1/waiters/unknown', { originator: roleOf(sid), waiter: WAITER, notices: unknown.map(n => n.id) }) === SUPERSEDED) return SUPERSEDED
  if (shown.length && await ack($, at, epoch, shown, claims, key) === SUPERSEDED) return SUPERSEDED
  await $.store.delete(key)
  return 'settled'
}

// readTitles reads the titles at the end of the session's transcript, if it
// changed since the last read, and reports a changed name. The same read
// sees whether the conversation continued in another session (away). It reads the whole
// file with $.fs when it is at most TAIL_BYTES, else only its last
// TAIL_BYTES with tail ($.fs reads whole files only, up to 4 MiB, and
// transcripts grow far past that). A read that fails changes nothing, and
// a title once found is kept until a newer one replaces it. One read runs
// at a time; a session that ended meanwhile drops it.
function readTitles($) {
  reading ??= (async () => {
    try {
      const path = transcriptPath
      if (!path || await inert($)) return
      const taken = epoch
      // A new session's transcript appears with its first row.
      const sample = await transcriptTail($, path)
      if (!sample) return
      const { size, mtimeMs, text } = sample
      if (size === readSize && mtimeMs === readMtime) return
      const sid = await $.session.id()
      if (taken !== epoch || path !== transcriptPath) return
      readSize = size
      readMtime = mtimeMs
      const to = continuedOf(text, sid, size > TAIL_BYTES)
      if (to === false || (to && (away?.sid !== sid || away.to !== to))) away = to ? { sid, to, settled: false } : null
      const found = titlesOf(text, sid, size > TAIL_BYTES)
      const before = nameOf(title, autoTitle)
      if (found.custom !== null) title = found.custom
      if (found.auto !== null) autoTitle = found.auto
      const after = nameOf(title, autoTitle)
      if (after.name !== before.name || after.nameSource !== before.nameSource) void report($)
    } catch (err) {
      $.ui.log('Cuejack: could not read the session title (' + failureStatus(err) + ')', { to: 'debug' })
    } finally {
      reading = null
    }
  })()
  return reading
}

// rename records a new custom title and reports it.
function rename($, name) {
  if (name === null || name === title) return
  title = name
  void report($)
}

// listLoop reads the open tasks of this session for the view, with the
// providers' model names (kept CATALOG_MS) and the selected task's pending
// approval or question. It reads again after WAIT_SECONDS, at once when woken
// (a notice, a Cuejack tool call, a press, a new epoch), and backs off after
// errors. Each round binds its identity once and runs listRound with io
// alone, so every request, write, toast and error report of the round belongs
// to the session it started in. The first round of an epoch empties the view.
async function listLoop($) {
  const st = { failures: 0, before: null, beforeEpoch: -1, catalog: null, catalogAt: 0 }
  for (;;) {
    let pause = WAIT_SECONDS * 1000
    if (await $.session.id() === endedId) { // /clear has not switched ids yet
      await $.clock.sleep(250)
      continue
    }
    const io = await bind($)
    if (clearedEpoch !== io.epoch) {
      clearedEpoch = io.epoch
      await clearView($)
    }
    try {
      await listRound(io, st)
      st.failures = 0
    } catch (err) {
      if (err === STALE) continue // a new identity: read again at once
      st.failures += 1
      pause = backoff(st.failures)
      await io.view(v => ({ ...v, failed: true })).catch(() => {})
      if (st.failures >= 3) await io.note('cuejack: daemon unreachable (' + cut(String(err?.message ?? err), 80) + ')').catch(() => {})
    }
    const woke = new Promise(resolve => { viewWake = resolve })
    await Promise.race([$.clock.sleep(pause), woke])
    viewWake = null
  }
}

// listRound is one read of the task list for identity io. A task that
// reaches completed, input-required or failed is toasted; the first read
// of an epoch toasts nothing.
async function listRound(io, st) {
  if (st.beforeEpoch !== io.epoch) {
    st.before = null
    st.beforeEpoch = io.epoch
  }
  const now = await io.now()
  if (!st.catalog || now - st.catalogAt > CATALOG_MS) {
    st.catalog = catalogOf(await io.get('/v1/providers'))
    st.catalogAt = now
  }
  const page = await io.get('/v1/tasks?asking=true&originator=' + encodeURIComponent(io.originator))
  const listed = (page.tasks ?? []).map(t => rowOf(t, st.catalog))
  // After the first selection, only its context can supply another.
  const choose = from => selection => {
    if (from.some(r => r.id === selection?.id)) return selection
    const agents = agentsOf(from)
    const agent = selection ? agents.find(a => a.contextId === selection.contextId) : agents[0]
    return selection ? { ...selection, id: agent?.id ?? null, activity: false } : selectionOf(agent)
  }
  // The selected task's request is read before the list is shown: what the
  // newer read says of it replaces what the list says.
  const chosen = choose(listed)(await io.selection())
  const task = listed.find(r => r.id === chosen?.id)
  const asked = await readRequest(io, task)
  const rows = listed.map(r => r === task ? heed(r, asked) : r).filter(Boolean)
  const lines = toasts(st.before, rows)
  const at = await io.now()
  await io.view(v => ({ rows, asked, note: st.failures ? '' : v.note, sid: io.sid, failed: false, more: !!(page.nextCursor || page.remoteMore), now: Math.max(v.now, at) }))
  st.before = Object.fromEntries(rows.map(r => [r.id, r.state]))
  for (const line of lines) await io.toast(line)
  const before = await io.selectedNow()
  await io.select(choose(rows))
  if (await io.selectedNow() !== before) watchWake?.()
}

// readRequest is what the open request of task asks, null for none to read:
// another machine's is read there.
async function readRequest(io, task) {
  const { kind, id } = task?.request ?? {}
  if (!id || task.remote) return null
  try {
    return readOf(task.request, await io.get('/v1/' + kind + 's/' + encodeURIComponent(id) + '?originator=' + encodeURIComponent(io.originator), REQUEST_MS))
  } catch (err) {
    if (err === STALE) throw err
    return { id, error: cut(String(err?.message ?? err), 120) }
  }
}

// watchLoop reads the selected task's transcript (GET /v1/watch with
// detail=full) into the feed, keeping KEEP_ITEMS items, only while the pane
// is open. $.http.fetch cannot abort a request, so one read at
// most is in flight: a read whose task, pane or session changed meanwhile
// finishes and is dropped, and the next starts from a snapshot. Reads wait
// at most WATCH_WAIT_SECONDS, which bounds how long a new selection waits
// for the read before it. A failed read keeps the task's feed, notes its
// error there (watchRound) and backs off; the retry starts from a snapshot.
// Each round binds its identity and runs watchRound with io alone.
async function watchLoop($) {
  const st = { cursor: '', watching: null, epoch: -1, failures: 0 }
  for (;;) {
    const woke = new Promise(resolve => { watchWake = resolve })
    let pause = 0
    try {
      pause = await watchRound(await bind($), st)
    } catch (err) {
      st.cursor = '' // the next read starts from a snapshot
      if (err === STALE) st.watching = null
      else {
        st.failures += 1
        pause = backoff(st.failures)
      }
    }
    if (pause) await Promise.race([$.clock.sleep(pause), woke])
  }
}

// watchRound is one transcript read for identity io; it returns how long to
// wait before the next (0: at once).
async function watchRound(io, st) {
  const sel = await io.selectedNow()
  if (!sel || !await io.paneOpen() || !await io.live()) {
    st.watching = null
    return WAIT_SECONDS * 1000
  }
  if (sel !== st.watching || st.epoch !== io.epoch) {
    st.watching = sel
    st.epoch = io.epoch
    st.cursor = ''
    await io.feed(() => ({ taskId: sel, items: [] }))
  }
  let page
  try {
    page = await io.get('/v1/watch?originator=' + encodeURIComponent(io.originator) + '&task=' + encodeURIComponent(sel) +
      '&detail=full&limit=' + WATCH_LINES + (st.cursor ? '&cursor=' + encodeURIComponent(st.cursor) + '&wait=' + WATCH_WAIT_SECONDS + 's' : ''))
  } catch (err) {
    // The error goes on this task's feed only (a feed is drawn only for its
    // task); the next page that applies replaces it.
    if (err !== STALE) {
      const error = 'Cannot read activity: ' + cut(String(err?.message ?? err), 120)
      await io.feed(f => f?.taskId === sel ? { ...f, error } : f)
    }
    throw err
  }
  if (await io.selectedNow() !== sel || !await io.paneOpen()) {
    st.watching = null // dropped
    return 0
  }
  st.cursor = page.cursor ?? st.cursor
  const at = await io.now()
  await io.view(v => ({ ...v, now: Math.max(v.now, at) }))
  await io.feed(f => ({ taskId: sel, items: feedOf(f?.taskId === sel ? f.items : [], page) }))
  if (page.tasks?.length) viewWake?.()
  st.failures = 0
  return 0
}

async function get($, path, timeoutMs) {
  const res = await $.http.fetch(BASE + path, { method: 'GET', socketPath: agentSocket, ...(timeoutMs ? { timeoutMs } : {}) })
  if (!res.ok) throw new Error(path.replace(/\?.*$/, '') + ': HTTP ' + res.status + (res.text ? ' ' + cut(res.text, 120) : ''))
  return JSON.parse(res.text)
}

// SUPERSEDED is the typed answer of a waiter request that the daemon refused
// with a conflict. Callers stop their work and pass it up; none of them
// changes the yield.
const SUPERSEDED = 'superseded'

// waiterFetch sends one request of this load's waiter for session at.sid in
// epoch at.epoch (registration, poll, offers, acks, unknown reports, input,
// stop and control outcomes, usage and activity reports), with the next
// dispatch sequence and the registration generation current as it is sent.
// It is the one place that reads a
// conflict (409). A current conflict (conflictNow) moves the runner into
// the yield and returns SUPERSEDED. A stale one says nothing about the
// current registration: it is a plain failed answer. Any other answer is
// returned with its seq, so the runner orders its effects by dispatch.
async function waiterFetch($, at, path, body) {
  const seq = ++dispatched
  // A request sent before this load registered at.sid in at.epoch (an
  // early activity or usage report, a continued session's settling) has
  // no registration to be superseded: its conflict is a failed answer.
  const under = heldIn?.sid === at.sid && heldIn.epoch === at.epoch ? registrations : null
  const res = await $.http.fetch(BASE + path, {
    method: 'POST', socketPath: agentSocket, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  })
  if (res.status === 409 && conflictNow(at, under)) {
    // The yield keeps the newest conflict of its session id and epoch: a
    // late older one never moves its sequence back.
    if (!yieldedIn(at) || seq > yielded.seq) yielded = { sid: at.sid, epoch: at.epoch, seq }
    return SUPERSEDED
  }
  return { status: res.status, ok: res.ok, headers: res.headers, text: res.text, seq }
}

// waiterPost is waiterFetch for a JSON answer: SUPERSEDED, the parsed body,
// or a throw for any other failure.
async function waiterPost($, at, path, body) {
  const res = await waiterFetch($, at, path, body)
  if (res === SUPERSEDED) return res
  if (!res.ok) throw httpFailure(res)
  return JSON.parse(res.text)
}

// conflictNow reports whether a conflict of a request for at, sent under
// registration generation under, counts: the request was sent while this
// load held its own registration of at (under is not null), at is still
// the current session (the same epoch, that id not ended), and the
// registration it was sent under is still the current one. A conflict that arrives after a session
// end, or after a later registration succeeded (a reclaim keeps the id and
// epoch, and one still pending at dispatch is not yet current), changes
// nothing.
function conflictNow(at, under) {
  return under !== null && at.epoch === epoch && at.sid !== endedId && under === registrations
}

// clearYield ends the yield on a clearing answer (a served or not-found
// poll, a registration) sent as seq, only if it was sent after the
// conflict that set the yield: an answer sent earlier says nothing about it.
function clearYield(seq) {
  if (yielded && seq > yielded.seq) yielded = null
}

// yieldedIn reports whether the runner yields in at.
function yieldedIn(at) {
  return yielded?.sid === at.sid && yielded.epoch === at.epoch
}

async function post($, path, body) {
  const res = await $.http.fetch(BASE + path, {
    method: 'POST', socketPath: agentSocket, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  })
  if (!res.ok) throw httpFailure(res)
  return JSON.parse(res.text)
}
