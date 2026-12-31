// Role binding in the Mod: synthetic transcripts, daemon replies and host
// calls only.
import { describe, expect, mock, test } from 'claude-code/testing'
import { continuedOf, TAIL_BYTES } from '../hooks/logic.js'
import endCases from './fixtures/end-cases.js'
import { configDir } from '../hooks/config.js'

const SESSION = { timeoutMs: 30_000 }
const row = (type: string, sessionId = 's1', extra = {}) => JSON.stringify({ type, sessionId, ...extra }) + '\n'
const user = (sid = 's1') => row('user', sid, { message: { content: 'work' } })
const marker = (from = 's1', to = 's2') => row('continued-in', from, { continuedInSessionId: to })
const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })

// fixture is one Mod load in session sid. Transcripts live in files under
// /p/; at a session's first registration the daemon links it to the one
// parent whose file ends with a marker naming it (as the Go plugin's
// reverse lookup does).
function fixture(on: any, sid = 's1') {
  mock.env(on, {})
  const store = new Map<string, any>(), files = new Map<string, { text: string, mtime: number }>()
  const clock = mock.clock(on)
  const seen = {
    releaseBodies: [] as any[], reports: [] as any[], holdAbsent: null as null | (() => Promise<void>), holdId: null as null | (() => Promise<void>), links: new Set<string>(),
    sid, registrations: [] as any[], polls: [] as any[], releases: 0, unknown: [] as any[], acks: 0, offers: 0, claimable: [] as any[], statuses: [] as any[],
    retired: new Set<string>(), roles: new Map<string, string>(), known: new Set<string>(), unreadable: '', notices: [] as any[], stopped: false,
    // The delivery side: notices pending for the main poll, an owner input,
    // and hooks that write the marker at an action's boundary.
    pending: [] as any[], ownerInput: null as any, submits: [] as any[], appends: [] as any[], inputs: [] as string[],
    onReread: null as null | (() => void), onSending: null as null | (() => void),
  }
  const write = (id: string, text: string) => files.set('/p/' + id + '.jsonl', { text, mtime: (files.get('/p/' + id + '.jsonl')?.mtime ?? 0) + 1 })
  const append = (id: string, text: string) => write(id, (files.get('/p/' + id + '.jsonl')?.text ?? '') + text)
  on('session.id', async () => {
    const hold = seen.holdId
    if (hold) { seen.holdId = null; await hold() }
    return { value: seen.sid }
  })
  on('session.messages', () => ({ value: [] }))
  on('session.start', ($: any, e: any) => ({ cwd: e.cwd }))
  on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
  on('classic.SessionStart', () => ({}))
  on('command.register', () => ({ value: undefined }))
  on('ui.log', () => ({ value: undefined }))
  on('ui.status', ($: any, e: any) => { seen.statuses.push(e.text); return { value: undefined } })
  on('fs.exists', async ($: any, e: any) => {
    const hold = seen.holdAbsent
    if (hold) { seen.holdAbsent = null; await hold() }
    return { value: files.has(e.path) }
  })
  on('fs.stat', ($: any, e: any) => {
    if (e.path === seen.unreadable) throw new Error('synthetic unreadable transcript')
    if (seen.links.has(e.path)) return { value: { kind: 'directory', isLink: true, size: 0, mtimeMs: 1 } }
    const f = files.get(e.path)!
    return { value: { size: f.text.length, mtimeMs: f.mtime, kind: 'file', isLink: false } }
  })
  on('fs.read', ($: any, e: any) => ({ value: files.get(e.path)!.text }))
  on('process.run', ($: any, e: any) => {
    const text = files.get(e.argv[3])!.text
    return { value: { exitCode: 0, stdout: e.argv[0] === 'head' ? text.slice(0, TAIL_BYTES) : text.slice(-TAIL_BYTES), stderr: '' } }
  })
  on('store.get', ($: any, e: any) => ({ value: store.get(e.key) }))
  on('store.set', ($: any, e: any) => { store.set(e.key, e.value); return { value: undefined } })
  on('store.delete', ($: any, e: any) => { store.delete(e.key); return { value: undefined } })
  on('prompt.submit', ($: any, e: any) => { seen.submits.push(e); return { text: e.text } })
  on('session.append', ($: any, e: any) => { seen.appends.push(e); return { value: {} } })
  on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
  const gates: (() => void)[] = []
  on('tool.call', async () => { await new Promise<void>(r => gates.push(r)); return { result: 'ok' } })
  on('http.fetch', async ($: any, e: any) => {
    const path = e.url.replace('http://cuejack', '').replace(/\?.*$/, '')
    const body = JSON.parse(e.init?.body ?? '{}')
    const key = body.originator
    if (path === '/v1/waiters') {
      seen.registrations.push(body)
      if (seen.retired.has(key)) {
        return reply(403, { code: 'permission_denied', message: 'This conversation continued in session s2. Work there. Cuejack tools do not work in this session.' })
      }
      // The daemon links only at a session's first registration, to the
      // one parent whose own transcript names it (reverse lookup).
      let role = seen.roles.get(key) ?? key
      const first = !seen.known.has(key)
      seen.known.add(key)
      if (first && role === key) {
        const parents = [...files.keys()].map(p => p.slice(3, -6)).filter(p => p !== key.slice(7) &&
          continuedOf(files.get('/p/' + p + '.jsonl')!.text, p, false) === key.slice('claude:'.length))
        if (parents.length === 1) {
          role = seen.roles.get('claude:' + parents[0]) ?? 'claude:' + parents[0]
          seen.retired.add('claude:' + parents[0])
          seen.roles.set(key, role)
        }
      }
      return reply(200, { live: true, originator: role })
    }
    if (path === '/v1/waiters/release') { seen.releaseBodies.push(body); seen.releases++; return reply(200, { released: true }) }
    if (path === '/v1/waiters/unknown') { seen.unknown.push(body); return reply(200, { recorded: true }) }
    if (path === '/v1/waiters/input') {
      seen.inputs.push(body.outcome)
      if (body.outcome === 'sending') { seen.ownerInput = null; seen.onSending?.(); seen.onSending = null }
      return reply(200, { recorded: true })
    }
    if (path === '/v1/notices/ack') { seen.acks++; return reply(200, {}) }
    if (path === '/v1/agents/observe') { seen.reports.push(body); return reply(200, { recorded: true }) }
    if (path === '/v1/waiters/offers') { seen.offers++; return reply(200, { tasks: seen.claimable.splice(0) }) }
    if (path === '/v1/waiters/poll') {
      seen.polls.push(body)
      if (seen.stopped) return reply(409, {})
      if (!body.inputs) return reply(200, { notices: seen.notices })
      if (e.url.includes('wait=0s') && seen.onReread) { seen.onReread(); seen.onReread = null }
      const input = seen.ownerInput ? { input: seen.ownerInput } : {}
      if (seen.pending.length) return reply(200, { notices: seen.pending, digest: 'dgt_ab', text: 'A notice\n(digest dgt_ab)', ...input })
      if (seen.ownerInput) return reply(200, { notices: [], ...input })
      await clock.sleep(1000)
      return reply(200, { notices: [] })
    }
    return reply(200, { tasks: [], profiles: [], providers: [] })
  })
  const begin = async ($: any, source = 'startup', path = '/p/' + seen.sid + '.jsonl') => {
    await $.classic.SessionStart({ source, session_id: seen.sid, transcript_path: path } as never)
    await $.session.start({ cwd: '/tmp', surface: 'terminal', isInteractive: true })
    await clock.settle()
  }
  const endTools = () => { for (const end of gates.splice(0)) end() }
  return { seen, store, files, write, append, clock, begin, endTools }
}

describe('role binding logic', () => {
  test('the last own conversation row gives the continuation; metadata is neutral', () => {
    expect(continuedOf(user() + marker(), 's1', false)).toBe('s2')
    expect(continuedOf(marker() + row('custom-title'), 's1', false)).toBe('s2')
    expect(continuedOf(marker() + user(), 's1', false)).toBe(false)
    expect(continuedOf(marker() + row('assistant'), 's1', false)).toBe(false)
    expect(continuedOf(marker() + user('other'), 's1', false)).toBe('s2')
    expect(continuedOf(marker('s1', '../x'), 's1', false)).toBe(null)
    // A malformed terminal own marker after a conversation row is
    // unknown, not the ordinary end the older row would say.
    for (const bad of ['../bad', 's1', null, '']) {
      expect(continuedOf(user() + row('continued-in', 's1', { continuedInSessionId: bad }), 's1', false)).toBe(null)
    }
    expect(continuedOf(marker() + '{"type":"user"', 's1', false)).toBe('s2')
  })

  // The same table the Go reader's test reads.
  test('the end classification table matches the Go reader', () => {
    const want = (c: any) => c.want === 'continued' ? c.next : c.want === 'ordinary' ? false : null
    for (const c of endCases.cases) expect([c.name, continuedOf(c.text, endCases.session, false)]).toEqual([c.name, want(c)])
  })

})

describe('role binding', () => {
  // The successor's own transcript does not exist yet when it registers: the daemon finds the
  // parent by its marker; the Mod sends no candidates.
  test('an agent-view fork serves its parent\'s role from its first registration; no offers', SESSION, async ($, on) => {
    const f = fixture(on, 's2')
    f.write('s1', user('s1') + marker())
    await f.begin($, 'fork')
    expect(f.seen.registrations[0].originator).toBe('claude:s2')
    expect(f.seen.registrations[0].parents).toBe(undefined)
    await f.clock.advance(3000)
    expect(f.seen.polls.length > 0).toBe(true)
    expect(f.seen.polls.every(p => p.originator === 'claude:s1')).toBe(true)
    expect(f.seen.offers).toBe(0)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a marker that comes after the first registration links nothing; the fork keeps offers', SESSION, async ($, on) => {
    const f = fixture(on, 's2')
    f.write('s1', user('s1'))
    await f.begin($, 'fork')
    await f.clock.advance(3000)
    f.append('s1', marker())
    await f.clock.advance(5000)
    expect(f.seen.registrations.length).toBe(1)
    expect(f.seen.polls.every(p => p.originator === 'claude:s2')).toBe(true)
    expect(f.seen.offers > 0).toBe(true)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  // The offer waits for idle; a session end meanwhile makes it another
  // epoch's, though the resumed session has the same id.
  for (const resumed of [false, true]) {
    test(resumed ? 'an offer of an ended epoch is not submitted: the same id resumed' : 'an offer is submitted once the fork is idle', SESSION, async ($, on) => {
      const f = fixture(on, 's2')
      f.seen.claimable = [{ taskId: 'task_1', state: 'working' }]
      await f.begin($, 'fork')
      expect(f.seen.offers).toBe(1)
      expect(f.seen.submits.length).toBe(0) // it settles first
      if (resumed) {
        await $.session.end({ sessionId: 's2', reason: 'other' } as never)
        await f.begin($, 'resume')
      }
      await f.clock.advance(5000)
      expect(f.seen.submits.length).toBe(resumed ? 0 : 1)
      f.seen.stopped = true; await f.clock.advance(2000)
    })
  }

  test('a wrong link keeps the session its own role', SESSION, async ($, on) => {
    const f = fixture(on, 's2')
    f.write('s1', user('s1') + marker('s1', 'other'))
    await f.begin($, 'fork')
    await f.clock.advance(5000)
    expect(f.seen.registrations.length).toBe(1)
    expect(f.seen.polls.every(p => p.originator === 'claude:s2')).toBe(true)
    expect(f.seen.offers > 0).toBe(true)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a chain A -> B -> C keeps the first role', SESSION, async ($, on) => {
    const f = fixture(on, 's3')
    f.seen.roles.set('claude:s2', 'claude:s1')
    f.write('s2', user('s2') + marker('s2', 's3'))
    await f.begin($, 'fork')
    await f.clock.advance(2000)
    expect(f.seen.polls[0].originator).toBe('claude:s1')
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('agent view: the parent stops taking notices at its marker, settles its claims and releases nothing', SESSION, async ($, on) => {
    const f = fixture(on, 's1')
    f.write('s1', user('s1'))
    await f.begin($)
    await f.clock.advance(2000)
    // A digest it submitted without proof: an assigned notice is unknown.
    f.store.set('claims:s1', { n1: { digest: 'dgt_x', state: 'submitting' }, n2: { digest: 'dgt_x', state: 'submitting' } })
    f.seen.notices = [{ id: 'n1', routeVersion: 1, kind: 'assigned' }, { id: 'n2', routeVersion: 1, kind: 'result' }]
    f.append('s1', marker())
    await f.clock.advance(3000)
    const polls = f.seen.polls.filter(p => p.inputs).length
    await f.clock.advance(10000)
    expect(f.seen.polls.filter(p => p.inputs).length).toBe(polls)
    expect(f.seen.unknown.length).toBe(1)
    expect(f.seen.unknown[0].notices).toEqual(['n1'])
    expect(f.store.has('claims:s1')).toBe(false)
    expect(f.seen.releases).toBe(0)
    // A user row in the parent lifts it: the conversation went on here.
    f.append('s1', user('s1'))
    await f.clock.advance(3000)
    expect(f.seen.polls.filter(p => p.inputs).length > polls).toBe(true)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a stale parent waiter yields at the conflict: it registers nothing and polls only at the yield pace', SESSION, async ($, on) => {
    const f = fixture(on, 's1')
    f.write('s1', user('s1'))
    await f.begin($)
    f.seen.stopped = true
    await f.clock.advance(3000)
    const polls = f.seen.polls.length
    const registrations = f.seen.registrations.length
    await f.clock.advance(10000)
    expect(f.seen.polls.length - polls <= 2).toBe(true)
    expect(f.seen.registrations.length).toBe(registrations)
  })

  for (const [label, tail, released] of [
    ['/bg: a continued-in tail', user('s1') + marker(), 0],
    ['an ordinary end', user('s1'), 1],
  ] as const) {
    test('session end after ' + label + (released ? ' releases' : ' releases nothing'), SESSION, async ($, on) => {
      const f = fixture(on, 's1')
      f.write('s1', user('s1'))
      await f.begin($)
      await f.clock.advance(1500)
      f.write('s1', tail)
      await $.session.end({ sessionId: 's1', reason: 'other' } as never)
      await f.clock.advance(1000)
      expect(f.seen.releases).toBe(released)
      f.seen.stopped = true; await f.clock.advance(2000)
    })
  }

  // Only a classified ordinary end releases. A bounded tail with no
  // own conversation row (metadata after the marker fills it) and a
  // transcript that is missing are unknown.
  for (const [label, tail] of [
    ['metadata filling the bounded tail', user('s1') + marker() + row('custom-title', 's1', { customTitle: 'x'.repeat(TAIL_BYTES) })],
    ['a missing transcript', null],
    ['a malformed marker after a user row', user('s1') + marker('s1', '../bad')],
  ] as const) {
    test('a session end with ' + label + ' releases nothing', SESSION, async ($, on) => {
      const f = fixture(on, 's1')
      f.write('s1', user('s1'))
      await f.begin($)
      await f.clock.advance(1500)
      if (tail === null) f.files.delete('/p/s1.jsonl')
      else f.write('s1', tail)
      await $.session.end({ sessionId: 's1', reason: 'other' } as never)
      await f.clock.advance(1000)
      expect(f.seen.releases).toBe(0)
      f.seen.stopped = true; await f.clock.advance(2000)
    })
  }

  test('a session end whose transcript cannot be read releases nothing', SESSION, async ($, on) => {
    const f = fixture(on, 's1')
    f.write('s1', user('s1'))
    await f.begin($)
    await f.clock.advance(1500)
    f.append('s1', user('s1'))
    f.seen.unreadable = '/p/s1.jsonl'
    await $.session.end({ sessionId: 's1', reason: 'other' } as never)
    await f.clock.advance(1000)
    expect(f.seen.releases).toBe(0)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a resumed retired session is refused and stops, with a status', SESSION, async ($, on) => {
    const f = fixture(on, 's1')
    f.seen.retired.add('claude:s1')
    // The owner resumed it and typed: the conversation goes on here too.
    f.write('s1', user('s1') + marker() + user('s1'))
    await f.begin($, 'resume')
    await f.clock.advance(5000)
    expect(f.seen.registrations.length).toBe(1)
    expect(f.seen.polls.length).toBe(0)
    expect(f.seen.statuses.some(s => typeof s === 'string' && s.includes('continued in another session'))).toBe(true)
  })

  // One continuation gate before each delivery and control action.
  // A marker written while an owner input, a digest or a preview is being
  // prepared stops the write into the continued session.
  test('an owner input claimed as the marker lands is refused, not submitted', SESSION, async ($, on) => {
    const f = fixture(on, 's1')
    f.write('s1', user('s1'))
    await f.begin($)
    await f.clock.advance(1500)
    f.seen.onSending = () => f.append('s1', marker())
    f.seen.ownerInput = { id: 'inp_1', text: 'owner words', timing: 'queue' }
    await f.clock.advance(5000)
    expect(f.seen.submits.filter(e => e.asUser).length).toBe(0)
    expect(f.seen.inputs).toEqual(['sending', 'refused'])
    expect(f.seen.releases).toBe(0)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a digest prepared as the marker lands is not submitted and its claim is given back', SESSION, async ($, on) => {
    const f = fixture(on, 's1')
    f.write('s1', user('s1'))
    await f.begin($)
    await f.clock.advance(1500)
    f.seen.onReread = () => f.append('s1', marker())
    f.seen.pending = [{ id: 'n1', routeVersion: 1, kind: 'assigned' }]
    await f.clock.advance(5000)
    expect(f.seen.submits.length).toBe(0)
    expect(f.seen.unknown.length).toBe(0)
    expect(f.store.has('claims:s1')).toBe(false)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a preview prepared as the marker lands is not appended', SESSION, async ($, on) => {
    const f = fixture(on, 's1')
    f.write('s1', user('s1'))
    await f.begin($)
    await $.turn.start({ turnId: 't1', text: 'work' })
    void $.tool.call({ tool: 'Bash', command: 'make' })
    await f.clock.settle()
    f.seen.onReread = () => f.append('s1', marker())
    f.seen.pending = [{ id: 'n1', routeVersion: 1, kind: 'result' }]
    await f.clock.advance(8000)
    expect(f.seen.appends.length).toBe(0)
    f.endTools(); f.seen.stopped = true; await f.clock.advance(2000)
  })
})

// The daemon ends a session that ran no turn when its process is gone,
// whatever the timing.
describe('a session end without an ordinary transcript releases nothing', () => {
  const project = configDir + '/projects/-tmp'
  const path = project + '/s1.jsonl'
  const hold = () => {
    let entered!: () => void
    let release!: () => void
    const reached = new Promise<void>(r => { entered = r })
    const ready = new Promise<void>(r => { release = r })
    return { reached, release, wait: async () => { entered(); await ready } }
  }

  test('a missing path outside the projects folder', SESSION, async ($, on) => {
    const f = fixture(on)
    await f.begin($, 'startup', '/outside/s1.jsonl')
    await f.clock.advance(1500)
    await $.session.end({ sessionId: 's1', reason: 'other' } as never)
    expect(f.seen.releaseBodies).toEqual([])
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('an end held across a same-id resume', SESSION, async ($, on) => {
    const f = fixture(on)
    await f.begin($, 'startup', path)
    await f.clock.advance(1500)
    const gate = hold()
    f.seen.holdAbsent = gate.wait
    const ending = $.session.end({ sessionId: 's1', reason: 'other' } as never)
    await gate.reached
    await f.begin($, 'resume', path)
    await f.clock.advance(3000)
    expect(f.seen.registrations.length).toBe(2)
    expect(f.seen.registrations[1].waiter).toBe(f.seen.registrations[0].waiter)
    gate.release()
    await ending
    expect(f.seen.releaseBodies).toEqual([])
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a missing leaf below a symlinked project', SESSION, async ($, on) => {
    const f = fixture(on)
    f.seen.links.add(project)
    await f.begin($, 'startup', path)
    await f.clock.advance(1500)
    await $.session.end({ sessionId: 's1', reason: 'other' } as never)
    expect(f.seen.releaseBodies).toEqual([])
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('an end that overtakes the first turn start', SESSION, async ($, on) => {
    const f = fixture(on)
    await f.begin($, 'startup', path)
    await f.clock.advance(1500)
    const gate = hold()
    f.seen.holdId = gate.wait
    const starting = $.turn.start({ turnId: 't1', text: 'first turn' })
    await gate.reached
    await $.session.end({ sessionId: 's1', reason: 'other' } as never)
    gate.release()
    await starting
    expect(f.seen.releaseBodies).toEqual([])
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('a first turn before the transcript is written', SESSION, async ($, on) => {
    const f = fixture(on)
    await f.begin($, 'startup', path)
    await f.clock.advance(1500)
    await $.turn.start({ turnId: 't1', text: 'work' })
    await f.clock.settle()
    await $.session.end({ sessionId: 's1', reason: 'other' } as never)
    expect(f.seen.releaseBodies).toEqual([])
    f.seen.stopped = true; await f.clock.advance(2000)
  })
})

// Claude Code gives the session that /clear starts the last one's custom
// title (docs: sessions, /clear), in the hook input and in its transcript, and
// gives it again at a resume.
describe('the name of a session nobody typed into', () => {
  const start = async (on: any, $: any, source: string, title?: string) => {
    const f = fixture(on)
    on('command.run', () => ({ value: undefined }))
    on('classic.UserPromptSubmit', () => ({}))
    f.write('s1', row('custom-title', 's1', { customTitle: 'api work' }))
    await again(f, $, source, title)
    return f
  }
  const again = async (f: any, $: any, source: string, title?: string) => {
    await $.classic.SessionStart({ source, session_id: 's1', session_title: title, transcript_path: '/p/s1.jsonl' } as never)
    await $.session.start({ cwd: '/tmp', surface: 'terminal', isInteractive: true })
    await f.clock.settle()
  }
  const last = (f: any) => { const a = f.seen.reports.at(-1).activity; return [a.name, a.nameSource] }
  const stop = async (f: any) => { f.seen.stopped = true; await f.clock.advance(2000) }

  for (const [source, title] of [['clear', 'api work'], ['resume', 'api work'], ['resume', undefined], ['startup', undefined]] as const) {
    test('a kept title is reported only beside a turn: ' + source + (title ? '' : ', in the transcript alone'), SESSION, async ($, on) => {
      const f = await start(on, $, source, title)
      // Each owner input reads the transcript again.
      f.append('s1', row('custom-title', 's1', { customTitle: 'api work' }))
      f.seen.ownerInput = { id: 'inp_1', text: 'hi' }
      await f.clock.advance(3000)
      expect(f.seen.inputs.includes('sending')).toBe(true)
      expect(f.seen.reports.length > 0).toBe(true)
      expect(f.seen.reports.every((r: any) => r.activity.name === null)).toBe(true)
      await $.turn.start({ text: 'go', turnId: 't1' })
      await f.clock.settle()
      expect(last(f)).toEqual(['api work', 'user'])
      await stop(f)
    })
  }

  test('a session of /clear that is resumed still has no name of its own', SESSION, async ($, on) => {
    const f = await start(on, $, 'clear', 'api work')
    await $.session.end({ sessionId: 's1', reason: 'exit' } as never)
    await f.clock.advance(1500)
    await again(f, $, 'resume', 'api work')
    await f.clock.advance(1500)
    expect(f.seen.registrations.length > 1).toBe(true)
    expect(f.seen.reports.every((r: any) => r.activity.name === null)).toBe(true)
    await stop(f)
  })

  test('a /rename after /clear is this session\'s name, also the same one', SESSION, async ($, on) => {
    const f = await start(on, $, 'clear', 'api work')
    expect(last(f)).toEqual([null, null])
    await $.command.run({ command: 'rename', args: 'api work' } as never)
    await f.clock.settle()
    expect(last(f)).toEqual(['api work', 'user'])
    await stop(f)
  })

  test('a title given at the start is this session\'s name', SESSION, async ($, on) => {
    const f = await start(on, $, 'startup', 'api work')
    expect(last(f)).toEqual(['api work', 'user'])
    await stop(f)
  })
})
