// Notice rows (docs/modules/claude-code-notice-rows.md): the transcript row
// of a digest the Mod submitted, drawn from the digest's typed data (`GET
// /v1/digests/{id}`), never from its text. Pure: a model of each item, and
// trees from a surface's element table (E, from $.ui.resolve). Nothing
// here reads the daemon or $.
import { HAND } from './card.js'
import { ASKS, askCell, cards, cellsOf, cellsOfFigures, dots, duration, findingCounts, findingLine, first, fit, plain, rank, timeOf } from './look.jsx'

// How a request stands (service DigestRequest): its recorded answer, given or
// only chosen so far, or another end. The last has no answer to show; the
// notice's detail explains it.
const ANSWERS = { 'allowed-once': 'allowed once', 'allowed-always': 'always allowed', rejected: 'rejected', answered: 'answered', declined: 'declined', chosen: 'answered' }
const CHOICES = { 'allowed-once': 'allow once', 'allowed-always': 'always allow', rejected: 'reject', answered: 'answer', declined: 'decline', chosen: 'answer' }
const ENDS = { completed: 'completed elsewhere', closed: 'session closed' }
// The same in a word, where a group's differ.
const SHORT = { 'allowed-once': 'allowed', 'allowed-always': 'allowed', rejected: 'rejected', answered: 'answered', declined: 'declined' }
const WORD = 24 // the widest conclusion that is not one of ours

const wordIn = (words, key) => Object.hasOwn(words, key) ? words[key] : first(plain(key), WORD)

function standing({ choice, by, end }) {
  if (!choice) return end ? wordIn(ENDS, end) : ''
  return (end ? wordIn(ANSWERS, choice) : wordIn(CHOICES, choice) + ' chosen') + (by === 'owner' ? ' by you' : '')
}

// linesOfText keeps a text's lines, each plain: an approval's detail has one
// for each field.
const linesOfText = t => String(t ?? '').split('\n').map(plain).filter(Boolean).join('\n')

const settledAs = r => (r.end && Object.hasOwn(SHORT, r.choice ?? '') ? SHORT[r.choice] : standing(r))

// The kinds without a conclusion of their own; one that is not here is
// unknown to this plugin.
const PLAIN = ['canceled', 'interrupted', 'resolved']

// noticeOf is what a row shows of a digest item. face, harness and
// finalizer are its card (card.js); mark and tone its sign where no card
// is drawn; word its conclusion ('' for the common good end); figures what
// stands at the right edge, each { tone, text, minor }, minor what a narrow
// list leaves out; sum its word in the head of a group; findings the
// review's, the gravest first. known says that the item was read and its kind is one of
// ours; waits is an open request, whoever it waits for; time what a small row has at its right edge: how long the task took or how
// the request ended. quiet draws the whole notice in grey: it asks for nothing any more, or never did.
//
// A good end and gold are only ever what the daemon said: a check needs GO
// or succeeded, gold needs request.wait `owner`. Anything absent or
// not known here is drawn as not known. live says that the live list has the
// digest as the owner's: without it no request is gold, whatever its view
// says. now (ms) dates the owner's wait; no other is dated, as a row past the
// followed ones is not read again and its number would stand still.
export function noticeOf(item, now, live = false) {
  const n = item?.notice
  const out = { face: 'unreadable', harness: '', finalizer: false, mark: '–', tone: 't3', word: 'unreadable notice', who: '', machine: '', title: '',
    summary: '', kind: '', sum: 'unreadable', figures: /** @type {{ tone: string, text: string, minor?: boolean }[]} */ ([]), findings: /** @type {any[]} */ ([]), needs: false, known: false, waits: false, time: /** @type {{ tone: string, text: string } | null} */ (null), quiet: true }
  if (!n || (item.evidence !== 'visible' && item.evidence !== 'gone')) return out
  const task = item.task ?? null
  const report = task?.report ?? null
  const textOf = n.kind === 'approval' ? linesOfText : plain
  Object.assign(out, { harness: item.harness || '', finalizer: item.finalizer === true, who: plain(n.executor || task?.executor), machine: plain(n.machine),
    title: plain(task?.title), summary: textOf(n.summary || n.detail), kind: String(n.kind), known: true, quiet: false })
  const say = (face, mark, tone, word) => Object.assign(out, { face, mark, tone, word, sum: tone === 'live' ? 'done' : word })
  // scheduled is what comes from a schedule: its message or a notice about it.
  const scheduled = (word, name) => {
    say('timer', '◷', 'info', word)
    out.sum = 'scheduled'
    out.kind = 'schedule'
    out.who = plain(name) || 'a schedule'
  }
  // ctrl+o shows the text the agent read, which has no more of a message of the reader's own.
  const lost = n.kind === 'undeliverable' || n.kind === 'dropped'
  // Only the daemon says that a message was not delivered; any other may have been read.
  const end = n.messageEnd === 'not-delivered' ? 'not delivered' : 'not acknowledged'
  const cut = field => (item.cut?.includes(field) ? ' … (cut' + (lost ? ')' : '; ctrl+o shows more)') : '')
  const figure = (tone, text, minor = false) => out.figures.push({ tone, text, minor })
  const result = n.kind === 'result' || n.kind === 'update'
  if (n.verdict === 'NOGO') say('nogo', '✕', 'fail', 'NOGO')
  else if (result && n.outcome === 'failed') say('fail', '✕', 'fail', 'failed')
  else if (n.verdict === 'GO') say('go', '✓', 'live', 'GO')
  else if (result && n.outcome === 'succeeded' && !n.verdict) say('ok', '✓', 'live', '')
  else if (result) say('unreadable', '?', 't3', first(plain(n.verdict || n.outcome), WORD) || 'no outcome')
  else if (n.kind === 'idle') say('idle', '✱', 'caution', 'no report')
  else if (Object.hasOwn(ASKS, n.kind)) {
    const { gold, calm, was, mark, word } = ASKS[n.kind]
    const asked = item.request
    const end = asked ? standing(asked) : ''
    if (end) {
      say(was, mark, 't3', word)
      out.quiet = true
      out.sum = settledAs(asked)
      figure('t3', end)
      out.time = out.figures[0]
      if (!asked.choice) out.summary = textOf(n.detail || n.summary)
    } else {
      out.needs = live && asked?.wait === 'owner'
      if (out.needs) say(gold, mark, 'needs', word)
      else say(calm, mark, 'info', word)
      out.sum = out.needs ? 'needs you' : 'waiting'
      out.waits = true
      const at = timeOf(n.createdAt)
      if (out.needs && at !== null && now >= at) figure('needs', 'waiting ' + duration(now - at))
    }
  } else if (n.kind === 'message' || n.kind === 'undeliverable') {
    const m = n.message?.metadata
    if (n.kind === 'message' && m?.schedule) scheduled('timer', m.schedule.name)
    else {
      say('message', '@', 'info', lost ? end : 'message')
      out.who = plain(lost ? m?.toName || m?.to : m?.fromName || m?.from) || 'an agent'
    }
    out.title = ''
    out.summary = plain((n.message?.parts ?? []).filter(p => p.kind === 'text').map(p => p.text).join(' ')) || out.summary
    out.summary += cut('message')
  } else if (n.kind === 'dropped') {
    // A message to a task that ended first: the executor's, not the task's.
    say('message', '@', 't3', end)
    out.who ||= 'an agent'
    out.title = ''
    out.summary = plain(n.text || n.detail) + cut(n.text ? 'text' : 'detail')
    out.quiet = true
  } else if (n.kind === 'schedule') {
    scheduled('schedule', n.scheduleName)
    out.summary = plain(n.detail) + cut('detail')
  } else if (n.kind === 'assigned' || n.kind === 'cancelling') {
    // Work on a task from the agent who, or its end. The notice does not say
    // whether the text is the brief or a later one, nor who ended the task.
    const [word, sum, field] = n.kind === 'assigned' ? ['task', 'to do', 'text'] : ['stop work', 'to stop', 'detail']
    say('message', '@', 'info', word)
    out.sum = sum
    out.who = plain(n.fromName || n.from) || 'an agent'
    out.summary = plain(n[field]) + cut(field)
  } else {
    say('canceled', '–', 't3', first(plain(n.kind), WORD) || 'notice')
    if (!PLAIN.includes(n.kind)) Object.assign(out, { sum: 'other', known: false })
    out.quiet = true
  }
  out.findings = [...report?.findings ?? []].sort((a, b) => rank(a.severity) - rank(b.severity))
  if (n.verdict) for (const t of findingCounts(report)) figure('fail', t)
  if (report?.commitCount > 0) figure('t3', report.commitCount + (report.commitCount === 1 ? ' commit' : ' commits'), true)
  if (n.verdict || result) {
    const from = timeOf(task?.createdAt)
    const to = timeOf(report?.createdAt)
    if (from !== null && to !== null && to >= from) {
      figure('t3', duration(to - from), true)
      out.time = out.figures.at(-1)
    }
  }
  if (item.evidence === 'gone') figure('t3', 'gone')
  return out
}

// digestShape says whether a read answered digest id with the fields the
// rows need: its id and a list of items, each an object. An empty list is
// valid (it draws the engine's row); an item marked unreadable is valid.
export function digestShape(view, id) {
  const isObject = v => typeof v === 'object' && v !== null && !Array.isArray(v)
  return isObject(view) && view.digestId === id && Array.isArray(view.items) && view.items.every(isObject)
}

// rowsOf is the model of a whole digest view, or null when it shows nothing
// (no item): the caller then draws the engine's row. count is every notice
// the digest carried, the ones the read left out or lost included.
export function rowsOf(view, now, live = false) {
  const items = Array.isArray(view?.items) ? view.items : []
  if (items.length === 0) return null
  const notices = items.map((item, at) => ({ at, ...noticeOf(item, now, live) }))
  // What needs the owner stands first; the rest keeps its order.
  notices.sort((a, b) => Number(b.needs) - Number(a.needs) || a.at - b.at)
  const missing = (view.omitted > 0 ? view.omitted : 0) + (view.itemsDeleted > 0 ? view.itemsDeleted : 0)
  return { notices, count: notices.length + missing, missing }
}

// UNREAD are the rows of a small turn whose digest is not there to read.
export const UNREAD = rowsOf({ items: [{}] }, 0)

// The widths of a digest's row.
const UNKNOWN = 120 // the columns when the surface does not say its own
const NARROW = 80
const columnsOf = d => d.columns || UNKNOWN

const nameCells = m => cellsOf(m.who) + (m.machine ? 1 + cellsOf(m.machine) : 0)

// The widths of a line are shared out in this order: the conclusion, the
// name, the figures, then the title. What finds no room beside the others
// goes to a line of its own, whole or wrapped; only a closed notice's title,
// summary and name are cut.
const NAME = 18 // the widest name column of a list
const TITLE = 12 // the least a title is worth on a shared line
const TITLE_BESIDE_FIGURES = 24

// nameOf is who, on which machine; whole wraps it.
function nameOf(E, m, c, whole) {
  const { Text } = E
  return (
    <Text key="name" wrap={whole ? 'wrap' : 'truncate-end'} color={m.quiet ? c.t3 : undefined} bold={!m.quiet}>
      {m.who}{m.machine ? <Text key="machine" color={c.t3} bold={false}>{'@' + m.machine}</Text> : ''}
    </Text>
  )
}

const wordOf = (E, m, c) => <E.Text key="word" color={c[m.tone]} bold={!m.quiet}>{m.word}</E.Text>
const figuresOf = (E, list, c, key) => <E.Text key={key} wrap="wrap">{dots(E, list, c)}</E.Text>

// one is a notice beside its card, in width cells: a line with its name,
// conclusion, title and figures, then two lines of its summary, or one and
// its gravest finding. Opened, every text is whole.
function one(E, m, c, width, open) {
  const { Box, Text } = E
  const grey = m.quiet ? c.t3 : undefined
  const word = cellsOf(m.word)
  const name = Math.min(nameCells(m), Math.max(4, width - (word ? word + 2 : 0)))
  const left = name + (word ? (name ? 2 : 0) + word : 0)
  const figures = cellsOfFigures(m.figures)
  const beside = m.figures.length > 0 && left + 2 + (m.title && !open ? TITLE_BESIDE_FIGURES + 2 : 0) + figures <= width
  const room = width - left - 2 - (beside ? figures + 2 : 0)
  const title = m.title && !open && room >= TITLE
  const worst = m.word === 'NOGO' ? m.findings[0] : undefined
  return [
    <Box key="line" flexDirection="row" width="100%">
      {name ? <Box width={name} flexShrink={0}>{nameOf(E, m, c, open)}</Box> : null}
      {word ? <Box flexShrink={0} marginLeft={name ? 2 : 0}>{wordOf(E, m, c)}</Box> : null}
      <Box flexShrink={1} minWidth={0} marginLeft={title ? 2 : 0}>{title ? <Text key="title" wrap="truncate-end" color={grey}>{m.title}</Text> : null}</Box>
      {beside ? <Box flexShrink={0} marginLeft={2}>{figuresOf(E, m.figures, c, 'figures')}</Box> : null}
    </Box>,
    m.title && !title ? <Text key="title" wrap={open ? 'wrap' : 'truncate-end'} color={grey} bold={open && !m.quiet}>{m.title}</Text> : null,
    m.figures.length && !beside ? figuresOf(E, m.figures, c, 'figures') : null,
    m.summary ? (open
      ? <Box key="summary" marginTop={m.title ? 1 : 0}><Text wrap="wrap" color={grey}>{m.summary}</Text></Box>
      : <Text key="summary" color={m.quiet ? c.t3 : c.muted} maxLines={worst ? 1 : 2}>{m.summary}</Text>) : null,
    open && m.findings.length ? <Box key="findings" flexDirection="column" marginTop={1}>{m.findings.map((f, i) => findingLine(E, f, c, 'finding-' + i, false))}</Box> : null,
    worst && !open ? findingLine(E, worst, c, 'worst', true) : null,
  ]
}

// press makes body a control that opens or closes notice at, on a terminal
// (d.onOpen). A Button that holds a Box keeps one column at its left, for
// its focus bar: the gap to the card.
function press(E, key, d, at, body) {
  const { Box, Button } = E
  const grow = { flexGrow: 1, flexShrink: 1, minWidth: 0 }
  return d.onOpen
    ? <Box key={key} {...grow}><Button key={'open-' + at} label={'notice ' + (at + 1)} plain onPress={() => d.onOpen(at)}><Box flexDirection="column" width="100%">{body}</Box></Button></Box>
    : <Box key={key} {...grow} flexDirection="column" marginLeft={1}>{body}</Box>
}

// cardOf is the card of a single notice, a control like the text beside it:
// the column that a Button keeps is the one left of the card.
function cardOf(E, m, c, d) {
  const { Box, Button } = E
  const card = cards(E, [m], c, d.form)
  return d.onOpen
    ? <Box key="card" width={4} flexShrink={0} marginLeft={-1}><Button key={'card-' + m.at} label={'card ' + (m.at + 1)} plain onPress={() => d.onOpen(m.at)}><Box>{card}</Box></Button></Box>
    : card
}

// The words of a group's head in their order; any other word follows.
const SUMS = ['needs you', 'NOGO', 'failed', 'waiting', 'no report', 'done', 'message']
const place = s => (SUMS.indexOf(s) + 1 || SUMS.length + 1)
const KINDS = { approval: 'approvals', question: 'questions', uncertain: 'uncertain tasks', result: 'results', message: 'messages' }

// headOf is the head of several notices: what they are, when all are of one
// kind, and what they mean, without a number when all mean the same; settled
// requests that ended alike say it whole. Messages mean nothing more.
function headOf({ notices, count, missing }) {
  const kind = notices[0].kind
  const same = !missing && notices.every(m => m.kind === kind) && Object.hasOwn(KINDS, kind)
  const groups = new Map()
  for (const m of notices) groups.set(m.sum, [...groups.get(m.sum) ?? [], m])
  const sums = [...groups].sort((a, b) => place(a[0]) - place(b[0])).map(([word, list]) => {
    const end = list[0].figures[0]?.text
    const alike = same && list[0].quiet && list.every(m => m.figures[0]?.text === end)
    return { tone: list[0].tone, text: groups.size > 1 || missing ? list.length + ' ' + word : alike && end ? end : word }
  })
  return { count: count + ' ' + (same ? KINDS[kind] : 'notices'), sums: same && kind === 'message' ? [] : sums }
}

// listed is one notice of several, in width cells: its mark, name,
// conclusion and title in columns, the figures at the right or below. The
// columns are the list's (wide); a list too narrow for them stands each
// title below its name and conclusion. Opened, every text is whole.
function listed(E, m, c, d, open, wide, width) {
  const { Box, Text } = E
  const grey = m.quiet ? c.t3 : undefined
  const list = open || width >= NARROW - 2 ? m.figures : m.figures.filter(f => !f.minor)
  const figures = cellsOfFigures(list)
  const beside = list.length > 0 && !wide.stacked && wide.left + TITLE + 2 + figures <= width
  const worst = m.word === 'NOGO' ? m.findings[0] : undefined
  const text = m.title || (open ? m.summary : m.summary.replaceAll('\n', ' · '))
  const title = text ? <Text key="title" wrap={open ? 'wrap' : 'truncate-end'} color={m.title ? grey : m.quiet ? c.t3 : c.muted}>{text}</Text> : null
  const below = wide.stacked ? 2 : 2 + wide.name
  return press(E, 'n-' + m.at, d, m.at, [
    <Box key="line" flexDirection="row" width="100%">
      <Box width={2} flexShrink={0}><Text color={c[m.tone]} bold>{m.mark}</Text></Box>
      <Box width={wide.name} paddingRight={Math.min(2, wide.name - 4)} flexShrink={0}>{nameOf(E, m, c, open)}</Box>
      {wide.word ? <Box width={wide.word} flexShrink={0}>{m.word ? wordOf(E, m, c) : null}</Box> : null}
      {wide.stacked ? null : <Box flexShrink={1} minWidth={0}>{title}</Box>}
      {beside ? <Box flexShrink={0} marginLeft={2}>{figuresOf(E, list, c, 'figures')}</Box> : null}
    </Box>,
    wide.stacked && title ? <Box key="title-line" paddingLeft={below}>{title}</Box> : null,
    list.length && !beside ? <Box key="figures-line" paddingLeft={below}>{figuresOf(E, list, c, 'figures')}</Box> : null,
    open ? <Box key="whole" flexDirection="column" paddingLeft={below} marginBottom={1}>
      {m.title && m.summary ? <Text key="summary" wrap="wrap" color={m.quiet ? c.t3 : c.muted}>{m.summary}</Text> : null}
      {m.findings.map((f, i) => findingLine(E, f, c, 'finding-' + i, false))}
    </Box> : worst ? <Box key="worst" paddingLeft={below}>{findingLine(E, worst, c, 'worst', true)}</Box> : null,
  ])
}

// columnsOfList are a list's columns in width cells: a name gives way to
// the conclusion, and where no title fits beside the two it is stacked.
function columnsOfList(notices, width) {
  const word = Math.max(...notices.map(m => cellsOf(m.word)))
  const wordColumn = word ? word + 2 : 0
  const name = Math.max(4, Math.min(NAME, Math.max(...notices.map(nameCells)) + 2, width - 2 - wordColumn))
  const left = 2 + name + wordColumn
  return { name, word: wordColumn, left, stacked: left + TITLE > width }
}

// noticeRow draws a digest's row. d is the drawing: its form, the columns
// it has, open (the places of the notices a click opened, or every one
// under ctrl+o), onOpen on a terminal, and raw, the text the agent read,
// shown whole at the end under ctrl+o. ask puts the Image that asks for
// pictures in the row's last column, kept free in every form, so the
// answer moves nothing.
export function noticeRow(E, rows, c, d) {
  const { Box, Text } = E
  const isOpen = m => d.raw !== undefined || d.open.includes(m.at)
  const width = Math.max(1, columnsOf(d) - 1)
  let body
  if (rows.notices.length === 1 && rows.missing === 0) {
    const m = rows.notices[0]
    body = <Box key="one" flexDirection="row" width="100%">{cardOf(E, m, c, d)}{press(E, 'body', d, m.at, one(E, m, c, width - 4, isOpen(m)))}</Box>
  } else {
    const wide = columnsOfList(rows.notices, width - 1)
    const head = headOf(rows)
    body = (
      <Box key="many" flexDirection="column" width="100%">
        <Box key="head" flexDirection="row" marginBottom={1}>
          {cards(E, rows.notices, c, d.form, { most: columnsOf(d) < NARROW ? HAND / 2 : HAND })}
          <Box flexDirection="column" marginLeft={2} flexGrow={1} flexShrink={1} minWidth={0}>
            <Text key="count" bold>{head.count}</Text>
            {head.sums.length ? figuresOf(E, head.sums, c, 'tally') : null}
          </Box>
        </Box>
        {rows.notices.map(m => listed(E, m, c, d, isOpen(m), wide, width - 1))}
        {rows.missing > 0 ? <Text key="missing" color={c.t3}>{' +' + rows.missing + ' not shown'}</Text> : null}
      </Box>
    )
  }
  return (
    <Box key="cuejack-row" flexDirection="column">
      <Box key="notices" flexDirection="row">
        <Box flexDirection="column" width={d.form === 'mark' ? '100%' : width}>{body}</Box>
        {d.ask ? askCell(E) : null}
      </Box>
      {d.raw !== undefined ? (
        <Box key="raw" flexDirection="column" marginTop={1}>
          <Text key="raw-head" color={c.t3}>What the agent read</Text>
          <Text key="raw-text" color={c.t3}>{d.raw}</Text>
        </Box>
      ) : null}
    </Box>
  )
}

// quietRow draws the notices of a small quiet turn (quiet.js): one is its card
// beside its line and the note, or what the notice says when there is no note;
// several are their lines and the note once. d is noticeRow's; a click
// anywhere opens the turn.
export function quietRow(E, rows, note, c, d) {
  const { Box, Text } = E
  const width = Math.max(1, columnsOf(d) - 1)
  const [m] = rows.notices
  const one = rows.notices.length === 1 && rows.missing === 0
  const said = noteOf(note) || (one ? m.summary.replaceAll('\n', ' · ') : '')
  const below = said ? <Text key="note" wrap="truncate-end" color={c.muted}>{said}</Text> : null
  const time = Math.max(...rows.notices.map(timeCells))
  const wide = one ? null : columnsOfList(rows.notices, width - 1 - time)
  return (
    <Box key="cuejack-row" flexDirection="row">
      <Box flexDirection="row" width={width}>
        {one ? cardOf(E, m, c, d) : null}
        {press(E, 'body', d, 0, one ? [quietLine(E, m, c, width - 4), below] : [
          ...rows.notices.map(n => quietLine(E, n, c, width - 1, wide)),
          rows.missing > 0 ? <Text key="missing" color={c.t3}>{' +' + rows.missing + ' not shown'}</Text> : null,
          below ? <Box key="note" paddingLeft={2}>{below}</Box> : null,
        ])}
      </Box>
      {d.ask ? askCell(E) : null}
    </Box>
  )
}

// timeCells is the time of m with the gap before it.
const timeCells = m => (m.time ? cellsOf(m.time.text) + 2 : 0)

// quietLine is a notice on one line of width cells: name, conclusion, title and
// time, in a list with its mark and in the list's columns (wide). The conclusion and
// the time are whole; the title has what the name leaves, and then the name is cut.
function quietLine(E, m, c, width, wide) {
  const { Box, Text } = E
  const word = wide ? wide.word : m.word ? cellsOf(m.word) + 2 : 0
  const room = width - word - timeCells(m)
  const name = wide ? wide.name : Math.max(0, Math.min(nameCells(m), room))
  const title = m.title && room - name - 2 >= 4
  return (
    <Box key={'line-' + m.at} flexDirection="row" width="100%" height={1} overflow="hidden">
      {wide ? <Box width={2} flexShrink={0}><Text color={c[m.tone]} bold>{m.mark}</Text></Box> : null}
      {name ? <Box width={name} paddingRight={wide ? Math.min(2, name - 4) : 0} flexShrink={0}>{nameOf(E, m, c, false)}</Box> : null}
      {word ? <Box width={wide ? word : undefined} flexShrink={0} marginLeft={!wide && name ? 2 : 0}>{m.word ? wordOf(E, m, c) : null}</Box> : null}
      {title ? <Box flexShrink={1} minWidth={0} marginLeft={wide ? 0 : 2}><Text key="title" wrap="truncate-end" color={c.t3}>{m.title}</Text></Box> : null}
      {m.time ? <Box flexShrink={0} marginLeft={2}>{figuresOf(E, [m.time], c, 'time')}</Box> : null}
    </Box>
  )
}

// noteOf is the model's note: no control or format characters reach the
// terminal, and at most the tool's 200 characters.
const noteOf = note => typeof note === 'string' ? Array.from(note.replace(/\s+/g, ' ').replace(/[\p{Cc}\p{Cf}]/gu, '').trim()).slice(0, 200).join('') : ''

// noReplyLine is a quiet end of a turn, with its note on one line; withLine
// puts it under the engine's own row of the other calls.
export function noReplyLine({ Text }, note) {
  const why = noteOf(note)
  return <Text dimColor>{'· no reply needed' + (why ? ': ' + why : '')}</Text>
}

// noRow is a row that takes no line; Claude Code draws its own for null.
export const noRow = ({ Box }) => <Box />

export function withLine({ Box }, row, line) {
  return <Box flexDirection="column">{row}{line}</Box>
}

// ownerRow is the owner's message as the engine draws it (row, null for files
// alone), with the device it came from above it and its files below, in columns
// when given. raw is the text the agent read (under ctrl+o).
export function ownerRow({ Box, Text }, { device, files }, row, columns, raw) {
  // Spaces stay: they can be all that tells two names apart.
  const names = files.join(', ').replace(/[\p{Cc}\u2028\u2029]/gu, ' ')
  return (
    <Box flexDirection="column">
      {device ? <Text dimColor>{'  ' + device}</Text> : null}
      {row}
      {names ? <Text dimColor>{'  ' + (columns ? fit(names, columns - 2) : names)}</Text> : null}
      {raw !== undefined ? (
        <Box flexDirection="column" marginTop={1}>
          <Text dimColor>What the agent read</Text>
          <Text dimColor>{raw}</Text>
        </Box>
      ) : null}
    </Box>
  )
}
