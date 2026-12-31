// A person's Stop holds: Claude Code drops every prompt of a plugin until somebody
// sends input in the window (2.1.358). The Mod then submits nothing, tells the row and the
// terminal, and delivers after the next sign of input.
import { describe, expect, mock, test } from 'claude-code/testing'
import { digestOf, isStop, waitLine } from '../hooks/logic.js'

const SESSION = { timeoutMs: 30_000 }
const DROP = 'the session was stopped and nobody has sent input since'

// late: how long Claude Code takes to answer a drop; ackLate: how long the daemon takes to
// record a refused input; down: no request gets through.
type World = { drop: string | null, kinds: string[], input?: boolean, late?: number, ackLate?: number, down?: boolean, sid?: string }

// drive runs the Mod against a daemon with notices (their kinds) that wait, and a
// Claude Code that drops prompts while world.drop is set.
const drive = async ($: any, on: any, world: World, body: (seen: any, clock: any) => Promise<void>) => {
  mock.env(on, {})
  const store: any = mock.store(on)
  const clock = mock.clock(on)
  const seen = { submits: [] as string[], entered: [] as string[], polls: [] as any[], reports: [] as any[], statuses: [] as any[], acks: 0, unknown: 0, inputs: [] as any[], store }
  let done = false
  on('session.id', () => ({ value: world.sid ?? 'sess-1' }))
  on('session.end', (_: any, e: any) => ({ sessionId: e.sessionId }))
  on('classic.SessionStart', () => ({}))
  on('session.messages', () => ({ value: [] }))
  on('session.start', (_: any, e: any) => ({ cwd: e.cwd }))
  on('session.stop', (_: any, e: any) => ({ isTurnRunning: e.isTurnRunning }))
  on('command.run', () => ({ text: 'ok' }))
  on('turn.start', (_: any, e: any) => ({ turnId: e.turnId }))
  on('turn.complete', () => ({ text: '' }))
  on('ui.status', (_: any, e: any) => { seen.statuses.push(e.text); return { value: undefined } })
  on('prompt.submit', async (_: any, e: any) => {
    if (e.origin?.kind !== 'plugin') return { text: e.text }
    seen.submits.push(e.text)
    if (world.drop) {
      const drop = world.drop
      if (world.late) await clock.sleep(world.late)
      return { drop }
    }
    seen.entered.push(e.text)
    const turnId = 'turn-' + digestOf(e.text)
    await $.turn.start({ text: e.text, turnId })
    await $.turn.complete({ turnId, reason: 'answer', answer: '' })
    return { text: e.text }
  })
  const reply = (status: number, out: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(out) } })
  on('http.fetch', async (_: any, e: any) => {
    const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, ''), sent = JSON.parse(e.init?.body ?? '{}')
    if (world.down) return reply(503, {})
    if (path === '/v1/waiters') return reply(200, { live: true })
    if (path === '/v1/agents/observe') { seen.reports.push(sent.activity); return reply(200, { recorded: true }) }
    if (path === '/v1/waiters/unknown') { seen.unknown++; world.kinds = []; return reply(200, {}) }
    if (path === '/v1/waiters/input') {
      seen.inputs.push([sent.outcome, sent.reason])
      if (sent.outcome === 'refused' && world.ackLate) await clock.sleep(world.ackLate)
      world.input = false
      return reply(200, { recorded: true })
    }
    if (path === '/v1/notices/ack') { seen.acks++; world.kinds = []; return reply(200, { acknowledged: 1 }) }
    if (path !== '/v1/waiters/poll') return reply(404, {})
    if (done) return reply(409, {})
    seen.polls.push(sent)
    if (world.input) return reply(200, { notices: [], input: { id: 'inp_1', text: '[From the user, iPhone]\n\nhi' } })
    const n = world.kinds.length
    if (sent.refused ? n === (sent.waiting ?? 0) : !n) await clock.sleep(1000)
    if (sent.refused || !n) return reply(200, { notices: [], ...(sent.refused && n ? { waiting: n } : {}) })
    return reply(200, { notices: world.kinds.map((kind, i) => ({ id: 'ntc_' + i, routeVersion: 1, kind })), digest: 'dgt_1', text: 'Cuejack: notices\n(digest dgt_1)' })
  })
  const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: true })
  await clock.advance(1000)
  await body(seen, clock)
  done = true
  await clock.advance(6000)
  await started
}

// stopTurn is a turn that a person stops.
const stopTurn = async ($: any, clock: any) => {
  await $.turn.start({ text: 'go', turnId: 't1' })
  await $.session.stop({ isTurnRunning: true, source: 'user', via: 'terminal' })
  await $.turn.complete({ turnId: 't1', reason: 'aborted', answer: '' })
  await clock.advance(1000)
}

describe('a stop holds the notices', () => {
  test('reads the drop of a Stop and counts in words', () => {
    expect([DROP, 'blocked by a hook', 'the session is waiting for auto mode'].map(isStop)).toEqual([true, false, false])
    expect([1, 2].map(waitLine)).toEqual(['1 message waits until you write', '2 messages wait until you write'])
  })

  test('nothing is submitted, the row and the terminal say it, and the typed words end it once', SESSION, async ($, on) => {
    const world = { drop: null as string | null, kinds: [] as string[] }
    await drive($, on, world, async (seen, clock) => {
      world.drop = DROP
      await stopTurn($, clock)
      expect([seen.reports.at(-1).state, seen.reports.at(-1).stopped]).toEqual(['idle', true])
      expect(seen.statuses.filter(Boolean)).toEqual([])
      world.kinds = ['message']
      await clock.advance(6000)
      world.kinds = ['message', 'result']
      await clock.advance(20_000)
      expect(seen.submits).toEqual([])
      expect(seen.statuses.filter(Boolean)).toEqual([waitLine(1), waitLine(2)])
      world.drop = null
      await $.prompt.submit({ text: 'go on' })
      await $.turn.start({ text: 'go on', turnId: 't2' })
      expect(seen.reports.at(-1).stopped).toBe(false)
      await clock.advance(6000)
      expect(seen.entered.length).toBe(0) // the user's turn runs
      await $.turn.complete({ turnId: 't2', reason: 'answer', answer: 'ok' })
      await clock.advance(6000)
      expect([seen.submits.length, seen.entered.length, seen.acks, seen.unknown]).toEqual([1, 1, 1, 0])
      expect(seen.statuses.at(-1)).toBe(undefined)
    })
  })

  // Whatever this load believes, a try goes every minute: a wrong belief costs a
  // minute, never the delivery.
  test('a Stop is tried again after a minute', SESSION, async ($, on) => {
    const world: World = { drop: null, kinds: [] }
    await drive($, on, world, async (seen, clock) => {
      world.drop = DROP
      await stopTurn($, clock)
      world.kinds = ['message']
      await clock.advance(50_000)
      expect(seen.submits.length).toBe(0)
      await clock.advance(80_000)
      expect(seen.submits.length).toBe(2)
      expect([seen.entered.length, seen.acks, seen.reports.at(-1).stopped]).toEqual([0, 0, true])
      expect(seen.statuses).toEqual([waitLine(1)]) // the tries do not flicker
      world.drop = null // it takes prompts again, and no sign told the Mod
      await clock.advance(70_000)
      expect([seen.entered.length, seen.acks, seen.reports.at(-1).stopped, seen.statuses.at(-1)]).toEqual([1, 1, false, undefined])
    })
  })

  // The answer of an earlier submit says nothing about the time after the input.
  test('a drop that comes after the next input holds nothing', SESSION, async ($, on) => {
    const world: World = { drop: DROP, kinds: ['message'], late: 3000 }
    await drive($, on, world, async (seen, clock) => {
      expect(seen.submits.length).toBe(1)
      world.drop = null
      await $.command.run({ command: 'cost', args: '' })
      await clock.advance(10_000)
      expect([seen.submits.length, seen.entered.length, seen.acks, seen.unknown]).toEqual([2, 1, 1, 0])
      expect(seen.reports.some((r: any) => r.stopped)).toBe(false)
    })
  })

  for (const clear of [false, true]) test('nor one that comes after the session ended by ' + (clear ? '/clear' : 'a resume'), SESSION, async ($, on) => {
    const world: World = { drop: DROP, kinds: ['message'], late: 3000, sid: 'sess-1' }
    await drive($, on, world, async (seen, clock) => {
      expect(seen.submits.length).toBe(1)
      await $.session.end({ sessionId: 'sess-1', reason: clear ? 'clear' : 'resume' })
      world.drop = null
      if (clear) world.sid = 'sess-2'
      await $.classic.SessionStart({ session_id: world.sid, source: clear ? 'clear' : 'resume' } as any)
      await $.session.start({ cwd: '/tmp', surface: 'terminal', isInteractive: true })
      await clock.advance(20_000)
      expect([seen.polls.at(-1).originator, seen.polls.at(-1).refused, seen.entered.length, seen.acks]).toEqual(['claude:' + world.sid, undefined, 1, 1])
    })
  })

  // The daemon records the phone's refused words slowly, and the person types meanwhile.
  for (const ackLate of [0, 3000]) test('words from the phone hold nothing after the next typed ones, recorded in ' + ackLate + ' ms', SESSION, async ($, on) => {
    const world: World = { drop: null, kinds: [], input: false, ackLate }
    await drive($, on, world, async (seen, clock) => {
      world.drop = DROP
      await stopTurn($, clock)
      world.input = true
      await clock.advance(2000)
      expect(seen.inputs.map((x: any) => x[0])).toEqual(['sending', 'refused'])
      world.drop = null
      await $.prompt.submit({ text: 'continue' })
      await $.turn.start({ text: 'continue', turnId: 't2' })
      await clock.advance(3500)
      await $.turn.complete({ turnId: 't2', reason: 'answer', answer: 'yes' })
      world.kinds = ['message']
      await clock.advance(10_000)
      expect([seen.reports.at(-1).state, seen.reports.at(-1).stopped, seen.entered.length, seen.acks]).toEqual(['idle', false, 1, 1])
    })
  })

  test('the present state goes again after lost contact', SESSION, async ($, on) => {
    const world: World = { drop: DROP, kinds: [] }
    await drive($, on, world, async (seen, clock) => {
      await stopTurn($, clock)
      expect(seen.reports.at(-1).stopped).toBe(true)
      world.down = true
      world.drop = null
      await $.command.run({ command: 'cost', args: '' })
      await clock.advance(5000)
      world.down = false
      await clock.advance(20_000)
      expect(seen.reports.at(-1).stopped).toBe(false)
      const reports = seen.reports.length
      await clock.advance(20_000)
      expect(seen.reports.length).toBe(reports) // once
    })
  })

  // A reload forgets the Stop. One drop tells it; what was dropped stays unclaimed, so a
  // peer's task is not held for the owner as unknown.
  test('a load that saw no Stop learns it from one drop, and a command ends it', SESSION, async ($, on) => {
    const world = { drop: DROP as string | null, kinds: ['assigned'] }
    await drive($, on, world, async (seen, clock) => {
      await clock.advance(40_000)
      expect([seen.submits.length, seen.acks, seen.unknown]).toEqual([1, 0, 0])
      expect(seen.reports.at(-1).stopped).toBe(true)
      world.drop = null
      await $.command.run({ command: 'usage', args: '' })
      await clock.advance(8000)
      expect([seen.submits.length, seen.entered.length, seen.acks, seen.unknown]).toEqual([2, 1, 1, 0])
    })
  })

  // Claude Code refuses less than this Mod thinks: a turn that no person began.
  test('a turn that starts without a person costs one try', SESSION, async ($, on) => {
    const world = { drop: DROP as string | null, kinds: ['message'] }
    await drive($, on, world, async (seen, clock) => {
      await clock.advance(10_000)
      await $.turn.start({ text: 'a job ended', turnId: 't3' })
      await $.turn.complete({ turnId: 't3', reason: 'answer', answer: '' })
      await clock.advance(30_000)
      expect(seen.submits.length).toBe(2)
      expect(seen.reports.at(-1).stopped).toBe(true)
    })
  })

  test('a drop for another reason is tried again after a minute, and is no Stop', SESSION, async ($, on) => {
    const world = { drop: 'blocked by a hook' as string | null, kinds: ['message'] }
    await drive($, on, world, async (seen, clock) => {
      await clock.advance(50_000)
      expect([seen.submits.length, seen.reports.some((r: any) => r.stopped), seen.statuses.filter(Boolean).length]).toEqual([1, false, 0])
      world.drop = null
      await clock.advance(20_000)
      expect([seen.entered.length, seen.acks]).toEqual([1, 1])
    })
  })

  test('/clear ends it', SESSION, async ($, on) => {
    const world = { drop: DROP as string | null, kinds: ['message'] }
    await drive($, on, world, async (seen, clock) => {
      await clock.advance(5000)
      world.drop = null
      await $.session.end({ sessionId: 'sess-0', reason: 'clear' })
      await clock.advance(8000)
      expect([seen.submits.length, seen.entered.length]).toEqual([2, 1])
    })
  })

  test("the owner's words from the phone are refused at once, with the reason", SESSION, async ($, on) => {
    const world = { drop: null as string | null, kinds: [] as string[], input: false }
    await drive($, on, world, async (seen, clock) => {
      world.drop = DROP
      await stopTurn($, clock)
      world.input = true
      await clock.advance(3000)
      expect(seen.inputs.map((x: any) => x[0])).toEqual(['sending', 'refused'])
      expect(seen.inputs[1][1]).toContain('stopped by hand')
    })
  })
})
