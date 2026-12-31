// Notice rows: the transcript row of a digest the cuejack plugin submitted,
// drawn by this companion plugin (docs/modules/claude-code-notice-rows.md).
// Run by `make check` with
// `claude plugin test`; the daemon is a mocked $.http.fetch with synthetic
// digests, the clock a mock. No session or model.
import { describe, expect, mock, test } from 'claude-code/testing'
import { HAND, picture } from '../hooks/card.js'
import { ASK } from '../hooks/ask.js'
import { PALETTE, colorsOf, duration } from '../hooks/look.jsx'
import { noticeOf, rowsOf } from '../hooks/notices.jsx'
import { ownerInputOf } from '../hooks/register.js'
import inputFiles from './fixtures/input-files.js'

const ROWS = { timeoutMs: 30_000 }
const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
const NOW = Date.parse('2026-12-07T10:00:30Z')
const DARK = PALETTE.dark
// A string matches any text that holds it; exact matches the leaf alone.
const exact = (t: string) => new RegExp('^' + t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$')

const notice = (kind: string, more: Record<string, unknown> = {}) => ({ id: 'n_' + kind, kind, payload: '', contextId: 'c', routeVersion: 1, createdAt: '2026-12-07T09:50:00.123456789Z', ...more })
const taskOf = (title: string, report?: Record<string, unknown>) => ({
  title, state: 'completed', executor: 'Ada', createdAt: '2026-12-07T09:00:00.5Z', ...(report ? { report: { commitCount: 0, createdAt: '2026-12-07T09:42:00Z', ...report } } : {}),
})
const RESULT = { evidence: 'visible', notice: notice('result', { outcome: 'succeeded', summary: 'Moved the notice rows.\nSecond line.', executor: 'Ada', taskId: 't1' }), harness: 'claude', task: taskOf('Notice rows', { commitCount: 3 }) }
const NOGO = { evidence: 'visible', notice: notice('result', { outcome: 'succeeded', verdict: 'NOGO', summary: 'Two defects.', executor: 'Rex', taskId: 't2' }),
  task: taskOf('Review notice rows', { findings: [
    { id: 'A', severity: 'P2', scenario: 'x' }, { id: 'B', severity: 'P1', scenario: 'y' }, { id: 'C', severity: 'P2', scenario: 'z' },
  ], findingsOmitted: 2 }) }
const APPROVAL = { evidence: 'visible', notice: notice('approval', { summary: 'Run git push?', executor: 'Ada', taskId: 't3', approvalId: 'apr_1' }), request: { wait: 'owner' }, task: taskOf('Push') }
const digest = (id: string, items: any[], more: Record<string, unknown> = {}) => ({ digestId: id, phase: 'delivered', createdAt: '2026-12-07T09:55:00Z', originator: 'claude:sid', items, ...more })

// The text is the agent-facing text the cuejack plugin submitted; it names the digest
// on its last line and says nothing the rows are drawn from.
const text = (id: string) => 'Cuejack: agent-facing text that the rows never read.\nA second line of it.\n(digest ' + id + ')'
const plugin = (id: string) => ({ text: text(id), origin: { kind: 'plugin', name: 'cuejack' }, isExpanded: false })

// engine, when set, is the engine's own drawing of a UserMessage row; sid
// is the session id; hold, when set, holds every digest read until it
// resolves (held() is called when a read reaches it); pictures is whether
// the terminal takes a blit of an Image.
type Daemon = { digests: Record<string, any>, down?: boolean, theme?: string, engine?: (text: string) => string,
  pictures?: boolean, blit?: (e: any) => any, sid?: string, hold?: Promise<void> | null, held?: () => void,
  // late holds one read back with the answer it already has.
  late?: Promise<void> | null,
  // rows are the conversation's rows after the prompt, as a turn's end reads them.
  rows?: any[], rowsFail?: boolean,
  // status is what a digest read answers instead; noStart raises no session.start.
  status?: number, noStart?: boolean }

async function start($: any, on: any, d: Daemon) {
  mock.env(on, {})
  mock.store(on)
  const clock = mock.clock(on, { now: NOW })
  const reads: string[] = []
  const flight = { now: 0, max: 0 } // digest reads in flight: now and the most at once
  on('session.id', () => ({ value: d.sid ?? 'sid' }))
  on('session.messages', () => {
    if (d.rowsFail) throw new Error('rows')
    return { value: d.rows ?? [] }
  })
  mock.session(on)
  on('turn.complete', ($: any, e: any) => ({ text: e.answer }))
  on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
  on('command.register', () => ({ value: undefined }))
  const debug: string[] = [] // the lines the plugin wrote to the debug log
  on('ui.log', ($: any, e: any) => {
    if (e.to === 'debug') debug.push(e.text)
    return { value: undefined }
  })
  on('ui.status', () => ({ value: undefined }))
  on('config.list', () => ({ value: [{ key: 'theme', value: d.theme ?? 'dark', kind: 'choice', label: 'Theme', provider: { plugin: 'engine', tier: 'core' }, isLocked: false }] }))
  on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
  const blits: any[] = []
  on('ui.blit', ($: any, e: any) => {
    blits.push(e)
    if (d.blit) return d.blit(e)
    return { value: d.pictures ? {} : { deny: 'the Image draws its alt here' } }
  })
  if (d.engine) on('ui.render', { component: 'UserMessage' }, ($: any, e: any) => ({ type: 'Text', props: {}, children: [d.engine!(e.props.text)] }))
  on('http.fetch', async ($: any, e: any) => {
    const url = String(e.url).replace('http://cuejack', '')
    const path = url.replace(/\?.*$/, '')
    if (path.startsWith('/v1/digests/')) {
      reads.push(url)
      expect(e.init.timeoutMs > 0).toBe(true)
      flight.max = Math.max(flight.max, ++flight.now)
      try {
        if (d.hold) {
          d.held?.()
          await d.hold
        }
      } finally {
        flight.now--
      }
      if (d.status) return reply(d.status, { error: { code: 'x', message: 'x' } })
      if (d.down) throw new Error('connect ENOENT')
      // As the daemon: a session key reads only its role's digests (here
      // every session is its own role).
      const view = d.digests[decodeURIComponent(path.slice('/v1/digests/'.length))]
      const who = new URL('http://x' + url).searchParams.get('originator')
      if (d.late) await d.late
      const own = view && (typeof view.originator !== 'string' || view.originator === who)
      return own ? reply(200, view) : reply(404, { error: { code: 'not_found', message: 'no digest has this id' } })
    }
    return reply(200, { tasks: [], providers: [] })
  })
  if (!d.noStart) await $.session.start({ cwd: '/tmp', surface: 'terminal', isInteractive: true })
  await clock.settle()
  return { clock, reads, flight, debug, blits }
}

const mount = ($: any, surface: string, props: any, columns = 100) => $.ui.mount({ plugin: 'cuejack-notices', surface, component: 'UserMessage', props, viewport: { columns, rows: 40 } })
const SURFACES = ['terminal', 'desktop'] as const
// wait lets the clock run, in the steps the plugin's own timers have.
const wait = async (clock: any, ms: number) => {
  for (let left = ms; left > 0; left -= 1000) await clock.advance(Math.min(left, 1000))
  await clock.settle()
}
// shown lets the live list be written after a drawing.
const shown = (clock: any) => wait(clock, 1000)
const isGold = async (row: any) => JSON.stringify(await row.drawn()).includes(DARK.gold)
const texts = async (row: any) => (await row.findAll({ type: 'Text' })).map((t: any) => t.text)
// png is the size and colour type of a PNG in base64.
const png = (text: string) => {
  const b = Uint8Array.fromBase64(text), v = new DataView(b.buffer)
  return { wide: v.getUint32(16), high: v.getUint32(20), type: b[25] }
}
// pixels reads a picture's colour at x, y, as card.js writes it: one stored block.
const pixels = (text: string) => {
  const b = Uint8Array.fromBase64(text), v = new DataView(b.buffer)
  const parts: Record<string, Uint8Array> = {}
  for (let at = 8; at < b.length; at += 12 + v.getUint32(at)) parts[String.fromCharCode(...b.subarray(at + 4, at + 8))] = b.subarray(at + 8, at + 8 + v.getUint32(at))
  const wide = v.getUint32(16)
  return (x: number, y: number) => {
    const c = parts.IDAT[7 + y * (wide + 1) + 1 + x]
    return [...parts.PLTE.subarray(c * 3, c * 3 + 3), parts.tRNS[c]].join(' ')
  }
}

describe('the quiet end', () => {
  const NO_REPLY = 'mcp__plugin_cuejack_cuejack__no_reply_needed'
  const call = (tool: string, input: object = {}) => ({ tool, input, isRunning: false, isErrored: false, isInterrupted: false })
  const group = ($: any, calls: object[], props: object = {}) => $.ui.mount({ plugin: 'cuejack-notices', surface: 'terminal', component: 'ToolGroup',
    props: { calls, isActive: false, isExpanded: false, isCallsOnly: true, ...props }, viewport: { columns: 100, rows: 40 } })
  test('one dim line with its note, under the line of other calls, and none in the full view', ROWS, async ($, on) => {
    on('ui.render', { component: 'ToolGroup' }, () => ({ type: 'Text', props: {}, children: ['Called cuejack'] }))
    await start($, on, { digests: {} })
    expect(await texts(await group($, [call(NO_REPLY, { note: 'sent to\n review' })]))).toEqual(['· no reply needed: sent to review'])
    expect(await texts(await group($, [call(NO_REPLY)]))).toEqual(['· no reply needed'])
    expect(await texts(await group($, [call(NO_REPLY, { note: '\u001b[31mred\u0007\u202e ' + '😀'.repeat(200) })]))).toEqual(['· no reply needed: [31mred ' + '😀'.repeat(192)])
    expect(await texts(await group($, [call('mcp__plugin_cuejack_cuejack__accept'), call(NO_REPLY)]))).toEqual(['Called cuejack', '· no reply needed'])
    // An error makes isCallsOnly false: the first of these two calls was refused.
    expect(await texts(await group($, [{ ...call(NO_REPLY), isErrored: true }, call(NO_REPLY)], { isCallsOnly: false }))).toEqual(['Called cuejack', '· no reply needed'])
    for (const row of [group($, [call('Read')]), group($, [call(NO_REPLY)], { isExpanded: true }), ...['isErrored', 'isRunning', 'isInterrupted'].map(k => group($, [{ ...call(NO_REPLY), [k]: true }]))]) expect(await texts(await row)).toEqual(['Called cuejack'])
  })
})

describe('a quiet turn', () => {
  const TOOLS = 'mcp__plugin_cuejack_cuejack__'
  const used = (id: string, tool = 'no_reply_needed', more: object = {}) => ({ tool_use_id: id, tool: TOOLS + tool, input: {}, text: 'Noted.', ...more })
  const says = (toolUses: any[], text = '') => ({ role: 'assistant', text, toolUses })
  const got = { role: 'user', text: '', toolUses: [], toolResults: [{ tool_use_id: 'a1', text: 'x', isError: false }] }
  const END = (note = 'sent to review') => [says([used('a1', 'task')]), got, says([used('a2', 'no_reply_needed', { input: { note } })]), got]
  const site = ($: any, component: string, requestId: string, props: object, more: object = {}) =>
    $.ui.mount({ plugin: 'cuejack-notices', surface: 'terminal', component, requestId, props, viewport: { columns: 100, rows: 40, isFullscreen: true }, ...more })
  const call = (id: string, name: string, input = {}) => ({ tool_use_id: id, tool: TOOLS + name, input, isRunning: false, isErrored: false, isInterrupted: false })
  // rowsOfTurn are the rows of the turn n: its card, its calls in one group, one alone, and "Baked for".
  const rowsOfTurn = async ($: any, n: string, more: object = {}, props: object = {}) => ({
    card: await site($, 'UserMessage', 'p' + n, { ...plugin('dgt_' + n), ...props }, more),
    group: await site($, 'ToolGroup', 'g' + n, { calls: [call(n + '1', 'task'), call(n + '2', 'no_reply_needed', { note: 'sent to review' })], isActive: false, isExpanded: false, isCallsOnly: true, ...props }, more),
    alone: await site($, 'ToolUse', n + '1', { ...call(n + '1', 'task'), isExpanded: false, ...props }, more),
    baked: await site($, 'TurnDuration', 'b' + n, { word: 'Baked', durationMs: 3000, isExpanded: false, ...props }, more),
  })
  const drawn = async (rows: any) => Object.fromEntries(await Promise.all(Object.entries(rows).map(async ([k, row]) => [k, await texts(row)])))
  const FULL = { group: ['TOOLS', '· no reply needed: sent to review'], alone: ['TOOL'], baked: ['BAKED'] }
  const GONE = { group: [], alone: [], baked: [] }
  const engines = (on: any) => { for (const [component, t] of [['ToolGroup', 'TOOLS'], ['ToolUse', 'TOOL'], ['TurnDuration', 'BAKED']]) on('ui.render', { component }, () => ({ type: 'Text', props: {}, children: [t] })) }
  const prompt = ($: any, uuid: string, words: string, origin: object = { kind: 'plugin', name: 'cuejack' }) =>
    $.session.append({ door: 'prompt', uuid, origin, message: { type: 'user', role: 'user', content: [{ type: 'text', text: words }] } })
  const ends = async ($: any, clock: any, n: string, more: object = {}) => {
    await $.turn.complete({ turnId: 't', reason: 'answer', answer: '', durationMs: 3000, isAborted: false, ...more })
    await $.session.append({ door: 'notice', uuid: 'b' + n, origin: { kind: 'engine' }, message: { type: 'system', name: 'turn_duration', content: [] } })
    await wait(clock, 2000)
  }
  // turn runs one turn of the digest n to its end and answers its rows.
  const turn = async ($: any, on: any, items: any[], rows: any[], more: object = {}, view: object = {}) => {
    engines(on)
    const { clock } = await start($, on, { digests: { dgt_a: digest('dgt_a', items, view) }, rows })
    await prompt($, 'pa', text('dgt_a'))
    const at = await rowsOfTurn($, 'a', more)
    const before = await drawn(at)
    await ends($, clock, 'a')
    return { clock, at, before, after: await drawn(at) }
  }

  test('once it ended, its card has two lines and its other rows none; a click opens it and closes it', ROWS, async ($, on) => {
    const { at, before, after } = await turn($, on, [NOGO], END())
    expect(before).toMatchObject(FULL)
    expect(before.card.some((t: string) => /1 P1/.test(t))).toBe(true)
    expect(after).toMatchObject(GONE)
    const small = after.card.filter((t: string) => t !== ' ')
    expect(small.filter((t: string) => /Rex|NOGO|Review|41m|sent to|P1|commit/.test(t))).toEqual(['Rex', 'NOGO', 'Review notice rows', '41m', '41m', 'sent to review'])
    await at.card.press({ key: 'open-0' })
    expect(await drawn(at)).toEqual(before)
    await at.card.press({ key: 'open-0' })
    expect(await drawn(at)).toEqual(after)
  })

  test('without a note it has what the report says, on one line', ROWS, async ($, on) => {
    const rows = [says([used('a2')]), got]
    expect((await turn($, on, [RESULT], rows)).after.card).toContain('Moved the notice rows. Second line.')
  })

  test('several notices have one line each and the note once', ROWS, async ($, on) => {
    const { after } = await turn($, on, [RESULT, NOGO], END())
    const all = after.card.join('|')
    for (const [word, n] of [['Notice rows', 1], ['Review notice rows', 1], ['sent to review', 1], ['notices', 0], ['P1', 0], ['Two defects', 0]] as const) expect(after.card.filter((t: string) => t === word || (n === 0 && t.includes(word))).length + ' ' + word).toBe(n + ' ' + word)
    expect(all).toContain('✕')
  })

  test('a notice that the owner had opened stays open', ROWS, async ($, on) => {
    engines(on)
    const { clock } = await start($, on, { digests: { dgt_a: digest('dgt_a', [RESULT]) }, rows: END() })
    await prompt($, 'pa', text('dgt_a'))
    const at = await rowsOfTurn($, 'a')
    await at.card.press({ key: 'open-0' })
    const before = await drawn(at)
    await ends($, clock, 'a')
    expect(await drawn(at)).toEqual(before)
    await at.card.press({ key: 'open-0' })
    expect(await drawn(at)).toMatchObject(GONE)
  })

  for (const [name, items, rows, view] of [
    ['with text before the call', [RESULT], [says([used('a2')], 'I did it.'), got], {}],
    ['with text after the call', [RESULT], [...END(), says([], 'One more thing.')], {}],
    ['with words of a person', [RESULT], [{ role: 'user', text: 'Wait', toolUses: [] }, ...END()], {}],
    ['whose call was refused', [RESULT], [says([used('a1', 'task'), used('a2', 'no_reply_needed', { isError: true })]), got], {}],
    ['whose call has no answer', [RESULT], [says([used('a1', 'task'), used('a2', 'no_reply_needed', { text: undefined })])], {}],
    ['that ended with another call', [RESULT], [says([used('a2'), used('a1', 'task')]), got], {}],
    ['with an approval that waits for the owner', [APPROVAL], END(), {}],
    ['with a request that waits for the agent', [RESULT, { ...APPROVAL, request: { wait: 'caller' } }], END(), {}],
    ['whose earlier call has no id', [RESULT], (([first, ...rest]) => [{ ...first, toolUses: [{ ...first.toolUses[0], tool_use_id: undefined }] }, ...rest])(END()), {}],
    ['with a notice that could not be read', [RESULT, { evidence: 'unreadable', notice: APPROVAL.notice }], END(), {}],
    ['with a notice of a kind not known here', [{ ...RESULT, notice: notice('verdict-wanted') }], END(), {}],
    ['with a notice that the read left out', [RESULT], END(), { omitted: 1 }],
  ] as [string, any[], any[], object][]) test('a turn ' + name + ' stays as it is', ROWS, async ($, on) => {
    const { before, after } = await turn($, on, items, rows, {}, view)
    // Only an owner's wait turns gold meanwhile, with its age.
    const card = (all: any) => all.card.filter((t: string) => !t.startsWith('waiting '))
    expect({ ...after, card: card(after) }).toEqual({ ...before, card: card(before) })
    expect(after).toMatchObject({ alone: ['TOOL'], baked: ['BAKED'] })
  })

  test('nothing changes on the main screen, where the screen is not known, on the desktop, and in the full view', ROWS, async ($, on) => {
    const { at } = await turn($, on, [RESULT], END())
    expect(await drawn(at)).toMatchObject(GONE)
    for (const row of Object.values(at)) await (row as any).unmount()
    for (const more of [{ viewport: { columns: 100, rows: 40, isFullscreen: false } }, { viewport: { columns: 100, rows: 40 } }, { surface: 'desktop', viewport: { columns: 100, rows: 40, isFullscreen: true } }]) {
      const card = await site($, 'UserMessage', 'pa', plugin('dgt_a'), more)
      expect((await texts(card)).some((t: string) => t.includes('3 commits'))).toBe(true)
      const group = await site($, 'ToolGroup', 'ga', { calls: [call('a2', 'no_reply_needed')], isActive: false, isExpanded: false, isCallsOnly: true }, more)
      expect(await texts(group)).toEqual(['· no reply needed'])
      for (const row of [card, group]) await row.unmount()
    }
    const whole = await drawn(await rowsOfTurn($, 'a', {}, { isExpanded: true }))
    expect(whole).toMatchObject({ group: ['TOOLS'], alone: ['TOOL'], baked: ['BAKED'] })
    expect(whole.card).toContain('What the agent read')
  })

  test('two prompts in one turn, another end than an answer, and a digest that cannot be read leave it as it is', ROWS, async ($, on) => {
    engines(on)
    const d: Daemon = { digests: Object.fromEntries(['a', 'b', 'c', 'd', 'e'].map(n => ['dgt_' + n, digest('dgt_' + n, [RESULT])])) }
    const { clock } = await start($, on, d)
    const run = async (n: string, more: object = {}) => {
      d.rows = JSON.parse(JSON.stringify(END()).replaceAll('"a1"', '"' + n + '1"').replaceAll('"a2"', '"' + n + '2"'))
      await prompt($, 'p' + n, text('dgt_' + n))
      const at = await rowsOfTurn($, n)
      await ends($, clock, n, more)
      return drawn(at)
    }
    await prompt($, 'pa', text('dgt_a'))
    expect(await run('b')).toMatchObject(FULL)
    expect(await run('c', { reason: 'aborted', isAborted: true })).toMatchObject(FULL)
    d.down = true
    expect(await run('d')).toMatchObject(FULL)
    d.down = false
    expect(await run('e')).toMatchObject(GONE)
  })

  test('it is small at once; "Baked for", which can come later or never, is drawn by then as no line', ROWS, async ($, on) => {
    engines(on)
    const { clock } = await start($, on, { digests: { dgt_a: digest('dgt_a', [RESULT]) }, rows: END() })
    await prompt($, 'pa', text('dgt_a'))
    const { baked, ...at } = await rowsOfTurn($, 'a')
    await baked.unmount()
    await $.turn.complete({ turnId: 't', reason: 'answer', answer: '', durationMs: 3000, isAborted: false } as any)
    await clock.settle()
    expect(await drawn(at)).toMatchObject({ group: [], alone: [] })
    await wait(clock, 5000)
    await $.session.append({ door: 'notice', uuid: 'ba', origin: { kind: 'engine' }, message: { type: 'system', name: 'turn_duration', content: [] } } as any)
    expect(await texts(await site($, 'TurnDuration', 'ba', { word: 'Baked', durationMs: 3000, isExpanded: false }))).toEqual([])
    expect(await texts(await site($, 'TurnDuration', 'other', { word: 'Baked', durationMs: 3000, isExpanded: false }))).toEqual(['BAKED'])
  })

  test('"Baked for" can come before the end is heard', ROWS, async ($, on) => {
    engines(on)
    const { clock } = await start($, on, { digests: { dgt_a: digest('dgt_a', [RESULT]) }, rows: END() })
    await prompt($, 'pa', text('dgt_a'))
    const at = await rowsOfTurn($, 'a')
    await $.session.append({ door: 'notice', uuid: 'ba', origin: { kind: 'engine' }, message: { type: 'system', name: 'turn_duration', content: [] } } as any)
    expect(await drawn(at)).toMatchObject(FULL)
    await $.turn.complete({ turnId: 't', reason: 'answer', answer: '', durationMs: 3000, isAborted: false } as any)
    await clock.settle()
    expect(await drawn(at)).toMatchObject(GONE)
  })

  test('a click on the card opens it and closes it, as one on the text', ROWS, async ($, on) => {
    const { at, before, after } = await turn($, on, [NOGO], END())
    await at.card.press({ key: 'card-0' })
    expect(await drawn(at)).toEqual(before)
    await at.card.press({ key: 'card-0' })
    expect(await drawn(at)).toEqual(after)
  })

  test('a turn that ends without an answer, or whose rows cannot be read, leaves nothing behind', ROWS, async ($, on) => {
    engines(on)
    const seen: string[] = []
    on('state.get', ($: any, e: any, next: any) => { seen.push(e.key); return next(e) })
    const d: Daemon = { digests: Object.fromEntries(['a', 'b', 'c'].map(n => ['dgt_' + n, digest('dgt_' + n, [RESULT])])), rows: END() }
    const { clock } = await start($, on, d)
    // reads says whether a row still looks for a turn: only a noted one reads `quiet`.
    const reads = async (id: string) => {
      seen.length = 0
      await (await site($, 'TurnDuration', id, { word: 'Baked', durationMs: 1, isExpanded: false })).unmount()
      return seen.includes('quiet')
    }
    for (const [n, more, fails] of [['a', { reason: 'aborted', isAborted: true }, false], ['b', {}, true]] as const) {
      await prompt($, 'p' + n, text('dgt_' + n))
      expect(await reads('p' + n)).toBe(true)
      d.rowsFail = fails
      await ends($, clock, n, more) // its duration comes after the end
      d.rowsFail = false
      for (const id of ['p' + n, 'b' + n]) expect(id + (await reads(id))).toBe(id + 'false')
    }
    // An end that is never heard: the next prompt ends what the turn noted.
    await prompt($, 'pc', text('dgt_c'))
    await prompt($, 'pd', 'Hello', { kind: 'composer' })
    expect(await reads('pc')).toBe(false)
  })

  test('at every width a line holds, its conclusion and its time are whole, and the title goes before the name is cut', ROWS, async ($, on) => {
    const LONG = { ...NOGO, notice: { ...NOGO.notice, executor: '测试人员甲乙丙丁戊己庚辛壬癸' }, task: { ...NOGO.task, title: '审查终端里安静的消息收成一行' } }
    const d: Daemon = { digests: { dgt_a: digest('dgt_a', [LONG]), dgt_b: digest('dgt_b', [LONG, RESULT]) } }
    engines(on)
    const { clock } = await start($, on, d)
    for (const n of ['a', 'b']) {
      d.rows = JSON.parse(JSON.stringify(END('图片下面那段长提示已经缩短 '.repeat(9))).replaceAll('"a1"', '"' + n + '1"').replaceAll('"a2"', '"' + n + '2"'))
      await prompt($, 'p' + n, text('dgt_' + n))
      await ends($, clock, n)
      for (const columns of [30, 40, 50, 80, 130, 300]) {
        const card = await site($, 'UserMessage', 'p' + n, plugin('dgt_' + n), { viewport: { columns, rows: 40, isFullscreen: true } })
        const cut = layout(await card.drawn(), columns)
        const all = await texts(card)
        const at = columns + ' ' + n + ' '
        for (const whole of ['NOGO', '41m']) expect(at + (all.includes(whole) && !cut.includes(whole))).toBe(at + 'true')
        // The name is cut only on a line without the title.
        const name = cut.some(t => t.startsWith('测试人员')), title = all.some((t: string) => t.startsWith('审查'))
        expect(at + (n === 'a' && name && title)).toBe(at + 'false')
        if (n === 'a') expect(at + title).toBe(at + (columns >= 50))
        await card.unmount()
      }
    }
  })
})

describe('notice rows', () => {
  test('one result: its name, title and figures, then the summary, never the text', ROWS, async ($, on) => {
    const { reads } = await start($, on, { digests: { dgt_a1: digest('dgt_a1', [RESULT]) } })
    for (const surface of SURFACES) {
      const row = await mount($, surface, plugin('dgt_a1'))
      expect(await row.find({ type: 'Text', text: exact('Notice rows') })).toBeDefined()
      expect((await row.find({ type: 'Text', text: exact('Ada') })).props.bold).toBe(true)
      // The figures stand apart from the title, so a long title is cut and they are not.
      expect(await row.find({ type: 'Text', text: exact('3 commits · 41m') })).toBeDefined()
      const summary = await row.find({ type: 'Text', text: exact('Moved the notice rows. Second line.') })
      expect(summary.props).toMatchObject({ color: DARK.muted, maxLines: 2 })
      expect(await row.find({ type: 'Text', text: /agent-facing|Cuejack|succeeded/ })).toBeUndefined()
      await row.unmount()
    }
    // The read names the session's originator, and the answer is kept.
    expect(reads).toEqual(['/v1/digests/dgt_a1?originator=claude%3Asid'])
  })

  test('a NOGO review shows its findings by severity and the gravest one', ROWS, async ($, on) => {
    await start($, on, { digests: { dgt_b2: digest('dgt_b2', [NOGO]) }, theme: 'light' })
    for (const surface of SURFACES) {
      const row = await mount($, surface, plugin('dgt_b2'))
      expect((await row.find({ type: 'Text', text: exact('NOGO') })).props.color).toBe(PALETTE.light.fail)
      expect(await row.find({ type: 'Text', text: exact('1 P1 · 2 P2 · +2 more · 41m') })).toBeDefined()
      expect((await row.find({ type: 'Text', text: exact('Two defects.') })).props.maxLines).toBe(1)
      expect(await row.find({ type: 'Text', text: exact('P1  y') })).toBeDefined()
      expect(await row.find({ type: 'Text', text: exact('P2  x') })).toBeUndefined()
      await row.unmount()
    }
  })

  // Gold is the daemon's word that only the owner can act (request.wait),
  // for every kind; a request the caller can answer is calm.
  test('gold only when the request waits for the owner', ROWS, async ($, on) => {
    const ask = (kind: string, wait: string) => ({ ...APPROVAL, notice: { ...APPROVAL.notice, kind }, request: { wait } })
    const cases = ['approval', 'question', 'uncertain'].flatMap(kind => ['owner', 'caller', 'unknown'].map(wait => ({ kind, wait })))
    const digests = Object.fromEntries(cases.map((c, i) => ['dgt_c' + i, digest('dgt_c' + i, [ask(c.kind, c.wait)])]))
    const { clock } = await start($, on, { digests: { ...digests, dgt_d1: digest('dgt_d1', [RESULT, ask('approval', 'caller'), ask('question', 'owner')]) } })
    for (const [i, c] of cases.entries()) {
      const row = await mount($, 'terminal', plugin('dgt_c' + i))
      const word = c.kind[0].toUpperCase() + c.kind.slice(1)
      await shown(clock)
      expect((await row.find({ type: 'Text', text: exact(word) })).props.color).toBe(c.wait === 'owner' ? DARK.needs : DARK.info)
      // Only the owner's wait is read again, so only it has an age.
      expect((await row.findAll({ type: 'Text', text: exact('waiting 10m') })).length > 0).toBe(c.wait === 'owner')
      expect(JSON.stringify(await row.drawn()).includes(DARK.gold)).toBe(c.wait === 'owner')
      await row.unmount()
    }
    const row = await mount($, 'terminal', plugin('dgt_d1'))
    await shown(clock)
    expect(await row.find({ type: 'Text', text: exact('1 needs you · 1 waiting · 1 done') })).toBeDefined()
    await row.unmount()
  })

  test('a settled request turns grey and says its outcome, in a row already drawn', ROWS, async ($, on) => {
    const d: Daemon = { digests: { dgt_e1: digest('dgt_e1', [APPROVAL]) } }
    const { clock, reads } = await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_e1'))
    await shown(clock)
    expect((await row.find({ type: 'Text', text: exact('Approval') })).props.color).toBe(DARK.needs)
    d.digests.dgt_e1 = digest('dgt_e1', [{ ...APPROVAL, request: { choice: 'allowed-once', by: 'owner', end: 'answered' } }])
    await wait(clock, 11_000)
    expect((await row.find({ type: 'Text', text: exact('Approval') })).props.color).toBe(DARK.t3)
    expect(await row.find({ type: 'Text', text: exact('allowed once by you') })).toBeDefined()
    expect(await row.find({ type: 'Text', text: /waiting/ })).toBeUndefined()
    expect(await isGold(row)).toBe(false)
    // Nothing is open any more: it is not read again.
    const settled = reads.length
    await wait(clock, 120_000)
    expect(reads.length).toBe(settled)
    await row.unmount()
  })

  // Most requests are the caller's to answer: their rows follow too.
  test('a request the agent answers turns grey at the next read; one that becomes the owner\'s turns gold', ROWS, async ($, on) => {
    const ask = (request: any) => [{ ...APPROVAL, request }]
    const d: Daemon = { digests: { dgt_e2: digest('dgt_e2', ask({ wait: 'unknown' })), dgt_e3: digest('dgt_e3', ask({ wait: 'caller' })) } }
    const { clock, reads } = await start($, on, d)
    const answered = await mount($, 'terminal', plugin('dgt_e2'))
    const escalated = await mount($, 'terminal', plugin('dgt_e3'))
    await shown(clock)
    for (const row of [answered, escalated]) {
      expect((await row.find({ type: 'Text', text: exact('Approval') })).props.color).toBe(DARK.info)
      expect(await row.find({ type: 'Text', text: /waiting/ })).toBeUndefined() // no number that could stand still
    }
    d.digests.dgt_e2.items = ask({ choice: 'rejected', by: 'agent', end: 'answered' })
    d.digests.dgt_e3.items = ask({ wait: 'owner' })
    await wait(clock, 11_000)
    expect((await answered.find({ type: 'Text', text: exact('Approval') })).props.color).toBe(DARK.t3)
    expect(await answered.find({ type: 'Text', text: exact('rejected') })).toBeDefined()
    expect(await isGold(escalated)).toBe(true)
    // The settled one is not read again, the open one is.
    const before = reads.length
    await wait(clock, 30_000)
    expect(new Set(reads.slice(before).map(x => x.replace(/^.*(dgt_\w+).*$/, '$1')))).toEqual(new Set(['dgt_e3']))
    await answered.unmount()
    await escalated.unmount()
  })

  test('a ninth open digest, whoever it waits for, pushes out the oldest', ROWS, async ($, on) => {
    const ids = Array.from({ length: 9 }, (_, i) => 'dgt_9' + i)
    const d: Daemon = { digests: Object.fromEntries(ids.map((id, i) =>
      [id, digest(id, [{ ...APPROVAL, request: { wait: i === 8 ? 'caller' : 'owner' } }], { createdAt: '2026-12-07T09:0' + i + ':00.000000000Z' })])) }
    const { clock, reads } = await start($, on, d)
    const rows: any[] = []
    for (const id of ids.slice(0, 8)) rows.push(await mount($, 'terminal', plugin(id)))
    await shown(clock)
    expect(await Promise.all(rows.map(isGold))).toEqual(Array(8).fill(true))
    rows.push(await mount($, 'terminal', plugin(ids[8])))
    await shown(clock)
    expect(await Promise.all(rows.map(isGold))).toEqual([false, ...Array(7).fill(true), false])
    const before = reads.length
    await wait(clock, 11_000)
    expect(reads.slice(before).map(x => x.replace(/^.*(dgt_\w+).*$/, '$1')).sort()).toEqual(ids.slice(1))
    for (const row of rows) await row.unmount()
  })

  test('several notices: the owner\'s first, counts, one line each in columns', ROWS, async ($, on) => {
    const { clock } = await start($, on, { digests: { dgt_d4: digest('dgt_d4', [RESULT, { ...NOGO, notice: { ...NOGO.notice, machine: 'mbp' } }, APPROVAL], { omitted: 1 }) } })
    for (const surface of SURFACES) {
      const row = await mount($, surface, plugin('dgt_d4'))
      await shown(clock)
      expect(await row.find({ type: 'Text', text: exact('4 notices') })).toBeDefined()
      expect(await row.find({ type: 'Text', text: exact('1 needs you · 1 NOGO · 1 done') })).toBeDefined()
      expect(await row.find({ type: 'Text', text: exact('Rex@mbp') })).toBeDefined()
      const all = await texts(row)
      const at = (t: string) => all.indexOf(t)
      expect(at('Push') < at('Notice rows') && at('Notice rows') < at('Review notice rows')).toBe(true)
      expect(await row.find({ type: 'Text', text: exact('P1  y') })).toBeDefined()
      expect(await row.find({ type: 'Text', text: /\+1 not shown/ })).toBeDefined()
      expect(await row.find({ type: 'Text', text: /Moved the notice rows|Two defects|Run git push/ })).toBeUndefined()
      await row.unmount()
    }
  })

  test('a task from another agent names that agent and reads as a message does', ROWS, async ($, on) => {
    const of = (kind: string, more: any) => ({ evidence: 'visible', notice: notice(kind, more), task: taskOf('Sort the backlog') })
    await start($, on, { digests: {
      dgt_b1: digest('dgt_b1', [of('assigned', { from: 'claude-cli-1', fromName: 'desk', text: 'Please sort the backlog.' })]),
      dgt_b2: digest('dgt_b2', [of('cancelling', { from: 'claude-cli-1', detail: 'No longer needed.' })]),
      dgt_b3: digest('dgt_b3', [{ ...of('assigned', { from: 'claude-cli-1', text: 'The first part' }), cut: ['text'] }]),
      dgt_b4: digest('dgt_b4', [of('assigned', { from: 'a' }), of('assigned', { from: 'a' }), of('cancelling', { from: 'a' })]),
    } })
    const one = (await texts(await mount($, 'terminal', plugin('dgt_b1')))).join(' ')
    for (const t of ['desk', 'task', 'Sort the backlog', 'Please sort the backlog.']) expect(one).toContain(t)
    for (const t of ['assigned', 'new task', 'cut']) expect(one).not.toContain(t)
    const two = (await texts(await mount($, 'terminal', plugin('dgt_b2')))).join(' ')
    for (const t of ['claude-cli-1', 'stop work', 'No longer needed.']) expect(two).toContain(t)
    expect((await texts(await mount($, 'terminal', plugin('dgt_b3')))).join(' ')).toContain('The first part … (cut; ctrl+o shows more)')
    expect((await texts(await mount($, 'terminal', plugin('dgt_b4')))).join(' ')).toContain('2 to do · 1 to stop')
  })

  test('what a schedule sends has the clock, its name and one word in a group', ROWS, async ($, on) => {
    const metadata = { from: 'schedule:sch_1', fromName: 'Namek', schedule: { id: 'sch_1', name: 'look-again', setBy: 'the owner' } }
    const timer = (more = {}) => ({ evidence: 'visible', notice: notice('message', { message: { parts: [{ kind: 'text', text: 'Read the build.' }], metadata } }), ...more })
    const about = (more = {}) => ({ evidence: 'visible', notice: notice('schedule', { scheduleId: 'sch_1', scheduleName: 'look-again', detail: 'It missed a run.' }), ...more })
    const agent = { evidence: 'visible', notice: notice('message', { message: { parts: [{ kind: 'text', text: 'Hi.' }], metadata: { from: 'h1' } } }) }
    await start($, on, { digests: {
      dgt_c1: digest('dgt_c1', [timer()]), dgt_c2: digest('dgt_c2', [about()]), dgt_c3: digest('dgt_c3', [timer({ cut: ['message'] })]),
      dgt_c4: digest('dgt_c4', [about({ cut: ['detail'] })]), dgt_c5: digest('dgt_c5', [agent, timer(), about()]), dgt_c6: digest('dgt_c6', [timer(), timer()]),
    } })
    const said = async (id: string) => (await texts(await mount($, 'terminal', plugin(id)))).join(' ')
    const one = await said('dgt_c1')
    for (const t of ['◷', 'look-again', 'timer', 'Read the build.']) expect(one).toContain(t)
    for (const t of ['Namek', '@', 'message', 'cut']) expect(one).not.toContain(t)
    const two = await said('dgt_c2')
    for (const t of ['◷', 'look-again', 'schedule', 'It missed a run.']) expect(two).toContain(t)
    expect(await said('dgt_c3')).toContain('Read the build. … (cut; ctrl+o shows more)')
    expect(await said('dgt_c4')).toContain('It missed a run. … (cut; ctrl+o shows more)')
    expect(await said('dgt_c5')).toContain('1 message · 2 scheduled')
    const lost = noticeOf({ evidence: 'visible', cut: ['message'], notice: { ...agent.notice, kind: 'undeliverable' } }, NOW)
    expect(lost.summary).toBe('Hi. … (cut)') // the agent's text has only the failure
    const all = await said('dgt_c6')
    expect(all).toContain('2 notices scheduled')
    // One look for both, and its picture is not the envelope's.
    const [a, b] = [timer(), about()].map(item => noticeOf(item, NOW))
    expect([a.face, a.mark, a.tone, a.quiet]).toEqual(['timer', '◷', 'info', false])
    expect([b.face, b.mark, b.tone, b.quiet]).toEqual([a.face, a.mark, a.tone, a.quiet])
    const [clock, envelope] = ['timer', 'message'].map(face => picture([{ face, harness: '', finalizer: false, up: false }]).png)
    expect(clock).not.toBe(envelope)
  })

  test('a message that was not delivered names whom it was for and says its own words', ROWS, async ($, on) => {
    const dropped = (more = {}, cut: string[] = []) => ({ evidence: 'visible', cut, harness: 'claude', task: taskOf('Sort the backlog'),
      notice: notice('dropped', { messageEnd: 'not-delivered', taskId: 't1', executor: 'Theemin', text: 'Also check the log.', detail: 'Your message msg_1 was not delivered: the task ended.', ...more }) })
    await start($, on, { digests: { dgt_e1: digest('dgt_e1', [dropped()]), dgt_e2: digest('dgt_e2', [dropped(), RESULT]) } })
    const one = (await texts(await mount($, 'terminal', plugin('dgt_e1')))).join(' ')
    for (const t of ['Theemin', 'not delivered', 'Also check the log.']) expect(one).toContain(t)
    for (const t of ['dropped', 'Sort the backlog', 'msg_1']) expect(one).not.toContain(t)
    expect((await texts(await mount($, 'terminal', plugin('dgt_e2')))).join(' ')).toContain('1 done · 1 not delivered')
    const m = noticeOf(dropped({}, ['text']), NOW)
    expect([m.face, m.mark, m.quiet, m.summary]).toEqual(['message', '@', true, 'Also check the log. … (cut)'])
    // A message to another machine's task has only the sentence.
    const away = noticeOf({ evidence: 'visible', notice: notice('dropped', { messageEnd: 'not-delivered', detail: 'Your message was not sent.' }) }, NOW)
    expect([away.who, away.word, away.summary]).toEqual(['an agent', 'not delivered', 'Your message was not sent.'])
    const peer = (more = {}) => noticeOf({ evidence: 'visible', notice: notice('undeliverable', { ...more, message: { parts: [], metadata: { from: 'me', fromName: 'desk', to: 'h2', toName: 'Bea' } } }) }, NOW)
    // Without the daemon's word that it was not delivered, it may have been read.
    for (const [end, word] of [['not-delivered', 'not delivered'], ['not-acknowledged', 'not acknowledged'], [undefined, 'not acknowledged']]) {
      const m = peer({ messageEnd: end })
      expect([m.who, m.word, m.sum]).toEqual(['Bea', word, word])
    }
  })

  test('the head of a group names what it holds and how it ended', ROWS, async ($, on) => {
    const of = (kind: string, request?: any, more = {}) => ({ evidence: 'visible', notice: notice(kind, { executor: 'Ada', ...more }), ...(request ? { request } : {}), task: taskOf('T') })
    const ended = (kind: string, choice: string, by?: string) => of(kind, { choice, by, end: 'answered' })
    const done = of('result', undefined, { outcome: 'succeeded' })
    const heads: [any[], string, string, number?][] = [
      [[ended('approval', 'allowed-once'), ended('approval', 'allowed-once')], '2 approvals', 'allowed once'],
      [[ended('approval', 'allowed-once', 'owner'), ended('approval', 'allowed-once', 'owner')], '2 approvals', 'allowed once by you'],
      [[ended('approval', 'allowed-once'), ended('approval', 'rejected'), ended('approval', 'allowed-always', 'owner')], '3 approvals', '2 allowed · 1 rejected'],
      [[ended('approval', 'allowed-once'), ended('approval', 'allowed-always')], '2 approvals', 'allowed'],
      [[ended('question', 'answered'), ended('question', 'declined')], '2 questions', '1 answered · 1 declined'],
      [[of('approval', { wait: 'caller' }), of('approval', { wait: 'unknown' })], '2 approvals', 'waiting'],
      [[of('approval', { end: 'withdrawn' }), of('approval', { choice: 'allowed-once' })], '2 approvals', '1 withdrawn · 1 allow once chosen'],
      [[done, done], '2 results', 'done'],
      [[done, ended('approval', 'allowed-once'), of('idle'), of('canceled')], '4 notices', '1 no report · 1 done · 1 allowed · 1 canceled'],
      [[of('undeliverable', undefined, { messageEnd: 'not-acknowledged' }), of('undeliverable', undefined, { messageEnd: 'not-acknowledged' })], '2 notices', 'not acknowledged'],
      [[of('undeliverable', undefined, { messageEnd: 'not-acknowledged' }), of('undeliverable', undefined, { messageEnd: 'not-delivered' }), of('dropped', undefined, { messageEnd: 'not-delivered' })], '3 notices', '1 not acknowledged · 2 not delivered'],
      [[of('a_new_kind'), of('another')], '2 notices', 'other'],
      [[done, done], '3 notices', '2 done', 1],
    ]
    const message = of('message', undefined, { message: { parts: [{ kind: 'text', text: 'Hi.' }], metadata: { from: 'h1' } } })
    heads.push([[message, message], '2 messages', ''])
    await start($, on, { digests: Object.fromEntries(heads.map(([items, , , omitted], i) => ['dgt_a' + i, digest('dgt_a' + i, items, omitted ? { omitted } : {})])) })
    for (const [i, [, count, sums]] of heads.entries()) {
      const row = await mount($, 'terminal', plugin('dgt_a' + i))
      const all = await texts(row)
      expect(all.slice(all.indexOf(count), all.indexOf(count) + (sums ? 2 : 1))).toEqual(sums ? [count, sums] : [count])
      // Without a word of the head's own, each message still has its line's.
      if (!sums) expect(all.filter((t: string) => t === 'message').length).toBe(2)
      await row.unmount()
    }
  })

  test('an approval shows each field of its input on its own line, with its name', ROWS, async ($, on) => {
    const lines = 'command: echo hello\ndescription: timeout: 5'
    const ask = { ...APPROVAL, notice: { ...APPROVAL.notice, summary: lines }, request: { wait: 'caller' } }
    const untitled = { ...ask, task: undefined }
    await start($, on, { digests: { dgt_ab: digest('dgt_ab', [ask]), dgt_ac: digest('dgt_ac', [untitled, RESULT]) } })
    const one = await mount($, 'terminal', plugin('dgt_ab'))
    expect((await one.find({ type: 'Text', text: /command: echo hello/ })).text).toBe(lines)
    await one.unmount()
    // A closed row of a list has one line.
    const many = await mount($, 'terminal', plugin('dgt_ac'))
    expect(await texts(many)).toContain('command: echo hello · description: timeout: 5')
    await many.unmount()
    expect(noticeOf({ ...ask, request: { end: 'lost' }, notice: { ...ask.notice, detail: 'It was lost.' } }, NOW).summary).toBe('It was lost.')
  })

  test('idle, a message and a canceled notice', ROWS, async ($, on) => {
    const IDLE = { evidence: 'visible', notice: notice('idle', { executor: 'Miram', summary: 'The turn ended without a report.' }), task: taskOf('Review zips') }
    const MESSAGE = { evidence: 'visible', notice: notice('message', { machine: 'mbp', message: { parts: [{ kind: 'text', text: 'Pulled 1234567.' }], metadata: { from: 'h1', fromName: 'store' } } }) }
    const CANCELED = { evidence: 'visible', notice: notice('canceled', { executor: 'Ancha' }), task: taskOf('Review stock-inventory') }
    await start($, on, { digests: { dgt_a7: digest('dgt_a7', [IDLE]), dgt_b7: digest('dgt_b7', [MESSAGE]), dgt_c7: digest('dgt_c7', [CANCELED]) } })
    for (const surface of SURFACES) {
      let row = await mount($, surface, plugin('dgt_a7'))
      expect(await row.find({ type: 'Text', text: exact('Miram') })).toBeDefined()
      expect((await row.find({ type: 'Text', text: exact('no report') })).props.color).toBe(DARK.caution)
      await row.unmount()
      row = await mount($, surface, plugin('dgt_b7'))
      expect(await row.find({ type: 'Text', text: exact('store@mbp') })).toBeDefined()
      expect(await row.find({ type: 'Text', text: exact('Pulled 1234567.') })).toBeDefined()
      await row.unmount()
      row = await mount($, surface, plugin('dgt_c7'))
      expect((await row.find({ type: 'Text', text: exact('Ancha') })).props).toMatchObject({ color: DARK.t3, bold: false })
      await row.unmount()
    }
  })

  test('ctrl+o: every notice whole, then the text the agent read', ROWS, async ($, on) => {
    await start($, on, { digests: { dgt_e5: digest('dgt_e5', [NOGO]) }, engine: t => 'engine: ' + t })
    for (const surface of SURFACES) {
      const row = await mount($, surface, { ...plugin('dgt_e5'), isExpanded: true })
      for (const t of ['P1  y', 'P2  x', 'P2  z', 'Two defects.', 'What the agent read']) expect(await row.find({ type: 'Text', text: exact(t) })).toBeDefined()
      expect((await row.find({ type: 'Text', text: exact(text('dgt_e5')) })).props.color).toBe(DARK.t3)
      expect(await row.find({ type: 'Text', text: /^engine: / })).toBeUndefined()
      await row.unmount()
    }
  })

  test('a click opens one notice, and again closes it; only on a terminal', ROWS, async ($, on) => {
    const other = { ...NOGO, notice: { ...NOGO.notice, summary: 'Another review.' } }
    await start($, on, { digests: { dgt_e7: digest('dgt_e7', [NOGO, other]) } })
    const row = await mount($, 'terminal', plugin('dgt_e7'))
    const opened = async () => (await texts(row)).filter((t: string) => t === 'P2  x' || /Two defects|Another review/.test(t))
    expect(await opened()).toEqual([])
    await row.press({ key: 'open-1' })
    expect(await opened()).toEqual(['Another review.', 'P2  x'])
    await row.press({ key: 'open-1' })
    expect(await opened()).toEqual([])
    await row.unmount()
    const desktop = await mount($, 'desktop', plugin('dgt_e7'))
    expect(await desktop.findAll({ type: 'Button' })).toHaveLength(0)
    await desktop.unmount()
  })

  test('a narrow terminal shows half the hand', ROWS, async ($, on) => {
    await start($, on, { digests: { dgt_f2: digest('dgt_f2', Array.from({ length: 6 }, () => RESULT)) } })
    const row = await mount($, 'terminal', plugin('dgt_f2'), 60)
    expect(JSON.stringify(await row.drawn()).match(/"tile-\d"/g)?.length).toBe(3)
    await row.unmount()
  })

  test('falls back to the engine\'s row when the digest cannot be read, and draws again once it can', ROWS, async ($, on) => {
    const d: Daemon = { digests: {}, down: true, engine: t => 'engine: ' + t }
    const { reads } = await start($, on, d)
    const engine = async (props: any) => {
      const row = await mount($, 'terminal', props)
      expect(await row.find({ type: 'Text', text: /^engine: / })).toBeDefined()
      expect(await row.find({ type: 'Text', text: /Notice rows/ })).toBeUndefined()
      await row.unmount()
    }
    await engine(plugin('dgt_f6')) // daemon down
    d.down = false
    await engine(plugin('dgt_f6')) // unknown digest
    await engine({ ...plugin('dgt_f6'), origin: { kind: 'composer' } }) // the person's own prompt
    await engine({ ...plugin('dgt_f6'), origin: { kind: 'plugin', name: 'other' } })
    await engine({ ...plugin('x'), text: 'no digest here' })
    d.digests.dgt_f6 = digest('dgt_f6', [{ evidence: 'unreadable', notice: notice('result') }])
    // A failure was not kept: the next drawing reads again.
    const row = await mount($, 'terminal', plugin('dgt_f6'))
    expect(await row.find({ type: 'Text', text: exact('unreadable notice') })).toBeDefined()
    await row.unmount()
    expect(reads.length).toBe(3)
  })
})

// FIELD is synthetic with the shape of a field digest that drew raw:
// eight results, reviews with GO and NOGO and findings, a
// notice with a detail, an item whose summary the read cut, long
// multi-line Chinese summaries, routeVersion, settings, report.acceptedAt.
const LONG = Array.from({ length: 6 }, (_, i) => '第' + (i + 1) + '段：合成的总结文字，用来测试很长的多行内容，不含任何真实工作文本。'.repeat(4)).join('\n')
const fieldItem = (i: number) => ({
  evidence: 'visible',
  ...(i === 5 ? { cut: ['summary'] } : {}),
  notice: notice('result', {
    id: 'ntc_f' + i, payload: 'task', taskId: 'task_f' + i, contextId: 'ctx_f', attemptId: 'att_f' + i, state: 'completed', outcome: 'succeeded',
    carriesReport: true, head: '5f6113a7771d', executor: 'Exec' + i, profile: i % 2 ? 'codex-review' : 'claude-impl', routeVersion: 1,
    summary: i === 5 ? '' : LONG, ...(i % 2 ? { verdict: i % 4 === 1 ? 'NOGO' : 'GO' } : {}), ...(i === 3 ? { detail: '合成的说明。' } : {}),
  }),
  task: {
    title: '合成任务 ' + i, state: 'completed', executor: 'Exec' + i, profile: 'claude-impl', createdAt: '2026-12-07T09:00:00Z',
    settings: { basis: 'effective', provider: 'claude', profile: 'claude-impl', model: 'opus', modelName: 'Opus 5.5', effort: 'medium' },
    report: {
      branch: 'cuejack/synthetic-' + i, commitCount: i % 3, createdAt: '2026-12-07T09:46:24.526519000Z', acceptedAt: '2026-12-07T10:32:09.139811000Z',
      ...(i % 2 ? { findings: Array.from({ length: i % 4 + 1 }, (_, k) => ({ id: 'F' + k, severity: k ? 'P2' : 'P1', location: 'src/x.go:' + k, scenario: '【合成】场景' + k })) } : {}),
    },
  },
})
const FIELD = { ...digest('dgt_f8', Array.from({ length: 8 }, (_, i) => fieldItem(i))), phase: 'handed', handedAt: '2026-12-07T10:31:17.752183000Z', originatorHandle: 'claude-cli-0' }

describe('notice reads', () => {
  test('a session change during the read draws the engine\'s row, not the old session\'s notices', ROWS, async ($, on) => {
    let release = () => {}
    const d: Daemon = { digests: { dgt_aa1: digest('dgt_aa1', [RESULT]) }, engine: t => 'engine: ' + t }
    d.hold = new Promise<void>(resolve => { release = resolve })
    d.held = () => {
      d.sid = 'sid2' // /clear or a new id while the read waits
      release()
    }
    await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_aa1'))
    expect(await row.find({ type: 'Text', text: /^engine: / })).toBeDefined()
    expect(await row.find({ type: 'Text', text: exact('Ada') })).toBeUndefined()
    await row.unmount()
  })

  test('an answer of the wrong shape is a failed read: not kept, read again', ROWS, async ($, on) => {
    const d: Daemon = { digests: {}, engine: t => 'engine: ' + t }
    const { reads } = await start($, on, d)
    const bad = [{ digestId: 'dgt_bb1' }, { digestId: 'dgt_bb1', items: null }, { digestId: 'dgt_bb1', items: { a: 1 } }, { digestId: 'dgt_bb1', items: [null] }]
    for (const answer of bad) {
      d.digests.dgt_bb1 = answer
      const row = await mount($, 'terminal', plugin('dgt_bb1'))
      expect(await row.find({ type: 'Text', text: /^engine: / })).toBeDefined()
      await row.unmount()
    }
    d.digests.dgt_bb1 = digest('dgt_bb1', [RESULT])
    const row = await mount($, 'terminal', plugin('dgt_bb1'))
    expect(await row.find({ type: 'Text', text: exact('Ada') })).toBeDefined()
    await row.unmount()
    expect(reads.length).toBe(bad.length + 1)
    // A valid empty list is kept: it draws the engine's row and is not read again.
    d.digests.dgt_bb2 = digest('dgt_bb2', [])
    for (let i = 0; i < 2; i++) {
      const empty = await mount($, 'terminal', plugin('dgt_bb2'))
      expect(await empty.find({ type: 'Text', text: /^engine: / })).toBeDefined()
      await empty.unmount()
    }
    expect(reads.length).toBe(bad.length + 2)
  })

  // A resumed session draws its whole history at once: at most 16 reads
  // run, and a row past them waits for one, so every row has its notice.
  test('a read in flight is joined, at most 16 run, and rows past them wait', ROWS, async ($, on) => {
    let release = () => {}
    const d: Daemon = { digests: {}, engine: t => 'engine: ' + t }
    const ids = Array.from({ length: 40 }, (_, i) => 'dgt_c' + i.toString(16).padStart(2, '0'))
    for (const id of ids) d.digests[id] = digest(id, [RESULT])
    const { clock, reads, flight } = await start($, on, d)
    d.hold = new Promise<void>(resolve => { release = resolve })
    const first = mount($, 'terminal', plugin(ids[0]))
    const others = ids.slice(1).map(id => mount($, 'terminal', plugin(id)))
    const again = mount($, 'terminal', plugin(ids[0]))
    await Promise.resolve()
    release()
    const rows = await Promise.all([first, ...others, again])
    await clock.settle()
    expect(flight.max).toBe(16)
    expect(reads.filter(r => r.includes(ids[0] + '?')).length).toBe(1)
    expect(reads.length).toBe(ids.length) // each digest read once
    for (const row of rows) expect(await row.find({ type: 'Text', text: exact('Ada') })).toBeDefined()
    for (const row of rows) await row.unmount()
  })

  // Past 16 running and 96 waiting, a row draws the engine's row unread.
  test('at most 96 reads wait', ROWS, async ($, on) => {
    let release = () => {}
    const d: Daemon = { digests: {}, engine: t => 'engine: ' + t }
    const ids = Array.from({ length: 113 }, (_, i) => 'dgt_9' + i.toString(16).padStart(2, '0'))
    for (const id of ids) d.digests[id] = digest(id, [RESULT])
    const { clock, reads } = await start($, on, d)
    d.hold = new Promise<void>(resolve => { release = resolve })
    const mounting = ids.slice(0, 112).map(id => mount($, 'terminal', plugin(id)))
    await clock.settle()
    const last = await mount($, 'terminal', plugin(ids[112]))
    expect(await last.find({ type: 'Text', text: /^engine: / })).toBeDefined()
    release()
    const rows = await Promise.all(mounting)
    await clock.settle()
    expect(reads.length).toBe(112)
    expect(await rows[111].find({ type: 'Text', text: exact('Ada') })).toBeDefined()
    for (const row of [...rows, last]) await row.unmount()
  })

  // The engine aborts the calls of a drawing it drops for a newer one: the
  // newer drawing, which joined that read, reads itself, once.
  test('a drawing that joined a failed read reads once itself', ROWS, async ($, on) => {
    let release = () => {}
    const d: Daemon = { digests: { dgt_e4: digest('dgt_e4', [RESULT]) }, engine: t => 'engine: ' + t, down: true }
    const { clock, reads } = await start($, on, d)
    d.hold = new Promise<void>(resolve => { release = resolve })
    const mounting = [1, 2, 3].map(() => mount($, 'terminal', plugin('dgt_e4')))
    await clock.settle()
    expect(reads.length).toBe(1)
    release()
    const rows = await Promise.all(mounting)
    expect(reads.length).toBe(2)
    for (const row of rows) await row.unmount()
  })

  // This plugin runs here alone: nothing of the cuejack plugin's own code or
  // state is there.
  test('gold needs an answer in each round: without one it goes, with one it is back', ROWS, async ($, on) => {
    const d: Daemon = { digests: { dgt_a1: digest('dgt_a1', [APPROVAL]) } }
    const { clock } = await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_a1'))
    const stops: Partial<Daemon>[] = [{ down: true }, { status: 503 }, { hold: new Promise(() => {}) }]
    for (const [i, stop] of stops.entries()) {
      await wait(clock, 45_000)
      expect([i, await isGold(row)]).toEqual([i, true])
      Object.assign(d, stop)
      await wait(clock, 16_000) // a round, and the bound of its reads
      expect([i, await isGold(row)]).toEqual([i, false])
      expect((await row.find({ type: 'Text', text: exact('Approval') })).props.color).toBe(DARK.info)
      expect(await row.find({ type: 'Text', text: /waiting/ })).toBeUndefined()
      Object.assign(d, { down: false, status: undefined, hold: null })
    }
    await row.unmount()
  })

  test('without the session\'s own loop nothing is ever gold', ROWS, async ($, on) => {
    const { clock, reads } = await start($, on, { digests: { dgt_a9: digest('dgt_a9', [APPROVAL]) }, noStart: true })
    const row = await mount($, 'terminal', plugin('dgt_a9'))
    await wait(clock, 30_000)
    expect(await isGold(row)).toBe(false)
    expect(reads.length).toBe(1)
    await row.unmount()
  })

  test('of a hundred open digests the eight newest are gold and read again, by the ledger\'s nine digits', ROWS, async ($, on) => {
    const d: Daemon = { digests: {} }
    // All in one millisecond; drawn from the newest to the oldest.
    const ids = Array.from({ length: 100 }, (_, i) => 'dgt_b' + i.toString(16).padStart(2, '0'))
    ids.forEach((id, i) => { d.digests[id] = digest(id, [APPROVAL], { createdAt: '2026-12-07T09:00:00.123' + String(456000 + i) + 'Z' }) })
    const { clock, reads, flight } = await start($, on, d)
    const rows = await Promise.all(ids.toReversed().map(id => mount($, 'terminal', plugin(id))))
    await shown(clock)
    const golds = async () => (await Promise.all(rows.map(isGold))).map((g, i) => g ? 99 - i : -1).filter(i => i >= 0)
    const newest = [99, 98, 97, 96, 95, 94, 93, 92]
    expect(await golds()).toEqual(newest)
    const first = reads.length
    await wait(clock, 10_500)
    const asked = new Set(reads.slice(first).map(x => x.replace(/^.*(dgt_\w+).*$/, '$1')))
    for (const i of newest) expect(asked.has(ids[i])).toBe(true)
    expect(flight.max <= 16).toBe(true)
    // The daemon stops answering: no gold is left anywhere.
    d.status = 503
    await wait(clock, 16_000)
    expect(await golds()).toEqual([])
    // Every request is settled: none comes back, and the reading ends.
    d.status = undefined
    for (const id of ids) d.digests[id].items = [{ ...APPROVAL, request: { choice: 'rejected', by: 'agent', end: 'answered' } }]
    await wait(clock, 21_000)
    expect(await golds()).toEqual([])
    const last = reads.length
    await wait(clock, 60_000)
    expect(reads.length).toBe(last)
    for (const x of rows) await x.unmount()
  })

  test('a round that ends after its session did writes nothing', ROWS, async ($, on) => {
    let release = () => {}
    const d: Daemon = { digests: { dgt_a7: digest('dgt_a7', [APPROVAL]) } }
    const { clock, reads } = await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_a7'))
    await shown(clock)
    d.late = new Promise<void>(resolve => { release = resolve })
    await wait(clock, 10_500) // the round's read is in flight, with the old answer
    await $.session.end({ reason: 'resume', sessionId: 'sid', resume: { id: 'sid' } })
    d.late = null
    d.digests.dgt_a7 = digest('dgt_a7', [{ ...APPROVAL, request: { end: 'withdrawn' } }])
    const again = await mount($, 'terminal', plugin('dgt_a7'))
    release()
    await clock.settle()
    const after = reads.length
    await wait(clock, 30_000)
    for (const x of [row, again]) expect(await isGold(x)).toBe(false)
    expect(await again.find({ type: 'Text', text: exact('withdrawn') })).toBeDefined()
    expect(reads.length).toBe(after)
    for (const x of [row, again]) await x.unmount()
  })

  test('the reads that waited for an ended session leave their places', ROWS, async ($, on) => {
    let release = () => {}
    const d: Daemon = { digests: {}, engine: t => 'engine: ' + t }
    const ids = Array.from({ length: 112 }, (_, i) => 'dgt_8' + i.toString(16).padStart(2, '0'))
    for (const id of [...ids, 'dgt_8ff']) d.digests[id] = digest(id, [RESULT])
    const { clock } = await start($, on, d)
    d.hold = new Promise<void>(resolve => { release = resolve })
    const old = ids.map(id => mount($, 'terminal', plugin(id)))
    await clock.settle()
    await $.session.end({ reason: 'resume', sessionId: 'sid', resume: { id: 'sid' } })
    const fresh = mount($, 'terminal', plugin('dgt_8ff'))
    await clock.settle()
    release()
    const row = await fresh
    expect(await row.find({ type: 'Text', text: exact('Ada') })).toBeDefined()
    for (const x of [row, ...await Promise.all(old)]) await x.unmount()
  })

  test('a digest the session lost goes, and an answer asked for before cannot bring it back', ROWS, async ($, on) => {
    const d: Daemon = { digests: { dgt_d5: digest('dgt_d5', [APPROVAL]) }, engine: t => 'engine: ' + t }
    const { clock, reads } = await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_d5'))
    await shown(clock)
    // A reread is in flight with the old answer when the digest is lost: the
    // next one waits for it, so the last word is the last asked.
    let release = () => {}
    d.late = new Promise<void>(resolve => { release = resolve })
    await wait(clock, 10_500)
    d.late = null
    d.status = 404
    release()
    await wait(clock, 11_000)
    expect(await row.find({ type: 'Text', text: /^engine: / })).toBeDefined()
    const before = reads.length
    await wait(clock, 60_000)
    expect(reads.length).toBe(before)
    await row.unmount()
  })

  test('what began before a session ended counts for nothing in the same id again', ROWS, async ($, on) => {
    let release = () => {}
    const d: Daemon = { digests: { dgt_d8: digest('dgt_d8', [APPROVAL]) }, engine: t => 'engine: ' + t }
    const { reads } = await start($, on, d)
    d.late = new Promise<void>(resolve => { release = resolve })
    const old = mount($, 'terminal', plugin('dgt_d8'))
    while (!reads.length) await Promise.resolve()
    await $.session.end({ reason: 'resume', sessionId: 'sid', resume: { id: 'sid' } })
    d.late = null
    d.digests.dgt_d8 = digest('dgt_d8', [{ ...APPROVAL, request: { end: 'withdrawn' } }])
    const row = await mount($, 'terminal', plugin('dgt_d8'))
    release()
    const ended = await old
    const again = await mount($, 'terminal', plugin('dgt_d8'))
    for (const x of [row, again]) expect(await x.find({ type: 'Text', text: exact('withdrawn') })).toBeDefined()
    expect(await isGold(ended)).toBe(false)
    expect(reads.length).toBe(2)
    for (const x of [ended, row, again]) await x.unmount()
  })

  // A daemon that cannot answer causes no read loop while it is down.
  test('a failed read is not tried again by itself', ROWS, async ($, on) => {
    const d: Daemon = { digests: { dgt_e1: digest('dgt_e1', [RESULT]) }, engine: t => 'engine: ' + t, down: true }
    const { clock, reads } = await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_e1'))
    await clock.settle()
    expect(await row.find({ type: 'Text', text: /^engine: / })).toBeDefined()
    expect(reads.length).toBe(1)
    await row.unmount()
  })

  // A field digest that drew raw: its shape and size are not the cause
  // (the read, rowsOf and the trees draw it here).
  test('a digest of the field shape draws its notice rows', ROWS, async ($, on) => {
    const { reads } = await start($, on, { digests: { dgt_f8: FIELD } })
    const text = 'Cuejack: 8 notice(s). This delivery needs no ack.\n' + LONG + '\n(digest dgt_f8)'
    for (const surface of SURFACES) {
      const row = await mount($, surface, { ...plugin('dgt_f8'), text })
      expect(await row.find({ type: 'Text', text: exact('8 results') })).toBeDefined()
      expect(await row.find({ type: 'Text', text: exact('Exec1') })).toBeDefined()
      await row.unmount()
    }
    expect(reads.length).toBe(1)
  })

  // The engine's own row hides why a row fell back: the debug log says it,
  // with the read's failure, and how long each drawing took.
  test('each drawing says in the debug log what it drew and why', ROWS, async ($, on) => {
    const d: Daemon = { digests: { dgt_e2: digest('dgt_e2', [RESULT]), dgt_e3: digest('dgt_e3', [RESULT], { originator: 'claude:other' }) }, engine: t => 'engine: ' + t }
    const { clock, debug } = await start($, on, d)
    for (const id of ['dgt_e2', 'dgt_e3']) {
      const row = await mount($, 'terminal', plugin(id))
      await clock.settle()
      await row.unmount()
    }
    expect(debug).toContain('cuejack-notices: row dgt_e2: notice rows, tile in 0 ms')
    expect(debug).toContain('cuejack-notices: digest dgt_e3 as claude:sid: read failed: HTTP 404')
    expect(debug).toContain("cuejack-notices: row dgt_e3: the engine's row (not read) in 0 ms")
  })
})

describe('notice cards', () => {
  // The terminal is asked once by a blit of an unseen Image; the tile
  // stands until it says yes, then the drawn row has the picture in the
  // same cells.
  test('tiles until the terminal says it paints pictures, then one picture', ROWS, async ($, on) => {
    const { clock, blits } = await start($, on, { digests: { dgt_a1: digest('dgt_a1', [RESULT]), dgt_a2: digest('dgt_a2', [RESULT, NOGO, APPROVAL]) }, pictures: true })
    const row = await mount($, 'terminal', plugin('dgt_a1'))
    expect((await row.findAll({ type: 'Box', key: 'tile-0' })).length).toBe(1)
    expect((await row.find({ type: 'Image', key: ASK })).props).toMatchObject({ columns: 1, rows: 1, alt: ' ' })
    await clock.advance(100)
    await clock.settle()
    expect(blits).toHaveLength(1)
    const card = await row.find({ type: 'Image', key: 'cards' })
    expect(card.props).toMatchObject({ columns: 3, rows: 2, alt: '✓' })
    expect(png(card.props.source.png)).toEqual({ wide: 48, high: 68, type: 3 })
    expect(await row.find({ type: 'Box', key: 'tile-0' })).toBeUndefined()
    expect(await row.find({ type: 'Image', key: ASK })).toBeUndefined()
    // The next rows are pictures at once, and nobody asks again.
    const many = await mount($, 'terminal', plugin('dgt_a2'))
    await shown(clock)
    expect((await many.find({ type: 'Box', key: 'cards' })).props.width).toBe(8)
    expect((await many.find({ type: 'Image', key: 'cards' })).props).toMatchObject({ columns: 8, rows: 2, alt: '! ✓ ✕' })
    await clock.advance(5000)
    expect(blits).toHaveLength(1)
    await row.unmount()
    await many.unmount()
  })

  test('a terminal that denies keeps the tile; other surfaces draw a mark and are not asked', ROWS, async ($, on) => {
    const d: Daemon = { digests: { dgt_b1: digest('dgt_b1', [RESULT]) } }
    const { clock, blits } = await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_b1'))
    const before = JSON.stringify(await row.drawn())
    // A hand of tiles has the picture's width, so its swap moves no text.
    for (const [n, width, tiles] of [[2, 7, 2], [4, 11, 3], [5, 13, 3], [9, 21, 5]]) {
      const id = 'dgt_b0' + n
      d.digests[id] = digest(id, Array.from({ length: n }, () => RESULT))
      const hand = await mount($, 'terminal', plugin(id))
      expect((await hand.find({ type: 'Box', key: 'cards' })).props.width).toBe(width)
      expect(JSON.stringify(await hand.drawn()).match(/"tile-\d"/g)?.length).toBe(tiles)
      await hand.unmount()
    }
    await clock.advance(10_000)
    await clock.settle()
    expect(JSON.stringify(await row.drawn())).toBe(before)
    expect(blits.length).toBe(5)
    await row.unmount()
    const desktop = await mount($, 'desktop', plugin('dgt_b1'))
    expect((await desktop.find({ type: 'Text', text: exact('✓') })).props.color).toBe(DARK.live)
    expect(JSON.stringify(await desktop.drawn())).not.toMatch(/backgroundColor|"Image"/)
    await clock.advance(5000)
    expect(blits.length).toBe(5)
    await desktop.unmount()
  })

  test('the row drawn last is asked, and an answer of a session that ended counts for nothing', ROWS, async ($, on) => {
    let first = ''
    const d: Daemon = { digests: { dgt_c1: digest('dgt_c1', [RESULT]), dgt_c2: digest('dgt_c2', [RESULT]), dgt_c3: digest('dgt_c3', [RESULT]) } }
    d.blit = e => {
      first ||= e.requestId
      return { value: e.requestId === first ? { deny: 'not mounted' } : {} }
    }
    const { clock } = await start($, on, d)
    const one = await mount($, 'terminal', plugin('dgt_c1'))
    await clock.advance(40)
    await clock.settle()
    const two = await mount($, 'terminal', plugin('dgt_c2')) // while the first one is still asked
    await clock.advance(400)
    await clock.settle()
    expect((await two.find({ type: 'Image', key: 'cards' })).props.columns).toBe(3)
    await one.unmount()
    await two.unmount()
  })

  test('a late yes of a session that ended is not kept, also when its id is back', ROWS, async ($, on) => {
    let answer = (_: any) => {}
    const d: Daemon = { digests: { dgt_c4: digest('dgt_c4', [RESULT]) } }
    d.blit = () => new Promise(resolve => { answer = resolve })
    const { clock } = await start($, on, d)
    const row = await mount($, 'terminal', plugin('dgt_c4'))
    await clock.advance(40)
    await clock.settle()
    const late = answer
    await $.session.end({ reason: 'resume', sessionId: 'sid', resume: { id: 'sid' } })
    d.blit = () => ({ value: { deny: 'no' } })
    late({ value: {} })
    await clock.settle()
    const next = await mount($, 'terminal', plugin('dgt_c4'))
    expect(await next.find({ type: 'Box', key: 'tile-0' })).toBeDefined()
    await row.unmount()
    await next.unmount()
  })

  test('a hand is one bounded picture; the logo, the rim and the lift change it', () => {
    const card = (more = {}) => ({ face: 'ok', harness: 'claude', finalizer: false, up: false, ...more })
    const one = picture([card()])
    for (const more of [{ harness: 'codex' }, { harness: 'antigravity' }, { harness: 'zed' }, { harness: '' }, { finalizer: true }, { face: 'nogo' }]) expect(picture([card(more)]).png).not.toBe(one.png)
    // Harnesses with one initial share a picture; an unknown name's other sign is "?".
    expect(picture([card({ harness: 'zed' })])).toBe(picture([card({ harness: 'zulu' })]))
    expect(picture([card({ harness: '重' })])).toBe(picture([card({ harness: '' })]))
    expect(picture([card(), card()]).png).not.toBe(picture([card(), card({ up: true })]).png)
    const most = picture(Array.from({ length: 40 }, () => card()))
    expect(most.columns).toBe(21)
    expect(HAND).toBe(8)
    expect(png(most.png)).toEqual({ wide: 336, high: 68, type: 3 })
    expect(most.png.length < 33_000).toBe(true)
    expect(one.png.length < 6000).toBe(true)
  })

  test('a bound approval shows its neighbour at its clear margin, and no star is cut', () => {
    const hand = (...faces: string[]) => pixels(picture(faces.map(face => ({ face, harness: 'codex' }))).png)
    const [ok, bound] = [hand('ok', 'message'), hand('ok', 'ask')]
    // Column 40 is the next card's first: the message's own, but the paper beside the bound card.
    expect(bound(40, 20)).toBe(bound(38, 20))
    expect(ok(40, 20)).not.toBe(ok(38, 20))
    // The neighbour's lower star is gone whole: nothing of its orange is left.
    const orange = (at: string) => Number(at.split(' ')[0]) - Number(at.split(' ')[2]) > 40
    expect(orange(bound(8, 11))).toBe(true)
    for (let y = 40; y < 68; y++) for (let x = 30; x < 48; x++) expect(orange(bound(x, y))).toBe(false)
    // A card at work under the next one has neither its lower star nor its frame's right line; alone, both.
    const busy = hand('working', 'message')
    const work = hand('working') // two pixels higher than in a hand
    expect(work(37, 28)).not.toBe(work(36, 28))
    expect(work(38, 56)).not.toBe(work(30, 53))
    for (let y = 12; y < 54; y++) for (let x = 37; x < 40; x++) expect(busy(x, y)).toBe(busy(36, y))
    for (let y = 53; y < 62; y++) for (let x = 32; x < 40; x++) expect(busy(x, y)).toBe(busy(31, y))
    // A bound card under the next one has the frame's lower line to its end, no star.
    const under = hand('approval', 'message')
    const alone = hand('approval') // two pixels higher than in a hand
    expect(under(20, 12)).toBe(alone(20, 10))
    expect(under(38, 30)).toBe(under(30, 30))
    expect(alone(38, 30)).not.toBe(alone(30, 30))
  })
})

// cellsOf counts as the terminal does, for the layout check.
const cells = (t: string) => [...t].reduce((n, ch) => n + (/[\u2e80-\ua4cf\uac00-\ud7a3\uff00-\uff60]/.test(ch) ? 2 : 1), 0)
const kids = (n: any): any[] => n == null || n === false ? [] : Array.isArray(n) ? n.flatMap(kids) : typeof n === 'object' && !n.type ? kids(n.children) : [n]
const textOf = (n: any): string => kids(n).map(k => typeof k === 'object' ? textOf(k.children ?? k.props?.children) : String(k)).join('')

// layout checks a drawn tree in width cells: in each row the parts that do
// not shrink fit, and it returns the texts that are cut there (a text that
// truncates and is wider than its place).
function layout(node: any, width: number, cut: string[] = []): string[] {
  if (typeof node !== 'object' || node === null) return cut
  const p = node.props ?? {}
  const inside = (typeof p.width === 'number' ? Math.min(p.width, width) : width) - (p.paddingLeft ?? 0) - (p.paddingRight ?? 0)
  const children = kids(node.children ?? p.children)
  if (node.type === 'Text') {
    if (p.wrap === 'truncate-end' && cells(textOf(node)) > inside) cut.push(textOf(node))
    return cut
  }
  if (node.type === 'Box' && p.flexDirection === 'row') {
    const fixed = (k: any) => {
      const q = k.props ?? {}
      const own = typeof q.width === 'number' ? q.width : k.type === 'Image' ? q.columns : q.width === '100%' ? 0 : q.flexGrow || q.flexShrink ? 0 : cells(textOf(k))
      return own + (q.marginLeft ?? 0)
    }
    const gaps = (p.columnGap ?? 0) * Math.max(0, children.length - 1)
    const used = children.reduce((n, k) => n + fixed(k), gaps)
    if (used > inside) throw new Error('a row of ' + used + ' cells in ' + inside + ': ' + textOf(node))
    children.forEach((k, i) => { // a cut text in a column keeps a gap to the next one
      const q = k.props ?? {}
      const [only, ...more] = kids(k.children ?? q.children)
      if (typeof q.width !== 'number' || only?.type !== 'Text' || more.length || !children[i + 1]) return
      const gap = (q.paddingRight ?? 0) + (children[i + 1].props?.marginLeft ?? 0)
      if (only.props?.wrap === 'truncate-end' && cells(textOf(only)) > q.width - gap && gap === 0) throw new Error('no gap after ' + textOf(only))
    })
    for (const k of children) layout(k, k.props?.flexGrow || k.props?.flexShrink ? inside - used : fixed(k) - (k.props?.marginLeft ?? 0) || inside, cut)
    return cut
  }
  for (const k of children) layout(k, node.type === 'Button' ? inside - 1 : inside, cut)
  return cut
}

describe('notice layout', () => {
  const WIDTHS = [40, 60, 79, 80, 120, 200, 300]
  const TITLE = '重构结账页面的购物车与支付流程，并补齐端到端测试和设计走查'.repeat(3) + '完'
  const WORDS = '购物车与支付流程已经拆开，端到端测试补齐了十二条。'.repeat(6) + '末'
  const findings = [1, 2, 3].map(n => ({ id: 'F' + n, severity: 'P' + n, location: 'src/checkout/dialog.tsx:' + n, scenario: '场景'.repeat(40) + n }))
  const LONGEST = { ...NOGO, notice: { ...NOGO.notice, executor: 'Vindemiatrix', machine: 'mbp', summary: WORDS }, task: { title: TITLE, state: 'completed', createdAt: '2026-11-01T00:00:00Z', report: { commitCount: 12, createdAt: '2026-11-24T00:05:00Z', findings, findingsOmitted: 2 } } }
  const SETTLED = { ...APPROVAL, notice: { ...APPROVAL.notice, executor: 'Vindemiatrix', machine: 'mbp' }, request: { choice: 'allowed-once', by: 'owner', end: 'answered' }, task: taskOf(TITLE) }
  const WAITS = { ...SETTLED, request: { wait: 'owner' } }
  const TALK = { evidence: 'visible', notice: notice('message', { machine: 'mbp', message: { parts: [{ kind: 'text', text: WORDS }], metadata: { fromName: '一个名字很长的编排者会话主线' } } }) }
  const ODD = { evidence: 'visible', notice: notice('result', { outcome: 'an outcome this plugin does not know', executor: 'Ada' }), task: taskOf(TITLE) }
  const ENDED = { ...SETTLED, request: { end: 'completed' } }
  const ALL = [LONGEST, ENDED, SETTLED, WAITS, TALK, ODD, RESULT]

  test('at every width the fixed fields fit and the conclusion is whole', ROWS, async ($, on) => {
    const digests: Record<string, any> = { dgt_ff: digest('dgt_ff', ALL) }
    ALL.forEach((item, i) => { digests['dgt_f' + i] = digest('dgt_f' + i, [item]) })
    const { clock } = await start($, on, { digests })
    for (const width of WIDTHS) {
      for (const id of Object.keys(digests)) {
        const row = await mount($, 'terminal', plugin(id), width)
        await shown(clock)
        const cut = layout(await row.drawn(), width)
        const all = (await texts(row)).join('\n')
        const must = id === 'dgt_ff' ? ['NOGO', '1 P1 · 1 P2 · 1 P3 · +2 more', 'allowed once by you', 'completed elsewhere', 'waiting 1', 'message'] : []
        // A wide window shows more of a long title, up to its edge.
        if (id === 'dgt_f0') expect([width, cut.some(x => x.includes(TITLE.slice(-9)))]).toEqual([width, width < 300])
        for (const t of must) {
          expect([width, t, all.includes(t)]).toEqual([width, t, true])
          expect([width, t, cut.some(x => x.includes(t))]).toEqual([width, t, false])
        }
        await row.unmount()
      }
    }
  })

  test('open means whole: by a click and by ctrl+o nothing is cut, alone and in a list', ROWS, async ($, on) => {
    const digests: Record<string, any> = { dgt_ff: digest('dgt_ff', ALL) }
    ALL.forEach((item, i) => { digests['dgt_f' + i] = digest('dgt_f' + i, [item]) })
    await start($, on, { digests })
    for (const width of [40, 79, 80, 200]) {
      for (const [id, view] of Object.entries(digests)) {
        const byKey = await mount($, 'terminal', { ...plugin(id), isExpanded: true }, width)
        const byClick = await mount($, 'terminal', plugin(id), width)
        for (let i = 0; i < view.items.length; i++) await byClick.press({ key: 'open-' + i })
        for (const row of [byKey, byClick]) {
          expect([width, id, layout(await row.drawn(), width)]).toEqual([width, id, []])
          const all = (await texts(row)).join('\n')
          for (const item of view.items) {
            const m = noticeOf(item, NOW)
            for (const t of [m.who, m.word, m.title, m.summary, ...m.figures.map(f => f.text), ...m.findings.map((f: any) => f.scenario)]) expect(all).toContain(t)
          }
        }
        for (let i = 0; i < view.items.length; i++) await byClick.press({ key: 'open-' + i }) // closed again for the next width
        await byKey.unmount()
        await byClick.unmount()
      }
    }
  })
})

describe('notice model', () => {
  // A good end and gold are only what the daemon said, in the words and in
  // the picture that is drawn.
  test('missing, contrary or unknown evidence is never a check or gold', () => {
    const face = (kind: string, more = {}, item = {}, live = true) => noticeOf({ evidence: 'visible', notice: notice(kind, more), ...item }, NOW, live)
    const of = (m: any) => picture([m]).png
    const good = of(face('result', { outcome: 'succeeded' }))
    expect(face('result', { outcome: 'succeeded' })).toMatchObject({ face: 'ok', mark: '✓', tone: 'live' })
    for (const more of [{}, { outcome: null }, { outcome: '' }, { outcome: 'maybe' }, { outcome: 'succeeded', verdict: 'PASS' }]) {
      const m = face('result', more)
      expect(m).toMatchObject({ face: 'unreadable', mark: '?', tone: 't3' })
      expect(of(m)).not.toBe(good)
    }
    expect(face('result', { outcome: 'failed', state: 'failed', detail: 'The finalizer ended canceled without a report.' }))
      .toMatchObject({ face: 'fail', word: 'failed', summary: 'The finalizer ended canceled without a report.' })
    expect(face('result', { outcome: 'failed', verdict: 'GO' }).face).toBe('fail')
    for (const kind of ['approval', 'question', 'uncertain']) {
      const gold = of(face(kind, {}, { request: { wait: 'owner' } }))
      for (const request of [undefined, null, {}, { wait: 'caller' }, { wait: 'unknown' }, { wait: 'someone' }]) {
        const m = face(kind, {}, { request })
        expect(m.needs).toBe(false)
        expect(of(m)).not.toBe(gold)
      }
      // Off the live list nothing is gold, whatever the view says.
      expect(of(face(kind, {}, { request: { wait: 'owner' } }, false))).not.toBe(gold)
    }
  })

  test('the recorded answer and who made it, or another end with the notice\'s own detail', () => {
    const of = (request: any, more = {}) => noticeOf({ evidence: 'visible', notice: notice('question', { summary: 'Which?', ...more }), request }, NOW, true)
    expect([
      { choice: 'declined', by: 'agent' }, { choice: 'allowed-once', by: 'owner' }, { choice: 'declined', by: 'agent', end: 'answered' },
      { choice: 'allowed-once', by: 'owner', end: 'answered' }, { choice: 'allowed-once', end: 'answered' }, { choice: 'rejected', by: 'policy', end: 'answered' },
      { end: 'answered' }, { end: 'completed' }, { end: 'closed' }, { end: 'canceled' }, { end: 'a new end' },
    ].map(request => of(request).figures.map((f: any) => f.text).join(' · '))).toEqual([
      'decline chosen', 'allow once chosen by you', 'declined',
      'allowed once by you', 'allowed once', 'rejected',
      'answered', 'completed elsewhere', 'session closed', 'canceled', 'a new end',
    ])
    expect(of({ end: 'lost' }, { detail: 'Your answer was not delivered.' }).summary).toBe('Your answer was not delivered.')
    expect(of({ choice: 'declined', by: 'agent', end: 'answered' }, { detail: 'x' }).summary).toBe('Which?')
  })

  test('faces, words and tones come from typed fields only', () => {
    const of = (kind: string, more = {}, item = {}) => noticeOf({ evidence: 'visible', notice: notice(kind, more), ...item }, NOW, true)
    expect(of('idle', { executor: 'Ada' })).toMatchObject({ face: 'idle', word: 'no report', tone: 'caution', who: 'Ada' })
    expect(of('question')).toMatchObject({ face: 'query', word: 'Question', tone: 'info', needs: false })
    expect(of('question', {}, { request: { wait: 'owner' } })).toMatchObject({ face: 'question', tone: 'needs', needs: true })
    expect(of('uncertain', {}, { request: { end: 'resolved' } })).toMatchObject({ face: 'was-uncertain', quiet: true, needs: false, figures: [{ tone: 't3', text: 'resolved', minor: false }] })
    expect(of('result', { outcome: 'failed' })).toMatchObject({ face: 'fail', word: 'failed', tone: 'fail' })
    expect(of('result', { verdict: 'GO', outcome: 'succeeded' }, { harness: 'codex', finalizer: true })).toMatchObject({ face: 'go', word: 'GO', harness: 'codex', finalizer: true })
    expect(of('interrupted')).toMatchObject({ face: 'canceled', word: 'interrupted', quiet: true })
    expect(of('message', { message: { parts: [{ kind: 'text', text: '\nHello\nthere' }], metadata: { from: 'h1', fromName: 'Bea' } } }))
      .toMatchObject({ face: 'message', word: 'message', summary: 'Hello there', who: 'Bea', title: '' })
    expect(noticeOf({ evidence: 'gone', notice: notice('result', { outcome: 'succeeded' }) }, NOW).figures).toEqual([{ tone: 't3', text: 'gone', minor: false }])
    expect(noticeOf({ evidence: 'unreadable', notice: { id: 'n' } }, NOW)).toMatchObject({ face: 'unreadable', quiet: true })
    expect(rowsOf({ items: [] }, NOW)).toBe(null)
    expect(colorsOf('light-daltonized')).toBe(PALETTE.light)
    expect(colorsOf(undefined)).toBe(PALETTE.dark)
    expect([duration(30_000), duration(5 * 60_000), duration(120 * 60_000), duration(125 * 60_000)]).toEqual(['<1m', '5m', '2h', '2h 5m'])
  })
})

describe('owner rows', () => {
  const id = 'inp_' + 'ab'.repeat(16)

  test('the marker line is read in its form now and before', () => {
    for (const [line, device] of [['[From the user, iPhone · abababab]', 'iPhone'],
      ['[From the user, iPhone · abababab]\n[The user\'s phone shows ```mermaid blocks as diagrams.]', 'iPhone'], ['[From the user]', ''], ['[From the user · abababab]', ''],
      ['[From the user on device "Ada\'s \\"13\\"", through Cuejack · ' + id + ']', 'Ada\'s "13"'], ['[From the user, through Cuejack]', '']]) {
      expect(ownerInputOf(line + '\n\nhi\nthere')).toEqual({ device, text: 'hi\nthere', files: [] })
    }
    for (const text of ['hi', 'x [From the user]\n\nhi', '[From the user] hi', '[From the user, a]b]\n\nhi']) expect(ownerInputOf(text)).toBe(null)
  })

  test('the files that Cuejack names at the end are not the owner\'s words; a similar text elsewhere is', () => {
    for (const c of inputFiles.cases) expect(ownerInputOf(c.given)).toEqual({ device: c.device, text: c.text, files: c.line })
    // A list that the count does not confirm stays as it is.
    const one = inputFiles.cases[0]!.given, body = one.slice(one.indexOf('\n\n') + 2)
    const removed = body.replace(/- .*$/, '- photo-1.png: removed (7 days passed)')
    for (const [mark, text] of [['', body], [' · 2 files', body], [' · 1 file', removed]]) {
      expect(ownerInputOf('[From the user' + mark + ']\n\n' + text)).toEqual({ device: '', text, files: [] })
    }
  })

  test('the files are one dim line under the text, cut to the width; ctrl+o adds what the agent read', ROWS, async ($, on) => {
    await start($, on, { digests: {}, engine: text => 'engine:' + text })
    const row = (at: number, more = {}, columns = 100) => mount($, 'terminal',
      { text: inputFiles.cases[at]!.given, origin: { kind: 'plugin', name: 'cuejack', asUser: true }, isExpanded: false, ...more }, columns)
    const one = await row(0)
    expect(await one.find({ type: 'Text', text: exact('engine:' + inputFiles.cases[0]!.text) })).toBeTruthy()
    expect((await one.find({ type: 'Text', text: exact('  photo-1.png · 825 KB') }))?.props.dimColor).toBe(true)
    expect(await one.find({ type: 'Text', text: /files\/in|read-only/ })).toBeFalsy()
    await one.unmount()
    const cut = await row(1, {}, 30)
    expect(await cut.find({ type: 'Text', text: exact('  a (1 KB).png · 12 bytes, bu…') })).toBeTruthy()
    await cut.unmount()
    const alone = await row(2)
    expect(await alone.find({ type: 'Text', text: exact('  a.png · 5 bytes') })).toBeTruthy()
    expect(await alone.find({ type: 'Text', text: /engine:/ })).toBeFalsy()
    await alone.unmount()
    const at = (name: string) => inputFiles.cases.findIndex(c => c.name === name)
    const pasted = await row(at('the same pasted block alone, no upload'))
    expect(await pasted.find({ type: 'Text', text: exact('engine:' + inputFiles.cases[4]!.text) })).toBeTruthy()
    expect(await pasted.find({ type: 'Text', text: /old\.png · / })).toBeFalsy()
    await pasted.unmount()
    const spaces = await row(at('names that differ only in their spaces'))
    expect(await spaces.find({ type: 'Text', text: exact('  a  b.png · 12 bytes, a b.png · 12 bytes,    · 12 bytes') })).toBeTruthy()
    await spaces.unmount()
    const open = await row(0, { isExpanded: true })
    expect(await open.find({ type: 'Text', text: exact('What the agent read') })).toBeTruthy()
    expect(await open.find({ type: 'Text', text: exact(inputFiles.cases[0]!.given) })).toBeTruthy()
    await open.unmount()
  })

  test('an owner message is the engine\'s row without the line, under its device; only from the cuejack plugin', ROWS, async ($, on) => {
    await start($, on, { digests: {}, engine: text => 'engine:' + text })
    const props = (text: string, name = 'cuejack') => ({ text, origin: { kind: 'plugin', name, asUser: true }, isExpanded: false })
    const phone = await mount($, 'terminal', props('[From the user, iPhone · abababab]\n\nhello'))
    expect(await phone.find({ type: 'Text', text: exact('engine:hello') })).toBeTruthy()
    expect((await phone.find({ type: 'Text', text: /iPhone/ }))?.props.dimColor).toBe(true)
    await phone.unmount()
    const mac = await mount($, 'terminal', props('[From the user · abababab]\n\nhello'))
    expect(await mac.find({ type: 'Text', text: exact('engine:hello') })).toBeTruthy()
    await mac.unmount()
    const other = await mount($, 'terminal', props('[From the user, iPhone]\n\nhello', 'other'))
    expect(await other.find({ type: 'Text', text: /engine:\[From the user, iPhone\]/ })).toBeTruthy()
    await other.unmount()
  })
})
