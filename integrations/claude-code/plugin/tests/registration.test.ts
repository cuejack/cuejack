import { describe, expect, mock, test } from 'claude-code/testing'
import { failureStatus, httpFailure } from '../hooks/logic.js'

const SESSION = { timeoutMs: 30_000 }
const reply = (status: number, body: unknown) => ({ value: { status, ok: status < 300, headers: {}, text: JSON.stringify(body) } })

function fixture(on: any, options: any = {}) {
  if (options.env) on('env.get', options.env)
  else mock.env(on, {})
  mock.store(on)
  const clock = mock.clock(on)
  const seen = { sid: 's1', ids: 0, registrations: [] as any[], polls: 0, statuses: [] as (string | undefined)[], stopped: false }
  on('session.id', options.identity ?? (() => { seen.ids++; return { value: seen.sid } }))
  on('session.messages', options.messages ?? (() => ({ value: [] })))
  on('command.register', options.command ?? (() => ({ value: undefined })))
  on('ui.log', () => ({ value: undefined }))
  on('session.start', options.start ?? (($: any, e: any) => ({ cwd: e.cwd })))
  on('session.end', ($: any, e: any) => ({ sessionId: e.sessionId }))
  on('ui.status', ($: any, e: any) => { seen.statuses.push(e.text); return { value: undefined } })
  let request = async (path: string, e: any): Promise<any> => {
    if (path === '/v1/waiters') { seen.registrations.push(JSON.parse(e.init.body)); return reply(200, {}) }
    if (path === '/v1/waiters/poll') {
      seen.polls++
      if (seen.stopped) return reply(409, {})
      await clock.sleep(1000)
      return reply(200, { notices: [] })
    }
    return reply(200, { tasks: [], profiles: [], providers: [] })
  }
  on('http.fetch', ($: any, e: any) => request(e.url.replace('http://cuejack', '').replace(/\?.*$/, ''), e))
  return { clock, seen, requests: (f: typeof request) => { const prior = request; request = f; return prior } }
}
const begin = ($: any) => $.session.start({ cwd: '/tmp', surface: 'terminal', isInteractive: true })

describe('registration recovery', () => {
  test('a stalled history read and UI command do not delay registration or polling', SESSION, async ($, on) => {
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    const { clock, seen } = fixture(on, {
      messages: async () => { await gate; return { value: [] } },
      command: async () => { await gate; return { value: undefined } },
    })
    await begin($); await clock.settle()
    expect(seen.registrations.length).toBe(1)
    expect(seen.polls).toBe(1)
    release(); seen.stopped = true; await clock.advance(1000)
  })

  test('a rejected bootstrap environment read and identity retry in the same runner', SESSION, async ($, on) => {
    let envReads = 0, idReads = 0
    const { clock, seen } = fixture(on, {
      env: ($: any, e: any) => e.name === 'CUEJACK_ROLE' && ++envReads === 1 ? { deny: 'host not ready' } : { value: undefined },
      identity: () => ++idReads === 1 ? { deny: 'identity not ready' } : { value: 's1' },
    })
    await begin($); await clock.advance(8000)
    expect(envReads > 1).toBe(true)
    expect(idReads > 1).toBe(true)
    expect(seen.registrations.length).toBe(1)
    seen.stopped = true; await clock.advance(1000)
  })

  for (const [label, failure, expected] of [
    ['policy check', () => ({ deny: "cuejack: $.http.fetch: refused: Couldn't verify your organization's policy" }), 'Claude Code could not check its policy; check its login and network.'],
    ['policy', () => ({ deny: "cuejack: $.http.fetch: refused: this is disabled by your organization's policy" }), 'Claude Code refused the request; check its policy.'],
    ['login', () => ({ deny: 'cuejack: $.http.fetch: refused: OAuth token revoked; run /login' }), 'Claude Code refused the request; check its login.'],
    ['transport', () => ({ deny: 'cuejack: $.http.fetch(http://cuejack) failed: ECONNREFUSED' }), 'Cuejack daemon is not reachable.'],
    ['timeout', () => ({ deny: 'cuejack: $.http.fetch(http://cuejack) over /tmp/private.sock aborted: no complete answer within 30000ms' }), 'Cuejack daemon is slow to answer.'],
    ['HTTP', () => reply(403, { code: 'permission_denied', message: 'Registering a waiter needs the agent socket.' }), 'Cuejack daemon refused the request (HTTP 403). Permission denied.'],
  ] as const) {
    test(label + ' failure is named and readiness recovers without a new load', SESSION, async ($, on) => {
      const f = fixture(on)
      let ready = false, failures = 0
      const prior = f.requests(async (path, e) => {
        if (path === '/v1/waiters' && !ready) { failures++; return failure() }
        return prior(path, e)
      })
      await begin($); await f.clock.advance(3000)
      expect(failures).toBe(3)
      if (!f.seen.statuses.some(s => s?.startsWith(expected))) throw new Error('Wrong failure class: ' + JSON.stringify(f.seen.statuses))
      ready = true; await f.clock.advance(5000)
      expect(f.seen.registrations.length).toBe(1)
      expect(f.seen.polls > 0).toBe(true)
      expect(f.seen.statuses[f.seen.statuses.length - 1]).toBe(undefined)
      f.seen.stopped = true; await f.clock.advance(1000)
    })
  }

  test('a daemon restart re-registers after not_found', SESSION, async ($, on) => {
    const f = fixture(on)
    let restarted = false
    const prior = f.requests(async (path, e) => {
      if (path === '/v1/waiters/poll' && !restarted) { restarted = true; return reply(404, { code: 'not_found' }) }
      return prior(path, e)
    })
    await begin($); await f.clock.settle()
    expect(f.seen.registrations.length).toBe(2)
    expect(f.seen.registrations[0].waiter).toBe(f.seen.registrations[1].waiter)
    f.seen.stopped = true; await f.clock.advance(1000)
  })

  for (const resumeSameID of [false, true]) {
    test(resumeSameID ? 'same-id resume registers again with one runner' : '/clear registers the new identity', SESSION, async ($, on) => {
      const { clock, seen } = fixture(on)
      await begin($); await clock.settle()
      // A duplicate start does not start another delivery loop.
      await begin($); await clock.settle()
      expect(seen.registrations.length).toBe(1)
      expect(seen.polls).toBe(1)
      await $.session.end({ sessionId: 's1', reason: 'clear' } as never)
      if (!resumeSameID) seen.sid = 's2'
      await begin($); await clock.advance(1000)
      expect(seen.registrations.length).toBe(2)
      expect(seen.registrations[1].originator).toBe('claude:' + seen.sid)
      expect(seen.polls).toBe(2)
      seen.stopped = true; await clock.advance(1000)
    })
  }

  test('a start overtaken by session.end cannot revive its ended session', SESSION, async ($, on) => {
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    const { clock, seen } = fixture(on, { start: async ($: any, e: any) => { await gate; return { cwd: e.cwd } } })
    const started = begin($); await clock.settle()
    await $.session.end({ sessionId: 's1', reason: 'clear' } as never)
    release(); await started; await clock.settle()
    expect(seen.registrations.length).toBe(0)
  })

  test('history that finishes after /clear cannot enter the resumed identity', SESSION, async ($, on) => {
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    let reads = 0
    const f = fixture(on, { messages: async () => { const read = ++reads; if (read === 1) await gate; return { value: [{ role: 'user', text: read === 1 ? 'old prompt' : 'new prompt', toolUses: [] }] } } })
    const reports: any[] = []
    const prior = f.requests(async (path, e) => {
      if (path === '/v1/agents/observe') reports.push(JSON.parse(e.init.body))
      return prior(path, e)
    })
    await begin($); await f.clock.settle()
    await $.session.end({ sessionId: 's1', reason: 'clear' } as never)
    f.seen.sid = 's2'; await begin($); await f.clock.advance(1000)
    release(); await f.clock.settle()
    expect(f.seen.registrations.length).toBe(2)
    expect(reports.some(r => r.activity?.prompt === 'old prompt')).toBe(false)
    f.seen.stopped = true; await f.clock.advance(1000)
  })

  test('a poll from before a same-id resume cannot deliver in the resumed session', SESSION, async ($, on) => {
    const f = fixture(on)
    let release = () => {}, polls = 0, submits = 0
    const gate = new Promise<void>(resolve => { release = resolve })
    on('prompt.submit', () => { submits++; return { text: 'unexpected' } })
    const prior = f.requests(async (path, e) => {
      if (path === '/v1/waiters/poll') {
        if (++polls > 1) return reply(409, {})
        await gate
        return reply(200, { notices: [{ id: 'old', routeVersion: 1 }], text: 'old notice', digest: 'old' })
      }
      return prior(path, e)
    })
    await begin($); await f.clock.settle()
    await $.session.end({ sessionId: 's1', reason: 'clear' } as never)
    await begin($); release(); await f.clock.advance(2000)
    expect(submits).toBe(0)
    expect(f.seen.registrations.length).toBe(2)
  })

  test('same-id resume rebuilds and reports its history once in the new epoch', SESSION, async ($, on) => {
    let reads = 0, restart = false
    const f = fixture(on, { messages: () => ({ value: [{ role: 'user', text: 'history-' + (++reads), toolUses: [] }] }) })
    on('classic.SessionStart', () => ({}))
    const reports: any[] = []
    const prior = f.requests(async (path, e) => {
      if (path === '/v1/agents/observe') reports.push(JSON.parse(e.init.body))
      if (path === '/v1/waiters/poll' && restart) { restart = false; return reply(404, {}) }
      return prior(path, e)
    })
    await begin($); await f.clock.settle()
    expect(reads).toBe(1)
    expect(reports.some(r => r.activity?.prompt === 'history-1')).toBe(true)
    // Re-registration within the epoch must not schedule another rebuild.
    restart = true; await f.clock.advance(1000)
    expect(f.seen.registrations.length).toBe(2)
    expect(reads).toBe(1)
    await $.session.end({ sessionId: 's1', reason: 'clear' } as never)
    await begin($)
    await $.classic.SessionStart({ source: 'resume', session_id: 's1' } as never)
    await f.clock.advance(1000)
    expect(reads).toBe(2)
    expect(reports.some(r => r.originator === 'claude:s1' && r.activity?.prompt === 'history-2')).toBe(true)
    f.seen.stopped = true; await f.clock.advance(1000)
  })

  // The daemon's fence: a poll from another waiter than the newest is a
  // conflict (409) while that waiter holds the session, not found (404)
  // once it released it. A registration replaces the waiter; a reclaim
  // only while the waiter is its own, released or none.
  // onPoll(body, fence) runs before a poll is answered and may answer it.
  function fenced(f: any, onPoll: (body: any, fence: any) => any = () => undefined) {
    const fence = { waiter: '', released: false, refused: 0, usage: [] as number[], observe: [] as number[], reclaims: [] as number[] }
    f.requests(async (path: string, e: any) => {
      const body = e.init?.body ? JSON.parse(e.init.body) : {}
      if (path === '/v1/waiters') {
        f.seen.registrations.push(body)
        if (body.reclaim) {
          const held = fence.waiter && fence.waiter !== body.waiter && !fence.released
          fence.reclaims.push(held ? 409 : 200)
          if (held) return reply(409, { code: 'conflict' })
        }
        fence.waiter = body.waiter; fence.released = false
        return reply(200, {})
      }
      if (path === '/v1/waiters/poll') {
        f.seen.polls++
        const answer = await onPoll(body, fence)
        if (answer) return answer
        if (body.waiter !== fence.waiter) { fence.refused++; return reply(fence.released ? 404 : 409, { code: fence.released ? 'not_found' : 'conflict' }) }
        if (fence.released) return reply(404, { code: 'not_found' })
        await f.clock.sleep(1000)
        return reply(200, { notices: [] })
      }
      if (path === '/v1/agents/usage' || path === '/v1/agents/observe') {
        const status = body.waiter === fence.waiter && !fence.released ? 200 : 409
        fence[path === '/v1/agents/usage' ? 'usage' : 'observe'].push(status)
        const answer = reply(status, {})
        return f.hold ? f.hold(path, answer) : answer
      }
      return reply(200, { tasks: [], profiles: [], providers: [] })
    })
    return fence
  }

  test('a load that yielded registers again once the newer load released the session, and reports usage again', SESSION, async ($, on) => {
    const f = fixture(on)
    const fence = fenced(f)
    on('session.measure', ($: any, e: any) => ({ changed: e.changed }))
    const measure = async (percentUsed: number) => {
      await $.session.measure({ context: {}, rateLimits: [{ kind: 'five_hour', percentUsed }], changed: ['rateLimits'] } as never)
      await f.clock.settle()
    }
    await begin($); await f.clock.settle()
    expect(f.seen.registrations.length).toBe(1)
    const own = f.seen.registrations[0].waiter
    // Load B of the same session registers: this load's next poll conflicts.
    fence.waiter = 'load-b'
    await f.clock.advance(60_000)
    expect(f.seen.registrations.length).toBe(1)
    expect(fence.waiter).toBe('load-b')
    const refused = fence.refused
    expect(refused >= 2 && refused <= 14).toBe(true) // it watches at a bounded pace
    await measure(40)
    expect(fence.usage).toEqual([409]) // B's waiter serves the session's usage
    // B ends and releases: this load registers its own waiter again.
    fence.released = true
    await f.clock.advance(10_000)
    expect(f.seen.registrations.length).toBe(2)
    expect(f.seen.registrations[1].waiter).toBe(own)
    expect(f.seen.registrations[1].originator).toBe('claude:s1')
    expect(fence.waiter).toBe(own)
    expect(fence.released).toBe(false)
    await measure(100)
    expect(fence.usage).toEqual([409, 200])
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  // A second load of a running session can send an activity report (a
  // title it read) before it registers; that 409 must not yield it, or it
  // never registers and the older load keeps the session. A conflict means another load holds
  // the session only for a request sent while this load held its own
  // registration of that session id in that epoch.
  test('a conflict of a request sent before the load registered the session does not yield: the load registers and takes the session', SESSION, async ($, on) => {
    const f: any = fixture(on)
    on('command.run', () => ({ value: undefined }))
    const fence = fenced(f)
    fence.waiter = 'load-a' // the older load of the same session holds it
    await $.command.run({ command: 'rename', args: 'renamed' } as never)
    await f.clock.settle()
    const early = fence.observe.length
    expect(early >= 1 && fence.observe.every(s => s === 409)).toBe(true)
    expect(f.seen.registrations.length).toBe(0)
    await begin($); await f.clock.settle()
    expect(f.seen.registrations.length).toBe(1)
    expect(f.seen.registrations[0].reclaim).toBeUndefined()
    expect(fence.waiter).toBe(f.seen.registrations[0].waiter) // the newest load wins
    await f.clock.advance(3000)
    expect(fence.refused).toBe(0) // its polls are served
    expect(fence.observe.slice(early)).toContain(200) // the report goes out under the registration
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  // A registration without an answer (the connection closed) may have
  // committed: the load may hold the session. Its next registration of that
  // session id in that epoch is a reclaim, and a conflict after it yields,
  // so a newer load that registered meanwhile keeps the session.
  test('a registration whose answer was lost: a newer load that registered meanwhile keeps the session', SESSION, async ($, on) => {
    const f: any = fixture(on)
    on('command.run', () => ({ value: undefined }))
    const fence = fenced(f)
    let lose = true
    const inner = f.requests(async (path: string, e: any) => {
      if (path !== '/v1/waiters' || !lose) return inner(path, e)
      lose = false
      await inner(path, e) // the daemon commits the registration
      return { deny: 'cuejack: $.http.fetch: ConnectionClosed' }
    })
    await begin($); await f.clock.settle()
    const own = f.seen.registrations[0].waiter
    expect(fence.waiter).toBe(own)
    fence.waiter = 'load-b' // B registers while this load backs off
    await $.command.run({ command: 'rename', args: 'renamed' } as never)
    await f.clock.settle()
    expect(fence.observe[0]).toBe(409)
    await f.clock.advance(30_000)
    expect(fence.waiter).toBe('load-b')
    expect(f.seen.registrations.slice(1).every((r: any) => r.reclaim === true)).toBe(true)
    // B ends and releases: this load reclaims the session.
    fence.released = true
    await f.clock.advance(10_000)
    expect(fence.waiter).toBe(own)
    expect(fence.released).toBe(false)
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  // A load that holds the session registers again when its cwd or
  // transcript changes. A newer load can have registered since its last
  // poll: that registration is a reclaim too, so it never replaces the
  // newer load's waiter.
  test('a registration again for a changed cwd does not replace a newer load that registered since the last poll', SESSION, async ($, on) => {
    const f: any = fixture(on)
    const fence = fenced(f)
    await begin($); await f.clock.settle()
    const own = f.seen.registrations[0].waiter
    expect(fence.waiter).toBe(own) // its poll is in flight, served
    fence.waiter = 'load-b'
    await $.session.start({ cwd: '/other', surface: 'terminal', isInteractive: true })
    await f.clock.advance(30_000)
    expect(fence.waiter).toBe('load-b')
    expect(f.seen.registrations.slice(1).every((r: any) => r.reclaim === true && r.cwd === '/other')).toBe(true)
    fence.released = true
    await f.clock.advance(10_000)
    expect(fence.waiter).toBe(own)
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  test('a not-found poll is an earlier read: a load that registered after it keeps the session', SESSION, async ($, on) => {
    const f = fixture(on)
    let overtake = false
    const fence = fenced(f, (body, fence) => {
      if (!overtake || body.waiter === 'load-c') return
      // This poll reads B's release; C registers before the answer arrives.
      overtake = false
      fence.waiter = 'load-c'; fence.released = false
      return reply(404, { code: 'not_found' })
    })
    await begin($); await f.clock.settle()
    const own = f.seen.registrations[0].waiter
    fence.waiter = 'load-b'
    await f.clock.advance(10_000)
    fence.released = true; overtake = true
    await f.clock.advance(30_000)
    expect(fence.waiter).toBe('load-c')
    expect(fence.reclaims[0]).toBe(409)
    expect(f.seen.registrations.slice(1).every((r: any) => r.reclaim === true && r.waiter === own)).toBe(true)
    // C ends and releases: the load reclaims the session.
    fence.released = true
    await f.clock.advance(10_000)
    expect(fence.waiter).toBe(own)
    expect(fence.reclaims[fence.reclaims.length - 1]).toBe(200)
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  test('a conflict at a delivery re-read yields: a changed cwd does not register over the newer load', SESSION, async ($, on) => {
    const f = fixture(on)
    let polls = 0
    const fence = fenced(f, async (body, fence) => {
      if (body.waiter !== fence.waiter) return
      polls++
      if (polls === 2) return reply(200, { notices: [{ id: 'ntc_1', routeVersion: 1, kind: 'result' }], digest: 'dgt_1', text: 'R\n(digest dgt_1)' })
      if (polls === 3) {
        // B takes the session before the delivery's re-read, and a
        // same-id start changes the cwd.
        fence.waiter = 'load-b'
        await $.session.start({ cwd: '/other', surface: 'terminal', isInteractive: true })
        return reply(409, { code: 'conflict' })
      }
    })
    await begin($); await f.clock.advance(60_000)
    expect(polls >= 3).toBe(true)
    expect(f.seen.registrations.length).toBe(1)
    expect(fence.waiter).toBe('load-b')
  })

  // A conflict yields only in the session id and epoch its request was made
  // under: a re-read's 409 that arrives after the session ended and the
  // same id resumed leaves the new epoch's registration as usual.
  test('a conflict of an ended epoch changes nothing: the same id resumed registers as usual', SESSION, async ($, on) => {
    const f = fixture(on)
    let polls = 0, release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    const fence = fenced(f, async (body, fence) => {
      if (body.waiter !== fence.waiter) return
      polls++
      if (polls === 2) return reply(200, { notices: [{ id: 'ntc_1', routeVersion: 1, kind: 'result' }], digest: 'dgt_1', text: 'R\n(digest dgt_1)' })
      if (polls === 3) {
        // B takes the session; the delivery re-read's conflict is held.
        fence.waiter = 'load-b'
        await gate
        return reply(409, { code: 'conflict' })
      }
    })
    await begin($); await f.clock.advance(10_000)
    expect(polls).toBe(3)
    const own = f.seen.registrations[0].waiter
    await $.session.end({ sessionId: 's1', reason: 'resume' } as never)
    await begin($)
    release(); await f.clock.advance(10_000)
    expect(f.seen.registrations.length).toBe(2)
    expect(f.seen.registrations[1].waiter).toBe(own)
    expect(f.seen.registrations[1].reclaim).toBe(undefined)
    expect(fence.waiter).toBe(own)
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  test('a conflict at the claim offers yields: a changed cwd does not register over the newer load', SESSION, async ($, on) => {
    const f = fixture(on)
    on('classic.SessionStart', () => ({}))
    const fence = fenced(f)
    let offers = 0
    const prior = f.requests(async (path, e) => {
      if (path !== '/v1/waiters/offers') return prior(path, e)
      if (++offers > 1) return reply(200, { tasks: [] })
      // B takes the session while a same-id start changes the cwd.
      fence.waiter = 'load-b'
      await $.session.start({ cwd: '/other', surface: 'terminal', isInteractive: true })
      return reply(409, { code: 'conflict' })
    })
    await $.classic.SessionStart({ source: 'fork', session_id: 's1' } as never)
    await begin($); await f.clock.advance(60_000)
    expect(offers).toBe(1)
    expect(f.seen.registrations.length).toBe(1)
    expect(fence.waiter).toBe('load-b')
    fence.released = true; await f.clock.advance(10_000)
    expect(f.seen.registrations.length).toBe(2)
    expect(f.seen.registrations[1].cwd).toBe('/other')
    expect(fence.waiter).toBe(f.seen.registrations[0].waiter)
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  // Effects are ordered by dispatch: a served poll sent before a conflict
  // of a background report does not end the yield that conflict set.
  for (const kind of ['usage', 'observe'] as const) {
    test((kind === 'usage' ? 'a usage' : 'an activity') + ' report conflict yields: a served poll sent before it does not register over the newer load', SESSION, async ($, on) => {
      const f: any = fixture(on)
      on('session.measure', ($: any, e: any) => ({ changed: e.changed }))
      on('command.run', () => ({ value: undefined }))
      let hold = false, held = false, release = () => {}
      const gate = new Promise<void>(resolve => { release = resolve })
      const fence = fenced(f, async (body, fence) => {
        if (!hold || body.waiter !== fence.waiter) return
        hold = false; held = true
        await gate // A's waiter served this poll; its answer is late
        return reply(200, { notices: [] })
      })
      await begin($); await f.clock.settle()
      const own = f.seen.registrations[0].waiter
      hold = true; await f.clock.advance(2000)
      expect(held).toBe(true)
      fence.waiter = 'load-b'
      if (kind === 'usage') await $.session.measure({ context: {}, rateLimits: [{ kind: 'five_hour', percentUsed: 40 }], changed: ['rateLimits'] } as never)
      else await $.command.run({ command: 'rename', args: 'renamed' } as never)
      await f.clock.settle()
      expect(fence[kind]).toEqual([409])
      await $.session.start({ cwd: '/other', surface: 'terminal', isInteractive: true })
      release(); await f.clock.advance(30_000)
      expect(f.seen.registrations.length).toBe(1)
      expect(fence.waiter).toBe('load-b')
      // B releases: the load reclaims with the new cwd.
      fence.released = true; await f.clock.advance(10_000)
      expect(f.seen.registrations.length).toBe(2)
      expect(f.seen.registrations[1].cwd).toBe('/other')
      expect(fence.waiter).toBe(own)
      fence.waiter = 'gone'; await f.clock.advance(1000)
    })
  }

  test('a usage conflict sent before a reclaim stops nothing: usage reports go on under the new registration', SESSION, async ($, on) => {
    const f: any = fixture(on)
    on('session.measure', ($: any, e: any) => ({ changed: e.changed }))
    const measure = async (percentUsed: number) => {
      await $.session.measure({ context: {}, rateLimits: [{ kind: 'five_hour', percentUsed }], changed: ['rateLimits'] } as never)
      await f.clock.settle()
    }
    const fence = fenced(f)
    let release = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    let holding = true
    f.hold = async (path: string, answer: any) => {
      if (path !== '/v1/agents/usage' || !holding) return answer
      holding = false
      await gate // the refusal, sent while B held the session, is late
      return answer
    }
    await begin($); await f.clock.settle()
    const own = f.seen.registrations[0].waiter
    fence.waiter = 'load-b'
    await f.clock.advance(10_000)
    await measure(40)
    expect(fence.usage).toEqual([409])
    // B releases and the load reclaims before the refusal arrives.
    fence.released = true; await f.clock.advance(10_000)
    expect(fence.waiter).toBe(own)
    expect(fence.reclaims[fence.reclaims.length - 1]).toBe(200)
    release(); await f.clock.settle()
    await measure(100)
    await f.clock.advance(120_000)
    expect(fence.usage[fence.usage.length - 1]).toBe(200)
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  test('a late older conflict keeps the newer one: a served poll sent between them does not register over the newer load', SESSION, async ($, on) => {
    const f: any = fixture(on)
    on('session.measure', ($: any, e: any) => ({ changed: e.changed }))
    on('command.run', () => ({ value: undefined }))
    const gate = () => { let open = () => {}; const p = new Promise<void>(resolve => { open = resolve }); return { p, open } }
    const pollGate = gate(), observeGate = gate()
    let holdPoll = false, heldPoll = false, observes = 0
    const fence = fenced(f, async (body, fence) => {
      if (!holdPoll || body.waiter !== fence.waiter) return
      holdPoll = false; heldPoll = true
      await pollGate.p // A's waiter served this poll; its answer comes last
      return reply(200, { notices: [] })
    })
    const prior = f.requests(async (path: string, e: any) => {
      if (path === '/v1/agents/observe' && ++observes === 1) {
        await observeGate.p // the daemon reads this report only after B registered
      }
      return prior(path, e)
    })
    await begin($); await f.clock.settle()
    // Dispatch order: observe, poll, usage.
    await $.command.run({ command: 'rename', args: 'renamed' } as never)
    await f.clock.settle()
    holdPoll = true; await f.clock.advance(2000)
    expect(heldPoll).toBe(true)
    fence.waiter = 'load-b'
    await $.session.measure({ context: {}, rateLimits: [{ kind: 'five_hour', percentUsed: 40 }], changed: ['rateLimits'] } as never)
    await f.clock.settle()
    expect(fence.usage).toEqual([409]) // the newest conflict arrives first
    observeGate.open(); await f.clock.settle()
    expect(fence.observe).toEqual([409]) // the older conflict arrives second
    await $.session.start({ cwd: '/other', surface: 'terminal', isInteractive: true })
    pollGate.open(); await f.clock.advance(30_000)
    expect(f.seen.registrations.length).toBe(1)
    expect(fence.waiter).toBe('load-b')
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  test('a usage conflict sent while a reclaim was pending stops nothing: it belongs to the previous registration', SESSION, async ($, on) => {
    const f: any = fixture(on)
    on('session.measure', ($: any, e: any) => ({ changed: e.changed }))
    const measure = async (percentUsed: number) => {
      await $.session.measure({ context: {}, rateLimits: [{ kind: 'five_hour', percentUsed }], changed: ['rateLimits'] } as never)
      await f.clock.settle()
    }
    const gate = () => { let open = () => {}; const p = new Promise<void>(resolve => { open = resolve }); return { p, open } }
    const reclaimGate = gate(), usageGate = gate()
    let holdReclaim = false, heldReclaim = false, holdUsage = true
    const fence = fenced(f)
    const prior = f.requests(async (path: string, e: any) => {
      if (path === '/v1/waiters' && holdReclaim && JSON.parse(e.init.body).reclaim) {
        holdReclaim = false; heldReclaim = true
        await reclaimGate.p // the daemon takes the reclaim only after C released
      }
      return prior(path, e)
    })
    f.hold = async (path: string, answer: any) => {
      if (path !== '/v1/agents/usage' || !holdUsage) return answer
      holdUsage = false
      await usageGate.p // C's refusal of the report arrives after the reclaim
      return answer
    }
    await begin($); await f.clock.settle()
    const own = f.seen.registrations[0].waiter
    fence.waiter = 'load-b'
    await f.clock.advance(10_000)
    // B releases: the load sends a reclaim, which waits.
    holdReclaim = true; fence.released = true
    await f.clock.advance(10_000)
    expect(heldReclaim).toBe(true)
    // C registers; a usage report sent now is refused for C.
    fence.waiter = 'load-c'; fence.released = false
    await measure(40)
    expect(fence.usage).toEqual([409])
    // C releases, the reclaim succeeds, then the refusal arrives.
    fence.released = true
    reclaimGate.open(); await f.clock.settle()
    expect(fence.waiter).toBe(own)
    expect(fence.reclaims[fence.reclaims.length - 1]).toBe(200)
    usageGate.open(); await f.clock.settle()
    await measure(100)
    await f.clock.advance(120_000)
    expect(fence.usage[fence.usage.length - 1]).toBe(200)
    fence.waiter = 'gone'; await f.clock.advance(1000)
  })

  test('a yielded load never takes the session from a live newer load, even after another start event', SESSION, async ($, on) => {
    const f = fixture(on)
    const fence = fenced(f)
    await begin($); await f.clock.settle()
    fence.waiter = 'load-b' // B registered after this load's first registration
    await f.clock.advance(10_000)
    await begin($); await f.clock.advance(120_000)
    expect(f.seen.registrations.length).toBe(1)
    expect(fence.waiter).toBe('load-b')
  })
})

describe('registration diagnostic values', () => {
  const host = 'Claude Code refused the request.'
  const http = 'Cuejack daemon refused the request (HTTP 400).'
  for (const [name, reason] of [
    ['single quotes', "Invalid credential 'review-secret'"],
    ['lowercase assignment', 'Environment token=review-env'],
    ['escaped quotes', 'Bad "private prompt with \\\" secret-tail"'],
    ['mixed values', 'Bad "private prompt" sk-secret123 CUEJACK_SECRET=private https://host/private /Users/private'],
  ]) {
    test('host free text is never forwarded: ' + name, () => {
      expect(failureStatus(new Error('cuejack: $.http.fetch: refused: ' + reason))).toBe(host)
      expect(failureStatus(new Error(reason))).toBe(host)
      expect(failureStatus(new Error('cuejack: $.http.fetch: refused: OAuth token revoked; ' + reason))).toBe('Claude Code refused the request; check its login.')
      expect(failureStatus(new Error("cuejack: $.http.fetch: refused: Couldn't verify your organization's policy; " + reason))).toBe('Claude Code could not check its policy; check its login and network.')
      expect(failureStatus(new Error("cuejack: $.http.fetch: refused: disabled by your organization's policy; " + reason))).toBe('Claude Code refused the request; check its policy.')
    })
    test('daemon free text is never forwarded: ' + name, () => {
      expect(failureStatus(httpFailure({ status: 400, text: JSON.stringify({ message: reason }) }))).toBe(http)
      expect(failureStatus(httpFailure({ status: 400, text: JSON.stringify({ code: reason, message: reason }) }))).toBe(http)
      expect(failureStatus(httpFailure({ status: 400, text: JSON.stringify({ code: 'permission_denied', message: reason }) }))).toBe(http + ' Permission denied.')
    })
  }
  test('only exact daemon-owned reason texts are shown', () => {
    const reason = 'The cwd must be an absolute, clean path.'
    expect(failureStatus(httpFailure({ status: 400, text: JSON.stringify({ message: reason }) }))).toBe(http + ' ' + reason)
    expect(failureStatus(httpFailure({ status: 400, text: JSON.stringify({ message: reason + " 'private'" }) }))).toBe(http)
    expect(failureStatus(httpFailure({ status: 500, text: '<html>private response</html>' }))).toBe('Cuejack daemon refused the request (HTTP 500).')
  })
  test('a timeout says the daemon is slow', () => {
    for (const e of [
      new Error('cuejack: $.http.fetch(http://cuejack) over /tmp/private.sock aborted: no complete answer within 30000ms'),
      new Error('cuejack: $.http.fetch(http://cuejack) failed: ETIMEDOUT: connect ETIMEDOUT'),
      Object.assign(new Error('read'), { code: 'ETIMEDOUT' }),
      new Error('the request timed out'),
    ]) expect(failureStatus(e)).toBe('Cuejack daemon is slow to answer.')
  })
  test('no policy verdict names the login and network, not the policy', () => {
    const check = 'Claude Code could not check its policy; check its login and network.'
    const policy = 'Claude Code refused the request; check its policy.'
    expect(failureStatus(new Error("cuejack: $.http.fetch: refused: Couldn't verify your organization's policy. Try again."))).toBe(check)
    expect(failureStatus(new Error("cuejack: $.http.fetch: refused: Couldn't load your organization's policy"))).toBe(check)
    expect(failureStatus(new Error("cuejack: $.http.fetch: refused: Web fetch is disabled by your organization's policy"))).toBe(policy)
    expect(failureStatus(new Error('cuejack: $.http.fetch: refused: nonessential network traffic is disabled'))).toBe(policy)
  })
  test('a missing or refused socket says the daemon is not reachable', () => {
    for (const e of [
      new Error('cuejack: $.http.fetch(http://cuejack) over /tmp/private.sock failed: ENOENT: no such file or directory'),
      new Error('cuejack: $.http.fetch(http://cuejack) failed: ECONNREFUSED'),
      Object.assign(new Error('connect'), { code: 'ENOENT' }),
    ]) expect(failureStatus(e)).toBe('Cuejack daemon is not reachable.')
  })
  test('transport diagnostics are fixed, and host refusals take priority', () => {
    expect(failureStatus(new Error('cuejack: $.http.fetch: refused: request timed out'))).toBe(host)
    expect(failureStatus(new Error('cuejack: $.http.fetch: refused: policy request failed: ENOTFOUND'))).toBe(host)
    expect(failureStatus(new Error('cuejack: $.http.fetch(http://cuejack) over /tmp/private.sock failed: ConnectionClosed'))).toBe('Cuejack daemon is not reachable.')
  })
})

// A headless session (`claude -p`, stream-json, the SDK): its host ends the
// process only after every fetch in flight returns.
describe('headless sessions', () => {
  // The daemon holds a poll for its wait, looking every 250 ms, as
  // service.Poll does, and hands pending notices over until they are acked. inFlight counts the fetches
  // that have not returned.
  const daemon = ($t: any, on: any, f: ReturnType<typeof fixture>) => {
    const d = { waits: [] as string[], inFlight: 0, pending: [] as any[], submits: [] as string[], acks: [] as any[], releases: [] as any[] }
    on('turn.start', ($: any, e: any) => ({ turnId: e.turnId }))
    on('turn.complete', () => ({ text: '' }))
    on('prompt.submit', async ($: any, e: any) => {
      d.submits.push(e.text)
      // The host runs the submitted prompt: the turn that shows the digest.
      const turnId = 'turn-' + d.submits.length
      await $t.turn.start({ text: e.text, turnId })
      await $t.turn.complete({ turnId, reason: 'answer', answer: '' })
      return { text: e.text }
    })
    f.requests(async (path, e) => {
      d.inFlight++
      try {
        const body = JSON.parse(e.init?.body ?? '{}')
        if (path === '/v1/waiters') { f.seen.registrations.push(body); return reply(200, { live: true }) }
        if (path === '/v1/waiters/release') { d.releases.push(body); return reply(200, { released: true }) }
        if (path === '/v1/notices/ack') { d.acks.push(...body.refs); d.pending = []; return reply(200, {}) }
        if (path === '/v1/waiters/poll') {
          if (f.seen.stopped) return reply(409, {})
          const wait = /wait=(\d+)s/.exec(e.url)![1]
          if (body.inputs) d.waits.push(wait + 's')
          if (body.inputs) for (let t = 0; t < Number(wait) * 1000 && !d.pending.length; t += 250) await f.clock.sleep(250)
          if (d.pending.length) return reply(200, { notices: d.pending, digest: 'dgt_ab', text: 'A notice\n(digest dgt_ab)' })
          return reply(200, { notices: [] })
        }
        return reply(200, { tasks: [], profiles: [], providers: [] })
      } finally {
        d.inFlight--
      }
    })
    return d
  }

  test('a headless session never holds a poll; a sleep paces it', SESSION, async ($, on) => {
    const f = fixture(on)
    const d = daemon($, on, f)
    await $.session.start({ cwd: '/tmp', surface: null, isInteractive: false })
    await f.clock.advance(5000)
    expect(d.waits.length >= 4 && d.waits.length <= 7).toBe(true)
    expect(d.waits.every(w => w === '0s')).toBe(true)
    f.seen.stopped = true; await f.clock.advance(2000)
  })

  test('an interactive session keeps the long poll', SESSION, async ($, on) => {
    const f = fixture(on)
    const d = daemon($, on, f)
    await begin($); await f.clock.advance(5000)
    expect(d.waits).toEqual(['20s'])
    f.seen.stopped = true; await f.clock.advance(20_000)
  })

  // The end is not held, and nothing is lost on the way: the last notice is
  // shown and acked once, and the ending session releases its waiter.
  test('a headless session ends with no fetch in flight, its last notice shown and its waiter released', SESSION, async ($, on) => {
    const f = fixture(on)
    const d = daemon($, on, f)
    const transcript = JSON.stringify({ type: 'user', sessionId: 's1', message: { content: 'work' } }) + '\n'
    on('classic.SessionStart', () => ({}))
    on('fs.exists', () => ({ value: true }))
    on('fs.stat', () => ({ value: { size: transcript.length, mtimeMs: 1, kind: 'file', isLink: false } }))
    on('fs.read', () => ({ value: transcript }))
    await $.classic.SessionStart({ source: 'startup', session_id: 's1', transcript_path: '/p/s1.jsonl' } as never)
    await $.session.start({ cwd: '/tmp', surface: null, isInteractive: false })
    await f.clock.advance(3000)
    d.pending = [{ id: 'ntc_last', routeVersion: 1 }]
    await f.clock.advance(3000)
    expect(d.submits.length).toBe(1)
    expect(d.submits[0].includes('(digest dgt_ab)')).toBe(true)
    expect(d.acks.map(n => n.id)).toEqual(['ntc_last'])
    expect(d.inFlight).toBe(0)
    await $.session.end({ sessionId: 's1', reason: 'other' } as never)
    expect(d.releases.length).toBe(1)
    expect(d.releases[0].originator).toBe('claude:s1')
    expect(d.releases[0].waiter).toBe(f.seen.registrations[0].waiter)
    expect(d.acks.length).toBe(1)
    f.seen.stopped = true; await f.clock.advance(2000)
  })
})
