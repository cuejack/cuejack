// The quiet end of a notice's turn: when the Mod ends the turn after
// no_reply_needed. Sessions, tool results and daemon answers are synthetic.
import { describe, expect, mock, test } from 'claude-code/testing'
import { CALL_ALONE, NO_REPLY, asked, besideOthers, mainLoop, maybeUser, quietEnd, turnBegan, turnEnded, userWrote } from '../hooks/logic.js'

const DELEGATE = 'mcp__plugin_cuejack_cuejack__delegate'
const ID = 'dgt_0123456789abcdef0123456789abcdef'
const DIGEST = 'Cuejack: 1 notice(s).\n- update\n(digest ' + ID + ')'
// A plugin's prompt has text of Claude Code before and after it; this text is invented.
const FRAMED = 'A plugin wrote this:\n' + DIGEST + "\n\nInvented words — they end the frame, and 'quotes' are in them. Go on."
const ASK = '[From the user]\n\nWhat happened?'
const last = { tool: NO_REPLY, tool_use_id: 'toolu_q', input: {} }
const other = { tool: DELEGATE, tool_use_id: 'toolu_d', input: { brief: 'Review', provider: 'fake', cwd: '/repo' } }

// session is a session whose daemon has one digest, then nothing, and a phone
// steer for turn t1 once seen.steer is set. The Mod's submit of the digest
// starts steps as turn t1.
function session($: any, on: any, steps: () => Promise<void>, answer: (e: any) => any = () => ({ result: 'Noted.' })) {
  mock.env(on, {})
  mock.store(on)
  const clock = mock.clock(on)
  const kept = mock.session(on)
  const seen = { sid: 'sess-1', acked: 0, steer: false, done: false, hold: undefined as any, row: FRAMED as string | null, inputs: [] as string[], reports: [] as any[], replies: [] as any[], kept }
  on('session.id', () => ({ value: seen.sid }))
  on('session.cwd', () => ({ value: '/repo' }))
  on('session.messages', () => ({ value: [] }))
  on('session.start', (_: any, e: any) => ({ cwd: e.cwd }))
  on('session.end', (_: any, e: any) => ({ sessionId: e.sessionId }))
  on('turn.start', (_: any, e: any) => ({ turnId: e.turnId }))
  on('turn.complete', () => ({ text: '' }))
  on('ui.log', () => ({ value: undefined }))
  on('tool.run', (_: any, e: any) => answer(e))
  on('turn.step', async function* (_: any, e: any) {
    await seen.hold?.()
    return { turnId: e.turnId, index: e.index, answer: '', toolUses: seen.replies[e.index].map((c: any) => ({ name: c.tool, input: c.input })), stopReason: 'tool_use', usage: null } as never
  })
  on('prompt.submit', async (_: any, e: any) => {
    if (String(e.text) === DIGEST && !seen.acked) {
      if (seen.row) await row($, seen.row)
      void steps() // the submit returns before the turn it starts ends
    }
    return { text: e.text }
  })
  on('http.fetch', async (_: any, e: any) => {
    const path = new URL(e.url).pathname
    const reply = (status: number, body: any) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    if (path === '/v1/notices/ack') seen.acked++
    if (path === '/v1/waiters/input') seen.inputs.push(JSON.parse(e.init.body).outcome)
    if (path === '/v1/agents/observe') seen.reports.push(JSON.parse(e.init.body).activity)
    if (path === '/v1/waiters/poll') {
      if (seen.done) return reply(409, {})
      if (seen.steer && !seen.inputs.length) return reply(200, { notices: [], input: { id: 'inp_1', timing: 'steer', turnId: 't1', text: ASK } })
      if (!seen.acked) return reply(200, { notices: [{ id: 'ntc_1', routeVersion: 1 }], digest: ID, text: DIGEST })
      await clock.sleep(500)
      return reply(200, { notices: [] })
    }
    return reply(200, { live: true, recorded: true, acknowledged: 1 })
  })
  return { clock, seen }
}
// begin starts the session; with a first turn that the model ended by itself, so
// that nobody waits.
const begin = async ($: any, clock: any, first = true) => {
  const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
  await clock.settle()
  if (first) await turn($, 't0', 'earlier')
  return started
}
const turn = async ($: any, turnId: string, text: string, reason = 'answer') => {
  await $.turn.start({ turnId, text })
  await $.turn.complete({ turnId, reason, answer: 'x' } as never)
}
const reply = async ($: any, seen: any, calls: any[], turnId = 't1') => {
  seen.replies.push(calls)
  for await (const _ of $.turn.step({ turnId, index: seen.replies.length - 1, model: 'test', messageCount: 1 } as never)) {}
}
// row is the transcript row of a prompt, which comes before its turn.
const row = ($: any, content: any, origin: any = { kind: 'plugin', name: 'cuejack' }, more = {}) => $.session.append({ door: 'prompt', uuid: 'u', origin,
  message: { type: 'user', role: 'user', content: typeof content === 'string' ? [{ type: 'text', text: content }] : content }, ...more } as never)
const PICTURE = [{ type: 'image', source: { type: 'base64', media_type: 'image/png', data: 'AA==' } }]
const call = ($: any, c: any) => $.tool.call({ tool: c.tool, tool_use_id: c.tool_use_id, ...c.input } as never)
const says = ($: any, text: string, kind = 'composer', turnId?: string) => $.prompt.submit({ text, wait: false, origin: { kind }, ...(turnId ? { turnId } : {}) } as never)

describe('the quiet end', () => {
  // inNotice runs steps as the turn of the Mod's own digest.
  const inNotice = async ($: any, on: any, steps: (seen: any, clock: any) => Promise<void>, answer?: (e: any) => any) => {
    let failed: unknown, ran = false, ended!: () => void
    const end = new Promise<void>(r => { ended = r })
    const { clock, seen } = session($, on, async () => {
      ran = true
      await $.turn.start({ turnId: 't1', text: FRAMED })
      try { await steps(seen, clock) } catch (err) { failed = err }
      await $.turn.complete({ turnId: 't1', reason: 'answer', answer: '' })
      ended()
    }, answer)
    await begin($, clock)
    await clock.advance(3000)
    // The clock does not wait for the steps: on a busy computer the test ended before them.
    expect(ran).toBe(true)
    await end
    seen.done = true
    await clock.advance(1000)
    if (failed) throw failed
    return seen
  }

  test('ends the turn of its own digest after the only call of a reply', async ($, on) => {
    await inNotice($, on, async seen => {
      await reply($, seen, [last])
      expect((await call($, last)).isEnd).toBe(true)
      expect(seen.reports.at(-1).asked).toBe(false)
    })
  })

  for (const order of ['before', 'after']) test('goes on when another call failed ' + order + ' it, and ends after a call alone', async ($, on) => {
    await inNotice($, on, async seen => {
      const calls = order === 'before' ? [other, last] : [last, other]
      await reply($, seen, calls)
      const r: any = {}
      for (const c of calls) r[c.tool] = await call($, c)
      expect(JSON.stringify(r[NO_REPLY])).toContain(CALL_ALONE)
      expect([r[DELEGATE].isError, !!r[NO_REPLY].isEnd, r[NO_REPLY].isError]).toEqual([true, false, true])
      const again = { ...last, tool_use_id: 'toolu_r' }
      await reply($, seen, [again])
      expect((await call($, again)).isEnd).toBe(true)
    }, e => e.tool === NO_REPLY ? { result: 'Noted.' } : { result: 'cannot delegate', isError: true })
  })

  test('goes on while another call waits for permission', async ($, on) => {
    let deny!: () => void
    const asked = new Promise<void>(r => { deny = r })
    on('tool.check', async (_: any, e: any) => {
      if (e.tool !== DELEGATE) return { decision: 'allow' }
      await asked
      return { decision: 'deny', reason: 'no permission' }
    })
    await inNotice($, on, async seen => {
      await reply($, seen, [other, last])
      const pending = call($, other)
      expect(!!(await call($, last)).isEnd).toBe(false)
      deny()
      expect(JSON.stringify(await pending)).toContain('no permission')
    })
  })

  for (const when of ['before', 'after']) test('a phone message ' + when + ' the call, while Bash runs, gets its answer', async ($, on) => {
    let finish!: () => void
    const held = new Promise<void>(r => { finish = r })
    const bash = { tool: 'Bash', tool_use_id: 'toolu_b', input: { command: 'make' } }
    await inNotice($, on, async (seen, clock) => {
      await reply($, seen, [bash, last])
      const job = call($, bash)
      await clock.settle()
      const steer = async () => {
        seen.steer = true
        await clock.advance(21_000) // the next heartbeat's poll
        expect(seen.inputs).toEqual(['sending', 'delivered'])
      }
      if (when === 'before') await steer()
      expect(!!(await call($, last)).isEnd).toBe(false)
      if (when === 'after') await steer()
      finish()
      await job
      const again = { ...last, tool_use_id: 'toolu_r' }
      await reply($, seen, [again])
      expect(!!(await call($, again)).isEnd).toBe(false)
      expect(seen.reports.at(-1).asked).toBe(true)
    }, async e => {
      if (e.tool === 'Bash') await held
      return { result: e.tool === 'Bash' ? 'ok' : 'Noted.' }
    })
  })

  test('goes on when the user types before the call, or while it runs', async ($, on) => {
    let typed = false
    await inNotice($, on, async seen => {
      await reply($, seen, [last])
      expect(!!(await call($, last)).isEnd).toBe(false)
      expect(typed).toBe(true)
    }, async () => {
      await says($, 'And the logs?', 'composer', 't1')
      typed = true
      return { result: 'Noted.' }
    })
  })

  test('another program that writes into the turn changes nothing', async ($, on) => {
    await inNotice($, on, async seen => {
      await says($, 'The job ended.', 'task-notification', 't1')
      await reply($, seen, [last])
      expect((await call($, last)).isEnd).toBe(true)
    })
  })

  for (const [name, c, answer] of [
    ["a subagent's call", { agentId: 'a1' }, { result: 'Noted.' }],
    ['a failed call', {}, { result: 'x', isError: true }],
    ['a refused call', {}, { result: 'Not ended. Answer what your user wrote, or else tell them in short what happened.', isError: true }],
  ] as any) test(name + ' ends nothing', async ($, on) => {
    await inNotice($, on, async seen => {
      await reply($, seen, [last])
      expect(!!(await $.tool.run({ tool: NO_REPLY, tool_use_id: 'toolu_q', ...c } as never)).isEnd).toBe(false)
    }, () => answer)
  })

  for (const kind of ['composer', 'bridge']) test('a notice that the user pastes is their turn: ' + kind, async ($, on) => {
    const { clock, seen } = session($, on, async () => {})
    const text = 'Why did this happen?\n' + DIGEST
    await says($, text, kind)
    await $.turn.start({ turnId: 't1', text })
    await reply($, seen, [last])
    const r = await $.tool.run({ tool: NO_REPLY, tool_use_id: 'toolu_q' } as never)
    await clock.settle()
    expect([!!r.isEnd, seen.reports.at(-1)?.asked]).toEqual([false, true])
  })

  test('a call held across /clear ends nothing', async ($, on) => {
    await inNotice($, on, async seen => {
      await reply($, seen, [last])
      expect(!!(await call($, last)).isEnd).toBe(false)
    }, async () => {
      await $.session.end({ sessionId: 'sess-1', reason: 'clear' } as never)
      return { result: 'Noted.' }
    })
  })

  // A digest that waits for idle, then before, then the turn with text: what the
  // call in it did, and what the Mod reported.
  const after = async ($: any, on: any, before: (seen: any, clock: any) => Promise<void>, text = FRAMED, first = true, joined = async () => {}) => {
    const { clock, seen } = session($, on, async () => {})
    await begin($, clock, first)
    await before(seen, clock)
    await clock.advance(1800)
    await joined()
    await $.turn.start({ turnId: 't1', text })
    await reply($, seen, [last])
    const r = await call($, last)
    await clock.settle()
    const got = [r.isEnd === true, seen.reports.at(-1).asked]
    await $.turn.complete({ turnId: 't1', reason: 'answer', answer: '' } as never)
    seen.done = true
    await clock.advance(22_000)
    expect(seen.acked).toBe(1)
    return got
  }
  const QUIET = [true, false], REFUSED = [false, true]
  test('nobody waits: the digest ends quietly', async ($, on) => {
    expect(await after($, on, async () => {})).toEqual(QUIET)
  })
  test('another frame of Claude Code than today', async ($, on) => {
    const other = 'Changed line\n' + DIGEST + '\nChanged end'
    expect(await after($, on, async seen => { seen.row = other }, other)).toEqual(QUIET)
  })
  test('other text than the row has, or no row', async ($, on) => {
    expect(await after($, on, async () => {}, FRAMED + '\nAnd the logs?')).toEqual(REFUSED)
  })
  test('no row of the digest', async ($, on) => {
    expect(await after($, on, async seen => { seen.row = null })).toEqual(REFUSED)
  })
  // Prompts that join begin one turn, whose text is the last one's.
  const over = async ($: any, raw: string) => {
    await $.turn.start({ turnId: 't2', text: 'earlier' })
    await says($, raw, 'composer', 't2')
    await $.turn.complete({ turnId: 't2', reason: 'answer', answer: 'ok' } as never)
  }
  for (const [name, raw, content] of [['a rewritten prompt', 'What happened?', 'Please explain the logs'], ['a picture', '', PICTURE], ['a prompt', 'logs', 'logs']] as const) {
    test(name + ' typed over the turn before, joined to the digest', async ($, on) => {
      expect(await after($, on, () => over($, raw), FRAMED, true, () => row($, content, { kind: 'composer' }))).toEqual(REFUSED)
    })
    test(name + ', with the turn of a background task between', async ($, on) => {
      expect(await after($, on, async () => {
        await over($, raw)
        await turn($, 't3', 'A background job ended.')
      }, FRAMED, true, () => row($, content, { kind: 'composer' }))).toEqual(REFUSED)
    })
  }
  for (const [name, origin] of [['of the phone', { kind: 'plugin', name: 'cuejack', asUser: true }], ['of no known source', undefined]] as const) test('a joined row ' + name, async ($, on) => {
    expect(await after($, on, async () => {}, FRAMED, true, () => row($, 'logs', origin ?? { kind: 'unclassified' }))).toEqual(REFUSED)
  })
  test("a subagent's row, or a task's, changes nothing", async ($, on) => {
    expect(await after($, on, async () => {}, FRAMED, true, async () => {
      await row($, 'logs', { kind: 'composer' }, { agentId: 'a1' })
      await row($, 'A job ended.', { kind: 'task-notification' })
    })).toEqual(QUIET)
  })
  for (const reason of ['aborted', 'error', 'refusal']) test('a turn of the user that ended by ' + reason + ' answered nothing', async ($, on) => {
    expect(await after($, on, async () => {
      await says($, 'logs')
      await turn($, 't2', 'logs', reason)
    })).toEqual(REFUSED)
  })
  test('a dropped prompt counts until the next turn has ended', async ($, on) => {
    expect(await after($, on, () => says($, 'cancelled'))).toEqual(REFUSED)
  })
  test('a Mod that just loaded does not know who waits', async ($, on) => {
    expect(await after($, on, async () => {}, FRAMED, false)).toEqual(REFUSED)
  })

  for (const [ms, ends] of [[2999, true], [3000, false], [3200, false]] as const) test('a reply that ends after ' + ms + ' ms', async ($, on) => {
    let release!: () => void
    const held = new Promise<void>(r => { release = r })
    await inNotice($, on, async (seen, clock) => {
      seen.hold = () => held
      const streaming = reply($, seen, [last])
      await clock.settle()
      const job = call($, last)
      await clock.advance(ms)
      release()
      await streaming
      expect((await job).isEnd === true).toBe(ends)
    })
  })
})

describe("the record of the main loop", () => {
  const loop = () => Object.assign(mainLoop(), { submitted: { sid: 's', text: DIGEST, row: FRAMED }, unanswered: false })
  const QUIET = [{ name: NO_REPLY }]
  // ends begins a turn with text and says whether it could end quietly.
  const ends = (l: any, text: string) => { turnBegan(l, 't', text); expect(asked(l)).toBe(!quietEnd(l, QUIET, { result: 'x' })); return !asked(l) }

  test('a digest counts once, and only the whole text of this Mod\'s', () => {
    const l = loop()
    expect(ends(l, FRAMED + '\nWhy?')).toBe(false)
    expect(ends(l, 'Why?\n' + FRAMED)).toBe(false)
    expect(ends(l, FRAMED)).toBe(true)
    expect(ends(l, FRAMED)).toBe(false)
  })
  test('two digests, one after another', () => {
    const l = loop()
    expect(ends(l, FRAMED)).toBe(true)
    turnEnded(l, 't', 'answer')
    l.submitted = { sid: 's', text: 'the next', row: 'the next' }
    expect(ends(l, 'the next')).toBe(true)
  })
  test('words over a digest\'s turn hold it and the next one, not the third', () => {
    const l = loop()
    turnBegan(l, 't', FRAMED)
    userWrote(l)
    expect(asked(l)).toBe(true)
    turnEnded(l, 't', 'answer')
    for (const want of [false, true]) {
      l.submitted = { sid: 's', text: DIGEST, row: FRAMED }
      expect(ends(l, FRAMED)).toBe(want)
      turnEnded(l, 't', 'answer')
    }
  })
  test('words after the end was given wait for a turn of their own', () => {
    const l = loop()
    expect(ends(l, FRAMED)).toBe(true)
    userWrote(l)
    turnEnded(l, 't', 'answer')
    expect(l.unanswered).toBe(true)
  })
  test('the end of another turn changes nothing', () => {
    const l = loop()
    userWrote(l)
    turnBegan(l, 't', 'x')
    turnEnded(l, 'other', 'answer')
    expect([l.turn.id, l.unanswered]).toEqual(['t', true])
  })
  test('the call stands alone, or it is refused', () => {
    const l = loop()
    turnBegan(l, 't', FRAMED)
    const quiet = { name: NO_REPLY }, bash = { name: 'Bash' }
    for (const calls of [null, [bash], [quiet, bash], [quiet, quiet]]) expect(quietEnd(l, calls, { result: 'x' })).toBe(false)
    expect([[quiet, bash], [quiet, quiet], [quiet], [bash, bash], null].map(calls => besideOthers(l, calls))).toEqual([true, true, false, false, false])
    // Where the user may wait, the server's refusal says more.
    userWrote(l)
    expect(besideOthers(l, [quiet, bash])).toBe(false)
  })
  test('a prompt can be the user\'s unless its source is known to be another', () => {
    for (const kind of ['composer', 'bridge', 'sdk', 'unclassified']) expect(maybeUser({ kind } as any)).toBe(true)
    expect(maybeUser(undefined as any)).toBe(true)
    expect(maybeUser({ kind: 'plugin', name: 'x', asUser: true } as any)).toBe(true)
    for (const origin of [{ kind: 'plugin', name: 'x' }, { kind: 'task-notification' }, { kind: 'peer' }]) expect(maybeUser(origin as any)).toBe(false)
  })
})
