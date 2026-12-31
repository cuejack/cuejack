// The Cuejack view: the band above the prompt and the /cuejack-ui pane
// (docs/modules/claude-code-view.md). Run by `make check` with `claude
// plugin test`; the daemon is a mocked $.http.fetch, the clock a mock.
import { describe, expect, mock, test } from 'claude-code/testing'
import {
  KEEP_ITEMS, STALE, agentsOf, cardOf, catalogOf, countsOf, effortOf, feedOf, fold, heed, identityGate, markOf, modelOf, placeOf, placeToAct, readOf, rowOf, safe, shape, shortModel, tasksOf, toasts,
} from '../hooks/view.js'
import { PALETTE, cellsOf, first, fit, last, linesOf } from '../hooks/look.jsx'
import { ASK } from '../hooks/ask.js'
import { pane as paneTree } from '../hooks/draw.jsx'
import { MARKS } from '../hooks/marks.js'
import { CODEX_SNAPSHOT, CODEX_DELTA } from './fixtures/codex-watch.js'

const PROVIDERS = {
  providers: [
    { name: 'claude', adapter: { defaultModel: 'default', models: [
      { id: 'default', name: 'Default (recommended)', description: 'Opus' }, { id: 'opus', name: 'Opus 5.5' }, { id: 'sonnet', name: 'Sonnet 5.5' },
    ] } },
    { name: 'codex', adapter: { defaultModel: 'gpt-6.1-sol', models: [{ id: 'gpt-6.1-sol', name: '6.1 Sol' }] } },
  ],
}
const CATALOG = catalogOf(PROVIDERS)

// asking is the open request a listed task is shown by, and whom it waits for.
const asking = (kind: string, id: string, wait = 'caller', more = 0) => ({ wait, request: { kind, id, createdAt: '2026-10-10T09:00:00Z' }, ...(more ? { requestsMore: more } : {}) })
const task = (id: string, ctx: string, state: string, more: Record<string, unknown> = {}) => ({
  taskId: id, contextId: ctx, state, title: 'Title of ' + id, brief: 'brief', profile: 'claude-impl', provider: 'claude',
  createdAt: '2026-10-10T09:5' + id.slice(-1) + ':00Z', workspace: { name: 'ws-' + ctx },
  options: { context: { resolved: { model: 'opus', effort: 'medium' } } }, ...more,
})

// Each state with what its row says: who it waits for (task.wait), its verdict,
// its card, its word and where it counts.
const STATES = [
  ['submitted', '', {}, 'queued', 'queued', 'queued'],
  ['working', '', {}, 'working', 'working', 'working'],
  ['input-required', 'approval', { wait: 'owner' }, 'approval', 'Approval', 'needs'],
  ['input-required', 'approval', { wait: 'caller' }, 'ask', 'Approval', 'waiting'],
  ['input-required', 'approval', { wait: 'unknown' }, 'ask', 'Approval', 'waiting'],
  ['input-required', 'approval', {}, 'ask', 'Approval', 'waiting'], // another machine's: no wait
  ['input-required', 'question', { wait: 'owner' }, 'question', 'Question', 'needs'],
  ['input-required', 'question', { wait: 'caller' }, 'query', 'Question', 'waiting'],
  ['input-required', 'owner-resolution', { wait: 'owner' }, 'uncertain', 'Uncertain', 'needs'],
  ['input-required', 'no-report', {}, 'idle', 'no report', 'waiting'],
  ['completed', '', {}, 'ok', '', 'done'],
  ['completed', '', { report: { verdict: 'GO' } }, 'go', 'GO', 'done'],
  ['completed', '', { report: { verdict: 'NOGO' } }, 'nogo', 'NOGO', 'done'],
  ['completed', '', { report: { verdict: 'MAYBE' } }, 'unreadable', 'MAYBE', 'done'],
  // A question that outlives its task still needs its owner.
  ['completed', '', { ...asking('question', 'q1', 'owner') }, 'question', 'Question', 'needs'],
  ['completed', '', { ...asking('question', 'q1') }, 'query', 'Question', 'waiting'],
  ['failed', '', {}, 'fail', 'failed', 'done'],
  ['canceled', '', {}, 'canceled', 'canceled', 'done'],
  ['rejected', '', {}, 'fail', 'rejected', 'done'],
] as const
const DARK = PALETTE.dark

describe('view logic', () => {
  test('every state has its card, word and place; gold only for wait owner in a read that answered', () => {
    for (const [state, reason, more, face, word, group] of STATES) {
      const row = rowOf(task('t1', 'c1', state, { reason, ...more }), CATALOG)
      const card = cardOf(row)
      expect([state, reason, card.face, card.word, card.group]).toEqual([state, reason, face, word, group])
      expect(card.needs).toBe((more as any).wait === 'owner')
      expect(card.tone === 'needs').toBe(card.needs)
      const stale = cardOf(row, false)
      expect([stale.needs, stale.tone === 'needs', stale.group === 'needs']).toEqual([false, false, false])
      expect(row.state).toBe(state)
    }
  })

  // Any split of a list keeps the selected row, leaves no agent out of reach,
  // and takes no more rows than it has, once each list has its two.
  test('the owner is sent to a place that can act, or to none in particular', () => {
    const where = (kind: string, more = {}) => placeToAct({ request: { kind }, ...more } as any)
    const at = (list: string) => 'Open it in the Cuejack menu bar, or run cuejack ' + list + ' list.'
    expect([where('approval'), where('question'), where('uncertain'), where('new')]).toEqual([at('approval'), at('question'), at('task'), 'Open Cuejack to see it.'])
    expect([where('approval', { remote: true, machine: 'mbp' }), where('new', { remote: true })]).toEqual(['On mbp: ' + at('approval'), 'On another machine: Open Cuejack to see it.'])
  })

  test('a paged part comes back into range, and what follows counts only rows not drawn', () => {
    const at = (total: number, room: number, live: number, sel = 0, low = false) => placeOf({ room, live: total, needs: 0, done: 0, tasks: 1, sel: { live: sel, done: -1, task: -1 }, from: { live, done: 0, task: 0 }, low, most: 40 }).live
    expect(at(14, 5, 2, 0, true).places).toContain(0)
    expect(at(14, 40, 2).places).toEqual(Array.from({ length: 14 }, (_, i) => i)) // it grew: all are there
    expect(at(3, 5, 9).places).toEqual([0, 1, 2]) // the list shrank
    for (let from = 0; from < 14; from++) for (const sel of [0, 7, 13]) for (const room of [3, 5, 9, 13]) {
      const p = at(14, room, from, sel)
      expect([from, sel, room, p.places.includes(sel), p.places.length + Number(p.more) <= room]).toEqual([from, sel, room, true, true])
      expect([from, sel, room, p.rest]).toEqual([from, sel, room, Array.from({ length: 14 - p.end }, (_, i) => p.end + i).filter(i => !p.places.includes(i)).length])
    }
  })

  test('one budget places the selected agent first, then the owner\'s, then the rest', { timeoutMs: 30_000 }, () => {
    const none = { live: 0, done: 0, task: 0 }
    for (const low of [true, false]) for (const room of [6, 8, 12, 20, 40]) for (const [live, needs, done] of [[30, 30, 30], [30, 1, 30], [4, 0, 14], [0, 0, 14], [1, 1, 0], [6, 2, 2]]) {
      for (const sel of [{ live: -1, done: -1, task: -1 }, { live: live - 1, done: -1, task: 1 }, { live: -1, done: done - 1, task: -1 }]) {
        const at = (from: any) => placeOf({ room, live, needs, done, tasks: sel.task >= 0 ? 2 : 1, sel, from, low, most: 6 })
        const p = at(none)
        const label = JSON.stringify({ low, room, live, needs, done, sel })
        expect([label, sel.live < 0 || p.live.places.includes(sel.live), sel.done < 0 || p.done.places.includes(sel.done)]).toEqual([label, true, true])
        expect([label, p.used <= Math.max(room, (live ? 4 : 0) + (done ? 3 : 0) + (sel.task >= 0 ? 2 : 0))]).toEqual([label, true])
        // An ended list has four at most, a low pane's one and the selected.
        expect([label, p.done.places.length <= (low ? 1 + Number(sel.done > 0) : 4)]).toEqual([label, true])
        const seen = { live: new Set<number>(), done: new Set<number>() }
        for (const which of ['live', 'done'] as const) {
          let from: any = none
          for (let i = 0; i < 40; i++) {
            const q = at(from)
            q[which].places.forEach(x => seen[which].add(x))
            if (!q[which].next) break
            from = { ...from, [which]: q[which].next }
          }
        }
        expect([label, seen.live.size, seen.done.size]).toEqual([label, live, done])
      }
    }
    // The owner's come before the ended ones when room is short.
    expect(placeOf({ room: 9, live: 5, needs: 5, done: 4, tasks: 1, sel: { live: 0, done: -1, task: -1 }, from: none, low: false, most: 6 }).live.places).toEqual([0, 1, 2, 3, 4])
  })

  test('texts are cut by whole characters and counted by wrapped rows', () => {
    const lone = /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/
    for (let n = 1; n < 12; n++) for (const cut of [first('a中😀b😀c', n), last('a中😀b😀c', n), fit('a中😀b😀c', n)]) expect([n, lone.test(cut)]).toEqual([n, false])
    expect(rowOf(task('t1', 'c1', 'working', { title: 'x'.repeat(198) + '😀 and more text' }), CATALOG).title).toBe('x'.repeat(198) + '😀…')
    expect(linesOf('', 10)).toBe(1)
    expect(linesOf('one two three', 7)).toBe(2)
    expect(linesOf('one two three', 5)).toBe(3)
    expect(linesOf('abcdefghij\nb', 4)).toBe(4)
    expect(linesOf('重构结账页面', 6)).toBe(2)
  })

  test('the marks of a tile can be read on it, in both palettes', () => {
    const light = (hex: string) => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255).map(v => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)).reduce((n, v, i) => n + v * [0.2126, 0.7152, 0.0722][i]!, 0)
    for (const c of [PALETTE.dark, PALETTE.light]) {
      const [a, b] = [light(c.onRule), light(c.rule)].sort((x, y) => y - x) as [number, number]
      expect((a + 0.05) / (b + 0.05) >= 4.5).toBe(true)
    }
  })

  test('counts are agents by place; a list that goes on counts "at least"', () => {
    const rows = [task('t1', 'c1', 'working'), task('t2', 'c2', 'working'), task('t3', 'c3', 'completed'), task('t4', 'c4', 'input-required', { reason: 'approval', wait: 'owner' })].map(t => rowOf(t, CATALOG))
    expect(countsOf(agentsOf(rows), false)).toEqual({ needs: '1', waiting: '', working: '2', queued: '', done: '1' })
    expect(countsOf(agentsOf(rows), true)).toEqual({ needs: '1+', waiting: '', working: '2+', queued: '', done: '1+' })
  })

  test('the model is the one the turn ran with, then the catalog, then the id', () => {
    // An old turn keeps the name its session gave the alias then.
    const ran = task('t1', 'c1', 'working', { options: { ran: { effective: { model: 'opus', effort: 'high' }, modelName: 'Opus 4.1' }, context: { resolved: { model: 'opus' } } } })
    expect([modelOf(ran, CATALOG), effortOf(ran)]).toEqual(['opus-4.1', 'high'])
    // A task that has not run: the catalog's name now.
    expect([modelOf(task('t2', 'c1', 'submitted'), CATALOG), effortOf(task('t2', 'c1', 'submitted'))]).toEqual(['opus-5.5', 'medium'])
    // A versioned id is itself.
    const codex = task('t3', 'c2', 'working', { provider: 'codex', options: { context: { effective: { model: 'gpt-6.1-sol', effort: 'high' } } } })
    expect([modelOf(codex, CATALOG), effortOf(codex)]).toEqual(['gpt-6.1-sol', 'high'])
    // The default alias is resolved through its description; a default effort is left out.
    const def = task('t4', 'c3', 'working', { options: { context: { effective: { model: 'default', effort: 'default' } } } })
    expect(modelOf(def, CATALOG)).toBe('opus-5.5')
    expect(effortOf(def)).toBe('')
    // Nothing known: the id.
    expect(modelOf(task('t5', 'c4', 'working', { provider: 'other', options: { context: { resolved: { model: 'mystery' } } } }), CATALOG)).toBe('mystery')
  })

  test('who does a task: the nickname, a swarm\'s finalizer, a peer, else the profile or harness; and where', () => {
    const who = (more: Record<string, unknown>) => rowOf({ ...task('t1', 'c1', 'working'), ...more }, CATALOG).who
    expect(who({ executor: 'Rigel', assignee: 'x' })).toBe('Rigel')
    expect(who({ members: [{ name: 'a' }, { name: 'modeler', finalizer: true }] })).toBe('modeler')
    expect(who({ assignee: 'codex-cli-1' })).toBe('codex-cli-1')
    expect(who({})).toBe('claude-impl')
    expect(who({ profile: '' })).toBe('Claude Code')
    expect(who({ profile: '', provider: '' })).toBe('agent')
    expect(rowOf(task('t1', 'c1', 'working', { machine: 'mbp' }), CATALOG).machine).toBe('mbp')
    // A workspace that only repeats the title is not shown.
    expect(rowOf(task('t1', 'c1', 'working', { workspace: { title: 'Title of t1' } }), CATALOG).workspace).toBe('')
    expect(rowOf(task('t1', 'c1', 'working'), CATALOG).workspace).toBe('ws-c1')
  })

  test('an age counts from the report, the start of a wait, or the creation', () => {
    const at = { createdAt: '2026-10-10T09:00:00Z', updatedAt: '2026-10-10T09:20:00Z' }
    const since = (state: string, more = {}) => rowOf(task('t1', 'c1', state, { ...at, ...more }), CATALOG).since
    expect(since('working')).toBe(at.createdAt)
    expect(since('submitted')).toBe(at.createdAt)
    expect(since('input-required')).toBe(at.updatedAt)
    expect(since('canceled')).toBe(at.updatedAt)
    expect(since('completed', { report: { createdAt: '2026-10-10T09:15:00Z' } })).toBe('2026-10-10T09:15:00Z')
  })

  test('a text is fitted by its cells, wide characters counted as two', () => {
    expect(fit('checkout', 8)).toBe('checkout')
    expect(fit('checkout', 6)).toBe('check…')
    for (const n of [1, 2, 5, 8, 11]) expect(cellsOf(fit('重构结账页面 mix 的购物车', n)) <= n).toBe(true)
    expect(fit('重构结账', 0)).toBe('')
  })

  test('agents are counted per context, the one waiting for the owner first', () => {
    const rows = [task('t1', 'c1', 'working'), task('t2', 'c1', 'input-required'), task('t3', 'c2', 'completed'), task('t4', 'c3', 'working'),
      task('t5', 'c5', 'input-required', { reason: 'question', wait: 'owner', createdAt: '2026-10-01T00:00:00Z' })]
      .map(t => rowOf(t, CATALOG))
    const agents = agentsOf(rows)
    expect(agents.map(a => a.contextId)).toEqual(['c5', 'c1', 'c3', 'c2'])
    expect(agents[1]?.id).toBe('t2')
  })

  test('settings have short model names; an agent\'s tasks are its own, the newest first', () => {
    expect(rowOf(task('t1', 'c1', 'working'), CATALOG).model).toBe('opus 5.5')
    expect(rowOf(task('t1', 'c1', 'working', { title: '', brief: '\nFirst line\nMore text' }), CATALOG).title).toBe('First line More text')
    for (const [model, expected] of [['gpt-6.1-sol', 'sol 6.1'], ['claude-opus-5-5', 'opus 5.5'],
      ['claude-sonnet-4-6-20261001', 'sonnet 4.6'], ['gpt-custom', 'custom'], ['', '']]) {
      expect(shortModel(model)).toBe(expected)
    }
    const rows = [task('t1', 'c1', 'working'), task('t2', 'c1', 'completed'), task('t3', 'c2', 'completed')].map(t => rowOf(t, CATALOG))
    expect(tasksOf(rows, 'c1').map(t => t.id)).toEqual(['t2', 't1'])
  })

  test('newest first compares times, not text: .720248Z is after .72Z', () => {
    const rows = [task('t1', 'c1', 'working', { createdAt: '2026-10-22T10:00:37.72Z' }),
      task('t2', 'c1', 'working', { createdAt: '2026-10-22T10:00:37.720248Z' })].map(t => rowOf(t, CATALOG))
    expect(tasksOf(rows, 'c1').map(t => t.id)).toEqual(['t2', 't1'])
    expect(agentsOf(rows)[0]?.id).toBe('t2')
  })

  test('each context uses its most urgent task, then its newest task at that rank', () => {
    const states = ['input-required', 'working', 'submitted', 'completed', 'failed', 'canceled']
    const rows = states.map((state, i) => rowOf(task('t' + i, 'c1', state, {
      createdAt: '2026-10-11T00:0' + i + ':00Z', workspace: undefined,
    }), CATALOG))
    for (let i = 0; i < rows.length; i++) {
      for (const order of [rows.slice(i), rows.slice(i).reverse()]) {
        const agents = agentsOf(order)
        expect(agents.length).toBe(1)
        expect(agents[0]).toEqual(rows[i]) // also carries this task's label and model
      }
    }
    const newer = rowOf(task('t9', 'c1', 'working', { createdAt: '2026-10-11T00:09:00Z' }), CATALOG)
    expect(agentsOf([rows[1], newer])[0]?.id).toBe('t9')
    expect(agentsOf([newer, rows[1]])[0]?.id).toBe('t9')
  })

  test('toasts name who, what became of it and the task, never at the first read', () => {
    const rows = [rowOf(task('t1', 'c1', 'completed', { executor: 'Rigel' }), CATALOG), rowOf(task('t2', 'c2', 'input-required', { reason: 'approval', wait: 'owner' }), CATALOG),
      rowOf(task('t3', 'c3', 'working'), CATALOG), rowOf(task('t4', 'c4', 'completed', { report: { verdict: 'NOGO' } }), CATALOG)]
    expect(toasts(null, rows)).toEqual([])
    expect(toasts({ t1: 'working', t2: 'working', t3: 'submitted', t4: 'working' }, rows)).toEqual([
      'Cuejack: Rigel · done · Title of t1', 'Cuejack: claude-impl · Approval · Title of t2', 'Cuejack: claude-impl · NOGO · Title of t4'])
  })

  test('the transcript keeps the last three of a run of tool calls, the newest thought and plan, bounded', () => {
    let items: any[] = []
    items = fold(items, { kind: 'message', text: 'Reading ' })
    items = fold(items, { kind: 'message', text: '**AGENTS.md**', cont: true })
    items = fold(items, { kind: 'thought', text: 'first thought' })
    items = fold(items, { kind: 'plan', plan: [{ content: 'old plan', status: 'pending' }] })
    for (let i = 0; i < 5; i++) items = fold(items, { kind: 'tool', tool: { id: 'c' + i, title: 'tool ' + i, status: 'pending' } })
    items = fold(items, { kind: 'tool', tool: { id: 'c4', status: 'completed' } })
    items = fold(items, { kind: 'thought', text: 'second thought' })
    items = fold(items, { kind: 'plan', plan: [{ content: 'new plan', status: 'in_progress' }] })
    items = fold(items, { kind: 'message', text: 'evil \u001b[2Jtext\u0007' })
    const blocks = shape(items) as any[]
    expect(blocks[0]).toEqual({ kind: 'message', text: 'Reading **AGENTS.md**' })
    const tools = blocks.find(b => b.kind === 'tools')
    expect(tools.hidden).toBe(2)
    expect(tools.shown.map((t: any) => t.title)).toEqual(['tool 2', 'tool 3', 'tool 4'])
    expect(tools.shown[2].status).toBe('completed')
    expect(blocks.filter(b => b.kind === 'thought').map(b => b.text)).toEqual(['second thought'])
    expect(blocks.filter(b => b.kind === 'plan').map(b => b.items[0].content)).toEqual(['new plan'])
    expect(blocks[blocks.length - 1].text).toBe('evil text')
    expect(safe('a\u001b[31mb\tc\n')).toBe('ab\tc\n')
    let many: any[] = []
    for (let i = 0; i < KEEP_ITEMS + 50; i++) many = fold(many, { kind: 'note', text: 'n' + i })
    expect(many.length).toBe(KEEP_ITEMS)
    expect(fold([], { kind: 'message', text: 'x'.repeat(10_000) })[0].text.length).toBe(4000)
    expect(feedOf(many, { snapshot: { lines: [{ entry: { kind: 'note', text: 'fresh' } }] }, lines: [] }).length).toBe(1)
  })

  test('Codex watch snapshots and overflow resets replace old items; deltas continue messages', () => {
    const initial = feedOf([{ kind: 'message', text: 'old task' }], CODEX_SNAPSHOT)
    const blocks = shape(initial)
    const tools = blocks.find(b => b.kind === 'tools')
    expect(tools.shown.length).toBe(1)
    expect(tools.shown[0].status).toBe('completed')
    expect(blocks.find(b => b.kind === 'thought').text).toBe('Compare working and queued tasks')
    expect(feedOf(initial, CODEX_DELTA).slice(-1)[0].text).toBe('Inspecting **agent state**. Found the request limit.')
    const reset = feedOf(initial, { reset: true, snapshot: { lines: [{ entry: { kind: 'message', text: 'fresh after overflow' } }] }, lines: [] })
    expect(reset).toEqual([{ kind: 'message', text: 'fresh after overflow' }])
    const cut = feedOf(initial, { snapshot: { lines: [{ entry: { kind: 'activity_deleted', text: 'Earlier activity of this closed work was deleted on 2026-11-14.' } },
      { entry: { kind: 'message', text: 'kept' } }] }, lines: [] })
    expect(shape(cut)).toEqual([{ kind: 'deleted', text: 'Earlier activity of this closed work was deleted on 2026-11-14.' }, { kind: 'message', text: 'kept' }])
  })

  test('what a request asks is whole, of the id asked for, and newer than the list', () => {
    const read = (kind: string, a: any) => readOf({ kind, id: 'r1' }, a) as any
    expect(read('approval', { approvalId: 'r1', state: 'pending', toolCall: { title: 'Run it?', detail: 'go test\n./...' }, options: [{ optionId: 'a' }] })).toEqual({ id: 'r1', text: 'Run it?', detail: 'go test\n./...', mode: '', escalated: false, settled: false })
    const long = 'x'.repeat(5000)
    expect(read('question', { questionId: 'r1', state: 'pending', mode: 'form', message: long + '\u001b[31m', url: 'https://e.com', fields: [{ name: 'rule', title: 'Rule', choices: [{ value: 'a', title: 'A' }, { value: 'b' }] }, { name: 'why' }] })).toEqual({
      id: 'r1', text: long, detail: 'https://e.com\n· Rule: A, b\n· why', mode: 'form', escalated: false, settled: false })
    expect(read('approval', { approvalId: 'other', state: 'pending' }).error).toBeDefined()
    const row = rowOf(task('t1', 'c1', 'input-required', { reason: 'approval', ...asking('approval', 'r1') }), CATALOG)
    const after = (of: any, more: any) => heed(of, read('approval', { approvalId: 'r1', state: 'pending', ...more })) as any
    expect([after(row, {}).wait, after(row, { escalated: true }).wait, after(row, { decision: 'allow' }).wait, after(row, { state: 'resolved', escalated: true }).wait]).toEqual(['caller', 'owner', 'settled', 'settled'])
    // A settled sole request does not wait: its executor goes on, or its task
    // is there for the report alone, and signed not at all.
    const settled = (state: string, more: any = {}) => after(rowOf(task('t1', 'c1', state, { reason: 'approval', ...asking('approval', 'r1', 'owner'), ...more }), CATALOG), { decision: 'allow' })
    const place = (of: any) => [cardOf(of).group, cardOf(of).word]
    expect(place(settled('input-required'))).toEqual(['working', 'settled'])
    expect(place(settled('input-required', { requestsMore: 1 }))).toEqual(['waiting', 'Approval'])
    expect(place(settled('completed', { report: { verdict: 'GO', createdAt: '2026-10-10T09:15:00Z' } }))).toEqual(['done', 'GO'])
    expect(settled('completed', { report: { createdAt: '2026-10-10T09:15:00Z' } }).since).toBe('2026-10-10T09:15:00Z')
    expect(settled('completed', { report: { acceptedAt: 'now' } })).toBe(null)
    expect(heed(row, { id: 'r2', escalated: true } as any)).toBe(row)
    expect(heed(row, { id: 'r1', error: 'x' } as any)).toBe(row)
  })
})

// View is what a test's daemon and engine hold: the tasks (per originator
// when tasksFor is given), what a request asks by its id, the session id,
// whether the pane is open, and a gate that holds task-list reads.
type View = { tasks: any[], sid?: string, paneOpen?: boolean, theme?: string, hideTheme?: boolean, failTheme?: boolean,
  // now is the clock's start.
  now?: number, late?: Promise<void> | null,
  placed?: { isPlaced: false, reason: string },
  // pictures: the terminal takes a blit of an Image; more: the list goes on.
  pictures?: boolean, more?: boolean, remoteMore?: boolean,
  // asks answers a request's read by its id; an Error fails it.
  asks?: Record<string, any>,
  tasksFor?: (originator: string) => any[], hold?: Promise<void> | null,
  // holdProviders holds provider reads, failTasks fails task-list reads,
  // holdPost holds the pane's task messages once they reached the daemon
  // (posted() is called).
  holdProviders?: Promise<void> | null, failTasks?: (originator: string) => boolean,
  holdPost?: Promise<void> | null, posted?: () => void, watchSnapshot?: any, watchDelta?: any,
  watchFor?: (taskId: string) => any,
  // failWatch fails a task's watch reads (HTTP 500), a long poll at its end.
  failWatch?: (taskId: string) => boolean }

// daemon mocks the agent socket for the view: the task list, providers, a
// watch that snapshots once and then long-polls for its wait, approvals,
// questions and the posts the pane makes. The agent socket cannot accept a
// URL question. It counts watch reads in flight. The notice poll and
// registration answer as an idle daemon would.
function daemon(on: any, clock: any, state: View) {
  const posts: { path: string, body: any }[] = []
  const gets: string[] = []
  const watch = { inFlight: 0, most: 0 }
  const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })
  on('http.fetch', async ($: any, e: any) => {
    const url = String(e.url).replace('http://cuejack', '')
    const path = url.replace(/\?.*$/, '')
    if (e.init?.method === 'POST') {
      if (path === '/v1/waiters') return reply(200, { live: true })
      if (path === '/v1/waiters/poll') {
        await clock.sleep(20_000)
        return reply(200, { notices: [] })
      }
      const body = JSON.parse(e.init.body)
      posts.push({ path, body })
      if (state.holdPost && path.endsWith('/message')) {
        state.posted?.()
        await state.holdPost
      }
      return reply(200, {})
    }
    gets.push(url)
    if (path === '/v1/providers') {
      if (state.holdProviders) await state.holdProviders
      return reply(200, PROVIDERS)
    }
    if (path === '/v1/tasks') {
      const who = decodeURIComponent(url.replace(/^.*originator=/, '').replace(/&.*$/, ''))
      const tasks = state.tasksFor ? state.tasksFor(who) : state.tasks
      if (state.hold) await state.hold
      if (state.failTasks?.(who)) return reply(500, { error: { code: 'internal', message: 'down' } })
      return reply(200, { tasks: tasks.filter(t => !t.report?.acceptedAt || t.request || t.wait), ...(state.more ? { nextCursor: 't1' } : {}), ...(state.remoteMore ? { remoteMore: true } : {}) })
    }
    const asked = state.asks?.[path.split('/')[3]]
    if (asked instanceof Error) return reply(503, { error: { code: 'unavailable', message: asked.message } })
    if (asked) return reply(200, asked)
    if (/^\/v1\/(approvals|questions)\//.test(path)) return reply(404, {})
    if (path === '/v1/watch') {
      // Match service.Watch's validation, even on the first snapshot read.
      const query = new URLSearchParams(url.split('?')[1])
      const limit = Number(query.get('limit') ?? 0)
      if (limit < 0 || limit > 100) return reply(400, { error: { code: 'invalid_argument', message: 'limit must be between 1 and 100 lines' } })
      const failed = () => state.failWatch?.(query.get('task') ?? '')
      const failure = () => reply(500, { error: { code: 'internal', message: 'synthetic watch read failure' } })
      watch.inFlight++
      watch.most = Math.max(watch.most, watch.inFlight)
      try {
        if (url.includes('cursor=')) {
          await clock.sleep(1000 * Number(url.replace(/^.*wait=(\d+)s.*$/, '$1')))
          if (failed()) return failure()
          return reply(200, state.watchDelta ?? { cursor: 'w2', lines: [] })
        }
      } finally {
        if (url.includes('cursor=')) watch.inFlight--
      }
      watch.inFlight--
      if (failed()) return failure()
      if (state.watchFor) return reply(200, await state.watchFor(query.get('task') ?? ''))
      if (state.watchSnapshot) return reply(200, state.watchSnapshot)
      return reply(200, { cursor: 'w1', snapshot: { tasks: [], lines: [
        { entry: { kind: 'message', text: 'Reading **AGENTS.md** first.' } },
        ...[0, 1, 2, 3, 4].map(i => ({ entry: { kind: 'tool', tool: { id: 'c' + i, title: 'grep step ' + i, status: 'completed' } } })),
        { entry: { kind: 'thought', text: 'an old thought' } },
        { entry: { kind: 'thought', text: 'the newest thought' } },
        { entry: { kind: 'plan', plan: [{ content: 'remove internal/ui', status: 'in_progress' }] } },
      ] }, lines: [] })
    }
    return reply(404, {})
  })
  return { posts, gets, watch }
}

async function start($: any, on: any, state: View, env: Record<string, string> = {}) {
  mock.env(on, env)
  mock.store(on)
  // Holds back the answers of the clock reads made while state.late is set.
  const clockOn = (name: any, handler: any, ...rest: any[]) => on(name, name === 'clock.now' ? async (...a: any[]) => {
    const held = state.late
    const now = await handler(...a)
    if (held) await held
    return now
  } : handler, ...rest)
  const clock = mock.clock(clockOn as any, state.now ? { now: state.now } : undefined)
  const shown: string[] = []
  state.sid ??= 'sid'
  state.paneOpen ??= true
  on('session.id', () => ({ value: state.sid }))
  on('config.list', () => {
    if (state.failTheme) throw new Error('not exposed')
    return { value: state.hideTheme ? [] : [{ key: 'theme', value: state.theme ?? 'dark', kind: 'choice', label: 'Theme', provider: { plugin: 'engine', tier: 'core' }, isLocked: false }] }
  })
  on('config.set', ($: any, e: any) => {
    state.theme = e.value
    return { value: e.value }
  })
  on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
  on('ui.panes', () => ({ value: state.paneOpen ? [{ id: 'cuejack', title: 'Cuejack', isShown: true, isFocused: true }] : [] }))
  on('ui.close', () => {
    state.paneOpen = false
    return { value: undefined }
  })
  const opened: any[] = []
  on('ui.open', ($: any, e: any) => {
    opened.push(e)
    state.paneOpen = true
    return { value: state.placed ?? { isPlaced: true } }
  })
  on('session.messages', () => ({ value: [] }))
  on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
  on('command.register', () => ({ value: { command: 'cuejack-ui' } }))
  on('ui.toast', ($: any, e: any) => {
    shown.push(e.text)
    return { value: undefined }
  })
  const blits: any[] = []
  on('ui.blit', ($: any, e: any) => {
    blits.push(e)
    return { value: state.pictures ? {} : { deny: 'the Image draws its alt here' } }
  })
  // The engine's own drawing beneath the plugin: nothing of Cuejack's.
  on('ui.render', () => ({ type: 'Box', props: {}, children: [] }))
  const d = daemon(on, clock, state)
  await $.session.start({ cwd: '/tmp', surface: 'terminal', isInteractive: true })
  await clock.settle()
  return { clock, shown, opened, blits, ...d }
}

// Tests that mount drawings do real work per act (renders, the chain) on
// the mocked clock; under a loaded machine a suite took 23 s and one such
// test passed the kit's default 5 s, so they get the budget the usage
// tests have. Nothing in them waits on the wall clock.
const MOUNTS = { timeoutMs: 30_000 }

const BAND = { hasSurvey: false, isWorking: false, maxRows: 4, bodyColumns: 110, scroll: { offset: 0, bodyRows: 3 } } as any
const PANE = (placement: string, bodyRows = 30, bodyColumns = 70) => ({ title: 'Cuejack', isFocused: true, bodyColumns, placement, scroll: { offset: 0, bodyRows } } as any)
const SURFACES = ['terminal', 'desktop', 'vscode', 'mobile'] as const
const bandOf = ($: any, surface: string = 'terminal', props: any = {}) => $.ui.mount({ plugin: 'cuejack', surface, component: 'AbovePrompt', props: { ...BAND, ...props } })
const paneOf = ($: any, surface: string = 'terminal', bodyRows = 30, bodyColumns = 70) => $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE('inline', bodyRows, bodyColumns) })
// textOf is all a drawing says; keysOf its controls' keys that start so.
const textOf = (node: any): string => typeof node === 'string' ? node : Array.isArray(node) ? node.map(textOf).join('') : node ? textOf(node.children ?? node.props?.children ?? '') : ''
const keysOf = async (ui: any, start: string) => (await ui.findAll({ type: 'Button' })).map((b: any) => b.key).filter((k: string) => k?.startsWith(start))
// marked says that task id is the selected one: on its own row, or on its
// agent's when the agent has no other.
const marked = async (ui: any, id: string) => ((await ui.find({ key: 'task-' + id })) ?? (await ui.find({ key: 'row-' + id })))?.text.startsWith('▌') ?? false
const gold = (drawn: any) => /#e8c35a|#856000/.test(JSON.stringify(drawn))

const FOUR = () => [
  task('t1', 'c1', 'working', { options: { ran: { effective: { model: 'opus', effort: 'medium' }, modelName: 'Opus 5.5' }, context: { resolved: { model: 'opus', effort: 'medium' } } } }),
  task('t2', 'c1', 'input-required', { reason: 'approval', ...asking('approval', 'apr_1', 'owner'), executor: 'Lesath' }),
  task('t3', 'c2', 'working', { executor: 'Vega', provider: 'codex', profile: 'codex-review', options: { context: { effective: { model: 'gpt-6.1-sol', effort: 'high' } } } }),
  task('t4', 'c3', 'completed', { executor: 'Mirach' }),
  task('t5', 'c4', 'failed', { executor: 'Sargas' }),
]
const APPROVAL = { approvalId: 'apr_1', state: 'pending', toolCall: { title: 'Run command', detail: 'command: git push origin cuejack/fix-typo' } }

// expectMark checks the card mark; pictures says that the terminal paints them.
async function expectMark(ui: any, surface: string, name: string, pictures: boolean) {
  await ui.drawn() // The mounted tree is validated by the surface.
  const files = (await ui.findAll({ type: 'Image' })).filter((i: any) => i.props.source.file)
  if (surface !== 'terminal') {
    const svgs = await ui.findAll({ type: 'Svg' })
    expect(svgs.map((x: any) => [x.props.source === MARKS[name], x.props.width, x.props.height, x.props.alt])).toEqual([[true, 16, 16, '✱']])
    expect(files.length).toBe(0)
  } else if (pictures) {
    expect(files.length).toBe(1)
    expect(files[0].props.source.file).toMatch(new RegExp('^/.*/assets/' + name + '\\.png$'))
    expect([files[0].props.columns, files[0].props.rows, files[0].props.alt]).toEqual([2, 1, '✱'])
  } else {
    expect((await ui.find({ type: 'Text', text: '✱ ' })).props.color).toBe(DARK.brand)
    expect(files.length).toBe(0)
  }
}

describe('card marks', () => {
  for (const surface of SURFACES) {
    test('band and pane show each state and appearance on ' + surface, MOUNTS, async ($, on) => {
      const state: View = { tasks: [], theme: 'light', pictures: true }
      const { clock } = await start($, on, state)
      state.tasks = [task('t1', 'c1', 'submitted')]
      await clock.advance(20_000)
      const first = await bandOf($, surface)
      await clock.advance(20_000) // the terminal says that it paints pictures
      await first.unmount()
      for (const [raw, name] of [['submitted', 'mark'], ['working', 'mark'], ['input-required', 'mark-needs-you'], ['calm', 'mark']] as const) {
        // The owner's need wins even with another agent working; a request
        // that waits for the caller is no need.
        state.tasks = raw === 'input-required' || raw === 'calm'
          ? [task('t1', 'c1', 'input-required', { reason: 'question', wait: raw === 'calm' ? 'caller' : 'owner' }), task('t2', 'c1', 'working'), task('t3', 'c2', 'working')]
          : [task('t1', 'c1', raw)]
        await clock.advance(20_000)
        for (const theme of [raw === 'working' || raw === 'input-required' ? 'light' : 'dark'] as const) {
          state.theme = theme
          const expected = name + (theme === 'dark' ? '-dark' : '')
          const band = await bandOf($, surface)
          await expectMark(band, surface, expected, true)
          expect(await band.find({ type: 'Text', text: /Cuejack/ })).toBeDefined()
          await band.unmount()
          const pane = await paneOf($, surface, 14)
          await expectMark(pane, surface, expected, true)
          await pane.unmount()
        }
      }
    })
  }

  test('theme changes redraw mounted marks; hidden or unreadable themes default to dark', MOUNTS, async ($, on) => {
    const state: View = { tasks: [task('t1', 'c1', 'working')] }
    await start($, on, state)
    const band = await bandOf($, 'desktop')
    await expectMark(band, 'desktop', 'mark-dark', false)
    await $.config.set({ key: 'theme', value: 'light-ansi' })
    await expectMark(band, 'desktop', 'mark', false)
    await band.unmount()
    expect(markOf([], undefined)).toBe('mark-dark')
    for (const way of ['hideTheme', 'failTheme'] as const) {
      state[way] = true
      const unknown = await bandOf($, 'desktop')
      await expectMark(unknown, 'desktop', 'mark-dark', false)
      await unknown.unmount()
    }
  })
})

test('band and pane say one age of a request at every moment, moved by the reads of either', MOUNTS, async ($, on) => {
  const state: View = { tasks: [task('t1', 'c1', 'input-required', { reason: 'approval', ...asking('approval', 'apr_1', 'owner') })], asks: { apr_1: APPROVAL }, now: Date.parse('2026-10-10T09:00:01Z') }
  const { clock } = await start($, on, state)
  const band = await bandOf($)
  const pane = await paneOf($)
  const ageIn = async (ui: any, key: string) => /(\d+s)\s*$/.exec((await ui.find({ key })).text)?.[1]
  const seen = new Set<string>()
  for (let i = 0; i < 24; i++) {
    await clock.advance(1000)
    const said = await ageIn(band, 'open-t1')
    expect([i, await ageIn(pane, 'row-t1')]).toEqual([i, said])
    expect(await pane.find({ type: 'Text', text: new RegExp('needs you · ' + said + '$') })).toBeDefined()
    seen.add(String(said))
  }
  expect(seen.size > 3).toBe(true) // the transcript's reads move both
  await band.unmount()
  await pane.unmount()
})

test('a read whose time comes late moves no age back; a new session starts its own', MOUNTS, async ($, on) => {
  const state: View = { tasks: [task('t1', 'c1', 'input-required', { reason: 'approval', ...asking('approval', 'apr_1', 'owner') })], asks: { apr_1: APPROVAL }, now: Date.parse('2026-10-10T09:00:01Z') }
  const { clock } = await start($, on, state)
  const band = await bandOf($)
  const said = async () => Number(/(\d+)s\s*$/.exec((await band.find({ key: 'open-t1' })).text)?.[1])
  let release = () => {}
  state.late = new Promise<void>(resolve => { release = resolve })
  await clock.advance(5000) // the transcript's read takes its time, and waits
  state.late = null
  await clock.advance(16_000) // the list is read and written meanwhile
  const before = await said()
  expect(before >= 20).toBe(true)
  release()
  await clock.settle()
  expect(await said()).toBe(before)
  await clock.advance(6000)
  expect((await said()) > before).toBe(true)
  await band.unmount()
  // The kept time is the session's: the next one counts from its own reads.
  state.tasks = [task('t1', 'c1', 'working', { createdAt: '2026-10-10T09:00:20Z' })]
  await $.session.end({ sessionId: 'sid', reason: 'clear' } as never)
  state.sid = 'sid2'
  await clock.advance(21_000)
  const next = await bandOf($)
  expect((await next.find({ key: 'open-t1' })).text).toMatch(/\d+s\s*$/)
  await next.unmount()
})

describe('pictures', () => {
  test('tiles until the terminal says it paints; then pictures with keys of their own, in the same cells', MOUNTS, async ($, on) => {
    const state: View = { tasks: FOUR(), asks: { apr_1: APPROVAL }, pictures: true }
    const { clock, blits } = await start($, on, state)
    const band = await bandOf($)
    const pane = await paneOf($)
    const images = async (ui: any) => (await ui.findAll({ type: 'Image' })).map((i: any) => i.key)
    expect([await images(band), await images(pane)]).toEqual([[ASK], [ASK]])
    expect(JSON.stringify(await band.drawn())).toContain('backgroundColor')
    await clock.advance(20_000)
    expect(blits.length >= 1).toBe(true)
    expect(blits.every(b => b.key === ASK)).toBe(true)
    for (const [ui, want] of [[band, ['cuejack-mark', 'cards', 'card-t3', 'pile']], [pane, ['cards', 'pile', 'card']]] as const) {
      expect(await images(ui)).toEqual([...want])
      expect(JSON.stringify(await ui.drawn())).not.toContain('backgroundColor')
      for (const i of await (ui as any).findAll({ type: 'Image' })) expect(i.props.alt.length > 0).toBe(true)
    }
    await band.unmount()
    await pane.unmount()
  })

  test('a terminal that never says yes is asked by its first drawings only', MOUNTS, async ($, on) => {
    const { clock, blits } = await start($, on, { tasks: FOUR(), asks: { apr_1: APPROVAL } })
    const band = await bandOf($)
    for (let i = 0; i < 10; i++) await clock.advance(20_000)
    const asked = blits.length
    expect(asked > 0 && asked <= 30).toBe(true)
    for (let i = 0; i < 5; i++) await clock.advance(20_000)
    expect(blits.length).toBe(asked)
    expect(await band.find({ type: 'Image', key: 'cards' })).toBeUndefined()
    await band.unmount()
  })
})

describe('band', () => {
  test('names who needs the owner first, then at most three, and the pile to sign; a name opens the pane on it', MOUNTS, async ($, on) => {
    const { opened } = await start($, on, { tasks: FOUR(), asks: { apr_1: APPROVAL } })
    for (const surface of SURFACES) {
      const band = await bandOf($, surface)
      expect((await band.find({ key: 'needs' })).text).toMatch(/^Lesath  Approval  Title of t2  .*\[ Open \]/)
      expect((await band.find({ key: 'open-t3' })).text).toContain('Vega')
      expect((await band.find({ key: 'band-sign' })).text).toContain('2 to sign')
      // Not in the band: the count of all agents, the model, "working".
      expect(textOf(await band.drawn())).not.toMatch(/agents|sol|high|working/)
      await band.press({ key: 'open-t3' })
      const pane = await paneOf($, surface)
      expect(await marked(pane, 't3')).toBe(true)
      await pane.unmount()
      await band.press({ key: 'review' })
      await band.press({ key: 'band' })
      await band.unmount()
    }
    expect(opened.length).toBe(12)
    expect(opened[0].id).toBe('cuejack')
  })

  test('one row without the owner\'s need, or where the band has room for one', MOUNTS, async ($, on) => {
    const state: View = { tasks: FOUR(), asks: { apr_1: APPROVAL } }
    const { clock } = await start($, on, state)
    const low = await bandOf($, 'terminal', { maxRows: 1 })
    expect((await low.find({ key: 'band-row' })).props.height).toBe(1)
    expect((await low.find({ key: 'open-t2' })).text).toContain('Lesath Approval')
    expect(gold(await low.drawn())).toBe(true)
    await low.unmount()
    const band = await bandOf($)
    expect((await band.find({ key: 'band-row' })).props.height).toBe(2)
    state.tasks = FOUR().map((t: any) => ({ ...t, wait: t.wait && 'caller' }))
    await clock.advance(20_000)
    expect((await band.find({ key: 'band-row' })).props.height).toBe(1)
    expect((await band.find({ key: 'open-t2' })).text).toContain('Lesath Approval')
    expect(gold(await band.drawn())).toBe(false)
    await band.unmount()
  })

  test('a failed read says so and shows no gold and no number; the next good one brings them back', MOUNTS, async ($, on) => {
    let down = false
    const { clock } = await start($, on, { tasks: FOUR(), asks: { apr_1: APPROVAL }, failTasks: () => down })
    const band = await bandOf($)
    const pane = await paneOf($)
    expect([gold(await band.drawn()), gold(await pane.drawn())]).toEqual([true, true])
    down = true
    await clock.advance(20_000)
    expect(textOf(await band.drawn())).toContain('not read')
    expect(textOf(await pane.drawn())).toContain('The last read failed.')
    for (const ui of [band, pane]) {
      expect(gold(await ui.drawn())).toBe(false)
      expect(textOf(await ui.drawn())).not.toMatch(/\d+ (to sign|working|needs you)|To sign \d/)
      expect(textOf(await ui.drawn())).toContain('Lesath') // the last rows stay
    }
    down = false
    await clock.advance(120_000)
    expect([gold(await band.drawn()), gold(await pane.drawn())]).toEqual([true, true])
    expect(textOf(await pane.drawn())).toMatch(/1 needs you · 1 working/)
    await band.unmount()
    await pane.unmount()
  })

  // The kit does not lay out: this adds up the cells each part asks for.
  test('nothing is wider than the band, from 40 to 200 columns, with long and wide names', MOUNTS, async ($, on) => {
    const long = { title: '重构结账页面的购物车与支付流程，并补齐端到端测试', executor: 'Zubeneschamali', machine: 'macbook-pro' }
    const tasks = [task('t0', 'c0', 'input-required', { ...long, wait: 'owner', reason: 'approval' }), ...[1, 2, 3, 4, 5].map(i => task('t' + i, 'c' + i, i < 5 ? 'working' : 'completed', long))]
    await start($, on, { tasks })
    for (const columns of [35, 55, 74, 75, 95, 155, 195]) {
      const band = await bandOf($, 'terminal', { bodyColumns: columns })
      const left = (columns < 75 ? 3 : 12) + 5 // the mark, and the card on two rows
      const names = (await keysOf(band, 'open-')).slice(1)
      let agents = 1
      for (const key of names) agents += 3 + 1 + cellsOf((await band.find({ key })).text) + 2
      agents += cellsOf((await band.find({ key: 'more' }))?.text ?? '') + cellsOf((await band.find({ key: 'band-sign' })).text)
      const need = cellsOf((await band.find({ key: 'needs' })).text)
      expect([columns, names.length > 0, left + agents <= columns, left + need <= columns]).toEqual([columns, true, true, true])
      await band.unmount()
    }
  })

  test('draws nothing without open tasks', MOUNTS, async ($, on) => {
    await start($, on, { tasks: [] })
    const band = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'AbovePrompt', props: BAND })
    expect(await band.find({ type: 'Text', text: /Cuejack/ })).toBeUndefined()
    await band.unmount()
  })

  test('an executor session shows nothing and reads no task', MOUNTS, async ($, on) => {
    const { gets } = await start($, on, { tasks: FOUR() }, { CUEJACK_ROLE: 'executor' })
    const band = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'AbovePrompt', props: BAND })
    expect(await band.find({ type: 'Text', text: /Cuejack/ })).toBeUndefined()
    await band.unmount()
    const pane = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await pane.find({ type: 'Text', text: /Cuejack/ })).toBeUndefined()
    await pane.unmount()
    expect(gets.length).toBe(0)
  })

  test('a task-list read delayed across /clear never shows the ended session\'s agents in the new one', MOUNTS, async ($, on) => {
    // The old session sid has four agents, the replacement sid2 none.
    let release = () => {}
    const state: View = { tasks: [], tasksFor: who => (who === 'claude:sid' ? FOUR() : []), paneOpen: true }
    const { clock, gets } = await start($, on, state)
    const band = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'AbovePrompt', props: BAND })
    expect((await band.find({ key: 'needs' })).text).toContain('Lesath')
    await band.unmount()
    // The next read of sid's tasks is held by the daemon.
    state.hold = new Promise<void>(resolve => { release = resolve })
    await clock.advance(20_000)
    expect(gets.filter(g => g.startsWith('/v1/tasks')).length).toBe(2)
    // /clear: sid ends, sid2 replaces it, then the held read returns sid's rows.
    await $.session.end({ sessionId: 'sid', reason: 'clear' } as never)
    state.sid = 'sid2'
    const atEnd = gets.length
    state.hold = null
    release()
    await clock.advance(1000)
    for (const surface of ['terminal', 'desktop'] as const) {
      const after = await $.ui.mount({ plugin: 'cuejack', surface, component: 'AbovePrompt', props: BAND })
      expect(await after.find({ type: 'Text', text: /Cuejack/ })).toBeUndefined()
      await after.unmount()
    }
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await pane.find({ type: 'Text', text: /No open tasks/ })).toBeDefined()
    expect(await pane.find({ type: 'Markdown' })).toBeUndefined()
    await pane.unmount()
    // After the end nothing reads the ended originator's tasks or transcripts.
    const later = gets.slice(atEnd)
    expect(later.some(g => g.startsWith('/v1/tasks') && g.includes('originator=claude%3Asid2'))).toBe(true)
    expect(later.some(g => g.includes('originator=claude%3Asid&') || g.endsWith('originator=claude%3Asid'))).toBe(false)
  })

  test('a task that completes is toasted once', MOUNTS, async ($, on) => {
    const tasks = [task('t1', 'c1', 'working')]
    const { clock, shown } = await start($, on, { tasks })
    expect(shown).toEqual([])
    tasks[0] = task('t1', 'c1', 'completed')
    await clock.advance(20_000)
    expect(shown).toEqual(['Cuejack: claude-impl · done · Title of t1'])
    await clock.advance(20_000)
    expect(shown.length).toBe(1)
  })
})

describe('pane', () => {
  for (const surface of ['terminal', 'desktop', 'vscode', 'mobile'] as const) {
    for (const change of ['removed', 'signed'] as const) {
      test(surface + ': a selected task ' + change + ' keeps its agent and selects its surviving urgent task', MOUNTS, async ($, on) => {
        const state: View = { tasks: [task('t1', 'c1', 'working'), task('t2', 'c1', 'submitted'),
          task('t3', 'c2', 'input-required', { reason: 'no-report' })],
          watchFor: id => ({ cursor: 'w1', snapshot: { lines: [{ entry: { kind: 'message', text: 'Transcript ' + id } }] } }) }
        const { clock, gets } = await start($, on, state)
        const pane: any = await $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE('inline') })
        await pane.press({ key: 'row-t1' })
        await clock.advance(5000)
        expect(await pane.find({ type: 'Markdown', text: 'Transcript t1' })).toBeDefined()
        const at = gets.length
        state.tasks = [task('t2', 'c1', 'submitted'), task('t3', 'c2', 'input-required', { reason: 'no-report' }),
          ...(change === 'signed' ? [task('t1', 'c1', 'completed', { report: { acceptedAt: 'now' } })] : [])]
        await clock.advance(20_000)
        expect(await marked(pane, 't2')).toBe(true)
        expect(await pane.find({ type: 'Markdown', text: 'Transcript t2' })).toBeDefined()
        expect(gets.slice(at).some(g => g.startsWith('/v1/watch') && g.includes('task=t3'))).toBe(false)
        await pane.unmount()
      })
    }

    test(surface + ': an agent with no surviving open task leaves selection empty until the owner chooses another agent', MOUNTS, async ($, on) => {
      const state: View = { tasks: [task('t1', 'c1', 'working'), task('t3', 'c2', 'input-required', { reason: 'no-report' })],
        watchFor: id => ({ cursor: 'w1', snapshot: { lines: [{ entry: { kind: 'message', text: 'Transcript ' + id } }] } }) }
      const { clock, gets } = await start($, on, state)
      const pane: any = await $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE('inline') })
      await pane.press({ key: 'row-t1' })
      await clock.advance(5000)
      const at = gets.length
      state.tasks = [task('t3', 'c2', 'input-required', { reason: 'no-report' })]
      await clock.advance(40_000) // also the next poll must not choose a different agent
      expect(await pane.find({ key: 'detail' })).toBeUndefined()
      expect(await pane.find({ type: 'Markdown' })).toBeUndefined()
      expect(gets.slice(at).some(g => g.startsWith('/v1/watch') && g.includes('task=t3'))).toBe(false)
      await pane.press({ key: 'row-t3' })
      await clock.settle()
      expect(await marked(pane, 't3')).toBe(true)
      expect(await pane.find({ type: 'Markdown', text: 'Transcript t3' })).toBeDefined()
      await pane.unmount()
    })

    test(surface + ': the agent page follows the selected context after its rank changes', MOUNTS, async ($, on) => {
      const state: View = { tasks: [1, 2, 3, 4, 5, 6, 7].map(i => task('t' + i, 'c' + i, 'working')) }
      const { clock } = await start($, on, state)
      const pane: any = await $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE('inline', 14) })
      expect(await marked(pane, 't7')).toBe(true)
      state.tasks[6] = task('t7', 'c7', 'completed')
      await clock.advance(20_000)
      expect(await pane.find({ key: 'row-t7' })).toBeDefined()
      expect(await marked(pane, 't7')).toBe(true)
      await pane.unmount()
    })

    test(surface + ': reads and rank changes leave a paged list where it is, with the selected agent and task beside it', MOUNTS, async ($, on) => {
      const state: View = { tasks: [1, 2, 3, 4, 5, 6, 7].map(i => task('t' + i, 'c' + i, 'working')) }
      const { clock } = await start($, on, state)
      const pane: any = await paneOf($, surface, 14)
      const rows = async () => (await keysOf(pane, 'row-')).map((k: string) => k.slice(4))
      expect((await rows())[0]).toBe('t7') // the newest is selected and first
      await pane.press({ key: 'more-rows' })
      const paged = await rows()
      expect([paged.includes('t7'), paged.includes('t6')]).toEqual([true, false])
      await clock.advance(20_000)
      expect(await rows()).toEqual(paged)
      state.tasks[6] = task('t7', 'c7', 'completed') // it moves to the list to sign
      await clock.advance(20_000)
      expect([(await rows()).includes('t7'), await marked(pane, 't7')]).toEqual([true, true])
      // The tasks of one agent page alike.
      state.tasks = [1, 2, 3, 4, 5, 6, 7].map(i => task('t' + i, 'c7', 'working'))
      await clock.advance(20_000)
      await pane.press({ key: 'more-tasks' })
      state.tasks.push(task('t8', 'c7', 'submitted'))
      await clock.advance(20_000)
      const tasks = await keysOf(pane, 'task-')
      expect([tasks.includes('task-t7'), tasks.includes('task-t8'), await marked(pane, 't7')]).toEqual([true, false, true])
      await pane.unmount()
    })
  }

  test('one working agent has three open task sub-rows, matching band counts, and task selection changes the transcript', MOUNTS, async ($, on) => {
    const state: View = { tasks: [task('t1', 'c1', 'working'), task('t2', 'c1', 'completed'), task('t3', 'c1', 'completed'),
      task('t4', 'c1', 'completed', { report: { acceptedAt: '2026-10-11T00:00:00Z' } })],
      watchFor: id => ({ cursor: 'w1', snapshot: { lines: [{ entry: { kind: 'message', text: 'Transcript for ' + id } }] } }) }
    const { clock, gets, posts, watch } = await start($, on, state)
    const band = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'AbovePrompt', props: BAND })
    expect((await band.find({ key: 'agents' })).text).toContain('claude-impl')
    await band.unmount()
    for (const surface of ['terminal', 'desktop', 'vscode', 'mobile'] as const) {
      const pane: any = await $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE('inline') })
      const keys = (await pane.findAll({ type: 'Button' })).map((b: any) => b.key)
      expect(keys.filter((key: string) => key?.startsWith('row-'))).toEqual(['row-t1'])
      expect(keys.filter((key: string) => key?.startsWith('task-'))).toEqual(['task-t3', 'task-t2', 'task-t1'])
      expect(await pane.find({ type: 'Text', text: '1 working' })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: /opus 5\.5/ })).toBeDefined()
      expect(await marked(pane, 't1')).toBe(true)
      expect(await pane.find({ type: 'Markdown', text: 'Transcript for t1' })).toBeDefined()
      await pane.press({ key: 'task-t2' })
      expect(await pane.find({ type: 'Markdown', text: 'Transcript for t1' })).toBeUndefined()
      expect(await pane.find({ key: 'steer' })).toBeUndefined()
      await clock.advance(5000)
      // An ended task shows its report; its activity opens on a press.
      expect(await pane.find({ type: 'Markdown' })).toBeUndefined()
      expect(await pane.find({ key: 'report' })).toBeDefined()
      await pane.press({ key: 'activity' })
      expect(await pane.find({ type: 'Markdown', text: 'Transcript for t2' })).toBeDefined()
      expect(await pane.find({ key: 'report' })).toBeUndefined()
      await pane.press({ key: 'row-t1' }) // agent selection restores its most urgent task
      await clock.advance(5000)
      expect(await marked(pane, 't1')).toBe(true)
      if (surface !== 'mobile') await pane.input({ key: 'steer', text: 'Continue current work' })
      await pane.unmount()
    }
    expect(posts.filter(p => p.path.endsWith('/message')).map(p => p.path)).toEqual(Array(3).fill('/v1/tasks/t1/message'))
    expect(gets.filter(g => g.startsWith('/v1/watch')).every(g => Number(new URLSearchParams(g.split('?')[1]).get('limit')) <= 100)).toBe(true)
    expect(watch.most).toBe(1)
  })

  test('each agent and task page is bounded, and an older urgent task opens on its own page', MOUNTS, async ($, on) => {
    const tasks = [1, 2, 3, 4, 5, 6, 7].map(i => task('t' + i, 'c1', i === 1 ? 'input-required' : 'completed', { reason: i === 1 ? 'no-report' : '' }))
    await start($, on, { tasks })
    for (const surface of ['terminal', 'desktop', 'vscode', 'mobile'] as const) {
      const pane: any = await $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE('inline') })
      await pane.press({ key: 'row-t1' })
      expect(await pane.find({ type: 'Text', text: '1 waiting' })).toBeDefined()
      expect(await marked(pane, 't1')).toBe(true)
      const keys = async () => (await pane.findAll({ type: 'Button' })).map((b: any) => b.key).filter((k: string) => k?.startsWith('task-'))
      expect(await keys()).toEqual(['task-t7', 'task-t6', 'task-t5', 'task-t4', 'task-t3', 'task-t1'])
      await pane.press({ key: 'more-tasks' })
      expect(await keys()).toEqual(['task-t6', 'task-t5', 'task-t4', 'task-t3', 'task-t2', 'task-t1']) // a last part is full
      await pane.press({ key: 'more-tasks' }) // back to the first
      await pane.press({ key: 'task-t7' })
      expect(await marked(pane, 't7')).toBe(true)
      await pane.unmount()
    }
  })

  test('multiple pending and working tasks count once at the agent\'s most urgent state; the request follows the selected task', MOUNTS, async ($, on) => {
    const { clock } = await start($, on, { tasks: [
      task('t1', 'c1', 'input-required', { reason: 'question', ...asking('question', 'q1') }),
      task('t2', 'c1', 'input-required', { reason: 'approval', ...asking('approval', 'apr_1') }),
      task('t3', 'c1', 'working'), task('t4', 'c2', 'working'),
    ], asks: { apr_1: APPROVAL, q1: { questionId: 'q1', state: 'pending', message: 'Which path?' } } })
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('inline') })
    expect(await pane.find({ type: 'Text', text: '1 working' })).toBeDefined()
    expect(await pane.find({ type: 'Text', text: '1 waiting' })).toBeDefined()
    expect(await marked(pane, 't2')).toBe(true)
    const shown = async () => (await pane.find({ key: 'asked' }))?.text
    expect(await shown()).toContain('Run command')
    await pane.press({ key: 'task-t1' })
    await clock.settle()
    expect(await shown()).toContain('Which path?')
    await pane.press({ key: 'task-t3' })
    await clock.settle()
    expect(await shown()).toBeUndefined()
    await pane.unmount()
  })

  test('band, rows and detail show every state, and gold only for the owner\'s', MOUNTS, async ($, on) => {
    const state: View = { tasks: [] }
    const { clock } = await start($, on, state)
    for (const [raw, reason, more, , word, group] of STATES) {
      state.tasks = [task('t1', 'c1', raw, { reason, ...more })]
      await clock.advance(20_000)
      const band = await bandOf($)
      const pane = await paneOf($)
      expect([raw, reason, gold(await band.drawn()), gold(await pane.drawn())]).toEqual([raw, reason, group === 'needs', group === 'needs'])
      const row = (await pane.find({ key: 'row-t1' })).text
      if (word === 'working') expect(row).not.toContain('working') // its card says it
      else expect(row).toMatch(new RegExp('Title of t1 *' + word))
      if (group === 'done') expect((await band.find({ key: 'band-sign' })).text).toContain('1 to sign')
      else expect((await band.find({ key: 'open-t1' })).text).toContain('claude-impl')
      expect((await pane.find({ key: 'detail' })).text ?? textOf(await pane.drawn())).toContain(word)
      await band.unmount()
      await pane.unmount()
    }
  })

  test('shows the rows, the selected task, its transcript and messages it, on every surface', MOUNTS, async ($, on) => {
    const { posts, gets, clock } = await start($, on, { tasks: [task('t1', 'c1', 'working', { workspace: { name: 'fix-typo' }, title: 'Remove the TUI' }), task('t4', 'c3', 'completed')] })
    // The transcript is long-polled while the pane is open: after the
    // snapshot, reads wait from the cursor.
    await clock.advance(1)
    expect(gets.some(g => g.startsWith('/v1/watch') && g.includes('cursor=w1') && g.includes('wait=5s') && g.includes('originator=claude%3Asid'))).toBe(true)
    for (const surface of ['terminal', 'desktop', 'vscode', 'mobile'] as const) {
      const pane: any = await $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE(surface === 'terminal' ? 'dock' : 'inline') })
      expect(await pane.find({ key: 'row-t1' })).toBeDefined()
      expect(await pane.find({ key: 'row-t4' })).toBeDefined()
      const marks = (await pane.findAll({ type: 'Text', text: '▌' })).filter((m: any) => m.text === '▌')
      expect(marks.length).toBe(1)
      expect(marks[0].props.color).toBe(DARK.brand)
      expect(await pane.find({ type: 'Text', text: /Remove the TUI/ })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: 'opus 5.5 · medium' })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: 'working' })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: '1 to sign' })).toBeDefined()
      expect(await pane.find({ type: 'Markdown', text: /AGENTS\.md/ })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: /2 more tool calls/ })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: /grep step 1/ })).toBeUndefined()
      expect(await pane.find({ type: 'Text', text: /grep step 4/ })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: /the newest thought/ })).toBeDefined()
      expect(await pane.find({ type: 'Text', text: /an old thought/ })).toBeUndefined()
      // Only a card's cells have a background, on a terminal.
      expect(JSON.stringify(await pane.drawn()).includes('backgroundColor')).toBe(surface === 'terminal')
      expect(textOf(await pane.drawn())).toMatch(/claude-impl · fix-typo/)
      if (surface === 'mobile') {
        expect(await pane.find({ key: 'steer' })).toBeUndefined()
      } else {
        await pane.input({ key: 'steer', text: 'also drop scripts/pkg-config' })
      }
      await pane.unmount()
    }
    const sent = posts.filter(p => p.path === '/v1/tasks/t1/message')
    expect(sent.length).toBe(3)
    expect(sent[0]?.body).toEqual({ originator: 'claude:sid', text: 'also drop scripts/pkg-config' })
  })

  test('/cuejack-ui says when the pane is open but not shown, and why', MOUNTS, async ($, on) => {
    const state: View = { tasks: [task('t1', 'c1', 'working')], paneOpen: false }
    await start($, on, state)
    const run = () => $.command.run({ command: 'cuejack-ui', args: '' } as never) as Promise<any>
    expect((await run())?.text).toBe('Cuejack pane opened.')
    state.placed = { isPlaced: false, reason: 'The terminal is 90 columns; panes open unasked from 110.' }
    expect((await run())?.text).toBe('The Cuejack pane is open but not shown. The terminal is 90 columns; panes open unasked from 110.')
    state.placed = { isPlaced: false, reason: '' }
    expect((await run())?.text).toBe('The Cuejack pane is open but not shown. If the window is narrow, widen it.')
  })

  test('a working Codex task loads its transcript when the pane opens, then joins cursor deltas', MOUNTS, async ($, on) => {
    const state: View = { tasks: [task('t1', 'c1', 'working', { provider: 'codex', profile: 'codex-review',
      options: { context: { effective: { model: 'gpt-6.1-sol', effort: 'high' } } } })],
      paneOpen: false, watchSnapshot: CODEX_SNAPSHOT }
    const { clock, gets, watch } = await start($, on, state)
    expect(gets.some(g => g.startsWith('/v1/watch'))).toBe(false)
    await $.command.run({ command: 'cuejack-ui', args: '' } as never)
    await clock.settle()
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await marked(pane, 't1')).toBe(true)
    expect(await pane.find({ type: 'Text', text: 'Waiting for activity…' })).toBeUndefined()
    expect(await pane.find({ type: 'Markdown', text: 'Inspecting **agent state**.' })).toBeDefined()
    expect(await pane.find({ type: 'Text', text: /Compare working and queued tasks/ })).toBeDefined()
    expect(await pane.find({ type: 'Text', text: /rg agentsOf/ })).toBeDefined()
    expect(await pane.find({ type: 'Text', text: /Read the view tests/ })).toBeDefined()
    const reads = gets.filter(g => g.startsWith('/v1/watch'))
    expect(reads.length).toBe(2) // snapshot was immediate, then one long poll
    const first = new URLSearchParams(reads[0].split('?')[1])
    expect(first.get('task')).toBe('t1')
    expect(first.has('context')).toBe(false)
    expect(first.get('detail')).toBe('full')
    expect(first.has('cursor')).toBe(false)
    expect(Number(first.get('limit')) <= 100).toBe(true)
    expect(reads[1]).toContain('cursor=w1.7.fixture')
    expect(reads[1]).toContain('wait=5s')
    state.watchDelta = CODEX_DELTA
    await clock.advance(5000)
    expect(await pane.find({ type: 'Markdown', text: 'Inspecting **agent state**. Found the request limit.' })).toBeDefined()
    expect(gets.filter(g => g.startsWith('/v1/watch')).some(g => g.includes('cursor=w1.8.fixture'))).toBe(true)
    expect(watch.most).toBe(1)
    await pane.unmount()
    state.paneOpen = false // the kit's $ has no close method or ui.close event
    const atClose = gets.length
    await clock.advance(5000)
    expect(gets.slice(atClose).some(g => g.startsWith('/v1/watch'))).toBe(false)
  })

  test('a snapshot during a continuing read draws the retention cut item, with lines and alone', MOUNTS, async ($, on) => {
    const state: View = { tasks: [task('t1', 'c1', 'working', { provider: 'codex', profile: 'codex-review' })], paneOpen: false, watchSnapshot: CODEX_SNAPSHOT }
    const { clock } = await start($, on, state)
    await $.command.run({ command: 'cuejack-ui', args: '' } as never)
    await clock.settle()
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await pane.find({ type: 'Markdown', text: 'Inspecting **agent state**.' })).toBeDefined()
    const earlier = 'Earlier activity of this closed work was deleted on 2026-11-14: the ledger was over its limit for kept activity.'
    const item = (text: string, remains: boolean) => ({ at: '2026-11-14T10:00:00Z', text, deletedActivity: { at: '2026-11-14T10:00:00Z', by: 'budget', remains },
      entry: { kind: 'activity_deleted', text } })
    state.watchDelta = { cursor: 'w1.9.cut', snapshot: { tasks: [], lines: [item(earlier, true), { entry: { kind: 'message', text: 'newer line remains' } }] }, lines: [] }
    await clock.advance(5000)
    expect(await pane.find({ type: 'Markdown', text: 'Inspecting **agent state**.' })).toBeUndefined()
    expect(await pane.find({ type: 'Markdown', text: 'newer line remains' })).toBeDefined()
    const shown = await pane.find({ type: 'Text', text: new RegExp(earlier.replace(/[.]/g, '\\.')) })
    expect(shown).toBeDefined()
    expect(shown.props?.wrap).toBeUndefined() // not cut at the pane's width
    const all = 'The activity of this closed work was deleted on 2026-11-14.'
    state.watchDelta = { cursor: 'w1.9.all', snapshot: { tasks: [], lines: [item(all, false)] }, lines: [] }
    await clock.advance(5000)
    expect(await pane.find({ type: 'Markdown', text: 'newer line remains' })).toBeUndefined()
    expect(await pane.find({ type: 'Text', text: /The activity of this closed work was deleted on 2026-11-14\./ })).toBeDefined()
    expect(await pane.find({ type: 'Text', text: 'Waiting for activity…' })).toBeUndefined()
    await pane.unmount()
  })

  test('failed watch reads show their error, not "Waiting for activity…"; recovery draws activity', MOUNTS, async ($, on) => {
    let down = true
    const state: View = { tasks: [task('t1', 'c1', 'working', { provider: 'codex' })], failWatch: () => down }
    const { clock, gets } = await start($, on, state)
    await clock.advance(1000)
    await clock.advance(2000)
    expect(gets.filter(g => g.startsWith('/v1/watch')).length).toBe(3)
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await pane.find({ type: 'Text', text: 'Waiting for activity…' })).toBeUndefined()
    expect(await pane.find({ type: 'Text', text: /^Cannot read activity: .*HTTP 500/ })).toBeDefined()
    down = false
    await clock.advance(4000)
    expect(await pane.find({ type: 'Text', text: /Cannot read activity/ })).toBeUndefined()
    expect(await pane.find({ type: 'Markdown', text: 'Reading **AGENTS.md** first.' })).toBeDefined()
    await pane.unmount()
  })

  test('a watch error after activity keeps the feed and shows the error until the next snapshot', MOUNTS, async ($, on) => {
    let down = false
    const state: View = { tasks: [task('t1', 'c1', 'working')], failWatch: () => down }
    const { clock } = await start($, on, state)
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await pane.find({ type: 'Markdown', text: 'Reading **AGENTS.md** first.' })).toBeDefined()
    down = true
    await clock.advance(5000) // the long poll fails
    await clock.advance(1000) // the snapshot retry fails
    expect(await pane.find({ type: 'Text', text: 'Waiting for activity…' })).toBeUndefined()
    expect(await pane.find({ type: 'Text', text: /^Cannot read activity: .*HTTP 500/ })).toBeDefined()
    expect(await pane.find({ type: 'Markdown', text: 'Reading **AGENTS.md** first.' })).toBeDefined()
    down = false
    await clock.advance(2000)
    expect(await pane.find({ type: 'Text', text: /Cannot read activity/ })).toBeUndefined()
    expect(await pane.find({ type: 'Markdown', text: 'Reading **AGENTS.md** first.' })).toBeDefined()
    await pane.unmount()
  })

  test("a watch read that fails after the owner selected another task paints nothing on that task's pane", MOUNTS, async ($, on) => {
    let down = false
    let release = () => {}
    const held = new Promise<void>(resolve => { release = resolve })
    const state: View = { tasks: [task('t9', 'c1', 'working'), task('t4', 'c3', 'working')], failWatch: id => down && id === 't9',
      watchFor: async id => {
        if (id === 't4') await held // t4's snapshot waits, so the pane draws t4 before it applies
        return { cursor: 'w1', snapshot: { lines: [{ entry: { kind: 'message', text: 'Transcript ' + id } }] } }
      } }
    const { clock } = await start($, on, state)
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await pane.find({ type: 'Markdown', text: 'Transcript t9' })).toBeDefined()
    // t9's long poll is in flight; it fails after the owner selected t4.
    down = true
    await pane.press({ key: 'row-t4' })
    await clock.advance(5000)
    expect(await marked(pane, 't4')).toBe(true)
    expect(await pane.find({ type: 'Text', text: /Cannot read activity/ })).toBeUndefined()
    expect(await pane.find({ type: 'Text', text: 'Waiting for activity…' })).toBeDefined()
    release()
    await clock.settle()
    expect(await pane.find({ type: 'Markdown', text: 'Transcript t4' })).toBeDefined()
    expect(await pane.find({ type: 'Text', text: /Cannot read activity/ })).toBeUndefined()
    await pane.unmount()
  })

  test('the band uses an older working task ahead of its newer queued successor', MOUNTS, async ($, on) => {
    const tasks = [task('t1', 'c1', 'working', { workspace: undefined, title: 'Fix current work' }),
      task('t2', 'c1', 'submitted', { workspace: undefined, title: 'Queued follow-up' })]
    await start($, on, { tasks, paneOpen: false })
    const band = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'AbovePrompt', props: BAND })
    expect(await keysOf(band, 'open-')).toEqual(['open-t1'])
    expect((await band.find({ key: 'open-t1' })).text).toContain('Fix current work')
    expect(await band.find({ type: 'Text', text: /queued/ })).toBeUndefined()
    await expectMark(band, 'terminal', 'mark-dark', false)
    await band.unmount()
  })

  test('rapid selections and a closed pane leave at most one transcript read; the band needs none', MOUNTS, async ($, on) => {
    const state: View = { tasks: [task('t1', 'c1', 'working'), task('t4', 'c3', 'completed')], paneOpen: false }
    const { clock, gets, watch } = await start($, on, state)
    // Closed: no transcript read, and the band still draws from the list.
    await clock.advance(60_000)
    expect(gets.some(g => g.startsWith('/v1/watch'))).toBe(false)
    const band = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'AbovePrompt', props: BAND })
    expect((await band.find({ key: 'agents' })).text).toMatch(/claude-impl.*1 to sign/)
    await band.unmount()
    await $.command.run({ command: 'cuejack-ui', args: '' } as never)
    await clock.settle()
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(gets.filter(g => g.startsWith('/v1/watch') && g.includes('task=t1')).length).toBe(2) // the snapshot, then a long poll
    for (let i = 0; i < 12; i++) await pane.press({ key: i % 2 ? 'row-t1' : 'row-t4' })
    await pane.press({ key: 'row-t4' })
    expect(watch.most).toBe(1)
    expect(gets.filter(g => g.startsWith('/v1/watch')).length).toBe(2) // nothing new while the read is in flight
    expect(await marked(pane, 't4')).toBe(true)
    // The read in flight ends and is dropped; the selection starts from a snapshot.
    await clock.advance(5000)
    expect(gets.filter(g => g.startsWith('/v1/watch') && g.includes('task=t4') && !g.includes('cursor=')).length).toBe(1)
    expect(watch.most).toBe(1)
    await pane.press({ key: 'activity' })
    expect(await pane.find({ type: 'Markdown', text: /AGENTS\.md/ })).toBeDefined()
    // Closed: the read in flight ends, and none starts after it.
    await pane.unmount()
    state.paneOpen = false // the person closed it (the kit's $ raises no ui.close)
    const atClose = gets.filter(g => g.startsWith('/v1/watch')).length
    await clock.advance(120_000)
    expect(gets.filter(g => g.startsWith('/v1/watch')).length).toBe(atClose)
    expect(watch.inFlight).toBe(0)
    expect(watch.most).toBe(1)
  })

  test('a seventh task is reachable: the rows page', MOUNTS, async ($, on) => {
    const tasks = [1, 2, 3, 4, 5, 6, 7].map(i => task('t' + i, 'c' + i, 'working', { title: 'Work number ' + i }))
    await start($, on, { tasks })
    for (const surface of ['terminal', 'desktop', 'vscode', 'mobile'] as const) {
      const pane: any = await $.ui.mount({ plugin: 'cuejack', surface, component: 'Pane', requestId: 'cuejack', props: PANE('inline', 14) })
      const rows = async () => (await pane.findAll({ type: 'Button' })).map((b: any) => b.key).filter((k: string) => k?.startsWith('row-'))
      const first = await rows()
      expect(first.length < 7).toBe(true)
      expect(await pane.find({ key: 'more-rows' })).toBeDefined()
      await pane.press({ key: 'more-rows' })
      const second = await rows()
      expect([...new Set([...first, ...second])].sort()).toEqual(tasks.map(t => 'row-' + t.taskId))
      await pane.press({ key: second[0] })
      const picked = tasks.find(t => 'row-' + t.taskId === second[0])!
      expect(await pane.find({ type: 'Text', text: picked.title })).toBeDefined()
      expect(await marked(pane, picked.taskId)).toBe(true)
      await pane.press({ key: 'more-rows' }) // back to the first rows
      expect(await rows()).toEqual(first)
      await pane.unmount()
    }
  })

  // The pane counts its rows itself; past them the engine would scroll it.
  test('nothing is taller than the pane, from 12 to 60 rows, with none to 60 agents', MOUNTS, async ($, on) => {
    const state: View = { tasks: [], asks: { apr_1: APPROVAL } }
    const { clock } = await start($, on, state)
    const many = (n: number) => Array.from({ length: n }, (_, i) => task('t' + (100 + i), 'c' + i, i % 2 ? 'completed' : 'working', { createdAt: '2026-10-10T09:00:00.' + (100 + i) + 'Z' }))
    for (const tasks of [many(1), many(6), many(14), many(60), [FOUR()[1], ...many(60)]]) {
      state.tasks = tasks
      await clock.advance(20_000)
      for (const rows of [12, 14, 24, 45, 60]) {
        const pane = await paneOf($, 'terminal', rows)
        expect([tasks.length, rows, (await pane.find({ key: 'pane' })).props.minHeight]).toEqual([tasks.length, rows, rows])
        const shown = await keysOf(pane, 'row-')
        expect(shown.length >= Math.min(2, tasks.length)).toBe(true)
        if (tasks[0].wait) expect(shown).toContain('row-t2') // the owner's stands first
        await pane.unmount()
      }
    }
  })

  test('of sixty agents each is reached by paging its list, four to sign at a time', MOUNTS, async ($, on) => {
    const tasks = Array.from({ length: 60 }, (_, i) => task('t' + (100 + i), 'c' + i, i % 2 ? 'completed' : 'working'))
    await start($, on, { tasks })
    const pane: any = await paneOf($, 'terminal', 45)
    const seen = new Set<string>()
    for (const [more, mine] of [['more-rows', 0], ['more-done', 1]] as const) {
      for (let last = false; !last;) {
        const shown = (await keysOf(pane, 'row-')).filter((k: string) => Number(k.slice(5)) % 2 === mine)
        if (mine) expect(shown.length <= 4).toBe(true)
        shown.forEach((k: string) => seen.add(k))
        last = (await pane.find({ key: more })).text.includes('back to the first')
        await pane.press({ key: more })
      }
    }
    expect(seen.size).toBe(60)
    await pane.unmount()
  })

  test('an ended task shows its report, findings and settings; a pane that is told more counts "at least"', MOUNTS, async ($, on) => {
    const finding = (i: number) => ({ id: 'F' + i, severity: 'P' + (3 - i % 3), location: 'a.go:' + i, scenario: 'Scenario ' + i })
    const report = { verdict: 'NOGO', summary: 'The dialog\u001b[31m needs a fix.', createdAt: '2026-10-10T10:15:00Z', head: 'c16fe7e6aa11bb', commits: ['a', 'b'], findings: [0, 1, 2, 3, 4, 5].map(finding) }
    const state: View = { tasks: [task('t1', 'c1', 'completed', { executor: 'Achird', machine: 'mbp', createdAt: '2026-10-10T09:51:00Z', report })], more: true }
    await start($, on, state)
    for (const surface of SURFACES) {
      const pane: any = await paneOf($, surface, 40)
      const all = textOf(await pane.drawn())
      expect(all).toContain('The dialog needs a fix.')
      expect(all).toMatch(/P1 a\.go:2/)
      expect(all).toMatch(/\+2 findings · 2 P1 · 2 P2 · 2 P3 · 2 commits · 24m · .* ago · head c16fe7e6aa/)
      expect(all).toContain('opus 5.5 · medium')
      expect(all).toContain('Achird@mbp')
      expect(all).toContain('1+ to sign')
      expect(await pane.find({ type: 'Button', text: /accept|sign/i })).toBeUndefined() // the pane signs nothing
      await pane.unmount()
    }
  })

  test('a request is shown whole with whom it waits for; the pane answers nothing', MOUNTS, async ($, on) => {
    const long = 'Archive every file of the project, '.repeat(7) + 'but not the last one?'
    const asks = { apr_1: { ...APPROVAL, options: [{ optionId: 'allow', name: 'Allow', kind: 'allow_once' }] }, q_1: { questionId: 'q_1', state: 'pending', mode: 'form', message: long, fields: [{ name: 'why', type: 'string', required: true }] },
      q_url: { questionId: 'q_url', state: 'pending', mode: 'url', message: 'Sign in now?', url: 'https://example.com' } }
    const state: View = { asks, tasks: [] }
    const { posts, clock } = await start($, on, state)
    for (const [kind, id, wait, want] of [['approval', 'apr_1', 'owner', /Approval · needs you · .*Run command.*git push origin.*Open it in the Cuejack menu bar, or run cuejack approval list\./],
      ['approval', 'apr_1', 'unknown', /Approval · waits for an answer/], ['question', 'q_1', 'caller', /Question · waits for the orchestrator · .*last one\?/], ['question', 'q_1', 'owner', /Question · needs you.*or run cuejack question list\./], ['question', 'q_url', 'owner', /Question · needs you.*Sign in now\?https:\/\/example\.com/]] as const) {
      state.tasks = [task('t1', 'c1', 'input-required', { reason: kind, ...asking(kind, id, wait, 2) })]
      await clock.advance(20_000)
      for (const surface of SURFACES) for (const rows of [10, 60]) {
        const pane: any = await paneOf($, surface, rows)
        const { text } = await pane.find({ key: 'asked' })
        expect(text).toMatch(want)
        if (id === 'q_1') expect(text).toContain(long)
        expect(text).toContain('+2 more requests')
        expect(text.includes('menu bar')).toBe(wait === 'owner')
        expect([gold(await pane.drawn()), gold(await pane.find({ key: 'asked' }))]).toEqual([wait === 'owner', wait === 'owner'])
        // Its controls are the lists, the activity and the message input.
        expect((await keysOf(pane, '')).filter((k: string) => !/^(row|task|more)-|^activity$/.test(k))).toEqual([])
        expect((await pane.findAll({ type: 'Input' })).map((i: any) => i.key)).toEqual(surface === 'mobile' ? [] : ['steer'])
        expect(await pane.findAll({ type: 'Select' })).toEqual([])
        await pane.unmount()
      }
    }
    expect(posts).toEqual([])
  })

  test('the newer read of a request wins over the list; one that cannot be read, or is another machine\'s, says so', MOUNTS, async ($, on) => {
    const row = (wait: string, id = 'apr_1', more = {}) => task('t1', 'c1', 'input-required', { reason: 'approval', ...asking('approval', id, wait), ...more })
    const state: View = { tasks: [row('caller')], asks: { apr_1: APPROVAL } }
    const { clock, gets } = await start($, on, state)
    const pane: any = await paneOf($, 'terminal', 40)
    const band = await bandOf($)
    const shows = async (tasks: any[], ask: any, goldWanted: boolean, want: RegExp, never: RegExp) => {
      Object.assign(state, { tasks, asks: ask })
      await clock.advance(20_000)
      const all = textOf(await pane.drawn())
      expect([gold(await band.drawn()), gold(await pane.drawn())]).toEqual([goldWanted, goldWanted])
      expect(all).toMatch(want)
      expect(all).not.toMatch(never)
    }
    await shows([row('caller')], { apr_1: { ...APPROVAL, escalated: true } }, true, /needs you.*Open it in the Cuejack menu bar/, /orchestrator/)
    await shows([row('owner')], { apr_1: { ...APPROVAL, decision: 'allow' } }, false, /1 working.*Approval · settled/, /needs you|waits for|waiting|menu bar/)
    await shows([row('owner', 'apr_2')], { apr_1: APPROVAL, apr_2: new Error('down') }, true, /needs you.*Cannot read what it asks/, /Run command/)
    await shows([row('owner', 'apr_2')], { apr_2: APPROVAL }, true, /another request/, /Run command/) // an answer of the wrong id
    const before = gets.filter(g => g.startsWith('/v1/approvals')).length
    await shows([row('unknown', 'apr_9', { machine: 'mbp' })], {}, false, /waits for an answer.*On mbp: Open it in the Cuejack menu bar, or run cuejack approval list\./, /Cannot read/)
    expect(gets.filter(g => g.startsWith('/v1/approvals')).length).toBe(before)
    await pane.unmount()
    await band.unmount()
  })

  test('a signed task whose link is settled meanwhile leaves the pane at once', MOUNTS, async ($, on) => {
    const link = { questionId: 'q_1', state: 'pending', mode: 'url', message: 'Sign in?' }
    const state: View = { tasks: [task('t1', 'c1', 'completed', { executor: 'Mirach', ...asking('question', 'q_1', 'owner'), report: { acceptedAt: 'now' } }), task('t2', 'c2', 'working')], asks: { q_1: link } }
    const { clock } = await start($, on, state)
    const pane: any = await paneOf($, 'terminal', 40)
    expect(textOf(await pane.drawn())).toMatch(/1 needs you.*Sign in\?/)
    state.asks = { q_1: { ...link, action: 'decline' } }
    await clock.advance(20_000)
    expect(textOf(await pane.drawn())).not.toMatch(/Mirach|needs you|waiting|settled|to sign/)
    expect(await pane.find({ key: 'detail' })).toBeUndefined()
    await pane.unmount()
  })

  test('who a task waits for, when nobody could read it, is not known: never nobody', MOUNTS, async ($, on) => {
    const state: View = { tasks: [task('t1', 'c1', 'completed', { executor: 'Mirach', wait: 'unknown', report: { summary: 'Done.', acceptedAt: 'now' } }), task('t2', 'c2', 'working', { executor: 'Vega', wait: 'unknown' })] }
    const { gets } = await start($, on, state)
    expect(gets.filter(g => g.startsWith('/v1/tasks')).every(g => g.includes('asking=true'))).toBe(true)
    const pane: any = await paneOf($, 'terminal', 40)
    expect(textOf(await pane.drawn())).toMatch(/1 waiting · 1 working/)
    expect(textOf(await pane.drawn())).not.toContain('to sign')
    await pane.press({ key: 'row-t1' })
    expect(textOf(await pane.drawn())).toContain('What it asks is not known.')
    await pane.press({ key: 'row-t2' })
    expect(textOf(await pane.drawn())).toContain('Whether it asks for something is not known.')
    await pane.unmount()
  })

  test('a request outlives its task and its signature: it waits, dated by itself, and the report stays in reach', MOUNTS, async ($, on) => {
    const report = { summary: 'All done.', createdAt: '2026-10-10T09:40:00Z' }
    const link = { questionId: 'q_url', state: 'pending', mode: 'url', message: 'Sign in now?', url: 'https://example.com' }
    const ended = (wait: string, more = {}) => task('t1', 'c1', 'completed', { executor: 'Mirach', ...asking('question', 'q_url', wait), report: { ...report, ...more } })
    const state: View = { tasks: [ended('caller')], asks: { q_url: link } }
    const { clock } = await start($, on, state)
    for (const [wait, signed] of [['caller', false], ['caller', true], ['owner', false], ['owner', true]] as const) {
      state.tasks = [ended(wait, signed ? { acceptedAt: '2026-10-10T09:50:00Z' } : {}), task('t2', 'c2', 'completed', { report: { acceptedAt: 'now' } })]
      await clock.advance(20_000)
      const band = await bandOf($)
      const pane: any = await paneOf($, 'terminal', 40)
      expect(textOf(await band.drawn())).toContain('Mirach')
      expect(await band.find({ key: 'band-sign' })).toBeUndefined()
      expect(textOf(await pane.drawn())).toContain(wait === 'owner' ? '1 needs you' : '1 waiting')
      // Its own time, nine o'clock, not the report's.
      expect([rowOf(state.tasks[0], CATALOG).since, gold(await band.drawn())]).toEqual(['2026-10-10T09:00:00Z', wait === 'owner'])
      for (const open of [false, true, false]) {
        expect(Boolean(await pane.find({ key: 'report' }))).toBe(!open)
        expect(await pane.find({ key: 'asked' })).toBeDefined()
        await pane.press({ key: 'activity' })
      }
      await pane.press({ key: 'activity' })
      expect(textOf(await pane.drawn()).includes('signed')).toBe(signed)
      await band.unmount()
      await pane.unmount()
    }
  })

  test('nothing is said of findings that a report does not name, nor counted that a read may have cut', MOUNTS, async ($, on) => {
    await start($, on, { tasks: [task('t1', 'c1', 'completed', { report: { verdict: 'GO', summary: 'Fine.' } })], remoteMore: true })
    const pane = await paneOf($, 'terminal', 40)
    expect(textOf(await pane.drawn())).not.toMatch(/findings/i)
    expect(textOf(await pane.drawn())).toContain('1+ to sign')
    await pane.unmount()
  })

  test('of thirty gold agents one with two tasks is reached, selected and seen with both, low and high', MOUNTS, async ($, on) => {
    const tasks = [...Array.from({ length: 30 }, (_, i) => task('t' + (100 + i), 'c' + i, 'input-required', { reason: 'approval', ...asking('approval', 'apr_' + i, 'owner') })),
      task('t200', 'c3', 'completed'), ...Array.from({ length: 30 }, (_, i) => task('t' + (300 + i), 'd' + i, 'completed'))]
    const { clock } = await start($, on, { tasks, asks: { apr_1: APPROVAL } })
    for (const [rows, columns] of [[42, 72], [12, 40], [23, 40]] as const) {
      const pane: any = await paneOf($, 'terminal', rows, columns)
      for (let i = 0; i < 40 && !(await keysOf(pane, 'row-')).includes('row-t103'); i++) await pane.press({ key: 'more-rows' })
      await pane.press({ key: 'row-t103' })
      await clock.settle()
      expect([rows, await keysOf(pane, 'row-t103'), (await keysOf(pane, 'task-')).sort()]).toEqual([rows, ['row-t103'], ['task-t103', 'task-t200']])
      expect(await marked(pane, 't103')).toBe(true)
      for (const key of ['more-rows', 'more-done']) expect(cellsOf((await pane.find({ key })).text) <= columns - 2).toBe(true)
      await pane.unmount()
    }
    const band = await bandOf($, 'terminal', { bodyColumns: 35 })
    expect(cellsOf((await band.find({ key: 'needs' })).text) + 8 <= 35).toBe(true)
    await band.unmount()
  })

  // A press can arrive after the owner selected another task: what a drawing
  // hands its presses names its own task and the state meant.
  test('a press names the task it was drawn for, and the state it means', () => {
    const row = rowOf(task('t1', 'c1', 'completed', { report: { summary: 'x' } }), CATALOG)
    const calls: any[] = []
    const call = (name: string) => (...args: any[]) => { calls.push([name, ...args.map(a => a?.id ?? a)]) }
    const E = Object.fromEntries(['Box', 'Button', 'Input', 'Select', 'Text', 'Image', 'Svg', 'Markdown'].map(k => [k, k]))
    const tree = (activity: boolean) => paneTree(E, { c: DARK, form: 'mark', mark: 'mark', surface: 'desktop', columns: 72, bodyRows: 40, rows: [row], agents: [row], task: row, selected: row.id,
      counts: countsOf([row], false), fresh: true, known: true, now: 0, activity, blocks: [], page: { live: 0, done: 0, task: 0 },
      onActivity: call('activity') })
    const find = (node: any, key: string): any => Array.isArray(node) ? node.map(n => find(n, key)).find(Boolean) : node && typeof node === 'object' ? (node.key ?? node.props?.key) === key ? node : find(node.children ?? node.props?.children, key) : undefined
    for (const activity of [false, true]) find(tree(activity), 'activity').onPress()
    expect(calls).toEqual([['activity', 't1', true], ['activity', 't1', false]])
  })

})

describe('session boundaries', () => {
  // gateOn holds the first state read of key once armed, until released.
  const gateOn = (on: any, key: string) => {
    const g = { armed: false, release: () => {}, entered: () => {} }
    const held = new Promise<void>(r => { g.release = r })
    const seen = new Promise<void>(r => { g.entered = r })
    on('state.get', async ($: any, e: any, next: any) => {
      const value = await next(e)
      if (g.armed && e.key === key) {
        g.armed = false
        g.entered()
        await held
      }
      return value
    })
    return { g, seen }
  }

  // A drawing of each component: old-session rows, its own fresh gate, and
  // a session switch (/clear and a new id) while its own read is held.
  for (const component of ['Pane', 'AbovePrompt'] as const) {
    test(component + ': a drawing that read the old rows before /clear and an id change draws none of them', MOUNTS, async ($, on) => {
      const { g, seen } = gateOn(on, 'view')
      const state: View = { tasks: [], tasksFor: who => (who === 'claude:sid' ? FOUR() : []), paneOpen: true }
      const { clock } = await start($, on, state)
      g.armed = true
      const drawing = component === 'Pane'
        ? $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component, requestId: 'cuejack', props: PANE('dock') })
        : $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component, props: BAND })
      await seen
      await $.session.end({ sessionId: 'sid', reason: 'clear' } as never)
      state.sid = 'sid2'
      g.release()
      const drawn: any = await drawing
      expect(await drawn.find({ key: 'row-t2' })).toBeUndefined()
      expect(await drawn.find({ type: 'Text', text: /[1-9]\d* agents?/ })).toBeUndefined()
      await drawn.unmount()
      await clock.advance(1000)
    })
  }

  test('a providers read held across /clear and an id change requests nothing for the ended session', MOUNTS, async ($, on) => {
    let release = () => {}
    const state: View = { tasks: [], tasksFor: () => FOUR(), paneOpen: false, holdProviders: new Promise<void>(r => { release = r }) }
    const { clock, gets } = await start($, on, state)
    expect(gets.filter(g => g.startsWith('/v1/providers')).length).toBe(1)
    await $.session.end({ sessionId: 'sid', reason: 'clear' } as never)
    state.sid = 'sid2'
    state.holdProviders = null
    release()
    await clock.advance(1000)
    expect(gets.some(g => g.startsWith('/v1/tasks') && g.endsWith('originator=claude%3Asid'))).toBe(false)
    expect(gets.some(g => g.startsWith('/v1/tasks') && g.endsWith('originator=claude%3Asid2'))).toBe(true)
  })

  test('a task-list read held across an id change without a session end toasts nothing old', MOUNTS, async ($, on) => {
    const tasks = [task('t1', 'c1', 'working')]
    let release = () => {}
    const state: View = { tasks, paneOpen: false }
    const { clock, shown } = await start($, on, state)
    tasks[0] = task('t1', 'c1', 'completed')
    state.hold = new Promise<void>(r => { release = r })
    await clock.advance(20_000) // the next read is held
    state.sid = 'sid2' // a new id, no session.end
    state.hold = null
    release()
    await clock.advance(1000)
    expect(shown).toEqual([])
    const band = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'AbovePrompt', props: BAND })
    expect((await band.find({ key: 'band-sign' })).text).toContain('1 to sign') // sid2's own read
    await band.unmount()
  })

  test('a third failed read held across /clear reports nothing in the new session', MOUNTS, async ($, on) => {
    let release = () => {}
    const state: View = { tasks: [], failTasks: who => who === 'claude:sid', paneOpen: false }
    const { clock, gets } = await start($, on, state) // the first failure
    await clock.advance(1000) // the second
    state.hold = new Promise<void>(r => { release = r })
    await clock.advance(2000) // the third, held
    expect(gets.filter(g => g.startsWith('/v1/tasks')).length).toBe(3)
    await $.session.end({ sessionId: 'sid', reason: 'clear' } as never)
    state.sid = 'sid2'
    state.hold = null
    release()
    await clock.advance(1)
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await pane.find({ type: 'Text', text: /unreachable/ })).toBeUndefined()
    await pane.unmount()
  })

  test('a press whose post is held across /clear shows no toast or note in the new session', MOUNTS, async ($, on) => {
    let release = () => {}
    let posted = () => {}
    const reached = new Promise<void>(r => { posted = r })
    const state: View = { tasks: [task('t1', 'c1', 'working')], paneOpen: true, holdPost: new Promise<void>(r => { release = r }), posted }
    const { clock, shown, posts } = await start($, on, state)
    const pane: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    const pressing = pane.input({ key: 'steer', text: 'one more thing' })
    await reached
    expect(posts.filter(p => p.path === '/v1/tasks/t1/message').length).toBe(1)
    await $.session.end({ sessionId: 'sid', reason: 'clear' } as never)
    state.sid = 'sid2'
    state.holdPost = null
    release()
    await pressing
    expect(shown.filter(t => t.includes('message sent'))).toEqual([])
    await pane.unmount()
    await clock.advance(1000)
    const fresh: any = await $.ui.mount({ plugin: 'cuejack', surface: 'terminal', component: 'Pane', requestId: 'cuejack', props: PANE('dock') })
    expect(await fresh.find({ key: 'note' })).toBeUndefined()
    await fresh.unmount()
  })
})

// A session end that runs after the identity's session id read answered and
// before the effect it guarded, with the production gate (identityGate, which
// bind uses) and an exact microtask order: the end is queued by seen(), inside
// live(), so it runs after live() returned true and before the effect's own
// continuation.
describe('a session end between the check and the effect', () => {
  const world = (endBetween: boolean) => {
    const w = { epoch: 1, sid: 'sid', ended: null as string | null }
    const end = () => { // what session.end does to the identity
      w.ended = 'sid'
      w.epoch++
    }
    const seen = (id: string) => {
      if (id !== w.sid) {
        w.sid = id
        w.epoch++
      }
      if (endBetween) {
        endBetween = false
        void Promise.resolve().then(end) // the next microtask
      }
    }
    const gate = identityGate({ epoch: 1, sid: 'sid', seen, now: () => ({ epoch: w.epoch, sid: w.sid, ended: w.ended }), readId: async () => 'sid' })
    return { w, gate }
  }
  const stale = async (p: Promise<unknown>) => {
    try {
      await p
      return false
    } catch (err) {
      return err === STALE
    }
  }

  test('the end lands after live() said yes', async () => {
    const { w, gate } = world(true)
    expect(await gate.live()).toBe(true)
    expect(w.ended).toBe('sid') // already, when the caller resumes
  })

  test('a post (any effect) never starts for the ended session', async () => {
    const started: string[] = []
    const { w, gate } = world(true)
    expect(await stale(gate.effect(() => started.push('POST /v1/tasks/old/message')))).toBe(true)
    expect(w.ended).toBe('sid')
    expect(started).toEqual([])
    const quiet = world(false) // no end: it starts
    await quiet.gate.effect(() => started.push('POST'))
    expect(started).toEqual(['POST'])
  })

  test('a drawing of the ended session is its empty tree', async () => {
    const { gate } = world(true)
    expect(await gate.draw(() => 'old rows', () => 'empty')).toBe('empty')
    expect(await world(false).gate.draw(() => 'rows', () => 'empty')).toBe('rows')
  })
})
