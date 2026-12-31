// Token usage items: what the Mod captures and how it hands each item to the
// hook command. The Mod sends nothing itself. Synthetic events only: no
// session, no model, no process.
import { describe, expect, mock, test } from 'claude-code/testing'
import { backoff, compactItem, modelsOf, noteStep, openTurn, stepStarted, turnItem, turnKey } from '../hooks/logic.js'
import * as config from '../hooks/config.js'

const SESSION = { timeoutMs: 30_000 }
const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
const usage = { input_tokens: 4, output_tokens: 71, cache_read_input_tokens: 46939, cache_creation_input_tokens: 3221, model: 'claude-haiku-5-5' }

describe('token items', () => {
  test('an item forwards the event fields only, never text', () => {
    const e = { turnId: 't1', agentId: 'a1', reason: 'answer', answer: 'secret answer', usage: { ...usage, extra: 'x' } }
    expect(turnItem(e, 'T')).toEqual({ event: 'turn.complete', turnId: 't1', agentId: 'a1', at: 'T', capture: 'checked', usage })
    expect(turnItem({ turnId: 't1' }, 'T')).toBe(null) // nothing counted: no item, never 0
    const { model, ...counts } = usage
    expect(compactItem('load:1', undefined, usage, 'T')).toEqual({ event: 'session.compact', id: 'load:1', at: 'T', usage: counts })
    expect(compactItem('load:1', undefined, undefined, 'T')).toBe(null)
    // Counts go as received: no arithmetic, so none above 2^53 is changed
    // by the Mod (the engine's number is what JSON.stringify writes).
    const big = { ...usage, input_tokens: Number.MAX_SAFE_INTEGER + 2, output_tokens: 1e300 }
    const sent = turnItem({ turnId: 't1', usage: big }, 'T')
    expect(sent.usage.input_tokens).toBe(big.input_tokens)
    expect(JSON.stringify(sent.usage)).toBe(JSON.stringify(big))
  })

  test('a turn\'s steps give exact per-model sums; anything unsure gives none', () => {
    const turns = new Map()
    openTurn(turns, turnKey('t1', 'a1'), 's1', 'a1')
    const rec = turns.get(turnKey('t1', 'a1'))
    const u = (model: string, n: number) => ({ model, input_tokens: n, output_tokens: 1, cache_read_input_tokens: 2, cache_creation_input_tokens: 0 })
    const steps = [u('A', 100), null, u('B', 200), u('A', 5)] // null: no response, nothing counted
    steps.forEach((usage, i) => { stepStarted(rec, i); noteStep(rec, { usage }) })
    expect(modelsOf(rec)).toEqual([
      { model: 'A', input_tokens: 105, output_tokens: 2, cache_read_input_tokens: 4, cache_creation_input_tokens: 0 },
      { model: 'B', input_tokens: 200, output_tokens: 1, cache_read_input_tokens: 2, cache_creation_input_tokens: 0 },
    ])
    const fresh = () => { const m = new Map(); openTurn(m, 'k', 's1'); return m.get('k') }
    for (const bad of [
      u('C', Number.MAX_SAFE_INTEGER + 1), u('', 1), { ...u('A', 1), output_tokens: undefined }, { ...u('A', 1), input_tokens: 1.5 },
    ]) {
      const r = fresh()
      stepStarted(r, 0)
      noteStep(r, { usage: bad })
      expect(modelsOf(r)).toBe(undefined)
    }
    const sum = fresh()
    stepStarted(sum, 0); noteStep(sum, { usage: u('A', Number.MAX_SAFE_INTEGER) })
    stepStarted(sum, 1); noteStep(sum, { usage: u('A', 1) }) // the sum leaves the safe range
    expect(modelsOf(sum)).toBe(undefined)
    const five = fresh()
    ;['A', 'B', 'C', 'D', 'E'].forEach((m, i) => { stepStarted(five, i); noteStep(five, { usage: u(m, 1) }) })
    expect(modelsOf(five)).toBe(undefined)
    expect(turnItem({ turnId: 't1', usage }, 'T', rec).models.length).toBe(2)
  })

  test('the sums stand for the turn only when its steps came as 0..n-1, each with a result', () => {
    const u = (n: number) => ({ model: 'A', input_tokens: n, output_tokens: 1, cache_read_input_tokens: 0, cache_creation_input_tokens: 0 })
    const run = (indices: number[], results = indices.length) => {
      const m = new Map()
      openTurn(m, 'k', 's1')
      const r = m.get('k')
      indices.forEach((i, n) => { stepStarted(r, i); if (n < results) noteStep(r, { usage: u(10) }) })
      return modelsOf(r)
    }
    expect(run([0, 1, 2])?.[0].input_tokens).toBe(30)
    expect(run([0, 2])).toBe(undefined) // a gap
    expect(run([1])).toBe(undefined) // the first step was not seen
    expect(run([0, 0])).toBe(undefined) // a repeated index: never both, never one of them
    expect(run([0, 1], 1)).toBe(undefined) // the last step gave no result
    expect(run([0, 1, 2], 1)).toBe(undefined) // a step started while one had no result
  })

  test('a step that names a nested call marks its turn partial; only that fact is kept', () => {
    const m = new Map()
    openTurn(m, 'k', 's1', 'a1')
    const r = m.get('k')
    stepStarted(r, 0)
    noteStep(r, { usage: { ...usage }, serverToolUses: [{ id: 'srvtoolu_1', name: 'web_search', input: { q: 'secret' } }] })
    expect(turnItem({ turnId: 't1', agentId: 'a1', usage }, 'T', r).partial).toBe(undefined)
    stepStarted(r, 1)
    noteStep(r, { usage: { ...usage }, serverToolUses: [{ id: 'srvtoolu_2', name: 'advisor', input: { q: 'secret' }, startedAt: 1, endedAt: 2 }] })
    const item = turnItem({ turnId: 't1', agentId: 'a1', usage }, 'T', r)
    expect(item.partial).toBe('nested_calls')
    expect(item.models.length).toBe(1)
    expect(JSON.stringify(item).includes('secret') || JSON.stringify(item).includes('srvtoolu')).toBe(false)
    // A turn past the newest 256 keeps its mark with its session.
    const old = new Map()
    openTurn(old, 'k', 's1')
    stepStarted(old.get('k'), 0)
    noteStep(old.get('k'), { usage, serverToolUses: [{ id: 'x', name: 'advisor' }] })
    for (let i = 0; i < 256; i++) openTurn(old, 'k' + i, 's1')
    expect(turnItem({ turnId: 't', usage }, 'T', old.get('k'))).toMatchObject({ partial: 'nested_calls' })
    expect(turnItem({ turnId: 't', usage }, 'T', old.get('k')).models).toBe(undefined)
  })
})

// A Mod load with a daemon for its registration and a recorded hook
// command: run(document, n) answers the n-th run of the command.
const POLL_MS = 60_000
function session(on: any, run: (doc: any, n: number) => Promise<any> | any = () => ({ exitCode: 0 }), env?: (e: any) => any) {
  if (env) on('env.get', ($: any, e: any) => env(e))
  else mock.env(on, {})
  mock.store(on)
  const clock = mock.clock(on)
  const st = { sid: 's1', done: false, runs: [] as { argv: string[], init: any, doc: any }[], logs: [] as string[], posts: [] as string[] }
  on('session.id', () => ({ value: st.sid }))
  on('session.version', () => ({ value: { version: '2.1.322', base: '2.1.322' } }))
  on('session.cwd', () => ({ value: '/repo' }))
  on('session.messages', () => ({ value: [] }))
  on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
  on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
  on('turn.complete', () => ({ text: 'unchanged' }))
  on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
  on('ui.log', ($: any, e: any) => { st.logs.push(e.text); return { value: undefined } })
  on('process.run', async ($: any, e: any) => {
    const doc = JSON.parse(e.init?.stdin ?? 'null')
    st.runs.push({ argv: [...e.argv], init: e.init, doc })
    const out = await run(doc, st.runs.length)
    return { value: { exitCode: 0, stdout: '', stderr: '', ...out } }
  })
  on('http.fetch', async ($: any, e: any) => {
    const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
    st.posts.push(path)
    if (path === '/v1/waiters') return reply(200, {})
    if (path === '/v1/waiters/release') return reply(200, {})
    if (path === '/v1/waiters/poll') {
      if (st.done) return reply(409, {})
      await clock.sleep(POLL_MS)
      return reply(200, { notices: [] })
    }
    return reply(404, {})
  })
  const finish = async (started: Promise<unknown>) => { st.done = true; await clock.advance(POLL_MS + 1000); await started }
  return { clock, st, finish }
}
const begin = ($: any) => $.session.start({ cwd: '/repo', surface: 'terminal', isInteractive: true })
// end completes a turn; turn starts it in the current session first.
const end = ($: any, turnId: string, extra: any = {}) => $.turn.complete({ turnId, reason: 'answer', answer: 'text', usage, ...extra } as never)
const turn = async ($: any, turnId: string, extra: any = {}) => {
  await $.turn.start({ turnId, text: '', ...(extra.agentId ? { agentId: extra.agentId } : {}) } as never)
  return end($, turnId, extra)
}
const clear = async ($: any, clock: any, st: any, next: string) => {
  await $.session.end({ reason: 'clear', sessionId: st.sid } as never)
  st.sid = next
  await clock.advance(POLL_MS + 1000)
  await clock.settle()
}
const compacted = { messages: [{ role: 'assistant', text: 'summary', toolUses: [] }], usage: { input_tokens: 2388, output_tokens: 1215, cache_read_input_tokens: 36611, cache_creation_input_tokens: 0 } }
const compact = ($: any, extra: any = {}) => $.session.compact({ trigger: 'manual', messages: [{ role: 'user', text: 'work', toolUses: [] }], ...extra } as never)

describe('token hand-over', () => {
  test('a turn, a subagent\'s turn and a compaction each await one run of the hook command with the item on stdin', SESSION, async ($, on) => {
    const { clock, st, finish } = session(on)
    on('session.compact', () => compacted)
    const started = begin($)
    await clock.settle()
    expect(await turn($, 't1')).toEqual({ text: 'unchanged' }) // the hook's result is next(e)'s
    await turn($, 't1', { agentId: 'a1' })
    await compact($)
    await turn($, 't2')
    expect(st.runs.length).toBe(4) // one run each, none again
    for (const r of st.runs) {
      expect(r.argv).toEqual(config.usageHook)
      expect(r.init.timeoutMs).toBe(3000)
      expect(Object.keys(r.init).sort()).toEqual(['stdin', 'timeoutMs'])
      expect(Object.keys(r.doc).sort()).toEqual(['configDir', 'harnessVersion', 'item', 'session', 'waiter'])
      expect([r.doc.session, r.doc.harnessVersion, r.doc.waiter]).toEqual(['s1', '2.1.322', st.runs[0].doc.waiter])
      expect(r.doc.configDir).toBe(config.configDir) // the account of the turns
    }
    expect(typeof st.runs[0].doc.waiter === 'string' && st.runs[0].doc.waiter.length > 0).toBe(true)
    expect(st.runs.map(r => [r.doc.item.event, r.doc.item.turnId ?? 'c', r.doc.item.agentId ?? ''])).toEqual(
      [['turn.complete', 't1', ''], ['turn.complete', 't1', 'a1'], ['session.compact', 'c', ''], ['turn.complete', 't2', '']])
    expect(st.runs[0].doc.item.usage).toEqual(usage)
    expect(st.runs[2].doc.item.usage.model).toBe(undefined)
    expect(st.runs[2].doc.item.id.startsWith(st.runs[0].doc.waiter + ':')).toBe(true)
    expect(JSON.stringify(st.runs.map(r => r.doc)).includes('text')).toBe(false) // no answer or prompt text
    expect(st.posts.includes('/v1/agents/usage')).toBe(false) // the Mod posts no token item
    await finish(started)
  })

  test('the hook waits for the run, and the item is handed over before the turn\'s end returns', SESSION, async ($, on) => {
    const { clock, st, finish } = session(on, async () => { await clock.sleep(500); return { exitCode: 0 } })
    const started = begin($)
    await clock.settle()
    let ended = false
    const done = turn($, 't1').then(() => { ended = true })
    await clock.advance(400)
    expect([st.runs.length, ended]).toEqual([1, false])
    await clock.advance(200)
    await done
    expect(ended).toBe(true)
    await finish(started)
  })

  test('a run that fails changes nothing else: one debug line, the turn unchanged, no second try, the next item goes', SESSION, async ($, on) => {
    const { clock, st, finish } = session(on, (doc: any, n: number) => {
      if (n === 1) throw new Error('spawn ENOENT /secret/path')
      if (n === 2) return { exitCode: 1, stderr: 'x' }
      return { exitCode: 0 }
    })
    const started = begin($)
    await clock.settle()
    for (const t of ['a', 'b', 'c']) expect(await turn($, t)).toEqual({ text: 'unchanged' })
    // Past the Mod's longest retry pause (backoff's 30 s cap): a second try
    // would come within it. A longer span only runs more rounds of the
    // Mod's other loops, wall time this test does not need.
    await clock.advance(2 * backoff(Infinity))
    await clock.settle()
    expect(st.runs.map(r => r.doc.item.turnId)).toEqual(['a', 'b', 'c']) // nothing is kept or tried again
    const lines = st.logs.filter(l => l.includes('usage hook command'))
    expect(lines.length).toBe(2)
    expect(lines.some(l => l.includes('/secret/path'))).toBe(false) // its class only
    await finish(started)
  })

  test('an item goes under the session its work started in: an old subagent after /clear, and its compaction', SESSION, async ($, on) => {
    const { clock, st, finish } = session(on)
    on('session.compact', () => compacted)
    const started = begin($)
    await clock.settle()
    await $.turn.start({ turnId: 'old-sub', agentId: 'a1', text: '' } as never)
    await clear($, clock, st, 's2')
    await compact($, { trigger: 'auto', agentId: 'a1' })
    await end($, 'old-sub', { agentId: 'a1' })
    await compact($)
    await turn($, 'new')
    expect(st.runs.map(r => [r.doc.session, r.doc.item.event, r.doc.item.agentId ?? ''])).toEqual([
      ['s1', 'session.compact', 'a1'], ['s1', 'turn.complete', 'a1'], ['s2', 'session.compact', ''], ['s2', 'turn.complete', '']])
    await finish(started)
  })

  test('a turn\'s requests give its per-model sums; an observation with no known session is a loss with no session', SESSION, async ($, on) => {
    const { clock, st, finish } = session(on)
    on('session.compact', () => compacted)
    const step = (model: string, n: number) => ({ model, input_tokens: n, output_tokens: 10, cache_read_input_tokens: 1, cache_creation_input_tokens: 2 })
    on('turn.step', async function* ($: any, e: any) {
      return { turnId: e.turnId, index: e.index, answer: '', toolUses: [], stopReason: 'end_turn', usage: step(e.model, e.index === 0 ? 100 : 200) }
    })
    const started = begin($)
    await clock.settle()
    await $.turn.start({ turnId: 'm1', text: '' } as never)
    for await (const _ of $.turn.step({ turnId: 'm1', index: 0, model: 'A', messageCount: 1 } as never)) {}
    for await (const _ of $.turn.step({ turnId: 'm1', index: 1, model: 'B', messageCount: 2 } as never)) {}
    await end($, 'm1', { usage: { input_tokens: 300, output_tokens: 20, cache_read_input_tokens: 2, cache_creation_input_tokens: 4, model: 'B' } })
    expect(st.runs[0].doc.item.models).toEqual([step('A', 100), step('B', 200)])
    // An end whose start this load did not see, and a subagent's
    // compaction with no open turn: no session is invented.
    expect(await end($, 'never-started')).toEqual({ text: 'unchanged' })
    await compact($, { trigger: 'auto', agentId: 'gone' })
    expect(st.runs.slice(1).map(r => r.doc)).toEqual([{ loss: 'any' }, { loss: 'any' }])
    await finish(started)
  })

  test('the recorded shapes of 2026-11-12: the steps, a mid-turn compaction, a missed start, a gap, a repeat, the advisor', SESSION, async ($, on) => {
    const { clock, st, finish } = session(on)
    const c = (i: number, o: number, r: number, w: number, model = 'claude-haiku-5-5') =>
      ({ input_tokens: i, output_tokens: o, cache_read_input_tokens: r, cache_creation_input_tokens: w, model })
    const advisor = [{ id: 'srvtoolu_01', name: 'advisor', input: {}, startedAt: 1, endedAt: 2 }]
    const results: Record<string, any> = {}
    on('turn.step', async function* ($: any, e: any) {
      return { turnId: e.turnId, index: e.index, answer: '', toolUses: [], stopReason: 'end_turn', ...results[e.turnId + '/' + (e.agentId ?? '') + '/' + e.index] }
    })
    const steps = async (turnId: string, indices: number[], agentId?: string) => {
      for (const index of indices) for await (const _ of $.turn.step({ turnId, index, model: 'haiku', messageCount: 1, ...(agentId ? { agentId } : {}) } as never)) {}
    }
    const started = begin($)
    await clock.settle()
    // Steps equal to turn.complete (16 of 17 probed turns).
    results['eq//0'] = { usage: c(2, 82, 34601, 270) }
    results['eq//1'] = { usage: c(2, 139, 28184, 7457) }
    await $.turn.start({ turnId: 'eq', text: '' } as never)
    await steps('eq', [0, 1])
    await end($, 'eq', { usage: c(4, 221, 62785, 7727) })
    // Case 7, turn 3: turn.complete holds the step after the compaction only.
    results['cmp//0'] = { usage: c(2, 82, 34601, 270) }
    results['cmp//1'] = { usage: c(2, 139, 28184, 7457) }
    await $.turn.start({ turnId: 'cmp', text: '' } as never)
    await steps('cmp', [0, 1])
    await end($, 'cmp', { usage: c(2, 139, 28184, 7457) })
    // A gap and a repeated index: turn.complete's counts, no sums.
    for (const [id, idx] of [['gap', [0, 2]], ['rep', [0, 0]]] as const) {
      results[id + '//0'] = results[id + '//2'] = { usage: c(2, 82, 34601, 270) }
      await $.turn.start({ turnId: id, text: '' } as never)
      await steps(id, [...idx])
      await end($, id, { usage: c(2, 82, 34601, 270) })
    }
    // The advisor in a main turn and in a subagent's turn (case 4).
    results['adv//0'] = { usage: c(3, 120, 30000, 500), serverToolUses: advisor }
    results['sub/a1/0'] = { usage: c(5, 40, 1000, 20, 'claude-sonnet-5-5'), serverToolUses: advisor }
    await $.turn.start({ turnId: 'adv', text: '' } as never)
    await steps('adv', [0])
    await end($, 'adv', { usage: c(3, 120, 30000, 500) })
    await $.turn.start({ turnId: 'sub', agentId: 'a1', text: '' } as never)
    await steps('sub', [0], 'a1')
    await end($, 'sub', { agentId: 'a1', usage: c(5, 40, 1000, 20, 'claude-sonnet-5-5') })
    // A missed start: its steps and end have no open turn, so no session.
    await steps('missed', [0, 1])
    await end($, 'missed')
    const items = st.runs.map(r => r.doc.item ?? r.doc)
    expect(items.map(i => [i.turnId ?? i.loss, i.models, i.partial])).toEqual([
      ['eq', [c(4, 221, 62785, 7727)], undefined],
      ['cmp', [c(4, 221, 62785, 7727)], undefined],
      ['gap', undefined, undefined],
      ['rep', undefined, undefined],
      ['adv', [c(3, 120, 30000, 500)], 'nested_calls'],
      ['sub', [c(5, 40, 1000, 20, 'claude-sonnet-5-5')], 'nested_calls'],
      ['any', undefined, undefined],
    ])
    expect(items[1].usage).toEqual(c(2, 139, 28184, 7457)) // turn.complete goes as it came; the decoder chooses
    expect(items.slice(0, 6).every(i => i.capture === 'checked')).toBe(true) // this Mod checked its steps
    expect(JSON.stringify(items).includes('srvtoolu')).toBe(false)
    await finish(started)
  })

  test('a turn pushed out of the newest 256 keeps its session and is handed over without sums', SESSION, async ($, on) => {
    const { clock, st, finish } = session(on)
    const started = begin($)
    await clock.settle()
    for (let i = 0; i < 257; i++) await $.turn.start({ turnId: 'open-' + i, agentId: 'a-' + i, text: '' } as never)
    await end($, 'open-0', { agentId: 'a-0' })
    expect(st.runs.map(r => [r.doc.session, r.doc.item.turnId, r.doc.item.models])).toEqual([['s1', 'open-0', undefined]])
    await finish(started)
  })

  test('an executor session hands over nothing', SESSION, async ($, on) => {
    const { clock, st } = session(on, undefined, (e: any) => ({ value: e.name === 'CUEJACK_ROLE' ? 'executor' : undefined }))
    const started = begin($)
    await clock.settle()
    expect(await turn($, 'x1')).toEqual({ text: 'unchanged' })
    await clock.advance(10_000)
    await clock.settle()
    expect(st.runs.length).toBe(0)
    await started
  })
})
