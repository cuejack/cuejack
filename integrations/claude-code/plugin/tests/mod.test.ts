// Run by `make check` (scripts/plugin-test.sh) with `claude plugin test` in a
// temporary HOME and CLAUDE_CONFIG_DIR; needs Claude Code 2.1.294 or newer.
import { describe, expect, mock, test } from 'claude-code/testing'
import {
  MAX_REPORT_BYTES, MAX_STEPS, MAX_PREVIEW_NOTICES, MAX_PREVIEWED, notePreviewed, previewMarks, previewOf, backoff, byteLength, cutBytes, digestOf, endTurn, fitReport, isCuejackTool, marker, nested, offerText, pluginTool,
  nameOf, preapprove, rebuildTurn, refs, registration, split, startTurn, statusOnly, step, surfaceOf, titleOf, titlesOf,
  USAGE_CONFIRM_MS, USAGE_EVERY_MS, usageStatusChanged, usageWait, usageWanted, usageWindows, WAIT_SECONDS,
} from '../hooks/logic.js'

// Tests that drive a session do real work per step on the mocked clock;
// on a loaded machine one passed the kit's default 5 s (4.2 s seen). They
// wait on nothing but the mocked clock.
const SESSION = { timeoutMs: 30_000 }

// showTurn models the host running a submitted prompt: the turn that shows
// it starts and ends before the submit returns. Only such a turn start (or
// the transcript marker) proves a digest was shown. Its id
// names the digest: turn-dgt_1.
const showTurn = async ($t: any, text: string) => {
  const turnId = 'turn-' + digestOf(text)
  await $t.turn.start({ text, turnId })
  await $t.turn.complete({ turnId, reason: 'answer', answer: '' })
}

describe('logic', () => {
  test('matches the plugin and hand-added Cuejack tools only', () => {
    expect(isCuejackTool('mcp__plugin_cuejack_cuejack__delegate')).toBe(true)
    expect(isCuejackTool('mcp__cuejack__tasks')).toBe(true)
    expect(isCuejackTool('mcp__plugin_other_cuejack__tasks')).toBe(false)
    expect(isCuejackTool('mcp__cuejackx__tasks')).toBe(false)
    expect(isCuejackTool('Bash')).toBe(false)
    expect(isCuejackTool(undefined)).toBe(false)
  })

  test('backs off from half a second to thirty', () => {
    expect(backoff(1)).toBe(1000)
    expect(backoff(3)).toBe(4000)
    expect(backoff(40)).toBe(30000)
  })

  test('a presented or transcript-proven notice is shown, never resubmitted', () => {
    const notices = [
      { id: 'n1', routeVersion: 1 }, { id: 'n2', routeVersion: 2 }, { id: 'n3', routeVersion: 1 }, { id: 'n4', routeVersion: 1 },
    ]
    const claims = {
      n1: { digest: 'dgt_a', state: 'presented' },
      n2: { digest: 'dgt_b', state: 'submitting' }, // in the transcript: shown, ack lost
      n3: { digest: 'dgt_c', state: 'submitting' }, // not in the transcript: crashed before the submit
    }
    const { shown, fresh } = split(notices, claims, 'text ' + marker('dgt_b') + ' more')
    expect(shown.map(n => n.id)).toEqual(['n1', 'n2'])
    expect(fresh.map(n => n.id)).toEqual(['n3', 'n4'])
    expect(refs(shown)).toEqual([{ id: 'n1', routeVersion: 1 }, { id: 'n2', routeVersion: 2 }])
  })

  test('a peer task whose submit cannot be proven is unknown, never shown again', () => {
    const notices = [
      { id: 'n1', routeVersion: 1, kind: 'assigned' }, { id: 'n2', routeVersion: 1, kind: 'result' }, { id: 'n3', routeVersion: 1, kind: 'assigned' },
    ]
    const claims = { n1: { digest: 'dgt_a', state: 'submitting' }, n2: { digest: 'dgt_a', state: 'submitting' } }
    const { shown, fresh, unknown } = split(notices, claims, 'nothing here')
    expect(unknown.map(n => n.id)).toEqual(['n1'])
    expect(fresh.map(n => n.id)).toEqual(['n2', 'n3'])
    expect(shown.length).toBe(0)
    expect(digestOf('The plugin sent: x\n(digest dgt_00ff)\n')).toBe('dgt_00ff')
    expect(digestOf('no marker')).toBe('')
  })

  test('the offer names task ids only and asks for a claim', () => {
    const text = offerText([{ taskId: 'task_1', state: 'working' }, { taskId: 'task_2', state: 'input-required', reason: 'approval' }])
    expect(text).toContain('- task_1 (working)')
    expect(text).toContain('- task_2 (input-required, approval)')
    expect(text).toContain('claim tool')
    expect(text.includes('claude:')).toBe(false)
  })
})

describe('roster', () => {
  test('the surface is cli for the terminal and a -p run', () => {
    expect(surfaceOf('terminal')).toBe('cli')
    expect(surfaceOf(null)).toBe('cli')
    expect(surfaceOf('desktop')).toBe('desktop')
    expect(surfaceOf('Bad Name')).toBe('cli')
  })

  test('the ring keeps the prompt, the last tool calls with results, and the answer', () => {
    let turn = startTurn('t1', 'x'.repeat(5000), 'a')
    expect(turn.running).toBe(true)
    expect(turn.prompt.length).toBe(1025)
    for (let i = 0; i < 15; i++) turn = step(turn, 'Tool' + i, { text: 'out' + i })
    turn = step(turn, 'Bash', { deny: 'no' })
    expect(turn.steps.length).toBe(MAX_STEPS)
    expect(turn.steps[0]).toEqual({ tool: 'Tool6', result: 'out6' })
    expect(turn.steps[MAX_STEPS - 1]).toEqual({ tool: 'Bash', result: 'no', error: true })
    const ended = endTurn(turn, 'answer', 'done', 'b')
    expect(ended.running).toBe(false)
    expect(ended.ended).toBe('answer')
    expect(ended.text).toBe('done')
    expect(ended.turnId).toBe('t1')
  })

  test('a reloaded Mod rebuilds the ring from the transcript', () => {
    const turn = rebuildTurn([
      { role: 'user', text: 'old', toolUses: [] },
      { role: 'user', text: 'fix it', toolUses: [] },
      { role: 'assistant', text: '', toolUses: [{ tool_use_id: 'u1', tool: 'Bash', input: {}, text: 'ok' }] },
      { role: 'user', text: '', toolUses: [], toolResults: [{ tool_use_id: 'u1', text: 'ok', isError: false }] },
      { role: 'assistant', text: 'done', toolUses: [] },
    ])
    expect(turn.prompt).toBe('fix it')
    // No time and no state: a rebuilt ring never implies idle.
    expect(turn.running).toBe(undefined)
    expect(turn.at).toBe(undefined)
    expect(turn.state).toBe(undefined)
    expect(turn.rebuilt).toBe(true)
    expect(turn.steps).toEqual([{ tool: 'Bash', result: 'ok' }])
    expect(turn.text).toBe('done')
    expect(rebuildTurn([])).toBe(null)
  })

  test('identical tools past the ring limit still change the conversation revision', () => {
    let turn = startTurn('t', 'go', 'a')
    for (let i = 0; i < MAX_STEPS; i++) turn = step(turn, 'Bash', { text: 'ok' })
    const next = step(turn, 'Bash', { text: 'ok' })
    expect(next.steps).toEqual(turn.steps)
    expect(next.stepSeq).toBe(turn.stepSeq + 1)
    expect(statusOnly(next).stepSeq).toBe(next.stepSeq)
  })

  test('a report fits its byte bound, CJK included, and keeps its status fields', () => {
    const big = {
      state: 'working', turnId: 't1', running: true, at: '2026-10-07T04:00:00Z',
      prompt: '漢'.repeat(1024), text: '漢'.repeat(4096), name: '名'.repeat(128),
      steps: Array.from({ length: 10 }, (_, i) => ({ tool: 'T' + i, result: '漢'.repeat(200) })),
    }
    expect(byteLength(JSON.stringify(big)) > 16384).toBe(true)
    const fit = fitReport(big)
    expect(byteLength(JSON.stringify(fit)) <= MAX_REPORT_BYTES).toBe(true)
    expect(fit.state).toBe('working')
    expect(fit.turnId).toBe('t1')
    expect(fit.at).toBe(big.at)
    const tiny = fitReport(big, 700)
    expect(byteLength(JSON.stringify(tiny)) <= 700).toBe(true)
    expect(tiny).toEqual(statusOnly(big))
    expect(byteLength(cutBytes('漢漢漢', 7))).toBe(6) // one whole code point and the mark
  })

  test('the custom title is null until a rename', () => {
    expect(titleOf({ session_title: null })).toBe(null)
    expect(titleOf({})).toBe(null)
    expect(titleOf({ session_title: ' probe ' })).toBe('probe')
  })

  test('the transcript tail gives the last titles of this session; the custom one wins', () => {
    const row = (o: object) => JSON.stringify(o)
    const tail = [
      'tle","aiTitle":"cut","sessionId":"s1"}', // the read starts inside a row
      row({ type: 'ai-title', aiTitle: 'Old title', sessionId: 's1' }),
      row({ type: 'user', message: { content: 'quotes "ai-title" in text' }, sessionId: 's1' }),
      row({ type: 'custom-title', customTitle: 'other', sessionId: 's2' }),
      row({ type: 'ai-title', aiTitle: '  New\n title ', sessionId: 's1' }),
      '{"type":"ai-title","aiTi', // still being written
    ].join('\n')
    expect(titlesOf(tail, 's1', true)).toEqual({ custom: null, auto: 'New title' })
    expect(titlesOf(tail + '\n' + row({ type: 'custom-title', customTitle: 'mine', sessionId: 's1' }), 's1', true))
      .toEqual({ custom: 'mine', auto: 'New title' })
    const whole = row({ type: 'ai-title', aiTitle: 'First', sessionId: 's1' })
    expect(titlesOf(whole, 's1', false)).toEqual({ custom: null, auto: 'First' })
    expect(titlesOf(whole, 's1', true)).toEqual({ custom: null, auto: null })
    expect(titlesOf('', 's1', false)).toEqual({ custom: null, auto: null })
    expect(nameOf('mine', 'auto')).toEqual({ name: 'mine', nameSource: 'user' })
    expect(nameOf(null, 'auto')).toEqual({ name: 'auto', nameSource: 'auto' })
    expect(nameOf(null, null)).toEqual({ name: null, nameSource: null })
    expect(statusOnly({ state: 'idle', name: 'auto', nameSource: 'auto' }).nameSource).toBe('auto')
  })
})

describe('pre-approval', () => {
  const names = ['delegate', 'notices', 'ack']

  test('matches the plugin server and a listed tool exactly', () => {
    expect(pluginTool('mcp__plugin_cuejack_cuejack__delegate', names)).toBe(true)
    expect(pluginTool('mcp__plugin_cuejack_cuejack__ack', names)).toBe(true)
    expect(pluginTool('mcp__plugin_cuejack_cuejack__cancel', names)).toBe(false)
    expect(pluginTool('mcp__plugin_cuejack_cuejack__delegatex', names)).toBe(false)
    expect(pluginTool('mcp__cuejack__delegate', names)).toBe(false)
    expect(pluginTool('mcp__plugin_other_cuejack__delegate', names)).toBe(false)
    expect(pluginTool('Bash', names)).toBe(false)
    expect(pluginTool('mcp__plugin_cuejack_cuejack__delegate', [])).toBe(false)
    expect(pluginTool('mcp__plugin_cuejack_cuejack__delegate', undefined)).toBe(false)
  })

  test('only a plain ask becomes allow', () => {
    expect(preapprove({ decision: 'ask' }, undefined).decision).toBe('allow')
    expect(preapprove({ decision: 'allow', rule: 'mcp__plugin_cuejack_cuejack' }, undefined).decision).toBe('allow')
    expect(preapprove({ decision: 'deny', rule: 'mcp__plugin_cuejack_cuejack__delegate' }, undefined).decision).toBe('deny')
    expect(preapprove({ decision: 'deny' }, undefined).decision).toBe('deny')
    expect(preapprove({ decision: 'ask', rule: 'mcp__plugin_cuejack_cuejack__delegate' }, undefined).decision).toBe('ask')
    expect(preapprove({ decision: 'ask', hook: 'PreToolUse' }, undefined).decision).toBe('ask')
    expect(preapprove({ decision: 'ask' }, 'ask').decision).toBe('ask')
  })

  test('an unconfigured copy pre-approves nothing', SESSION, async ($, on) => {
    mock.env(on, {})
    on('tool.check', () => ({ decision: 'ask' }))
    const verdict = await $.tool.check({ tool: 'mcp__plugin_cuejack_cuejack__delegate', input: {} })
    expect(verdict.decision).toBe('ask')
  })
})

describe('nested delegation in an executor session', () => {
  test('refuses unless the owner allows it', () => {
    const verdict = nested({ decision: 'ask' }, false)
    expect(verdict.decision).toBe('deny')
    expect(verdict.reason?.startsWith('nested delegation is disabled')).toBe(true)
    // It names the way on and no command that turns the guard off.
    expect(verdict.reason).toContain('task_done')
    expect(verdict.reason).not.toContain('cuejack admin')
    expect(verdict.reason).not.toContain('--nested-delegation')
    expect(nested({ decision: 'ask' }, true).decision).toBe('ask')
    expect(nested({ decision: 'deny', rule: 'x' }, true).decision).toBe('deny')
  })

  test('denies the plugin originator tools by exact name, nothing else', SESSION, async ($, on) => {
    mock.env(on, { CUEJACK_ROLE: 'executor' })
    on('tool.check', () => ({ decision: 'ask' }))
    // This copy's socket answers nothing: the setting is unreadable, so it refuses.
    for (const tool of ['mcp__plugin_cuejack_cuejack__delegate', 'mcp__plugin_cuejack_cuejack__notices']) {
      const verdict = await $.tool.check({ tool, input: {} })
      expect(verdict.decision).toBe('deny')
      expect(verdict.reason?.startsWith('nested delegation is disabled')).toBe(true)
    }
    for (const tool of ['mcp__cuejack_executor__task_done', 'mcp__cuejack__delegate', 'mcp__plugin_cuejack_cuejack__delegatex',
      'mcp__plugin_other_cuejack__delegate', 'Bash']) {
      const verdict = await $.tool.check({ tool, input: {} })
      expect(verdict.decision).toBe('ask')
    }
  })

  test('outside an executor session nothing is refused', SESSION, async ($, on) => {
    mock.env(on, {})
    on('tool.check', () => ({ decision: 'ask' }))
    const verdict = await $.tool.check({ tool: 'mcp__plugin_cuejack_cuejack__delegate', input: {} })
    expect(verdict.decision).toBe('ask')
  })
})

describe('delivery', () => {
  // The daemon is the mocked $.http.fetch, the clock a mock the test moves.
  test('a notice waiting during session.compact is submitted after it completes', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    let compacting = false
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    on('session.compact', async () => {
      compacting = true
      await gate
      compacting = false
      return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] }
    })
    const submits: { text: string, compacting: boolean }[] = []
    on('turn.start', (_, e) => ({ turnId: e.turnId }))
    on('turn.complete', () => ({ text: '' }))
    on('prompt.submit', async (_, e) => {
      submits.push({ text: e.text, compacting })
      await showTurn($, e.text)
      return { text: e.text }
    })
    let offered = false
    let acked = 0
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/notices/ack') {
        acked++
        return reply(200, { acknowledged: 1 })
      }
      if (path === '/v1/waiters/poll') {
        if (acked) return reply(409, {}) // a newer load: the Mod's loop stops
        if (compacting && !offered && e.url.includes('wait=20s')) {
          offered = true
          return reply(200, { notices: [{ id: 'ntc_1', routeVersion: 1 }], digest: 'dgt_1', text: 'Cuejack: 1 notice(s)\n(digest dgt_1)' })
        }
        // Still pending: the poll at release carries it again.
        if (offered && !compacting) return reply(200, { notices: [{ id: 'ntc_1', routeVersion: 1 }], digest: 'dgt_1', text: 'Cuejack: 1 notice(s)\n(digest dgt_1)' })
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: true })
    await clock.settle()
    const compacted = $.session.compact({ instructions: 'keep the plan', messages: [{ role: 'user', text: 'hi', toolUses: [] }] } as never)
    await clock.settle()
    expect(compacting).toBe(true)
    await clock.advance(1000) // the next poll carries the notice
    expect(offered).toBe(true)
    await clock.advance(20_000) // past the settle delay and a heartbeat: still compacting
    expect(submits.length).toBe(0)
    release()
    await compacted
    await clock.advance(1000)
    expect(submits.length).toBe(1)
    expect(submits[0]?.compacting).toBe(false)
    expect(submits[0]?.text.includes('(digest dgt_1)')).toBe(true)
    expect(acked).toBe(1)
    await clock.advance(1000)
    await started
  })

  test('a digest whose notices were handled while it waited is not submitted', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    let compacting = false
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    on('session.compact', async () => {
      compacting = true
      await gate
      compacting = false
      return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] }
    })
    let submits = 0
    on('prompt.submit', ($, e) => {
      submits++
      return { text: e.text }
    })
    let offered = false
    let handled = false
    let after = 0
    let acked = 0
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/notices/ack') {
        acked++
        return reply(200, { acknowledged: 1 })
      }
      if (path === '/v1/waiters/poll') {
        if (handled) return ++after === 1 ? reply(200, { notices: [] }) : reply(409, {}) // the release poll, then stop the loop
        if (compacting && !offered && e.url.includes('wait=20s')) {
          offered = true
          return reply(200, { notices: [{ id: 'ntc_1', routeVersion: 1 }], digest: 'dgt_1', text: 'Cuejack: 1 notice(s)\n(digest dgt_1)' })
        }
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: true })
    await clock.settle()
    const compacted = $.session.compact({ instructions: 'keep the plan', messages: [{ role: 'user', text: 'hi', toolUses: [] }] } as never)
    await clock.settle()
    await clock.advance(1000)
    expect(offered).toBe(true)
    handled = true // the originator read it with notices and acked it
    release()
    await compacted
    await clock.advance(1000)
    await started
    expect(after).toBe(2)
    expect(submits).toBe(0)
    expect(acked).toBe(0)
  })

  // A host-driven session (the SDK, stream-json under Paseo) has no person
  // at the prompt, but it runs a submitted turn: it delivers like an
  // interactive one. An executor session stays inert.
  const hosted = ($t: any, on: any, env: Record<string, string>) => {
    mock.env(on, env)
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
    const seen = { submits: [] as string[], acked: 0, fetches: 0 }
    on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
    on('turn.complete', () => ({ text: '' }))
    on('prompt.submit', async ($: any, e: any) => {
      seen.submits.push(e.text)
      await showTurn($t, e.text)
      return { text: e.text }
    })
    let offered = false
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($: any, e: any) => {
      seen.fetches++
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/notices/ack') {
        seen.acked++
        return reply(200, { acknowledged: 1 })
      }
      if (path === '/v1/waiters/poll') {
        if (seen.acked) return reply(409, {}) // a newer load: the Mod's loop stops
        offered = true
        return reply(200, { notices: [{ id: 'ntc_1', routeVersion: 1 }], digest: 'dgt_1', text: 'Cuejack: 1 notice(s)\n(digest dgt_1)' })
      }
      return reply(404, {})
    })
    return { clock, seen, offered: () => offered }
  }

  test('a non-interactive session submits the digest at idle and acknowledges it', SESSION, async ($, on) => {
    const { clock, seen } = hosted($, on, {})
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: false })
    await clock.advance(1000)
    await clock.advance(1000)
    await started
    expect(seen.submits.length).toBe(1)
    expect(seen.submits[0]?.includes('(digest dgt_1)')).toBe(true)
    expect(seen.acked).toBe(1)
  })

  test('a non-interactive executor session neither polls nor submits', SESSION, async ($, on) => {
    const { clock, seen, offered } = hosted($, on, { CUEJACK_ROLE: 'executor' })
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: false })
    await clock.advance(1000)
    await clock.advance(1000)
    await started
    expect(offered()).toBe(false)
    expect(seen.submits.length).toBe(0)
    expect(seen.acked).toBe(0)
  })
})

// The poll at release is awaited: a compaction, a turn or a session end
// that begins while it is in flight gives the delivery up. Nothing is
// claimed, submitted or acknowledged, and the main loop polls again.
describe('owner inputs', () => {
  // The daemon's mocked answers for an owner input (inputs.md): the poll
  // hands it over until the Mod reports sending; each report answers with
  // `answer(outcome)`; the loop stops (409) once the input is settled.
  const drive = (on: any, clock: any, answer: (outcome: string) => boolean, onSending = () => {}) => {
    const seen = { reports: [] as { outcome: string, reason?: string }[], polls: [] as any[], settled: false }
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($: any, e: any) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/waiters/input') {
        const body = JSON.parse(e.init?.body ?? "{}")
        expect(body.inputId).toBe('inp_1')
        expect(body.waiter.length > 0).toBe(true)
        seen.reports.push({ outcome: body.outcome, reason: body.reason })
        if (body.outcome !== 'sending') seen.settled = true
        else onSending()
        return reply(200, { recorded: answer(body.outcome) })
      }
      if (path === '/v1/waiters/poll') {
        seen.polls.push(JSON.parse(e.init?.body ?? "{}"))
        if (seen.settled) return reply(409, {})
        if (!seen.reports.length) return reply(200, { notices: [], input: { id: 'inp_1', text: '[From the user]\n\nhi' } })
        if (!answer('sending')) return reply(409, {})
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    return seen
  }

  // An input that arrives while the session is busy is submitted once it is
  // idle, as the user's own words, after the sending report, and reported
  // delivered.
  test('is submitted once at idle as the user\'s words and reported delivered', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    let compacting = false
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    on('session.compact', async () => {
      compacting = true
      await gate
      compacting = false
      return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] }
    })
    const seen = drive(on, clock, () => true)
    const submits: { text: string, asUser: unknown, compacting: boolean, reports: number }[] = []
    on('prompt.submit', ($, e) => {
      submits.push({ text: e.text, asUser: (e.origin as any)?.asUser, compacting, reports: seen.reports.length })
      return { text: e.text }
    })
    const compacted = $.session.compact({ instructions: '', messages: [{ role: 'user', text: 'hi', toolUses: [] }] } as never)
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: true })
    await clock.advance(20_000)
    expect(submits.length).toBe(0)
    expect(seen.reports.length).toBe(0)
    release()
    await compacted
    await clock.advance(2000)
    expect(submits.length).toBe(1)
    expect(submits[0]?.text).toBe('[From the user]\n\nhi')
    expect(submits[0]?.asUser).toBe(true)
    expect(submits[0]?.compacting).toBe(false)
    expect(submits[0]?.reports).toBe(1) // sending was reported before the submit
    expect(seen.reports.map(r => r.outcome)).toEqual(['sending', 'delivered'])
    expect(seen.polls.every(p => p.inputs === true)).toBe(true)
    await clock.advance(1000)
    await started
  })

  // A compaction that starts after the claim holds the submit until it
  // ends; the input is submitted once, not refused.
  test('a compaction after the claim makes it wait for idle again', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    let compacting = false
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    on('session.compact', async () => {
      compacting = true
      await gate
      compacting = false
      return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] }
    })
    let compacted: Promise<unknown> | null = null
    const seen = drive(on, clock, () => true, () => {
      compacted ??= $.session.compact({ instructions: '', messages: [{ role: 'user', text: 'hi', toolUses: [] }] } as never)
    })
    const submits: boolean[] = []
    on('prompt.submit', ($, e) => { submits.push(compacting); return { text: e.text } })
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: true })
    await clock.advance(5000)
    expect(seen.reports.map(r => r.outcome)).toEqual(['sending'])
    expect(submits.length).toBe(0)
    release()
    await compacted
    await clock.advance(2000)
    expect(submits).toEqual([false])
    expect(seen.reports.map(r => r.outcome)).toEqual(['sending', 'delivered'])
    await clock.advance(1000)
    await started
  })

  test('a dropped prompt is reported refused with the reason', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    on('prompt.submit', () => ({ drop: 'blocked by a hook' }))
    const seen = drive(on, clock, () => true)
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: true })
    await clock.advance(3000)
    expect(seen.reports).toEqual([{ outcome: 'sending' }, { outcome: 'refused', reason: 'Claude Code did not take the prompt: blocked by a hook' }])
    await clock.advance(1000)
    await started
  })

  // The daemon moved nothing on sending (another load, or the input was
  // settled): the Mod never submits it.
  test('an input the daemon did not hand over is never submitted', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    let submits = 0
    on('prompt.submit', ($, e) => { submits++; return { text: e.text } })
    const seen = drive(on, clock, () => false)
    const started = $.session.start({ cwd: '/tmp', surface: null, isInteractive: true })
    await clock.advance(3000)
    expect(submits).toBe(0)
    expect(seen.reports.map(r => r.outcome)).toEqual(['sending'])
    await started
  })
})

describe('a release poll in flight', () => {
  for (const [name, move] of [
    ['a compaction starts', ($: any, seen: any) => {
      seen.compacted = $.session.compact({ instructions: '', messages: [{ role: 'user', text: 'hi', toolUses: [] }] } as never)
    }],
    ['a turn starts', async ($: any) => {
      await $.turn.start({ text: 'typed meanwhile', turnId: 't1' })
    }],
    ['the session ends', async ($: any, seen: any) => {
      await $.session.end({ sessionId: 'sess-1', reason: 'clear' } as never)
      seen.sid = 'sess-2'
    }],
  ] as const) {
    test('gives the delivery up when ' + name, SESSION, async ($, on) => {
      mock.env(on, {})
      // The test's $ has no store noun: the store is answered from a map the
      // test reads.
      const store = new Map<string, unknown>()
      on('store.get', ($: any, e: any) => ({ value: store.get(e.key) }))
      on('store.set', ($: any, e: any) => { store.set(e.key, e.value); return { value: undefined } })
      on('store.delete', ($: any, e: any) => { store.delete(e.key); return { value: undefined } })
      on('store.keys', () => ({ value: [...store.keys()] }))
      const clock = mock.clock(on)
      const seen = { sid: 'sess-1', submits: 0, acks: 0, polls: 0, released: false, done: false, compacted: null as null | Promise<unknown> }
      on('session.id', () => ({ value: seen.sid }))
      on('session.cwd', () => ({ value: '/repo' }))
      on('session.messages', () => ({ value: [] }))
      on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
      on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
      on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
      let compactGate = () => {}
      const compacting = new Promise<void>(resolve => { compactGate = resolve })
      on('session.compact', async () => {
        await compacting
        return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] }
      })
      on('prompt.submit', ($: any, e: any) => { seen.submits++; return { text: e.text } })
      let fetchGate = () => {}
      const fetched = new Promise<void>(resolve => { fetchGate = resolve })
      const digest = { notices: [{ id: 'ntc_1', routeVersion: 1 }], digest: 'dgt_1', text: 'Cuejack: 1 notice(s)\n(digest dgt_1)' }
      const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
      on('http.fetch', async ($: any, e: any) => {
        const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
        if (path === '/v1/waiters' || path === '/v1/waiters/release' || path === '/v1/agents/observe') return reply(200, { live: true, recorded: true })
        if (path === '/v1/notices/ack') {
          seen.acks++
          return reply(200, { acknowledged: 1 })
        }
        if (path === '/v1/waiters/poll') {
          if (seen.done) return reply(409, {}) // a newer load: the Mod's loop stops
          seen.polls++
          if (seen.polls === 1) return reply(200, digest)
          if (seen.polls === 2) { // the poll at release
            seen.released = true
            await fetched
            return reply(200, digest)
          }
          await clock.sleep(1000)
          return reply(200, { notices: [] })
        }
        return reply(404, {})
      })
      const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.settle()
      await clock.advance(1000) // past the settle delay: the poll at release is in flight
      expect(seen.released).toBe(true)
      await move($, seen)
      await clock.settle()
      seen.done = true
      fetchGate()
      await clock.advance(1000)
      expect(seen.submits).toBe(0)
      expect(seen.acks).toBe(0)
      expect(store.has('claims:sess-1')).toBe(false) // nothing was claimed
      compactGate()
      if (seen.compacted) await seen.compacted
      await clock.advance(20_000) // a heartbeat of a wait the loop may have begun meets the stop
      await started
      expect(seen.submits).toBe(0)
      expect(seen.acks).toBe(0)
    })
  }
})

describe('roster reports', () => {
  test('registers with cwd and surface, and reports the rebuilt ring when the daemon asks', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.cwd', () => ({ value: '/repo/sub' }))
    on('session.messages', () => ({ value: [
      { role: 'user', text: 'fix it', toolUses: [] },
      { role: 'assistant', text: 'done', toolUses: [{ tool_use_id: 'u1', tool: 'Bash', input: {}, text: 'ok' }] },
    ] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    const bodies: Record<string, any> = {}
    let asked = false
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      bodies[path] = JSON.parse(e.init?.body ?? '{}')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/agents/observe') return reply(200, { recorded: true })
      if (path === '/v1/waiters/poll') {
        if (!asked) {
          asked = true
          delete bodies['/v1/agents/observe']
          return reply(200, { notices: [], report: true })
        }
        if (bodies['/v1/agents/observe']) return reply(409, {}) // reported: stop the loop
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/repo/sub', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await clock.advance(1000)
    await started
    expect(bodies['/v1/waiters'].cwd).toBe('/repo/sub')
    expect(bodies['/v1/waiters'].surface).toBe('cli')
    const report = bodies['/v1/agents/observe']
    expect(report.originator).toBe('claude:sess-1')
    expect(report.waiter).toBe(bodies['/v1/waiters'].waiter)
    expect(report.activity.prompt).toBe('fix it')
    expect(report.activity.text).toBe('done')
    expect(report.activity.running).toBe(undefined)
    expect(report.activity.state).toBe(undefined) // no turn edge seen since the load: no state
    expect(report.activity.rebuilt).toBe(true)
    expect(report.activity.name).toBe(null)
    expect(report.activity.nameSource).toBe(null)
  })
})

describe('a refused report', () => {
  test('is logged and sent again with the status only', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: [{ role: 'user', text: 'x'.repeat(900), toolUses: [] }] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    const logs: string[] = []
    on('ui.log', ($, e) => { logs.push(e.text); return { value: undefined } })
    const reports: Record<string, any>[] = []
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/agents/observe') {
        const body = JSON.parse(e.init?.body ?? '{}')
        reports.push(body.activity)
        return body.activity.prompt ? reply(400, { code: 'invalid_argument', message: 'bad report canary-Mq4d-token' }) : reply(200, { recorded: true })
      }
      if (path === '/v1/waiters/poll') {
        if (reports.length >= 2) return reply(409, {})
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await clock.advance(1000)
    await started
    expect(reports.length).toBe(2)
    expect(reports[0].prompt.length > 0).toBe(true)
    expect(reports[1].prompt).toBe(undefined)
    expect(reports[1].rebuilt).toBe(true)
    expect(logs.some(l => l.includes('refused the activity report') && l.includes('HTTP 400'))).toBe(true)
    expect(logs.join('\n')).not.toContain('canary')
  })
})

describe('a report across /clear', () => {
  test('a retry is dropped when the session changed, never sent to the new one', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    let sid = 'sess-1'
    on('session.id', () => ({ value: sid }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: [{ role: 'user', text: sid === 'sess-1' ? 'old work' : 'new work', toolUses: [] }] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    on('session.end', ($, e) => ({ sessionId: e.sessionId }))
    const logs: string[] = []
    on('ui.log', ($, e) => { logs.push(e.text); return { value: undefined } })
    const reports: { originator: string, activity: Record<string, any> }[] = []
    let done = false
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters' || path === '/v1/waiters/release') return reply(200, { live: true })
      if (path === '/v1/agents/observe') {
        reports.push(JSON.parse(e.init?.body ?? '{}'))
        await clock.sleep(1000) // the first send is slow, and then refused
        return reply(404, { code: 'not_found' })
      }
      if (path === '/v1/waiters/poll') {
        if (done) return reply(409, {})
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    expect(reports.length).toBe(1) // the rebuilt ring of sess-1, in flight
    await $.session.end({ reason: 'clear', sessionId: 'sess-1' } as never)
    sid = 'sess-2'
    await clock.advance(1000)
    await clock.advance(1000)
    done = true
    await clock.advance(2000)
    await started
    expect(reports.filter(r => r.originator === 'claude:sess-1').length).toBe(1)
    // The new epoch has its own rebuild; it must never retry the old ring.
    const resumed = reports.filter(r => r.originator === 'claude:sess-2')
    expect(resumed.length > 0).toBe(true)
    expect(resumed.some(r => r.activity.prompt === 'new work')).toBe(true)
    expect(resumed.every(r => r.activity.prompt === undefined || r.activity.prompt === 'new work')).toBe(true)
    expect(logs.some(l => l.includes('not sent again'))).toBe(true)
  })
})

describe('report order', () => {
  test('idle fails, working lands, and the idle retry is dropped or rejected as stale', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    on('classic.SessionStart', () => ({}))
    on('turn.start', ($, e) => ({ turnId: e.turnId }))
    const logs: string[] = []
    on('ui.log', ($, e) => { logs.push(e.text); return { value: undefined } })
    // The daemon: it orders one waiter's reports by seq.
    let highest = 0
    let idleFails = true
    const sent: { seq: number, state: string, answer: string }[] = []
    let done = false
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/agents/observe') {
        const body = JSON.parse(e.init?.body ?? '{}')
        const state = body.activity.state
        if (state === 'idle' && idleFails) {
          idleFails = false
          await clock.sleep(1000)
          sent.push({ seq: body.seq, state, answer: 'failed' })
          return reply(503, { code: 'unavailable' })
        }
        if (body.seq <= highest) {
          sent.push({ seq: body.seq, state, answer: 'stale' })
          return reply(200, { recorded: false, stale: true })
        }
        highest = body.seq
        sent.push({ seq: body.seq, state, answer: 'recorded' })
        return reply(200, { recorded: true })
      }
      if (path === '/v1/waiters/poll') {
        if (done) return reply(409, {})
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.classic.SessionStart({ source: 'startup', session_id: 'sess-1' } as never) // idle: its send hangs, then fails
    await clock.settle()
    await $.turn.start({ text: 'go', turnId: 't1' }) // working: lands first
    await clock.settle()
    await clock.advance(1000) // the idle send fails now
    await clock.advance(1000)
    done = true
    await clock.advance(2000)
    await started
    const recorded = sent.filter(x => x.answer === 'recorded')
    expect(recorded.length).toBe(1)
    expect(recorded[0]?.state).toBe('working')
    // The idle retry never landed: dropped by the Mod, or rejected as stale.
    expect(sent.filter(x => x.state === 'idle' && x.answer === 'recorded').length).toBe(0)
    expect(sent.filter(x => x.state === 'idle').every(x => x.answer !== 'recorded')).toBe(true)
    expect(sent.some(x => x.state === 'idle' && x.answer === 'failed')).toBe(true)
  })

  test('an idle retry already in flight when working lands is rejected as stale, and that is final', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    on('classic.SessionStart', () => ({}))
    on('turn.start', ($, e) => ({ turnId: e.turnId }))
    on('ui.log', () => ({ value: undefined }))
    let highest = 0
    let idleCalls = 0
    const sent: { seq: number, state: string, answer: string }[] = []
    let done = false
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/agents/observe') {
        const body = JSON.parse(e.init?.body ?? '{}')
        const state = body.activity.state
        if (state === 'idle' && ++idleCalls === 1) {
          sent.push({ seq: body.seq, state, answer: 'failed' })
          return reply(503, { code: 'unavailable' }) // the first send fails at once
        }
        if (state === 'idle') await clock.sleep(1000) // the retry is slow: working lands meanwhile
        if (body.seq <= highest) {
          sent.push({ seq: body.seq, state, answer: 'stale' })
          return reply(200, { recorded: false, stale: true })
        }
        highest = body.seq
        sent.push({ seq: body.seq, state, answer: 'recorded' })
        return reply(200, { recorded: true })
      }
      if (path === '/v1/waiters/poll') {
        if (done) return reply(409, {})
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.classic.SessionStart({ source: 'startup', session_id: 'sess-1' } as never)
    await clock.settle() // the idle send failed; its retry is in flight
    await $.turn.start({ text: 'go', turnId: 't1' })
    await clock.settle()
    await clock.advance(1000)
    await clock.advance(1000)
    done = true
    await clock.advance(2000)
    await started
    expect(sent.map(x => x.state + ':' + x.answer)).toEqual(['idle:failed', 'working:recorded', 'idle:stale'])
  })
})

describe('tool.call binding', () => {
  const bound = ($t: any, on: any, answer: (n: number) => unknown) => {
    mock.env(on, {})
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    const order: string[] = []
    const seen: Record<string, unknown>[] = []
    on('http.fetch', ($: any, e: any) => {
      if (!e.url.endsWith('/v1/calls')) throw new Error('unexpected ' + e.url)
      order.push('named ' + e.init?.body)
      return { value: answer(order.length) }
    })
    on('tool.call', ($: any, e: any) => {
      order.push('called ' + e.tool)
      seen.push({ ...e })
      return { result: 'ok' }
    })
    return { order, seen, clock }
  }
  const OK = { status: 200, ok: true, headers: {}, text: '{}' }

  test('names the call to the daemon first and leaves its input as the model wrote it', SESSION, async ($, on) => {
    const { order, seen } = bound($, on, () => OK)
    const args = { tool: 'mcp__plugin_cuejack_cuejack__tasks', tool_use_id: 'toolu_1', all: true }
    await $.tool.call(args as never)
    await $.tool.call({ tool: 'mcp__other__tasks', tool_use_id: 'toolu_2' } as never)
    expect(order).toEqual(['named {"call":"toolu_1","session":"claude:sess-1"}', 'called ' + args.tool, 'called mcp__other__tasks'])
    expect(seen[0]).toEqual(args)
  })

  test('denies a call the daemon refused to bind', SESSION, async ($, on) => {
    const { seen } = bound($, on, () => ({ status: 409, ok: false, headers: {}, text: '{"error":{"code":"conflict","message":"taken"}}' }))
    const res = await $.tool.call({ tool: 'mcp__plugin_cuejack_cuejack__tasks', tool_use_id: 'toolu_1' } as never)
    expect(seen.length).toBe(0)
    expect(JSON.stringify(res)).toContain('could not bind')
  })

  test('refuses a session_id that the model wrote', SESSION, async ($, on) => {
    const { order } = bound($, on, () => OK)
    const res = await $.tool.call({ tool: 'mcp__plugin_cuejack_cuejack__tasks', tool_use_id: 'toolu_1', session_id: 'sess-2' } as never)
    expect(order).toEqual([])
    expect(JSON.stringify(res)).toContain('could not bind')
  })

  test('stops at one deadline while the daemon stalls', SESSION, async ($, on) => {
    mock.env(on, {})
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    const waits: number[] = []
    on('http.fetch', async ($: any, e: any) => {
      const ms = e.init?.timeoutMs ?? e.timeoutMs ?? 30_000
      waits.push(ms)
      await clock.advance(Math.min(ms, 2000)) // the request took this long, then failed
      throw new Error('timeout')
    })
    let res: unknown
    const call = $.tool.call({ tool: 'mcp__plugin_cuejack_cuejack__tasks', tool_use_id: 'toolu_1' } as never).then((r: unknown) => { res = r })
    for (let i = 0; i < 40 && res === undefined; i++) await clock.advance(250)
    await call
    expect(waits).toEqual([5000, 2750, 500])
    expect(JSON.stringify(res)).toContain('could not bind')
  })

  test('is inert in a Cuejack executor session', SESSION, async ($, on) => {
    mock.env(on, { CUEJACK_ROLE: 'executor' })
    // The kit's $.tool.call runs tool.check first (2.1.310): the owner
    // allows nested delegation, so the call reaches tool.call.
    on('http.fetch', ($, e) => {
      if (!e.url.endsWith('/v1/settings')) throw new Error('unexpected ' + e.url)
      return { value: { status: 200, ok: true, headers: {}, text: JSON.stringify({ nestedDelegation: true }) } }
    })
    const seen: Record<string, unknown>[] = []
    on('tool.call', ($, e) => {
      seen.push({ ...e })
      return { result: 'ok' }
    })
    on('session.id', () => ({ value: 'sess-1' }))
    await $.tool.call({ tool: 'mcp__plugin_cuejack_cuejack__delegate', brief: 'x' } as never)
    expect(seen.length).toBe(1)
    expect(seen[0]?.brief).toBe('x')
    expect('session_id' in (seen[0] ?? {})).toBe(false)
  })
})

describe('delivery modes', () => {
  // The daemon hands over one steer or interrupt message per poll, bound to
  // a turn id. The Mod acts only on the main loop's running
  // turn with that id, and reports the outcome under its waiter.
  const setup = ($t: any, on: any, polls: unknown[]) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: seen.sid }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
    on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
    on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
    on('turn.complete', () => ({ text: '' }))
    const seen = {
      aborted: [] as string[], outcomes: [] as string[], acked: 0, submits: [] as string[], done: false,
      inputs: [] as string[], // owner input reports
      abortError: '', abortTries: 0, inputClaim: null as null | (() => Promise<void>),
      sid: 'sess-1', // the session id; /clear moves it
      record: true, // the daemon's answer to a delivery report
      onSending: null as null | (() => Promise<void>), // runs before the daemon answers a sending report
      // hold: the Mod's next transcript read waits for it, a window between
      // the turn check and the append.
      hold: null as null | Promise<void>,
      logs: [] as string[], // the Mod's debug log lines
    }
    on('session.messages', async () => {
      if (seen.hold) {
        const h = seen.hold
        seen.hold = null
        await h
      }
      return { value: [] }
    })

    // The kit stores a plugin's append as a session does; this reads the
    // rows back.
    const session = mock.session(on)
    const appended = () => session.appended().map((r: any) => r.message.content[0].text)
    on('ui.log', ($: any, e: any) => { seen.logs.push(e.text); return { value: undefined } })
    on('turn.abort', ($: any, e: any) => {
      seen.abortTries++
      if (seen.abortError) return { deny: seen.abortError } // rejects the caller, as the engine's own does
      if (e.turnId !== 't1') return { deny: '$.turn.abort: no turn is running (asked for ' + e.turnId + ')' }
      seen.aborted.push(e.turnId)
      return { value: undefined }
    })
    on('prompt.submit', async ($: any, e: any) => { seen.submits.push(e.text); await showTurn($t, e.text); return { text: e.text } })
    // A local tool runs until the test ends it: the safe point for a steer.
    const gates: (() => void)[] = []
    on('tool.call', async () => { await new Promise<void>(r => gates.push(r)); return { result: 'ok' } })
    const runTool = async ($: any) => {
      const ended = $.tool.call({ tool: 'Bash', command: 'make' })
      await clock.settle()
      return async () => { gates.shift()?.(); await ended; await clock.settle() }
    }
    let last: unknown = null // the last poll's answer, until a poll finds nothing
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($: any, e: any) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters' || path === '/v1/agents/observe') return reply(200, { live: true, recorded: true })
      if (path === '/v1/waiters/delivery') {
        seen.outcomes.push(JSON.parse(e.init.body).outcome)
        if (seen.outcomes.at(-1) === 'sending') await seen.onSending?.()
        return reply(200, { recorded: seen.record })
      }
      if (path === '/v1/waiters/input') {
        const body = JSON.parse(e.init.body)
        seen.inputs.push(body.outcome)
        if (body.outcome === 'sending' && last) delete (last as any).input
        if (body.outcome === 'sending' && seen.inputClaim) await seen.inputClaim()
        return reply(200, { recorded: true })
      }
      if (path === '/v1/notices/ack') {
        seen.acked++
        return reply(200, { acknowledged: 1 })
      }
      if (path === '/v1/waiters/poll') {
        if (seen.done) return reply(409, {}) // a newer load: the Mod's loop stops
        if (e.url.includes('wait=0s') && last) return reply(200, last) // the poll at release: still pending
        if (polls.length) return reply(200, last = polls.shift())
        last = null
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    return { clock, seen, appended, runTool }
  }
  // Its digest id is hex, as the daemon's are: only such an id in a turn's
  // prompt binds that turn to the digest.
  const msg = (mode: string, turnId: string, state = '') => {
    const digest = 'dgt_' + [...mode + turnId + state].map(c => c.charCodeAt(0).toString(16)).join('')
    return {
      notices: [{ id: 'ntc_' + mode + turnId + state, routeVersion: 1 }], digest,
      text: 'Message from agent codex-cli-000001\n(digest ' + digest + ')',
      control: { messageId: 'msg_' + mode + turnId, mode, turnId, state },
    }
  }

  // An owner input that waits for idle never stops the loop: a
  // peer interrupt in the same poll still ends its turn, and the input is
  // submitted once the session is idle.
  test('an owner input waiting for idle keeps a peer interrupt working', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    const input = { id: 'inp_1', text: 'owner input' }
    polls.push({ ...msg('interrupt', 't1', 'pending'), input })
    await clock.advance(20_000)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.outcomes).toEqual(['sending', 'ended'])
    expect(seen.submits).toEqual([])
    expect(seen.inputs).toEqual([])
    await $.turn.complete({ turnId: 't1', reason: 'interrupted', answer: '' } as never)
    polls.push({ notices: [], input })
    await clock.advance(3000)
    expect(seen.submits).toEqual(['owner input'])
    expect(seen.inputs).toEqual(['sending', 'delivered'])
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('timed owner input appends user words at a safe point, never a peer digest', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended, runTool } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    const endTool = await runTool($)
    polls.push({ notices: [], input: { id: 'inp_1', text: '[From the user]\n\nNow', timing: 'steer', turnId: 't1' } })
    await clock.advance(3000)
    expect(appended()).toEqual(['[From the user]\n\nNow'])
    expect(seen.inputs).toEqual(['sending', 'delivered'])
    expect(seen.acked).toBe(0)
    expect(seen.submits).toEqual([])
    await endTool()
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('timed owner stop claims once, aborts its turn, then submits at idle', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push({ notices: [], input: { id: 'inp_1', text: 'owner stop and send', timing: 'interrupt', turnId: 't1' } })
    await clock.advance(3000)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.inputs).toEqual(['sending'])
    expect(seen.submits).toEqual([])
    await $.turn.complete({ turnId: 't1', reason: 'interrupted', answer: '' } as never)
    await clock.advance(3000)
    expect(seen.submits).toEqual(['owner stop and send'])
    expect(seen.inputs).toEqual(['sending', 'delivered'])
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('a timed owner control never acts on a newer running turn', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push({ notices: [], input: { id: 'inp_1', text: 'stale user words', timing: 'interrupt', turnId: 'old' } })
    await clock.advance(3000)
    expect(seen.aborted).toEqual([])
    expect(seen.inputs).toEqual(['sending', 'refused'])
    expect(seen.submits).toEqual([])
    expect(appended()).toEqual([])
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('an unknown owner interrupt never submits or tries the control again', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    seen.abortError = 'engine unavailable'
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push({ notices: [], input: { id: 'inp_1', text: 'unknown user words', timing: 'interrupt', turnId: 't1' } })
    await clock.advance(3000)
    await $.turn.complete({ turnId: 't1', reason: 'interrupted', answer: '' } as never)
    await clock.advance(3000)
    expect(seen.abortTries).toBe(1)
    expect(seen.inputs).toEqual(['sending'])
    expect(seen.submits).toEqual([])
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('an owner interrupt that Claude Code refuses for its turn id is refused, never sent', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    seen.abortError = '$.turn.abort: t1 is not the running turn (t9)'
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push({ notices: [], input: { id: 'inp_1', text: 'refused user words', timing: 'interrupt', turnId: 't1' } })
    await clock.advance(3000)
    await $.turn.complete({ turnId: 't1', reason: 'answer', answer: '' } as never)
    await clock.advance(3000)
    expect(seen.abortTries).toBe(1)
    expect(seen.inputs).toEqual(['sending', 'refused'])
    expect(seen.submits).toEqual([])
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('a retained queue prompt does not hold a newer owner steer', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended, runTool } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    seen.inputClaim = async () => {
      seen.inputClaim = null
      await $.turn.start({ text: 'human turn', turnId: 't1' })
    }
    polls.push({ notices: [], input: { id: 'inp_queue', text: 'after the turn', timing: 'queue' } })
    await clock.advance(3000)
    expect(seen.inputs).toEqual(['sending'])
    expect(seen.submits).toEqual([])
    const endTool = await runTool($)
    polls.push({ notices: [], input: { id: 'inp_now', text: '[From the user]\n\nNow', timing: 'steer', turnId: 't1' } })
    await clock.advance(3000)
    expect(appended()).toEqual(['[From the user]\n\nNow'])
    expect(seen.submits).toEqual([])
    await endTool()
    await $.turn.complete({ turnId: 't1', reason: 'completed', answer: '' } as never)
    await clock.advance(3000)
    expect(seen.submits).toEqual(['after the turn'])
    expect(seen.inputs).toEqual(['sending', 'sending', 'delivered', 'delivered'])
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('a steer is tried in its running turn only; another turn is stale', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended, runTool } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    const endTool = await runTool($)
    polls.push(msg('steer', 't1'), msg('steer', 't0'))
    await clock.advance(1000)
    await clock.advance(1000)
    await endTool()
    seen.done = true
    await clock.advance(1000)
    await started
    // t1 runs: the row is appended into it and acknowledged with its turn;
    // t0 does not run: stale without a try.
    expect(appended()).toEqual([msg('steer', 't1').text])
    expect(seen.outcomes).toEqual(['stale'])
    expect(seen.acked).toBe(1)
    expect(seen.submits.length).toBe(0)
  })

  test('a refused steer is not acknowledged and waits as queue', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended, runTool } = setup($, on, polls)
    on('session.append', { door: 'note' }, () => ({ deny: 'refused by policy canary-Mq4d-token' }))
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    const endTool = await runTool($)
    polls.push(msg('steer', 't1'))
    await clock.advance(1000)
    await endTool()
    seen.done = true
    await clock.advance(1000)
    await started
    expect(appended()).toEqual([])
    expect(seen.outcomes).toEqual(['stale'])
    expect(seen.acked).toBe(0)
    const line = seen.logs.find(l => l.includes('could not be appended'))
    expect(line).toContain('(a plugin refused it)')
    expect(seen.logs.join('\n')).not.toContain('canary')
  })

  // A field bug: a row appended while a response streamed
  // split the assistant message around its advisor result, and every later
  // request failed. A steer waits for a local tool of its turn.
  test('a steer waits for a local tool of its turn, never while a response streams', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended, runTool } = setup($, on, polls)
    let streamed!: () => void
    const streaming = new Promise<void>(r => { streamed = r })
    on('turn.step', async function* ($: any, e: any) {
      yield { kind: 'text', index: 0, text: 'part' }
      await streaming // a server tool runs inside the response
      return { turnId: e.turnId, index: e.index, answer: 'part', toolUses: [], stopReason: 'tool_use', usage: null }
    })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    const step = (async () => { for await (const chunk of $.turn.step({ turnId: 't1', index: 0, model: 'test', messageCount: 1 })) {} })()
    await clock.settle()
    polls.push(msg('steer', 't1'))
    await clock.advance(3000)
    const endTool = await runTool($) // a tool started while the response still streams
    await clock.advance(3000)
    expect(appended()).toEqual([])
    expect(seen.outcomes).toEqual([])
    streamed(); await step
    await clock.advance(1000)
    expect(appended()).toEqual([msg('steer', 't1').text])
    expect(seen.acked).toBe(1)
    await endTool()
    seen.done = true
    await clock.advance(1000)
    await started
  })

  test('a steer whose tool ends during its claim reads waits for the next tool, then is shown once', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended, runTool } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle(); await $.turn.start({ text: 'work', turnId: 't1' })
    const endTool = await runTool($)
    let release!: () => void
    seen.hold = new Promise<void>(r => { release = r })
    polls.push(msg('steer', 't1')); await clock.advance(1000)
    await endTool(); release(); await clock.settle(); await clock.advance(1000)
    expect(appended()).toEqual([])
    // The next safe point must still show and acknowledge exactly once.
    const endNext = await runTool($)
    await clock.advance(1000)
    expect(appended()).toEqual([msg('steer', 't1').text])
    expect(seen.acked).toBe(1)
    await endNext(); seen.done = true; await clock.advance(1000); await started
  })

  test('a steer waits while a compaction that began during its claim reads runs', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended, runTool } = setup($, on, polls)
    let compactEnd!: () => void
    const compactGate = new Promise<void>(r => { compactEnd = r })
    on('session.compact', async () => { await compactGate; return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] } })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle(); await $.turn.start({ text: 'work', turnId: 't1' })
    const endTool = await runTool($)
    let release!: () => void
    seen.hold = new Promise<void>(r => { release = r })
    polls.push(msg('steer', 't1')); await clock.advance(1000)
    const compact = $.session.compact({ trigger: 'manual', messages: [{ role: 'user', text: 'work', toolUses: [] }] })
    await clock.settle(); release(); await clock.settle(); await clock.advance(1000)
    const before = appended()
    compactEnd(); await compact; await endTool(); seen.done = true; await clock.advance(1000); await started
    expect(before).toEqual([])
  })
  test('a steer whose turn ends before a local tool runs is stale and waits as queue', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen, appended } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push(msg('steer', 't1'))
    await clock.advance(20_000) // past a heartbeat
    expect(appended()).toEqual([])
    expect(seen.outcomes).toEqual([])
    await $.turn.complete({ turnId: 't1', reason: 'complete', answer: 'done' } as never)
    await clock.advance(1000)
    expect(appended()).toEqual([])
    expect(seen.outcomes).toEqual(['stale'])
    expect(seen.acked).toBe(0)
    seen.done = true
    await clock.advance(1000)
    await started
  })

  test('an interrupt ends its bound turn, then the message is shown alone at idle', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push(msg('interrupt', 't1', 'pending'))
    await clock.advance(1000)
    expect(seen.outcomes).toEqual(['sending', 'ended'])
    expect(seen.aborted).toEqual(['t1'])
    await $.turn.complete({ turnId: 't1', reason: 'aborted', answer: '' } as never)
    polls.push(msg('interrupt', 't1', 'ended'))
    await clock.advance(1000)
    await clock.advance(1000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.submits.length).toBe(1)
    expect(seen.acked).toBe(1)
  })

  test('an interrupt for a turn that is not running is stale, and nothing is aborted', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'newer', turnId: 't2' })
    polls.push(msg('interrupt', 't1', 'sending'))
    await clock.advance(1000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.aborted.length).toBe(0)
    expect(seen.outcomes).toEqual(['stale'])
  })

  test('an interrupt that Claude Code refuses for its turn id is stale', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    seen.abortError = '$.turn.abort: no turn is running (asked for t1)'
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push(msg('interrupt', 't1', 'pending'))
    await clock.advance(1000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.abortTries).toBe(1)
    expect(seen.outcomes).toEqual(['sending', 'stale'])
  })

  // An abort error that says nothing about the turn is no outcome: the
  // daemon keeps the message sending and hands it over again.
  test('an interrupt whose abort outcome is unknown is not stale: the same turn is tried again', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    seen.abortError = 'engine unavailable'
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push(msg('interrupt', 't1', 'pending'), msg('interrupt', 't1', 'sending'))
    await clock.advance(1000)
    expect(seen.abortTries).toBe(1) // paced, not at once
    expect(seen.outcomes).toEqual(['sending'])
    seen.abortError = ''
    await clock.advance(3000)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.outcomes).toEqual(['sending', 'sending', 'ended'])
    expect(seen.submits).toEqual([])
    expect(seen.acked).toBe(0)
    seen.done = true
    await clock.advance(2000)
    await started
  })

  test('an interrupt whose abort outcome is unknown is stale once its turn ended, and never ends a newer turn', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    seen.abortError = 'engine unavailable'
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    polls.push(msg('interrupt', 't1', 'pending'), msg('interrupt', 't1', 'sending'))
    await clock.advance(1000)
    await $.turn.complete({ turnId: 't1', reason: 'answer', answer: '' } as never)
    await $.turn.start({ text: 'newer', turnId: 't2' })
    await clock.advance(3000)
    expect(seen.abortTries).toBe(1)
    expect(seen.outcomes).toEqual(['sending', 'stale'])
    seen.done = true
    await clock.advance(2000)
    await started
  })

  // A reload between two tries: this load saw no turn start, and the daemon
  // hands over the interrupt that the load before it left sending.
  test('after a reload, a sending interrupt is tried again by its turn id, then shown once', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    polls.push(msg('interrupt', 't1', 'sending'))
    await clock.advance(1000)
    expect(seen.abortTries).toBe(1)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.outcomes).toEqual(['sending', 'ended'])
    await $.turn.complete({ turnId: 't1', reason: 'aborted', answer: '' } as never)
    polls.push(msg('interrupt', 't1', 'ended'))
    await clock.advance(3000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.abortTries).toBe(1)
    expect(seen.submits).toEqual([msg('interrupt', 't1', 'ended').text])
    expect(seen.acked).toBe(1)
  })

  test('after a reload, a sending interrupt whose turn is over is refused, then shown once with the queue', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    polls.push(msg('interrupt', 't0', 'sending')) // the mock refuses every id but t1
    await clock.advance(1000)
    expect(seen.abortTries).toBe(1)
    expect(seen.aborted).toEqual([])
    expect(seen.outcomes).toEqual(['sending', 'stale'])
    const { control, ...queued } = msg('interrupt', 't0', 'sending')
    polls.push(queued)
    await clock.advance(3000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.submits).toEqual([queued.text])
    expect(seen.acked).toBe(1)
  })

  test('after a reload, an unknown abort outcome is tried again until this load hears the turn end', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    seen.abortError = 'engine unavailable'
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    polls.push(msg('interrupt', 't1', 'sending'), msg('interrupt', 't1', 'sending'), msg('interrupt', 't1', 'sending'))
    await clock.advance(3000)
    expect(seen.abortTries).toBe(2)
    expect(seen.outcomes).toEqual(['sending', 'sending'])
    await $.turn.complete({ turnId: 't1', reason: 'answer', answer: '' } as never)
    await clock.advance(3000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.abortTries).toBe(2)
    expect(seen.outcomes).toEqual(['sending', 'sending', 'stale'])
  })

  // The case of a new turn that this load saw start is 'an interrupt for a
  // turn that is not running is stale' above. A first try and a steer need
  // a turn that this load saw start.
  for (const [mode, state] of [['interrupt', 'pending'], ['steer', '']]) {
    test('after a reload, ' + mode + ' not tried before is stale, and nothing is aborted', SESSION, async ($, on) => {
      const polls: unknown[] = []
      const { clock, seen, appended } = setup($, on, polls)
      const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.settle()
      polls.push(msg(mode, 't1', state))
      await clock.advance(1000)
      seen.done = true
      await clock.advance(1000)
      await started
      expect(seen.abortTries).toBe(0)
      expect(appended()).toEqual([])
      expect(seen.outcomes).toEqual(['stale'])
    })
  }

  test('after a reload, a turn that starts while sending is reported leaves the interrupt stale', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    seen.onSending = async () => { await $.turn.start({ text: 'newer', turnId: 't2' }) }
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    polls.push(msg('interrupt', 't1', 'sending'))
    await clock.advance(1000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.abortTries).toBe(0)
    expect(seen.outcomes).toEqual(['sending', 'stale'])
  })

  test('an interrupt whose move to sending is not recorded leaves the turn alone', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ text: 'work', turnId: 't1' })
    seen.record = false // the recipient acknowledged it first
    polls.push(msg('interrupt', 't1', 'pending'))
    await clock.advance(1000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.outcomes).toEqual(['sending'])
    expect(seen.aborted.length).toBe(0)
  })

  // A steer's append takes no target: each window between the turn check
  // and the append (and the append itself) is checked again.
  for (const [name, move] of [
    ['the turn ends and a new one starts', async ($: any) => {
      await $.turn.complete({ turnId: 't1', reason: 'answer', answer: '' } as never)
      await $.turn.start({ text: 'newer', turnId: 't2' })
    }],
    ['the session is cleared', async ($: any, seen: any) => {
      await $.session.end({ sessionId: 'sess-1', reason: 'clear' } as never)
      seen.sid = 'sess-2'
    }],
  ] as const) {
    test('a steer is not appended when ' + name + ' before the append', SESSION, async ($, on) => {
      const polls: unknown[] = []
      const { clock, seen, appended } = setup($, on, polls)
      const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.settle()
      await $.turn.start({ text: 'work', turnId: 't1' })
      let release = () => {}
      seen.hold = new Promise<void>(resolve => { release = resolve })
      polls.push(msg('steer', 't1'))
      await clock.advance(1000) // the steer waits on the transcript read
      await move($, seen)
      release()
      await clock.settle()
      seen.done = true
      await clock.advance(1000)
      await started
      expect(appended()).toEqual([]) // never tried
      expect(seen.outcomes).toEqual(['stale'])
      expect(seen.acked).toBe(0)
    })
  }
})

describe('owner stops', () => {
  // The daemon hands over one owner stop per poll, bound to a turn id.
  // The Mod ends the turn only while it is the main loop's
  // running turn, after the daemon recorded sending, and reports the
  // outcome under its waiter.
  const setup = (on: any, polls: unknown[]) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    const seen = {
      aborted: [] as string[], reports: [] as { outcome: string, reason?: string }[], done: false,
      record: true, // the daemon's answer to a stop report
      abortError: '', // turn.abort throws this
      messages: [] as unknown[], // what session.messages answers
      polled: [] as any[],
    }
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
    on('session.messages', () => ({ value: seen.messages }))
    on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
    on('turn.complete', () => ({ text: '' }))
    on('ui.log', () => ({ value: undefined }))
    on('turn.abort', ($: any, e: any) => {
      // A refusal rejects the caller, as the engine's own does.
      if (seen.abortError) return { deny: seen.abortError }
      seen.aborted.push(e.turnId)
      return { value: undefined }
    })
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($: any, e: any) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters' || path === '/v1/agents/observe') return reply(200, { live: true, recorded: true })
      if (path === '/v1/waiters/stop') {
        const body = JSON.parse(e.init.body)
        expect(body.stopId).toBe('stp_1')
        seen.reports.push(body.reason ? { outcome: body.outcome, reason: body.reason } : { outcome: body.outcome })
        return reply(200, { recorded: seen.record })
      }
      if (path === '/v1/waiters/poll') {
        seen.polled.push(JSON.parse(e.init.body))
        if (seen.done) return reply(409, {})
        if (polls.length) return reply(200, polls.shift())
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    return { clock, seen }
  }
  const stopOf = (turnId: string) => ({ notices: [], stop: { id: 'stp_1', turnId } })
  const run = async ($: any, clock: any, seen: any, polls: unknown[], before: () => Promise<void>, turnId: string) => {
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await before()
    polls.push(stopOf(turnId))
    await clock.advance(1000)
    await clock.advance(1000)
    seen.done = true
    await clock.advance(1000)
    await started
  }

  test('a stop ends its running turn after the daemon recorded sending', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup(on, polls)
    await run($, clock, seen, polls, async () => { await $.turn.start({ text: 'work', turnId: 't1' }) }, 't1')
    expect(seen.polled[0].stops).toBe(true)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.reports).toEqual([{ outcome: 'sending' }, { outcome: 'ended' }])
  })

  test('a stop of another turn is refused, and nothing is aborted', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup(on, polls)
    await run($, clock, seen, polls, async () => {
      await $.turn.start({ text: 'work', turnId: 't1' })
      await $.turn.complete({ turnId: 't1', reason: 'answer', answer: '' } as never)
      await $.turn.start({ text: 'newer', turnId: 't2' })
    }, 't1')
    expect(seen.aborted).toEqual([])
    expect(seen.reports).toEqual([{ outcome: 'refused', reason: 'The turn moved on.' }])
  })

  test('after a load, a stop is refused until a turn starts', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup(on, polls)
    // The ring rebuilt from the transcript has no turn id.
    seen.messages = [{ role: 'user', text: 'work', toolUses: [] }, { role: 'assistant', text: 'working', toolUses: [] }]
    await run($, clock, seen, polls, async () => {}, 't1')
    expect(seen.aborted).toEqual([])
    expect(seen.reports.length).toBe(1)
    expect(seen.reports[0].outcome).toBe('refused')
    expect(seen.reports[0].reason).toContain('not known yet')
  })

  test('a stop whose sending is not recorded leaves the turn alone', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup(on, polls)
    seen.record = false
    await run($, clock, seen, polls, async () => { await $.turn.start({ text: 'work', turnId: 't1' }) }, 't1')
    expect(seen.aborted).toEqual([])
    expect(seen.reports).toEqual([{ outcome: 'sending' }])
  })

  test('Claude Code\'s refusal of the turn id is refused', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup(on, polls)
    seen.abortError = '$.turn.abort: t1 is not the running turn (t9)'
    await run($, clock, seen, polls, async () => { await $.turn.start({ text: 'work', turnId: 't1' }) }, 't1')
    expect(seen.reports).toEqual([{ outcome: 'sending' }, { outcome: 'refused', reason: 'The turn moved on.' }])
  })

  test('any other abort error stays unknown and is not tried again', SESSION, async ($, on) => {
    const polls: unknown[] = []
    const { clock, seen } = setup(on, polls)
    seen.abortError = 'engine unavailable'
    await run($, clock, seen, polls, async () => { await $.turn.start({ text: 'work', turnId: 't1' }) }, 't1')
    expect(seen.aborted).toEqual([])
    expect(seen.reports).toEqual([{ outcome: 'sending' }])
  })
})

describe('peer tasks', () => {
  // A task another agent assigned: its ack names the turn that showed it,
  // and a submit the transcript cannot prove is reported unknown, never
  // shown again.
  const setup = ($t: any, on: any, polls: unknown[], fail = false, late = false, ackFails = 0) => {
    mock.env(on, {})
    // The store keeps copies, as persistence does: a claim changed in memory
    // is stored only by its save.
    const store = new Map<string, any>()
    const copy = (v: any) => v === undefined ? v : JSON.parse(JSON.stringify(v))
    on('store.get', ($: any, e: any) => ({ value: copy(store.get(e.key)) }))
    on('store.set', async ($: any, e: any) => {
      // The save that makes a claim presented: a point where the test may
      // end the session before the write completes.
      if (Object.values(e.value ?? {}).some((c: any) => c?.state === 'presented')) await seen.at('save')
      store.set(e.key, copy(e.value))
      return { value: undefined }
    })
    on('store.delete', ($: any, e: any) => { store.delete(e.key); return { value: undefined } })
    const clock = mock.clock(on)
    const seen = {
      acks: [] as any[], unknown: [] as string[], submits: [] as string[], done: false,
      messages: [] as any[], endOnSubmit: false, keepTranscript: false, ackStatus: 503, polls: 0,
      afterSubmit: null as null | (() => Promise<void>),
      sid: 'sess-1', // the session id the host reports; an id change moves it
      // inject: a run per await point (submit, save, ack), each once;
      // reached: the points the Mod came to.
      inject: {} as Record<string, () => Promise<void>>, reached: [] as string[],
      at: async (point: string) => {
        seen.reached.push(point)
        const run = seen.inject[point]
        delete seen.inject[point]
        if (run) await run()
      },
    }
    const acked = new Set<string>() // the daemon drops acknowledged notices
    on('session.id', () => ({ value: seen.sid }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: seen.messages }))
    on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
    on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
    on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
    on('turn.complete', () => ({ text: '' }))
    on('prompt.submit', async ($: any, e: any) => {
      if (fail) {
        fail = false
        throw new Error('the session went away') // the submit's outcome is not known
      }
      seen.submits.push(e.text)
      if (!late) {
        await $t.turn.start({ text: e.text, turnId: 'turn-9' }) // the turn that shows it
        await $t.turn.complete({ turnId: 'turn-9', reason: 'answer', answer: '' })
      }
      if (seen.keepTranscript) seen.messages.push({ role: 'user', text: e.text, toolUses: [] })
      if (seen.endOnSubmit) {
        seen.endOnSubmit = false
        await $t.session.end({ sessionId: 'sess-1', reason: 'clear' })
      }
      const after = seen.afterSubmit
      seen.afterSubmit = null
      if (after) await after()
      await seen.at('submit')
      return { text: e.text }
    })
    let last: unknown = null // the last poll's answer, until a poll finds nothing
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($: any, e: any) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters' || path === '/v1/agents/observe') return reply(200, { live: true, recorded: true })
      if (path === '/v1/notices/ack') {
        const refs = JSON.parse(e.init.body).refs
        seen.acks.push(...refs)
        await seen.at('ack')
        if (ackFails > 0) {
          ackFails--
          // The message deliberately names another status: only the HTTP
          // status may classify this refusal.
          return reply(seen.ackStatus, { message: seen.ackStatus === 409 ? 'HTTP 503' : 'HTTP 409' })
        }
        for (const ref of refs) acked.add(ref.id)
        return reply(200, { acknowledged: 1 })
      }
      if (path === '/v1/waiters/unknown') {
        seen.unknown.push(...JSON.parse(e.init.body).notices)
        return reply(200, { recorded: true })
      }
      if (path === '/v1/waiters/poll') {
        seen.polls++
        if (seen.done) return reply(409, {})
        const open = (body: any) => ({ ...body, notices: body.notices.filter((n: any) => !acked.has(n.id)) })
        if (e.url.includes('wait=0s') && last) return reply(200, open(last)) // the poll at release: still pending
        while (polls.length) {
          last = open(polls.shift())
          if ((last as any).notices.length) return reply(200, last)
        }
        last = null
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    return { clock, seen, store }
  }

  // A submit whose turn never started proves nothing: session.end keeps the
  // claim, and resume decides on the transcript.
  for (const proven of [true, false]) {
    test('a submit overtaken by session.end keeps its claim; resume ' + (proven ? 'acks transcript evidence' : 'reports unknown'), SESSION, async ($, on) => {
      const poll = { notices: [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }
      const { clock, seen, store } = setup($, on, [poll, poll], false, true)
      seen.endOnSubmit = true
      seen.keepTranscript = proven
      await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.advance(1000)
      expect(seen.submits).toEqual([poll.text])
      expect(seen.acks).toEqual([])
      expect(store.get('claims:sess-1')).toEqual({ ntc_a: { digest: 'dgt_a', state: 'submitting' } })
      await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.advance(2000)
      expect(seen.submits).toEqual([poll.text])
      expect(seen.unknown).toEqual(proven ? [] : ['ntc_a'])
      expect(seen.acks).toEqual(proven ? [{ id: 'ntc_a', routeVersion: 1 }] : [])
      expect(store.has('claims:sess-1')).toBe(false)
      seen.done = true
      await clock.advance(1000)
    })
  }

  // The fence covers every await after the submit, not one point: an end
  // during the turn-binding wait, or an end and same-id resume (a new epoch)
  // before the continuation, keeps the claim unproven.
  test('a session end during the turn-binding wait keeps the submitting claim', SESSION, async ($, on) => {
    const poll = { notices: [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }
    const { clock, seen, store } = setup($, on, [poll], false, true)
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(1000)
    expect(seen.submits).toEqual([poll.text])
    expect(seen.acks).toEqual([])
    await $.session.end({ sessionId: 'sess-1', reason: 'clear' })
    await clock.advance(3000)
    expect(seen.acks).toEqual([])
    expect(store.get('claims:sess-1')).toEqual({ ntc_a: { digest: 'dgt_a', state: 'submitting' } })
    seen.done = true
    await clock.advance(1000)
  })

  test('a same-id end and resume before the submit continues reports the unproven task unknown', SESSION, async ($, on) => {
    const poll = { notices: [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }
    const { clock, seen, store } = setup($, on, [poll, poll], false, true)
    seen.afterSubmit = async () => {
      await $.session.end({ sessionId: 'sess-1', reason: 'clear' })
      await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    }
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(6000)
    expect(seen.submits).toEqual([poll.text])
    expect(seen.acks).toEqual([])
    expect(seen.unknown).toEqual(['ntc_a'])
    expect(store.has('claims:sess-1')).toBe(false)
    seen.done = true
    await clock.advance(1000)
  })

  // The save of a claim made presented without proof is the window the
  // fence could not close: session.end lands while the write is held. Only
  // proof writes presented, so this save never happens; resume reports the
  // task unknown.
  test('a session end held across the final claim save acks nothing unproven', SESSION, async ($, on) => {
    const poll = { notices: [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }
    const { clock, seen } = setup($, on, [poll, poll], false, true)
    let release = () => {}
    const barrier = new Promise<void>(resolve => { release = resolve })
    seen.inject.save = async () => {
      await $.session.end({ sessionId: 'sess-1', reason: 'clear' })
      await barrier
    }
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(4000)
    release()
    await clock.settle()
    expect(seen.reached.includes('save')).toBe(false)
    expect(seen.acks).toEqual([])
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(4000)
    expect(seen.submits).toEqual([poll.text])
    expect(seen.acks).toEqual([])
    expect(seen.unknown).toEqual(['ntc_a'])
    seen.done = true
    await clock.advance(1000)
  })

  // A session end or an end and same-id restart at each await after the
  // submit: in the submit, in the turn-binding wait, in the claim save and
  // in the ack. With the turn that showed the digest, the notice is acked
  // once, bound to that turn. Without it, no claim becomes presented,
  // nothing is acked, and the resumed session reports the task unknown.
  for (const proof of [true, false]) {
    for (const restart of [false, true]) {
      for (const point of ['submit', 'wait', 'save', 'ack']) {
        // The proving turn starts in the submit: no wait follows it.
        if (proof && point === 'wait') continue
        const name = (restart ? 'an end and restart' : 'an end') + ' at ' + point + (proof ? ' after the proving turn' : ' without proof')
        test(name + (proof ? ' acks the shown notice once' : ' acks nothing and reports it unknown'), SESSION, async ($, on) => {
          const poll = { notices: [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }
          const { clock, seen, store } = setup($, on, [poll, poll], false, !proof)
          const cut = async () => {
            await $.session.end({ sessionId: 'sess-1', reason: 'clear' })
            if (restart) await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
          }
          if (point !== 'wait') seen.inject[point] = cut
          await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
          await clock.advance(1000)
          expect(seen.submits).toEqual([poll.text])
          if (point === 'wait') {
            // The submit returned and the wait for the turn runs.
            expect(seen.acks).toEqual([])
            await cut()
          }
          if (!proof) expect(Object.values(store.get('claims:sess-1') ?? {}).some((c: any) => c.state === 'presented')).toBe(false)
          await clock.advance(3000)
          if (!restart) await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
          await clock.advance(4000)
          // Without proof the Mod never saves a presented claim or acks.
          if (point !== 'wait') expect(seen.reached.includes(point)).toBe(proof || point === 'submit')
          expect(seen.submits).toEqual([poll.text])
          expect(seen.acks).toEqual(proof ? [{ id: 'ntc_a', routeVersion: 1, turnId: 'turn-9', turnRunning: false }] : [])
          expect(seen.unknown).toEqual(proof ? [] : ['ntc_a'])
          expect(store.has('claims:sess-1')).toBe(false)
          seen.done = true
          await clock.advance(1000)
        })
      }
    }
  }

  // A proving turn carries the session id the host reported at its start.
  // A turn after an id change without session.end shows the digest in the
  // other session: it proves nothing for the session that submitted it.
  // Under the same id, the same turn is the proof.
  for (const changed of [true, false]) {
    test('a turn ' + (changed ? 'after an id change without session.end proves nothing' : 'under the same id proves the digest shown'), SESSION, async ($, on) => {
      const poll = { notices: [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }
      const { clock, seen, store } = setup($, on, [poll], false, true)
      seen.afterSubmit = async () => {
        if (changed) {
          seen.sid = 'sess-2'
          await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
        }
        await $.turn.start({ text: poll.text, turnId: 'turn-shown' })
        await $.turn.complete({ turnId: 'turn-shown', reason: 'answer', answer: '' })
      }
      await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.advance(1000)
      expect(seen.submits).toEqual([poll.text])
      if (changed) {
        expect(seen.acks).toEqual([])
        expect(store.get('claims:sess-1')).toEqual({ ntc_a: { digest: 'dgt_a', state: 'submitting' } })
      } else {
        expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 1, turnId: 'turn-shown', turnRunning: false }])
        expect(store.has('claims:sess-1')).toBe(false)
      }
      seen.done = true
      await clock.advance(3000)
    })
  }

  // Transcript recovery acks a kept claim. It names the turn of this
  // load's receipt only when that receipt is of the same session: a turn
  // seen with the digest in another session is never bound to this ack.
  for (const other of [true, false]) {
    test('transcript recovery ' + (other ? 'names no turn seen in another session' : 'names the turn seen in the same session'), SESSION, async ($, on) => {
      const poll = { notices: [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }
      const polls: unknown[] = []
      const { clock, seen, store } = setup($, on, polls)
      store.set('claims:sess-1', { ntc_a: { digest: 'dgt_a', state: 'submitting' } })
      seen.messages = [{ role: 'user', text: poll.text, toolUses: [] }]
      seen.sid = other ? 'sess-2' : 'sess-1'
      await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.settle()
      await $.turn.start({ text: poll.text, turnId: 'turn-seen' })
      await $.turn.complete({ turnId: 'turn-seen', reason: 'answer', answer: '' })
      seen.sid = 'sess-1'
      await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      polls.push(poll)
      await clock.advance(4000)
      expect(seen.submits).toEqual([])
      expect(seen.unknown).toEqual([])
      expect(seen.acks).toEqual([other ? { id: 'ntc_a', routeVersion: 1 } : { id: 'ntc_a', routeVersion: 1, turnId: 'turn-seen', turnRunning: false }])
      expect(store.has('claims:sess-1')).toBe(false)
      seen.done = true
      await clock.advance(1000)
    })
  }

  test('an ack 409 keeps every claim and yields; while the daemon serves the load, the claims recover with current routes, never resubmitted', SESSION, async ($, on) => {
    const notices = [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }, { id: 'ntc_r', routeVersion: 1, kind: 'result' }]
    const poll = { notices, digest: 'dgt_a', text: 'A and R\n(digest dgt_a)' }
    const current = { ...poll, notices: [notices[0], { ...notices[1], routeVersion: 3 }], digest: 'dgt_b', text: 'A and R\n(digest dgt_b)' }
    const { clock, seen, store } = setup($, on, [poll, current], false, false, 1)
    seen.ackStatus = 409
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(1000)
    expect(seen.acks).toEqual(notices.map(n => ({ id: n.id, routeVersion: 1, turnId: 'turn-9', turnRunning: false })))
    const claim = { digest: 'dgt_a', state: 'presented', turnId: 'turn-9' }
    expect(store.get('claims:sess-1')).toEqual({ ntc_a: claim, ntc_r: claim })
    // The yield pause: nothing is asked or acknowledged, a start event changes nothing.
    const polled = seen.polls
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(3000)
    expect(seen.polls).toBe(polled)
    expect(seen.acks.length).toBe(2)
    // The daemon serves the poll: the kept claims are acknowledged with the
    // current route versions and the original turn, and nothing is shown again.
    await clock.advance(3000)
    expect(seen.submits).toEqual([poll.text])
    expect(seen.acks.slice(2)).toEqual([{ id: 'ntc_a', routeVersion: 1, turnId: 'turn-9', turnRunning: false }, { id: 'ntc_r', routeVersion: 3, turnId: 'turn-9', turnRunning: false }])
    expect(store.has('claims:sess-1')).toBe(false)
    seen.done = true
    await clock.advance(1000)
  })

  test('claims kept after a refused ack recover with the current route versions and original turn', SESSION, async ($, on) => {
    const notices = [{ id: 'ntc_a', routeVersion: 1, kind: 'assigned' }, { id: 'ntc_r', routeVersion: 3, kind: 'result' }]
    const poll = { notices, digest: 'dgt_b', text: 'A and R\n(digest dgt_b)' }
    const { clock, seen, store } = setup($, on, [poll])
    const claim = { digest: 'dgt_a', state: 'presented', turnId: 'turn-original' }
    store.set('claims:sess-1', { ntc_a: claim, ntc_r: claim })
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(1000)
    expect(seen.submits).toEqual([])
    expect(seen.acks).toEqual(notices.map(n => ({ id: n.id, routeVersion: n.routeVersion, turnId: 'turn-original' })))
    expect(store.has('claims:sess-1')).toBe(false)
    seen.done = true
    await clock.advance(1000)
  })

  test('the ack names the turn that showed the task', SESSION, async ($, on) => {
    const polls: unknown[] = [{ notices: [{ id: 'ntc_1', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_1', text: 'Task task_1\n(digest dgt_1)' }]
    const { clock, seen } = setup($, on, polls)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await clock.advance(1000)
    await clock.advance(1000)
    seen.done = true
    await clock.advance(1000)
    await started
    expect(seen.submits.length).toBe(1)
    expect(seen.acks).toEqual([{ id: 'ntc_1', routeVersion: 1, turnId: 'turn-9', turnRunning: false }])
  })

  test('an unproven submit of a task is reported unknown, not shown again', SESSION, async ($, on) => {
    const poll = { notices: [{ id: 'ntc_2', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_2', text: 'Task task_2\n(digest dgt_2)' }
    // The first submit fails after its claim: the poll offers it again, and
    // the transcript does not show it.
    const polls: unknown[] = [poll, poll]
    const { clock, seen } = setup($, on, polls, true)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    for (let i = 0; i < 4; i++) await clock.advance(1000)
    seen.done = true
    await clock.advance(30000)
    await started
    expect(seen.unknown).toEqual(['ntc_2'])
    expect(seen.submits.length).toBe(0)
    expect(seen.acks.length).toBe(0)
  })

  test('the ack waits for a turn that starts after the submit returns', SESSION, async ($, on) => {
    const polls: unknown[] = [{ notices: [{ id: 'ntc_3', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_3', text: 'Task task_3\n(digest dgt_3)' }]
    const { clock, seen } = setup($, on, polls, false, true)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await clock.advance(1000) // submitted; the ack waits for its turn
    expect(seen.submits.length).toBe(1)
    expect(seen.acks.length).toBe(0)
    await $.turn.start({ text: seen.submits[0], turnId: 'turn-late' } as never)
    await clock.advance(200)
    expect(seen.acks).toEqual([{ id: 'ntc_3', routeVersion: 1, turnId: 'turn-late', turnRunning: true }])
    seen.done = true
    await clock.advance(3000)
    await started
  })

  test('an unknown task ends the round: the rest is shown from a new poll without it', SESSION, async ($, on) => {
    const a = { id: 'ntc_a', routeVersion: 1, kind: 'assigned' }
    const b = { id: 'ntc_b', routeVersion: 1, kind: 'assigned' }
    const polls: unknown[] = [
      { notices: [a], digest: 'dgt_a', text: 'Task A\n(digest dgt_a)' }, // its submit fails after the claim
      { notices: [a, b], digest: 'dgt_ab', text: 'Task A\nTask B\n(digest dgt_ab)' },
      { notices: [b], digest: 'dgt_b', text: 'Task B\n(digest dgt_b)' },
    ]
    const { clock, seen } = setup($, on, polls, true)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    for (let i = 0; i < 8; i++) await clock.advance(1000)
    seen.done = true
    await clock.advance(30000)
    await started
    expect(seen.unknown).toEqual(['ntc_a'])
    expect(seen.submits).toEqual(['Task B\n(digest dgt_b)'])
  })

  test('a retried ack keeps the turn the first one named', SESSION, async ($, on) => {
    const poll = { notices: [{ id: 'ntc_4', routeVersion: 1, kind: 'assigned' }], digest: 'dgt_4', text: 'Task task_4\n(digest dgt_4)' }
    const polls: unknown[] = [poll, poll]
    const { clock, seen } = setup($, on, polls, false, false, 1)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    for (let i = 0; i < 6; i++) await clock.advance(1000)
    seen.done = true
    await clock.advance(30000)
    await started
    expect(seen.submits.length).toBe(1)
    expect(seen.acks).toEqual([
      { id: 'ntc_4', routeVersion: 1, turnId: 'turn-9', turnRunning: false },
      { id: 'ntc_4', routeVersion: 1, turnId: 'turn-9', turnRunning: false },
    ])
  })
})

describe('registration', () => {
  test('the body names the session, the waiter, the cwd and the surface only', () => {
    expect(registration('claude:s1', 'w1', '/repo', 'cli')).toEqual({ originator: 'claude:s1', waiter: 'w1', cwd: '/repo', surface: 'cli' })
  })
  test('the transcript is the address only when it is this session\'s file', () => {
    expect(registration('claude:s1', 'w1', '/repo', 'cli', '/c/projects/-repo/s1.jsonl').address).toEqual({ transcriptPath: '/c/projects/-repo/s1.jsonl' })
    expect(registration('claude:s1', 'w1', '/repo', 'cli', '/c/projects/-repo/s0.jsonl').address).toBeUndefined()
    expect(registration('claude:s1', 'w1', '/repo', 'cli', null).address).toBeUndefined()
  })
})

describe('usage reports', () => {
  // These step a mocked clock through minutes in many settles: about a
  // second unloaded, longer than the 5 s default on a loaded machine.
  const USAGE_TIMING = { timeoutMs: 30_000 }
  // The daemon holds a poll for the wait the Mod asks (WAIT_SECONDS). Each
  // wait the mocked clock resolves costs real time, so a mock that answered
  // every second made twenty times the steps the product makes: about 2000
  // for twenty minutes, which outran USAGE_TIMING on a loaded machine.
  const held = (clock: any, url: string) => clock.sleep(Number(/[?&]wait=(\d+)s/.exec(url)?.[1] ?? 0) * 1000)

  test('keep plain windows only, and send at once only for a status change or after a minute', () => {
    expect(usageWindows([
      { kind: 'five_hour', percentUsed: 23.5, resetsAt: '2026-10-10T15:00:00.000Z' },
      { kind: 'spend_limit', percentUsed: 104 },
      { kind: 'Bad Kind', percentUsed: 1 },
      { kind: 'seven_day', percentUsed: Number.NaN },
      { kind: 'seven_day', percentUsed: 7, resetsAt: 'x'.repeat(65) },
      null,
    ])).toEqual([
      { kind: 'five_hour', percentUsed: 23.5, resetsAt: '2026-10-10T15:00:00.000Z' },
      { kind: 'spend_limit', percentUsed: 104 },
      { kind: 'seven_day', percentUsed: 7 },
    ])
    expect(usageWindows(undefined)).toEqual([])
    const five = [{ kind: 'five_hour', percentUsed: 40 }]
    expect(usageStatusChanged(five, [{ kind: 'five_hour', percentUsed: 41 }])).toBe(false)
    expect(usageStatusChanged(five, [{ kind: 'five_hour', percentUsed: 100 }])).toBe(true)
    expect(usageStatusChanged(five, [{ kind: 'seven_day', percentUsed: 40 }])).toBe(true)
    expect(usageStatusChanged(five, [...five, { kind: 'seven_day', percentUsed: 1 }])).toBe(true)
    const sent = { windows: five, at: 1000 }
    const more = [{ kind: 'five_hour', percentUsed: 41 }]
    expect(usageWanted(five, null, 0)).toBe(true)
    expect(usageWanted([], sent, 1000 + USAGE_CONFIRM_MS)).toBe(false)
    expect(usageWanted(five, sent, 1000 + USAGE_CONFIRM_MS - 1)).toBe(false)
    expect(usageWanted(five, sent, 1000 + USAGE_CONFIRM_MS)).toBe(true)
    expect(usageWanted(more, sent, 1001)).toBe(true)
    expect(usageWait(null, five, 0, 0)).toBe(0)
    expect(usageWait(sent, more, 0, 2000)).toBe(USAGE_EVERY_MS - 1000)
    expect(usageWait(sent, more, 0, 1000 + USAGE_EVERY_MS)).toBe(0)
    expect(usageWait(sent, [{ kind: 'five_hour', percentUsed: 100 }], 0, 2000)).toBe(0)
    // After a failed send, nothing goes before the retry, status change or not.
    expect(usageWait(null, five, 5000, 2000)).toBe(3000)
    expect(usageWait(sent, [{ kind: 'five_hour', percentUsed: 100 }], 5000, 2000)).toBe(3000)
  })

  test('reports session.measure windows under its waiter with the config dir, at most once a minute', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($, e) => ({ cwd: e.cwd }))
    on('session.measure', ($, e) => ({ changed: e.changed }))
    on('ui.log', () => ({ value: undefined }))
    const bodies: Record<string, any> = {}
    const usage: any[] = []
    let done = false
    let slow = false
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($, e) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      bodies[path] = JSON.parse(e.init?.body ?? '{}')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/agents/usage') {
        usage.push(bodies[path])
        if (slow) await clock.sleep(5000)
        return reply(200, { recorded: true })
      }
      if (path === '/v1/waiters/poll') {
        if (done) return reply(409, {})
        await held(clock, e.url)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = async (rateLimits: unknown[], changed = ['rateLimits']) => {
      await $.session.measure({ context: {}, rateLimits, changed } as never)
      await clock.settle()
    }
    const five = (percentUsed: number) => ({ kind: 'five_hour', percentUsed, resetsAt: '2026-10-10T15:00:00.000Z' })
    await measure([five(41.5)], ['context', 'rateLimits'])
    expect(usage.length).toBe(1)
    expect(usage[0].originator).toBe('claude:sess-1')
    expect(usage[0].waiter).toBe(bodies['/v1/waiters'].waiter)
    expect(usage[0].usage).toEqual({ configDir: '/nonexistent/cuejack-plugin-test/claude', rateLimits: [five(41.5)] })
    // Within the minute: held, and only the newest goes at its end.
    await measure([five(42)])
    await measure([five(43)])
    await measure([five(43)], ['context'])
    expect(usage.length).toBe(1)
    await clock.advance(USAGE_EVERY_MS)
    await clock.settle()
    expect(usage.length).toBe(2)
    expect(usage[1].usage.rateLimits).toEqual([five(43)])
    // A window that appears, or one that reaches its limit, goes at once.
    await measure([five(44), { kind: 'seven_day', percentUsed: 10 }])
    expect(usage.length).toBe(3)
    await measure([five(100), { kind: 'seven_day', percentUsed: 10 }])
    expect(usage.length).toBe(4)
    // No window: nothing is sent, and nothing is cleared.
    await measure([])
    expect(usage.length).toBe(4)
    // A measurement during the minute's send waits for the next minute,
    // never a second send at once.
    await measure([five(100), { kind: 'seven_day', percentUsed: 11 }])
    expect(usage.length).toBe(4)
    slow = true
    await clock.advance(USAGE_EVERY_MS)
    await clock.settle()
    expect(usage.length).toBe(5) // the held one, its answer still on its way
    await measure([five(100), { kind: 'seven_day', percentUsed: 12 }])
    await clock.advance(5000)
    await clock.settle()
    expect(usage.length).toBe(5)
    slow = false
    await clock.advance(USAGE_EVERY_MS)
    await clock.settle()
    expect(usage.length).toBe(6)
    expect(usage[5].usage.rateLimits[1].percentUsed).toBe(12)
    done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  // The sender takes the newest measurement after its last
  // await, so an older one delayed in it never goes after a newer one;
  // measurements in one tick send once; a failed first send is tried again
  // a minute later with the newest windows, and nothing throws.
  const usageEnv = (on: any, clock: any, answer: (n: number) => Promise<number> | number) => {
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: [] }))
    on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
    on('session.measure', ($: any, e: any) => ({ changed: e.changed }))
    const posted: number[] = []
    const state = { done: false }
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($: any, e: any) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/agents/usage') {
        posted.push(JSON.parse(e.init.body).usage.rateLimits[0].percentUsed)
        const status = await answer(posted.length)
        return reply(status, status === 409 ? { code: 'conflict' } : { recorded: true })
      }
      if (path === '/v1/waiters/poll') {
        if (state.done) return reply(409, {})
        await held(clock, e.url)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    return { posted, state }
  }
  const five = (percentUsed: number) => ({ kind: 'five_hour', percentUsed })
  const measureOf = ($: any, clock: any) => async (percentUsed: number, changed = ['rateLimits']) => {
    await $.session.measure({ context: {}, rateLimits: [five(percentUsed)], changed } as never)
    await clock.settle()
  }

  for (const confirmation of [false, true]) {
    test((confirmation ? 'a confirmation' : 'a first usage report') + ' refused with HTTP 409 stops usage for the load', USAGE_TIMING, async ($, on) => {
      mock.env(on, {})
      mock.store(on)
      const clock = mock.clock(on)
      on('session.id', () => ({ value: 'sess-1' }))
      on('ui.log', () => ({ value: undefined }))
      const refused = confirmation ? 2 : 1
      const { posted, state } = usageEnv(on, clock, async n => {
        if (n !== refused) return 200
        await clock.sleep(1000)
        return 409
      })
      const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
      await clock.settle()
      const measure = measureOf($, clock)
      await measure(89)
      if (confirmation) {
        await clock.advance(USAGE_CONFIRM_MS)
        await measure(89, ['context'])
      }
      expect(posted.length).toBe(refused)
      // A newer observation pending while the refusal arrives is dropped too.
      await measure(90)
      await clock.advance(1000)
      await clock.settle()
      await clock.advance(USAGE_EVERY_MS)
      await clock.settle()
      expect(posted.length).toBe(refused)
      // Neither a later confirmation nor a status change revives this load.
      await measure(89, ['context'])
      await measure(100)
      await clock.advance(USAGE_CONFIRM_MS)
      await measure(100, ['context'])
      expect(posted.length).toBe(refused)
      state.done = true
      await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
      await started
    })
  }

  test('unchanged windows confirm every five minutes only with a new measurement', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('ui.log', () => ({ value: undefined }))
    const { posted, state } = usageEnv(on, clock, () => 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = measureOf($, clock)
    // A first reading is useful even without a rateLimits change marker.
    await measure(89, ['context'])
    expect(posted).toEqual([89])
    for (let interval = 0; interval < 2; interval++) {
      await clock.advance(USAGE_CONFIRM_MS - 1)
      await measure(89, ['cost'])
      expect(posted.length).toBe(interval + 1)
      await clock.advance(1)
      await clock.settle()
      // The earlier observation must not become a timed heartbeat.
      expect(posted.length).toBe(interval + 1)
      await measure(89, ['context', 'cost'])
      expect(posted.length).toBe(interval + 2)
    }
    await clock.advance(20 * USAGE_EVERY_MS)
    await clock.settle()
    expect(posted).toEqual([89, 89, 89])
    await $.session.measure({ context: {}, rateLimits: [], changed: ['context'] } as never)
    await clock.settle()
    expect(posted.length).toBe(3)
    await measure(89, ['context'])
    expect(posted).toEqual([89, 89, 89, 89])
    // Changed windows keep the minute floor; a reached limit goes at once.
    await measure(90, ['context'])
    expect(posted.length).toBe(4)
    await clock.advance(USAGE_EVERY_MS)
    await clock.settle()
    expect(posted).toEqual([89, 89, 89, 89, 90])
    await measure(100, ['context'])
    expect(posted).toEqual([89, 89, 89, 89, 90, 100])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  test('a failed confirmation retries after a minute and only acceptance moves its interval', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('ui.log', () => ({ value: undefined }))
    const { posted, state } = usageEnv(on, clock, n => n === 2 ? 503 : 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = measureOf($, clock)
    await measure(89)
    await clock.advance(USAGE_CONFIRM_MS)
    await measure(89, ['context'])
    expect(posted).toEqual([89, 89])
    await clock.advance(USAGE_EVERY_MS - 1)
    await clock.settle()
    expect(posted.length).toBe(2)
    await clock.advance(1)
    await clock.settle()
    expect(posted).toEqual([89, 89, 89])
    await clock.advance(USAGE_CONFIRM_MS - 1)
    await measure(89, ['context'])
    expect(posted.length).toBe(3)
    await clock.advance(1)
    await measure(89, ['context'])
    expect(posted).toEqual([89, 89, 89, 89])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  test('an older measurement delayed in the sender never goes after a newer one', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    let holdIdOnce = false
    on('session.id', async () => {
      if (holdIdOnce) {
        holdIdOnce = false
        await clock.sleep(5000)
      }
      return { value: 'sess-1' }
    })
    on('ui.log', () => ({ value: undefined }))
    const { posted, state } = usageEnv(on, clock, () => 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = measureOf($, clock)
    holdIdOnce = true
    await measure(41)
    await measure(42)
    expect(posted).toEqual([])
    await clock.advance(5000)
    await clock.settle()
    expect(posted).toEqual([42])
    await clock.advance(USAGE_EVERY_MS)
    await clock.settle()
    expect(posted).toEqual([42])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  test('measurements in one tick are sent once, the newest', SESSION, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    on('ui.log', () => ({ value: undefined }))
    const { posted, state } = usageEnv(on, clock, () => 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const a = $.session.measure({ context: {}, rateLimits: [five(41)], changed: ['rateLimits'] } as never)
    const b = $.session.measure({ context: {}, rateLimits: [five(42)], changed: ['rateLimits'] } as never)
    await a
    await b
    await clock.settle()
    expect(posted).toEqual([42])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  test('a failed first send is tried again a minute later with the newest windows', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    on('session.id', () => ({ value: 'sess-1' }))
    const logs: string[] = []
    on('ui.log', ($, e) => { logs.push(e.text); return { value: undefined } })
    const { posted, state } = usageEnv(on, clock, n => n === 1 ? 503 : 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = measureOf($, clock)
    await measure(41)
    expect(posted).toEqual([41])
    expect(logs.some(l => l.includes('usage report was not taken'))).toBe(true)
    await measure(42)
    await clock.advance(30_000)
    await clock.settle()
    expect(posted).toEqual([41])
    await clock.advance(30_000)
    await clock.settle()
    expect(posted).toEqual([41, 42])
    expect(logs.some(l => l.includes('stopped'))).toBe(false)
    // The minute counts from the send that went out.
    await measure(43)
    await clock.advance(USAGE_EVERY_MS - 1000)
    await clock.settle()
    expect(posted).toEqual([41, 42])
    await clock.advance(1000)
    await clock.settle()
    expect(posted).toEqual([41, 42, 43])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  // The sender decides at the dispatch boundary, after
  // its awaited preparation, from the newest measurement and that time,
  // and the post's time is that time.
  test('a status change recorded while the sender reads the time goes when the read returns', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    let holdNowOnce = false
    let clock: any
    // Wraps the clock.now handler mock.clock registers.
    const clockOn = (name: any, handler: any, ...rest: any[]) => on(name, name === 'clock.now'
      ? async ($: any, e: any, next: any) => {
          if (holdNowOnce) {
            holdNowOnce = false
            await clock.sleep(5000)
          }
          return handler($, e, next)
        }
      : handler, ...rest)
    clock = mock.clock(clockOn as any)
    on('session.id', () => ({ value: 'sess-1' }))
    on('ui.log', () => ({ value: undefined }))
    const { posted, state } = usageEnv(on, clock, () => 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = measureOf($, clock)
    await measure(41)
    await clock.advance(1000)
    holdNowOnce = true
    await measure(42)
    await measure(100)
    expect(posted).toEqual([41])
    await clock.advance(5000)
    await clock.settle()
    expect(posted).toEqual([41, 100])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  test('an ordinary measurement never takes a superseded status change\'s turn', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    let holdIdOnce = false
    on('session.id', async () => {
      if (holdIdOnce) {
        holdIdOnce = false
        await clock.sleep(5000)
      }
      return { value: 'sess-1' }
    })
    on('ui.log', () => ({ value: undefined }))
    const { posted, state } = usageEnv(on, clock, () => 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = measureOf($, clock)
    await measure(41)
    await clock.advance(1000)
    holdIdOnce = true
    await measure(100)
    await measure(42)
    await clock.advance(5000)
    await clock.settle()
    expect(posted).toEqual([41])
    await clock.advance(53_000)
    await clock.settle()
    expect(posted).toEqual([41])
    await clock.advance(1000)
    await clock.settle()
    expect(posted).toEqual([41, 42])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  test('the minute counts from the time the report went out, after a slow session id', USAGE_TIMING, async ($, on) => {
    mock.env(on, {})
    mock.store(on)
    const clock = mock.clock(on)
    let holdIdOnce = false
    on('session.id', async () => {
      if (holdIdOnce) {
        holdIdOnce = false
        await clock.sleep(65_000)
      }
      return { value: 'sess-1' }
    })
    on('ui.log', () => ({ value: undefined }))
    const { posted, state } = usageEnv(on, clock, () => 200)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const measure = measureOf($, clock)
    holdIdOnce = true
    await measure(41)
    await clock.advance(65_000)
    await clock.settle()
    expect(posted).toEqual([41])
    await measure(42)
    expect(posted).toEqual([41])
    await clock.advance(59_000)
    await clock.settle()
    expect(posted).toEqual([41])
    await clock.advance(1000)
    await clock.settle()
    expect(posted).toEqual([41, 42])
    state.done = true
    await clock.advance(WAIT_SECONDS * 1000) // the held poll returns; the next one stops
    await started
  })

  test('an executor session reports no usage', SESSION, async ($, on) => {
    mock.env(on, { CUEJACK_ROLE: 'executor' })
    const clock = mock.clock(on)
    on('session.measure', ($, e) => ({ changed: e.changed }))
    const paths: string[] = []
    on('http.fetch', ($, e) => { paths.push(e.url); return { value: { status: 200, ok: true, headers: {}, text: '{}' } } })
    await $.session.measure({ context: {}, rateLimits: [{ kind: 'five_hour', percentUsed: 1 }], changed: ['rateLimits'] } as never)
    await clock.settle()
    expect(paths).toEqual([])
  })
})

describe('notice previews', () => {
  // appendWait holds an append's reply after the row is kept.
  const setup = ($t: any, on: any, appendFails = false, appendWait?: Promise<void>) => {
    mock.env(on, {})
    const store = new Map<string, any>()
    on('store.get', ($: any, e: any) => ({ value: store.get(e.key) }))
    on('store.set', ($: any, e: any) => { store.set(e.key, e.value); return { value: undefined } })
    on('store.delete', ($: any, e: any) => { store.delete(e.key); return { value: undefined } })
    on('store.keys', () => ({ value: [...store.keys()] }))
    const clock = mock.clock(on)
    const session = appendFails ? { appended: () => [] as any[] } : mock.session(appendWait ? ((type: any, ...args: any[]) => {
      if (type === 'session.append') {
        const last = args.length - 1, handler = args[last]
        args[last] = async (...a: any[]) => { const answer = await handler(...a); await appendWait; return answer }
      }
      return on(type, ...args)
    }) as any : on)
    const seen = { sid: 'sess-1', pending: [] as any[], acks: [] as any[], submits: [] as string[], done: false,
      hold: null as null | Promise<void>, ackFails: 0, appendCalls: 0, logs: [] as string[], previous: [] as string[],
      // stop: the next poll that does not wait (a heartbeat or a re-read)
      // also hands over this owner stop; stops are the stop reports.
      stop: null as null | { id: string, turnId: string }, stops: [] as string[], aborted: [] as string[],
      ownerInput: null as null | { id: string, text: string, timing: string, turnId: string },
      inputs: [] as string[], abortError: false, peerOutcomes: [] as string[],
      // control: an explicit control every notice poll also hands over;
      // routeSid: the session the daemon routes notices to.
      control: null as null | { messageId: string, mode: string, turnId: string, state: string }, routeSid: null as null | string }
    if (appendFails) on('session.append', () => { seen.appendCalls++; throw new Error('reply lost') })
    on('ui.log', ($: any, e: any) => { seen.logs.push(e.text); return { value: undefined } })
    on('session.id', () => ({ value: seen.sid }))
    on('session.cwd', () => ({ value: '/repo' }))
    on('session.messages', () => ({ value: [...seen.previous.map(text => ({ role: 'user', text, toolUses: [] })), ...session.appended().map((r: any) => ({ role: 'user', text: r.message.content[0].text, toolUses: [] }))] }))
    on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
    on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
    on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
    on('turn.complete', () => ({ text: '' }))
    on('prompt.submit', async ($: any, e: any) => { seen.submits.push(e.text); await showTurn($t, e.text); return { text: e.text } })
    on('turn.abort', ($: any, e: any) => {
      seen.aborted.push(e.turnId)
      if (seen.abortError) throw new Error('lost abort answer')
      return { value: undefined }
    })
    // A local tool runs until the test ends it, or its turn completes: the
    // safe point for a preview.
    const gates: (() => void)[] = []
    on('tool.call', async () => { await new Promise<void>(r => gates.push(r)); return { result: 'ok' } })
    const runTool = async ($: any) => {
      const ended = $.tool.call({ tool: 'Bash', command: 'make' })
      await clock.settle()
      return async () => { gates.shift()?.(); await ended; await clock.settle() }
    }
    const endTools = () => { for (const end of gates.splice(0)) end() }
    const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
    on('http.fetch', async ($: any, e: any) => {
      const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
      if (path === '/v1/agents/observe') return reply(200, { recorded: true })
      if (path === '/v1/waiters' || path === '/v1/waiters/release') return reply(200, { live: true, recorded: true })
      if (path === '/v1/waiters/delivery') {
        const outcome = JSON.parse(e.init.body).outcome
        seen.peerOutcomes.push(outcome)
        if (outcome === 'stale') seen.control = null // the daemon requeues the still-pending notice
        else if (seen.control) seen.control.state = outcome
        return reply(200, { recorded: true })
      }
      if (path === '/v1/waiters/input') {
        const body = JSON.parse(e.init.body)
        seen.inputs.push(body.outcome)
        if (body.outcome === 'sending') seen.ownerInput = null
        return reply(200, { recorded: true })
      }
      if (path === '/v1/waiters/stop') {
        seen.stops.push(JSON.parse(e.init.body).outcome)
        return reply(200, { recorded: true })
      }
      if (path === '/v1/notices/ack') {
        const refs = JSON.parse(e.init.body).refs
        seen.acks.push(...refs)
        if (seen.ackFails-- > 0) return reply(503, {})
        seen.pending = seen.pending.filter(n => !refs.some((r: any) => r.id === n.id))
        return reply(200, { acknowledged: refs.length })
      }
      if (path === '/v1/waiters/poll') {
        if (seen.done) return reply(409, {})
        const input = seen.ownerInput // retain this poll's answer across an in-flight response
        if (seen.hold && e.url.includes('wait=0s')) { const gate = seen.hold; seen.hold = null; await gate }
        const request = JSON.parse(e.init.body)
        const notices = request.originator !== 'claude:' + (seen.routeSid ?? 'sess-1') ? [] : seen.pending
        const stop = seen.stop && e.url.includes('wait=0s') ? seen.stop : undefined
        if (stop) seen.stop = null
        if (notices.length) {
          // The daemon names the notices the poll says were previewed.
          const shown = (request.previewed ?? []).filter((m: any) => notices.some(n => n.id === m.id))
          const note = shown.length ? 'previewed ' + shown.map((m: any) => m.id + '@' + m.at.slice(11, 19)).join(',') + '\n' : ''
          return reply(200, { notices, digest: 'dgt_ab', text: note + 'Cuejack notices\n' + notices.map(n => n.id).join('\n') + '\n(digest dgt_ab)', ...(stop ? { stop } : {}), ...(input ? { input } : {}), ...(seen.control ? { control: seen.control } : {}) })
        }
        if (stop || input) return reply(200, { notices: [], ...(stop ? { stop } : {}), ...(input ? { input } : {}) })
        await clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      return reply(404, {})
    })
    const add = (id: string, routeVersion = 1, kind = 'result') => { seen.pending.push({ id, routeVersion, kind }) }
    const finish = async () => { endTools(); seen.done = true; await clock.advance(2000) }
    return { seen, clock, session, store, add, finish, runTool, endTools }
  }

  // begin starts the main turn t1 and, unless told not to, a local tool in it.
  const begin = async ($: any, clock: any, withTool = true) => {
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    await $.turn.start({ turnId: 't1', text: 'work' })
    if (withTool) { void $.tool.call({ tool: 'Bash', command: 'make' }); await clock.settle() }
    return { started }
  }
  const preview = async (clock: any) => { await clock.advance(1000); await clock.advance(3000) }
  const complete = async ($: any, clock: any, turnId = 't1') => {
    await $.turn.complete({ turnId, reason: 'complete', answer: 'done' })
    await clock.advance(4000)
  }

  // Timed owner controls use the same poll boundary as owner stop, even
  // when the main loop is waiting inside a preview, a peer steer or idle.
  test('owner stop and send preempts preview without a safe point and preserves its notice', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    const { started } = await begin($, clock, false)
    add('ntc_a'); await clock.advance(1000)
    seen.ownerInput = { id: 'inp_1', text: 'owner words', timing: 'interrupt', turnId: 't1' }
    await clock.advance(16000)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.inputs).toEqual(['sending'])
    expect(seen.submits).toEqual([])
    expect(seen.pending.map(n => n.id)).toEqual(['ntc_a'])
    await complete($, clock)
    expect(seen.inputs).toEqual(['sending', 'delivered'])
    expect(seen.submits[0]).toBe('owner words')
    expect(seen.submits.length).toBe(2)
    expect(seen.acks.map(n => n.id)).toEqual(['ntc_a'])
    await finish(); await started
  })

  test('owner stop and send preempts a peer steer waiting in safeIn without losing peer work', SESSION, async ($, on) => {
    const { seen, clock, add, session, finish } = setup($, on)
    const { started } = await begin($, clock, false)
    add('ntc_peer')
    seen.control = { messageId: 'msg_peer', mode: 'steer', turnId: 't1', state: 'pending' }
    await clock.advance(1000) // control waits in safeIn: there is no local tool
    seen.ownerInput = { id: 'inp_1', text: 'owner words', timing: 'interrupt', turnId: 't1' }
    await clock.advance(16000)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.inputs).toEqual(['sending'])
    expect(session.appended().length).toBe(0)
    expect(seen.pending.map(n => n.id)).toEqual(['ntc_peer'])
    await complete($, clock)
    expect(seen.peerOutcomes).toEqual(['stale'])
    expect(seen.submits[0]).toBe('owner words')
    expect(seen.submits.length).toBe(2)
    expect(seen.acks.map(n => n.id)).toEqual(['ntc_peer'])
    expect(seen.inputs).toEqual(['sending', 'delivered'])
    await finish(); await started
  })

  test('owner stop and send preempts idleFor and keeps the queued notice for idle', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    on('session.compact', async () => { await gate; return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] } })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const compacted = $.session.compact({ trigger: 'manual', messages: [{ role: 'user', text: 'work', toolUses: [] }] } as never)
    await clock.settle()
    add('ntc_a'); await clock.advance(1000) // no main turn: delivery enters idleFor
    await $.turn.start({ turnId: 't1', text: 'work' })
    seen.ownerInput = { id: 'inp_1', text: 'owner words', timing: 'interrupt', turnId: 't1' }
    await clock.advance(16000)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.inputs).toEqual(['sending'])
    expect(seen.submits).toEqual([])
    await complete($, clock)
    release(); await compacted
    await clock.advance(4000)
    expect(seen.submits[0]).toBe('owner words')
    expect(seen.submits.length).toBe(2)
    expect(seen.acks.map(n => n.id)).toEqual(['ntc_a'])
    expect(seen.inputs).toEqual(['sending', 'delivered'])
    await finish(); await started
  })

  test('a nested Now waits for an append safe point and leaves peer notices unacknowledged', SESSION, async ($, on) => {
    const { seen, clock, add, session, finish, runTool } = setup($, on)
    const { started } = await begin($, clock, false)
    add('ntc_a'); await clock.advance(1000)
    seen.ownerInput = { id: 'inp_1', text: 'owner now', timing: 'steer', turnId: 't1' }
    await clock.advance(16000)
    expect(seen.inputs).toEqual([])
    expect(session.appended().length).toBe(0)
    const endTool = await runTool($)
    await clock.advance(3000) // preview re-read now finds a safe point
    const rows = session.appended().map((r: any) => r.message.content[0].text)
    expect(rows[0]).toBe('owner now')
    expect(rows.length).toBe(2)
    expect(seen.inputs).toEqual(['sending', 'delivered'])
    expect(seen.acks).toEqual([])
    await endTool(); await complete($, clock)
    expect(seen.acks.map(n => n.id)).toEqual(['ntc_a'])
    await finish(); await started
  })

  test('a nested poll answer from before same-id resume cannot abort the new turn', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    const { started } = await begin($, clock, false)
    add('ntc_a'); await clock.advance(1000)
    let release!: () => void
    seen.hold = new Promise<void>(r => { release = r })
    seen.ownerInput = { id: 'inp_old', text: 'old owner words', timing: 'interrupt', turnId: 't1' }
    await clock.advance(16000) // heartbeat is in flight with the old input
    expect(seen.hold).toBe(null)
    await $.session.end({ sessionId: 'sess-1' })
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await $.turn.start({ turnId: 't1', text: 'resumed work' }) // even a repeated turn id is fenced
    seen.ownerInput = null
    release(); await clock.settle(); await clock.advance(2000)
    expect(seen.aborted).toEqual([])
    expect(seen.inputs).toEqual([])
    await complete($, clock)
    expect(seen.submits.some(text => text.includes('old owner words'))).toBe(false)
    await finish(); await started
  })

  test('a lost nested owner abort answer stays unknown and is never repeated', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    const { started } = await begin($, clock, false)
    add('ntc_a'); await clock.advance(1000)
    seen.abortError = true
    seen.ownerInput = { id: 'inp_1', text: 'unknown owner words', timing: 'interrupt', turnId: 't1' }
    await clock.advance(32000)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.inputs).toEqual(['sending'])
    await complete($, clock)
    expect(seen.submits.some(text => text.includes('unknown owner words'))).toBe(false)
    expect(seen.acks.map(n => n.id)).toEqual(['ntc_a'])
    await finish(); await started
  })

  // An owner stop never waits behind a nested poll: each
  // heartbeat and re-read handles it where its answer arrives.
  test('a stop at a preview heartbeat during a compaction ends the turn at once', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    on('session.compact', async () => { await gate; return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] } })
    const { started } = await begin($, clock)
    const compacted = $.session.compact({ trigger: 'manual', messages: [{ role: 'user', text: 'work', toolUses: [] }] } as never)
    await clock.settle()
    add('ntc_a')
    await clock.advance(1000) // preview waits: a compaction runs beside the turn
    seen.stop = { id: 'stp_1', turnId: 't1' }
    await clock.advance(16000) // its heartbeat reads the stop
    expect(seen.stop).toBe(null)
    expect(seen.aborted).toEqual(['t1'])
    expect(seen.stops).toEqual(['sending', 'ended'])
    release(); await compacted
    await complete($, clock)
    await finish(); await started
  })

  test('a stop at an idle wait\'s heartbeat is handled before idle', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    on('session.compact', async () => { await gate; return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] } })
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const compacted = $.session.compact({ trigger: 'manual', messages: [{ role: 'user', text: 'work', toolUses: [] }] } as never)
    await clock.settle()
    add('ntc_a')
    await clock.advance(1000) // no main turn: the delivery waits for idle
    seen.stop = { id: 'stp_1', turnId: 't9' }
    await clock.advance(16000)
    expect(seen.stop).toBe(null)
    expect(seen.stops).toEqual(['refused'])
    expect(seen.submits).toEqual([])
    release(); await compacted
    await clock.advance(2000)
    expect(seen.submits.length).toBe(1)
    await finish(); await started
  })

  test('a stop in the re-read before a delivery is handled, and the digest still goes', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    seen.stop = { id: 'stp_1', turnId: 't9' }
    add('ntc_a')
    await clock.advance(2000)
    expect(seen.stop).toBe(null)
    expect(seen.stops).toEqual(['refused'])
    expect(seen.submits.length).toBe(1)
    await finish(); await started
  })

  test('previews once per notice, never acknowledges, then idle submits the original digest once', SESSION, async ($, on) => {
    const { seen, clock, session, store, add, finish } = setup($, on)
    on('turn.step', async function* ($, e) {
      yield { kind: 'text', index: 0, text: 'answer' }
      return { turnId: e.turnId, index: e.index, answer: 'answer', toolUses: [], stopReason: 'end_turn', usage: null }
    })
    const { started } = await begin($, clock)
    add('ntc_a', 7)
    await preview(clock)
    expect(session.appended().length).toBe(1)
    const row = session.appended()[0].message
    expect(row.type).toBe('user')
    expect(row.isMeta).toBe(true)
    expect(row.content[0].text).toContain('Cuejack early preview during this turn.')
    expect(row.content[0].text).toContain('delivered again after the turn')
    expect(row.content[0].text).toContain('No action is needed now unless you choose to act early.')
    expect(row.content[0].text).not.toContain('(digest')
    // A step answered without a request must not turn this hint into a receipt.
    for await (const chunk of $.turn.step({ turnId: 't1', index: 1, model: 'test', messageCount: 3 })) {}
    await clock.advance(10_000)
    expect(session.appended().length).toBe(1)
    expect(seen.acks).toEqual([])
    expect(seen.submits).toEqual([])
    expect(store.has('claims:sess-1')).toBe(false)
    seen.pending[0].routeVersion = 8 // idle uses its own release poll's versions
    await complete($, clock)
    // The digest goes as it is, after the note that names the previewed
    // notice.
    expect(seen.submits).toEqual(['previewed ntc_a@00:00:04\nCuejack notices\nntc_a\n(digest dgt_ab)'])
    expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 8, turnId: 'turn-dgt_ab', turnRunning: false }])
    await clock.advance(5000)
    expect(seen.submits.length).toBe(1)
    expect(store.has('claims:sess-1')).toBe(false)
    await finish(); await started
  })

  // A field bug: a preview appended while a
  // response streamed split the assistant message around its advisor
  // result, and every later request failed. A preview goes only while a
  // local tool runs and no response streams.

  test('/clear discards an unfinished old tool: a new turn without a tool previews nothing', SESSION, async ($, on) => {
    const { clock, session, seen, add, finish } = setup($, on)
    const { started } = await begin($, clock) // old tool has not settled
    await $.session.end({ sessionId: 'sess-1', reason: 'clear' } as never)
    seen.sid = 'sess-2'; seen.routeSid = 'sess-2'
    await clock.advance(1000)
    await $.turn.start({ turnId: 't2', text: 'new work' })
    add('ntc_new')
    await clock.advance(6000)
    const count = session.appended().length
    await finish(); await started
    expect(count).toBe(0) // t2 has no local tool
  })

  test('/clear discards an unfinished old stream: a tool of the new turn previews', SESSION, async ($, on) => {
    const { clock, session, seen, add, finish, runTool } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    on('turn.step', async function* ($: any, e: any) {
      yield { kind: 'text', index: 0, text: 'part' }
      await gate
      return { turnId: e.turnId, index: e.index, answer: 'part', toolUses: [], stopReason: 'end_turn', usage: null }
    })
    const { started } = await begin($, clock, false)
    const request = (async () => { for await (const chunk of $.turn.step({ turnId: 't1', index: 0, model: 'test', messageCount: 1 })) {} })()
    await clock.settle()
    await $.session.end({ sessionId: 'sess-1', reason: 'clear' } as never)
    seen.sid = 'sess-2'; seen.routeSid = 'sess-2'
    await clock.advance(1000)
    await $.turn.start({ turnId: 't2', text: 'new work' })
    const endTool = await runTool($)
    add('ntc_new'); await clock.advance(6000)
    const count = session.appended().length
    release(); await request; await endTool(); await finish(); await started
    expect(count).toBe(1)
  })

  test('a tool that ends during the re-read leaves the notice to the next round, shown once', SESSION, async ($, on) => {
    const { clock, session, seen, add, finish, runTool } = setup($, on)
    const { started } = await begin($, clock, false)
    const endTool = await runTool($)
    let release!: () => void
    seen.hold = new Promise<void>(r => { release = r })
    add('ntc_a'); await preview(clock)
    await endTool(); release(); await clock.settle(); await clock.advance(4000)
    expect(session.appended().length).toBe(0)
    const endNext = await runTool($)
    await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    await endNext(); await complete($, clock)
    expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 1, turnId: 'turn-dgt_ab', turnRunning: false }])
    await finish(); await started
  })

  test('the end of a turn clears its unfinished tool and stream marks', SESSION, async ($, on) => {
    const { clock, session, add, finish, runTool } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    on('turn.step', async function* ($: any, e: any) {
      yield { kind: 'text', index: 0, text: 'part' }; await gate
      return { turnId: e.turnId, index: e.index, answer: 'part', toolUses: [], stopReason: 'end_turn', usage: null }
    })
    const { started } = await begin($, clock)
    const request = (async () => { for await (const chunk of $.turn.step({ turnId: 't1', index: 0, model: 'test', messageCount: 1 })) {} })()
    await clock.settle()
    await $.turn.complete({ turnId: 't1', reason: 'interrupted', answer: '' } as never)
    await $.turn.start({ turnId: 't2', text: 'new work' })
    const endNext = await runTool($)
    add('ntc_a'); await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    release(); await request; await finish(); await started
  })

  test('a local tool started outside a main turn is not a safe point for the next turn', SESSION, async ($, on) => {
    const { clock, session, add, finish, runTool } = setup($, on)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle()
    const endOutside = await runTool($) // a plugin call before any main turn
    await $.turn.start({ turnId: 't1', text: 'work' })
    add('ntc_a'); await clock.advance(6000)
    const count = session.appended().length
    await endOutside(); await finish(); await started
    expect(count).toBe(0)
  })

  for (const cancel of [false, true]) test('a step mark clears after ' + (cancel ? 'generator return' : 'throw'), SESSION, async ($, on) => {
    const { clock, session, add, finish } = setup($, on)
    on('turn.step', async function* ($: any, e: any) {
      yield { kind: 'text', index: 0, text: 'part' }
      throw new Error('synthetic stream failure')
    })
    const { started } = await begin($, clock)
    const request = $.turn.step({ turnId: 't1', index: 0, model: 'test', messageCount: 1 })
    await request.next()
    if (cancel) await request.return(undefined as never)
    else { try { await request.next() } catch {} }
    add('ntc_a'); await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    await finish(); await started
  })

  test('parallel tools keep the safe point until the last one ends', SESSION, async ($, on) => {
    const { clock, session, add, finish, runTool } = setup($, on)
    const { started } = await begin($, clock, false)
    const endFirst = await runTool($); const endSecond = await runTool($)
    await endFirst(); add('ntc_a'); await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    await endSecond(); add('ntc_b'); await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    await finish(); await started
  })

  test('a subagent tool opens no safe point and a subagent step closes none', SESSION, async ($, on) => {
    const { clock, session, add, finish, runTool } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    on('turn.step', async function* ($: any, e: any) {
      yield { kind: 'text', index: 0, text: 'part' }; await gate
      return { turnId: e.turnId, index: e.index, answer: 'part', toolUses: [], stopReason: 'end_turn', usage: null }
    })
    const { started } = await begin($, clock, false)
    const childTool = $.tool.call({ tool: 'Bash', command: 'child', agentId: 'agent-1' })
    const childStep = (async () => { for await (const chunk of $.turn.step({ turnId: 'child', agentId: 'agent-1', index: 0, model: 'test', messageCount: 1 })) {} })()
    await clock.settle(); add('ntc_a'); await clock.advance(4000)
    expect(session.appended().length).toBe(0)
    await runTool($); await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    release(); await childStep; await finish(); await childTool; await started
  })

  test('a peer interrupt is handled while a preview waits for a safe point', SESSION, async ($, on) => {
    const { clock, session, seen, add, finish } = setup($, on)
    const { started } = await begin($, clock, false)
    add('ntc_a'); await clock.advance(1000)
    seen.pending = [{ id: 'ntc_interrupt', routeVersion: 1 }]
    seen.control = { messageId: 'msg_interrupt', mode: 'interrupt', turnId: 't1', state: 'pending' }
    await clock.advance(20_000) // heartbeat sees the interrupt, no safe point
    const aborted = [...seen.aborted]
    const rows = session.appended().length
    await finish(); await started
    expect(aborted).toEqual(['t1'])
    expect(rows).toBe(0)
  })

  test('no preview while a response streams or no local tool runs; one during a local tool', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish, runTool } = setup($, on)
    let streamed!: () => void
    const streaming = new Promise<void>(r => { streamed = r })
    on('turn.step', async function* ($: any, e: any) {
      yield { kind: 'text', index: 0, text: 'part' }
      await streaming // a server tool (the advisor) runs inside the response
      return { turnId: e.turnId, index: e.index, answer: 'part', toolUses: [], stopReason: 'tool_use', usage: null }
    })
    const { started } = await begin($, clock, false)
    add('ntc_a')
    await clock.advance(10_000) // no step and no tool: between requests
    expect(session.appended().length).toBe(0)
    const step = (async () => { for await (const chunk of $.turn.step({ turnId: 't1', index: 0, model: 'test', messageCount: 1 })) {} })()
    await clock.advance(10_000)
    expect(session.appended().length).toBe(0)
    const endTool = await runTool($) // started while the response still streams
    await clock.advance(10_000)
    expect(session.appended().length).toBe(0)
    streamed(); await step
    await clock.advance(1000)
    expect(session.appended().length).toBe(1)
    expect(session.appended()[0].message.content[0].text).toContain('ntc_a')
    await endTool()
    add('ntc_b')
    await clock.advance(10_000) // the tool ended: ntc_b waits
    expect(session.appended().length).toBe(1)
    const endNext = await runTool($)
    await clock.advance(1000)
    expect(session.appended().length).toBe(2)
    expect(session.appended()[1].message.content[0].text).toContain('ntc_b')
    await endNext()
    expect(seen.acks).toEqual([])
    await complete($, clock)
    expect(seen.submits.length).toBe(1)
    await finish(); await started
  })

  test('a turn with no safe point previews nothing and still delivers at idle', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    let streamed!: () => void
    const streaming = new Promise<void>(r => { streamed = r })
    on('turn.step', async function* ($: any, e: any) {
      yield { kind: 'text', index: 0, text: 'part' }
      await streaming
      return { turnId: e.turnId, index: e.index, answer: 'part', toolUses: [], stopReason: 'end_turn', usage: null }
    })
    const { started } = await begin($, clock, false)
    const step = (async () => { for await (const chunk of $.turn.step({ turnId: 't1', index: 0, model: 'test', messageCount: 1 })) {} })()
    add('ntc_a', 3)
    await clock.advance(20_000)
    streamed(); await step
    await complete($, clock)
    expect(session.appended().length).toBe(0)
    expect(seen.submits).toEqual(['Cuejack notices\nntc_a\n(digest dgt_ab)'])
    expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 3, turnId: 'turn-dgt_ab', turnRunning: false }])
    await finish(); await started
  })

  test('idle without a preview keeps main delivery and acknowledgement', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    add('ntc_a', 4)
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle(); await clock.advance(1000)
    expect(session.appended().length).toBe(0)
    expect(seen.submits).toEqual(['Cuejack notices\nntc_a\n(digest dgt_ab)'])
    expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 4, turnId: 'turn-dgt_ab', turnRunning: false }])
    await finish(); await started
  })

  test('coalesces a burst and previews only new notices in later windows', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    add('ntc_a')
    await clock.advance(1000); await clock.advance(2000)
    add('ntc_b')
    expect(session.appended().length).toBe(0)
    await clock.advance(1000)
    expect(session.appended().length).toBe(1)
    expect(session.appended()[0].message.content[0].text).toContain('ntc_a')
    expect(session.appended()[0].message.content[0].text).toContain('ntc_b')
    add('ntc_c')
    await clock.advance(3000)
    expect(session.appended().length).toBe(2)
    const text = session.appended()[1].message.content[0].text
    expect(text).toContain('ntc_c')
    expect(text).not.toContain('ntc_a')
    expect(text).not.toContain('ntc_b')
    expect(seen.acks).toEqual([])
    await finish(); await started
  })

  test('real compaction holds previews until it ends', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(resolve => { release = resolve })
    on('session.compact', async ($, e) => { await gate; return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] } })
    const { started } = await begin($, clock)
    const compact = $.session.compact({ trigger: 'manual', messages: [{ role: 'user', text: 'work', toolUses: [] }] })
    await clock.settle()
    add('ntc_a')
    await clock.advance(18_000)
    expect(session.appended().length).toBe(0)
    expect(seen.acks).toEqual([])
    release(); await compact; await clock.advance(3200)
    expect(session.appended().length).toBe(1)
    expect(seen.acks).toEqual([])
    await complete($, clock)
    expect(seen.submits.length).toBe(1)
    await finish(); await started
  })

  test('precompute leaves the main preview route open', SESSION, async ($, on) => {
    const { clock, session, add, finish } = setup($, on)
    let release!: () => void
    const gate = new Promise<void>(resolve => { release = resolve })
    on('session.compact', async () => { await gate; return { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }] } })
    const { started } = await begin($, clock)
    const compact = $.session.compact({ trigger: 'precompute', messages: [{ role: 'user', text: 'work', toolUses: [] }] })
    await clock.settle(); add('ntc_a'); await preview(clock)
    expect(session.appended().length).toBe(1)
    release(); await compact
    await finish(); await started
  })

  test('subagent edges neither replace nor end the main preview turn', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    await $.turn.start({ turnId: 'child', text: 'child', agentId: 'agent-1' })
    add('ntc_a'); await preview(clock)
    await $.turn.complete({ turnId: 'child', reason: 'complete', agentId: 'agent-1' })
    await clock.advance(4000)
    expect(session.appended().length).toBe(1)
    expect(session.appended()[0].agentId).toBeUndefined()
    expect(seen.submits).toEqual([])
    expect(seen.acks).toEqual([])
    await complete($, clock)
    expect(seen.submits.length).toBe(1)
    await finish(); await started
  })

  test('a turn ending during the release poll skips preview and delivers at idle', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    let release!: () => void
    seen.hold = new Promise<void>(resolve => { release = resolve })
    add('ntc_a'); await preview(clock)
    expect(session.appended().length).toBe(0)
    await $.turn.complete({ turnId: 't1', reason: 'complete', answer: 'done' })
    release(); await clock.settle(); await clock.advance(1000)
    expect(session.appended().length).toBe(0)
    expect(seen.submits.length).toBe(1)
    expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 1, turnId: 'turn-dgt_ab', turnRunning: false }])
    await finish(); await started
  })

  test('/clear during the final poll previews and delivers nothing to the new id', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    let release!: () => void
    seen.hold = new Promise<void>(resolve => { release = resolve })
    add('ntc_a'); await preview(clock)
    await $.session.end({ sessionId: 'sess-1' })
    seen.sid = 'sess-2'
    release(); await clock.settle(); await clock.advance(5000)
    expect(session.appended().length).toBe(0)
    expect(seen.acks).toEqual([])
    expect(seen.submits).toEqual([])
    await finish(); await started
  })

  test('per-turn dedupe resets even if the next turn starts before idle delivery', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    add('ntc_a'); await preview(clock)
    await $.turn.complete({ turnId: 't1', reason: 'complete', answer: 'done' })
    await $.turn.start({ turnId: 't2', text: 'more work' })
    void $.tool.call({ tool: 'Bash', command: 'make' })
    await clock.advance(4000)
    expect(session.appended().length).toBe(2)
    expect(seen.acks).toEqual([])
    await finish(); await started
  })

  test('bounds notices per turn and emits and more just once', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    for (let i = 0; i < MAX_PREVIEW_NOTICES; i++) add('ntc_' + i)
    await preview(clock)
    expect(session.appended().length).toBe(1)
    expect(session.appended()[0].message.content[0].text).not.toContain('and more')
    add('ntc_overflow')
    await clock.advance(3000)
    expect(session.appended().length).toBe(2)
    expect(session.appended()[1].message.content[0].text).toContain('\nand more')
    add('ntc_later'); await clock.advance(12_000)
    expect(session.appended().length).toBe(2)
    expect(seen.acks).toEqual([])
    await complete($, clock)
    expect(seen.acks.length).toBe(MAX_PREVIEW_NOTICES + 2)
    expect(seen.submits.length).toBe(1)
    await finish(); await started
  })

  test('a turn starting during idle settle waits for idle again without submitting', SESSION, async ($, on) => {
    const { seen, clock, session, add, finish } = setup($, on)
    add('ntc_a')
    const started = $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.settle(); await clock.advance(200)
    await $.turn.start({ turnId: 't1', text: 'human work' })
    await clock.advance(5000)
    expect(session.appended().length).toBe(0)
    expect(seen.submits).toEqual([])
    expect(seen.acks).toEqual([])
    await complete($, clock)
    expect(seen.submits.length).toBe(1)
    expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 1, turnId: 'turn-dgt_ab', turnRunning: false }])
    await finish(); await started
  })

  test('an unknown append leaves fresh notices free to preview and all notices pending for idle', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on, true)
    const { started } = await begin($, clock)
    add('ntc_a'); await preview(clock)
    add('ntc_b'); await clock.advance(3000)
    expect(seen.appendCalls).toBe(2)
    await clock.advance(6000)
    expect(seen.appendCalls).toBe(2)
    expect(seen.acks).toEqual([])
    await complete($, clock)
    // A lost answer may have kept the rows: the note names them.
    expect(seen.submits).toEqual(['previewed ntc_a@00:00:04,ntc_b@00:00:07\nCuejack notices\nntc_a\nntc_b\n(digest dgt_ab)'])
    expect(seen.acks).toEqual([{ id: 'ntc_a', routeVersion: 1, turnId: 'turn-dgt_ab', turnRunning: false }, { id: 'ntc_b', routeVersion: 1, turnId: 'turn-dgt_ab', turnRunning: false }])
    await finish(); await started
  })

  test('a later digest names the notices an early preview carried', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    add('ntc_a'); await preview(clock)
    add('ntc_b')
    await complete($, clock)
    expect(seen.submits).toEqual(['previewed ntc_a@00:00:04\nCuejack notices\nntc_a\nntc_b\n(digest dgt_ab)'])
    await finish(); await started
  })

  test('a refused preview row is not named in the digest', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    on('session.append', { door: 'note' }, () => ({ deny: 'refused' }))
    const { started } = await begin($, clock)
    add('ntc_a'); await preview(clock)
    await complete($, clock)
    expect(seen.submits).toEqual(['Cuejack notices\nntc_a\n(digest dgt_ab)'])
    await finish(); await started
  })

  test('a late preview append reply records no mark after same-id end and resume', SESSION, async ($, on) => {
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    const { seen, clock, session, add, finish } = setup($, on, false, gate)
    const { started } = await begin($, clock)
    add('ntc_a'); await preview(clock)
    expect(session.appended().length).toBe(1)
    await $.session.end({ sessionId: 'sess-1' })
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    release(); await clock.settle(); await clock.advance(6000)
    const delivered = [...seen.submits]
    await finish(); await started
    expect(delivered).toEqual(['Cuejack notices\nntc_a\n(digest dgt_ab)'])
  })

  test('a preview record is cleared at same-id end and resume', SESSION, async ($, on) => {
    const { seen, clock, add, finish } = setup($, on)
    const { started } = await begin($, clock)
    add('ntc_a'); await preview(clock)
    await $.session.end({ sessionId: 'sess-1' })
    await $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
    await clock.advance(6000)
    const delivered = [...seen.submits]
    await finish(); await started
    expect(delivered).toEqual(['Cuejack notices\nntc_a\n(digest dgt_ab)'])
  })

  test('the preview record is bounded and a poll gives only its own session', () => {
    const previewed = new Map()
    notePreviewed(previewed, ['ntc_a', 'ntc_b'], 'sess-1', 4000)
    notePreviewed(previewed, ['ntc_d'], 'sess-2', 0)
    expect(previewMarks(previewed, 'sess-1')).toEqual([{ id: 'ntc_a', at: '1970-01-01T00:00:04.000Z' }, { id: 'ntc_b', at: '1970-01-01T00:00:04.000Z' }])
    notePreviewed(previewed, Array.from({ length: MAX_PREVIEWED }, (_, i) => 'new_' + i), 'sess-1', 0)
    expect(previewed.size).toBe(MAX_PREVIEWED)
    expect(previewMarks(previewed, 'sess-1').length).toBe(MAX_PREVIEWED)
    expect(previewMarks(previewed, 'sess-1').some(m => m.id === 'ntc_a')).toBe(false)
  })

  test('preview rendering is short and has a bounded id list', () => {
    const notices = Array.from({ length: 100 }, (_, i) => ({ id: 'ntc_' + i, kind: 'result', taskId: 'tsk_' + i, summary: '中'.repeat(3000) }))
    const frame = previewOf(notices, new Set(), false)
    expect(frame.ids.length).toBe(MAX_PREVIEW_NOTICES)
    expect(byteLength(frame.text)).toBeLessThan(4096)
    expect(frame.text.split('\n').filter(line => line === 'and more').length).toBe(1)
    expect(previewOf(notices, new Set(frame.ids), true).text).toBe('')
  })
})
