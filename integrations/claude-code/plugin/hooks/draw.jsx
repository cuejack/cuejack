// The Cuejack view's trees (docs/modules/claude-code-view.md): pure
// functions of a surface's element table (E, from $.ui.resolve), what to
// draw, and the handlers register.js made. Nothing here reads the daemon or
// $ (a hooks module passes $ only within its own file). Only a card's cells
// have a background: the person's terminal may be transparent.

import { BAND_AGENTS, OPEN_STATES, age, askCard, cardOf, cut, placeOf, placeToAct, stateCard, tasksOf } from './view.js'
import { LOW, PILE, askCell, cards, cellsOf, cellsOfFigures, dots, duration, findingLine, fit, handWidth, linesOf, lowCards, timeOf } from './look.jsx'
import { MARKS } from './marks.js'

const TOOL = { pending: '◌', in_progress: '▸', completed: '✓', failed: '✕' }
const PLAN = { completed: '✓', in_progress: '▸' }
const NAME = 18 // the widest name column

// mark is the card mark, two cells: a picture where the terminal paints
// them, else ✱ in the brand's colour.
function mark(E, v) {
  const { Image, Svg, Text } = E
  if (v.surface !== 'terminal') return <Svg source={MARKS[v.mark]} width={16} height={16} alt="✱" />
  return v.form === 'picture'
    ? <Image key="cuejack-mark" source={{ file: v.imageRoot + '/' + v.mark + '.png', format: 'png' }} columns={2} rows={1} alt="✱" />
    : <Text color={v.c.brand}>✱ </Text>
}

// gapOf parts the mark from the word: a picture fills its two cells.
const gapOf = v => (v.form === 'picture' ? ' ' : '')

const whoIs = a => a.who + (a.machine ? '@' + a.machine : '')

// name is who, bold, and on which machine, in at most n cells.
function name(E, a, c, n, bold = true) {
  const { Text } = E
  const who = fit(a.who, n)
  const machine = a.machine ? fit('@' + a.machine, n - cellsOf(who)) : ''
  return <Text key="name" bold={bold}>{who}{machine ? <Text key="machine" color={c.t3} bold={false}>{machine}</Text> : ''}</Text>
}

// toSign is the pile of what waits to be signed, and how many: quiet, as it is
// the orchestrator's work. A failed read counts nothing and says so. It is
// null for none, else { body, cells }.
function toSign(E, done, count, v, words, pile = true) {
  const { Text, Box } = E
  const text = v.fresh ? count + words : 'not read'
  if (v.fresh && !done.length) return null
  const cells = cellsOf(text) + (pile && done.length ? (done.length > 1 ? PILE : LOW) + 1 : 0)
  return { cells, body: (
    <Box key="to-sign" flexDirection="row" flexShrink={0}>
      {pile && done.length ? lowCards(E, done.map(a => cardOf(a, v.fresh)), v.c, v.form, 'pile') : null}
      {pile && done.length ? <Text> </Text> : null}
      <Text key="count" color={v.fresh ? v.c.t3 : v.c.caution}>{text}</Text>
    </Box>
  ) }
}

// band is the row above the prompt: the mark, a card, a name, what they do
// and since when for at most three agents, `+N` for the rest, and the pile to
// sign at the right. A request that needs the owner stands above it with its
// card on both rows. Every name opens the pane on that agent.
export function band(E, v) {
  const { Box, Button, Text } = E
  const { c } = v
  const narrow = v.columns < 75
  const all = v.agents.map(a => ({ a, card: cardOf(a, v.fresh) }))
  const live = all.filter(x => x.card.group !== 'done')
  const asked = live.filter(x => x.card.needs)
  const first = asked[0] && v.maxRows > 1 ? asked[0] : null
  const others = live.filter(x => x !== first)
  const sign = toSign(E, v.agents.filter(a => cardOf(a).group === 'done'), v.counts.done, v, narrow ? '' : ' to sign')
  const base = narrow ? 3 : 12
  const since = a => v.fresh ? age(a.since, v.now) : ''
  let nameMost = NAME
  const least = ({ a, card }) => LOW + 1 + Math.min(nameMost, cellsOf(whoIs(a))) + (card.group !== 'working' ? 1 + cellsOf(card.word) : 0) + 1 + cellsOf(since(a))
  // Names that find no room are counted in +N; the room left goes to titles.
  const room = v.columns - base - (sign ? sign.cells + 2 : 0) - 1 - (first ? 5 : 0)
  const plus = n => (n > 0 ? 4 + String(n).length : 0)
  let shown = others.slice(0, BAND_AGENTS)
  const used = () => shown.reduce((n, x) => n + least(x) + 2, 0) + plus(others.length - shown.length)
  while (shown.length > 1 && used() > room) shown = shown.slice(0, -1)
  if (used() > room) nameMost = Math.max(4, NAME - (used() - room)) // one is left: its name gives way
  const spare = Math.floor((room - used()) / Math.max(1, shown.length))
  const line = (
    <Box key="agents" flexDirection="row" flexWrap="nowrap" width="100%">
      {shown.map(({ a, card }) => (
        <Box key={'agent-' + a.contextId} flexDirection="row" flexShrink={0} marginRight={2}>
          {lowCards(E, [card], c, v.form, 'card-' + a.id)}
          <Text> </Text>
          <Button key={'open-' + a.id} plain onPress={() => v.onOpen(a)}>
            {name(E, a, c, nameMost)}
            {card.group !== 'working' && spare >= 0 ? <Text key="word" color={c[card.tone]}>{' ' + card.word}</Text> : ''}
            {spare >= 14 ? <Text key="title" color={c.muted}>{'  ' + fit(a.title, spare - 2)}</Text> : ''}
            {since(a) ? <Text key="age" color={c.t3}>{' ' + since(a)}</Text> : ''}
          </Button>
        </Box>
      ))}
      {others.length > shown.length ? <Text key="more" color={c.t3}>{v.fresh ? '+' + (others.length - shown.length) + (v.more ? '+' : '') : '…'}</Text> : null}
      <Box flexGrow={1} />
      {sign ? <Button key="band-sign" plain label="to sign" onPress={() => v.onOpen(null)}>{sign.body}</Button> : null}
      {v.ask ? askCell(E) : <Text> </Text>}
    </Box>
  )
  const brand = (
    <Box key="brand" flexDirection="row" width={base} flexShrink={0}>
      {mark(E, v)}
      {narrow ? null : <Button key="band" plain onPress={() => v.onOpen(null)}><Text bold>{gapOf(v) + 'Cuejack'}</Text></Button>}
    </Box>
  )
  if (!first) return <Box key="band-row" flexDirection="row" height={1} overflow="hidden">{brand}{line}</Box>
  const { a, card } = first
  // The need's own words and the button have their cells first, then the
  // name; the title has what is left.
  const act = narrow ? '' : '[ Open ]'
  const ago = [since(a), asked.length > 1 ? '+' + (asked.length - 1) + (v.more ? '+' : '') : ''].filter(Boolean).join('  ')
  const across = v.columns - base - 5 - 2 - cellsOf(card.word) - (ago ? 2 + cellsOf(ago) : 0) - (act ? cellsOf(act) + 3 : 0)
  const who = Math.max(1, Math.min(NAME, cellsOf(whoIs(a)), across))
  const title = across - who - 2
  return (
    <Box key="band-row" flexDirection="row" height={2} overflow="hidden">
      <Box flexDirection="column" justifyContent="flex-end" width={base} flexShrink={0}>{brand}</Box>
      {cards(E, [card], c, v.form)}
      <Box flexDirection="column" flexGrow={1} flexShrink={1} minWidth={0} marginLeft={2}>
        <Box key="needs" flexDirection="row" width="100%">
          <Button key={'open-' + a.id} plain onPress={() => v.onOpen(a)}>
            {name(E, a, c, who)}
            <Text key="word" color={c.needs} bold>{'  ' + card.word}</Text>
            {title >= 4 ? <Text key="title">{'  ' + fit(a.title, title)}</Text> : ''}
            {ago ? <Text key="age" color={c.t3}>{'  ' + ago}</Text> : ''}
          </Button>
          <Box flexGrow={1} />
          {act ? <Button key="review" plain onPress={() => v.onOpen(a)}><Text color={c.needs} bold>{act}</Text></Button> : null}
          {act ? <Text>  </Text> : null}
        </Box>
        {line}
      </Box>
    </Box>
  )
}

// transcript draws the shaped items of the selected task, then the error
// of its last transcript read, if that read failed.
function transcript(E, blocks, width, error, c) {
  const { Text } = E
  const failed = error ? [<Text key="watch-error" color={c.fail} wrap="truncate-end">{cut(error, width * 2)}</Text>] : []
  if (blocks.length === 0) return failed.length ? failed : [<Text key="empty" color={c.t3}>Waiting for activity…</Text>]
  return [...items(E, blocks, width, c), ...failed]
}

function items(E, blocks, width, c) {
  const { Box, Markdown, Text } = E
  return blocks.slice(-40).map((b, n) => {
    switch (b.kind) {
      case 'message':
        return <Box key={'m' + n} marginTop={1}><Markdown key={'md' + n} text={b.text} /></Box>
      case 'tools':
        return (
          <Box key={'t' + n} flexDirection="column">
            {b.shown.map((t, k) => (
              <Text key={'t' + n + '-' + k} wrap="truncate-end">
                <Text color={t.status === 'failed' ? c.fail : t.status === 'completed' ? c.t3 : c.live}>{TOOL[t.status] ?? '·'} </Text>
                <Text color={t.status === 'completed' ? c.t3 : undefined}>{cut(t.title, width - 2)}</Text>
              </Text>
            ))}
            {b.hidden > 0 && <Text key={'t' + n + '-more'} color={c.t3}>  ⋯ {b.hidden} more tool call{b.hidden === 1 ? '' : 's'}</Text>}
          </Box>
        )
      case 'plan':
        return (
          <Box key={'p' + n} flexDirection="column" marginTop={1}>
            {b.items.map((p, k) => (
              <Text key={'p' + n + '-' + k} color={p.status === 'completed' ? c.t3 : undefined}>{PLAN[p.status] ?? '○'} {cut(p.content, width - 2)}</Text>
            ))}
          </Box>
        )
      case 'thought':
        return <Text key={'h' + n} color={c.t3} italic>∴ {cut(b.text, width * 2)}</Text>
      case 'deleted':
        // The statement of a retention cut wraps: it is read in full.
        return <Text key={'d' + n} color={c.t3}>— {b.text}</Text>
      default:
        return <Text key={'l' + n} color={c.t3} wrap="truncate-end">— {b.text}</Text>
    }
  })
}

// WHOM says whom a request waits for.
const WHOM = { owner: 'needs you', caller: 'waits for the orchestrator', settled: 'settled' }

// asked is the request of task t as a block, with the rows it takes in width
// cells: whom it waits for and since when, what it asks (whole), and where it
// is answered when that is not the orchestrator's work. The pane answers
// nothing.
function asked(E, v, t, width, air) {
  const { Box, Text } = E
  const { c } = v
  const { id } = t.request
  const card = askCard(t, v.fresh)
  const read = v.asked?.id === id && id ? v.asked : null
  const whom = [
    { tone: card.needs ? 'needs' : 't3', text: WHOM[v.fresh || t.wait !== 'owner' ? t.wait : ''] ?? 'waits for an answer' },
    ...(v.fresh && t.since ? [{ tone: 't3', text: age(t.since, v.now) }] : []),
  ]
  const parts = [<Text key="head" wrap="wrap"><Text color={c[card.tone]} bold>{card.mark + ' ' + card.word}</Text><Text color={c.t3}> · </Text>{dots(E, whom, c)}</Text>]
  let rows = linesOf(card.mark + ' ' + card.word + ' · ' + whom.map(w => w.text).join(' · '), width)
  const add = (key, text, color, bold) => {
    if (!text) return
    rows += linesOf(text, width)
    parts.push(<Text key={key} wrap="wrap" color={color} bold={bold}>{text}</Text>)
  }
  if (t.remote) add('elsewhere', placeToAct(t), c.t3)
  else {
    if (read?.error) add('state', 'Cannot read what it asks: ' + read.error, c.fail)
    else if (read) {
      add('text', read.text, undefined, true)
      add('detail', read.detail, undefined, false)
    } else if (id) add('state', 'Reading what it asks…', c.t3)
    else if (t.request.kind !== 'uncertain') add('state', 'What it asks is not known.', c.t3)
    if (t.wait === 'owner') add('elsewhere', placeToAct(t), c.t3)
  }
  if (t.requestsMore) add('more', '+' + t.requestsMore + ' more request' + (t.requestsMore === 1 ? '' : 's'), c.t3)
  return { rows, body: <Box key="asked" flexDirection="column" flexShrink={0} marginTop={air}>{parts}</Box> }
}

const COUNTS = [['needs', 'needs you', 'needs'], ['waiting', 'waiting', 'info'], ['working', 'working', 'live'], ['queued', 'queued', 't3']]
const ENDED = ['completed', 'failed', 'canceled', 'rejected']

// pane draws the /cuejack-ui pane into bodyRows by columns: a header with the
// hand of who is in play, the counts and the pile to sign; the agents in play,
// then those to sign; and the selected task: its open request, then
// its report or its transcript, and an input that messages it. A tree taller
// than the pane scrolls.
export function pane(E, v) {
  const { Box, Button, Text } = E
  const { c } = v
  // The mobile app draws no text field or select (Elements).
  v = { ...v, fields: v.surface !== 'mobile' }
  const inner = Math.max(28, v.columns - 2)
  const rows = Math.max(8, v.bodyRows)
  const low = rows < 24
  const between = rows < 12 ? 0 : 1 // the blank row between its parts
  const tiny = inner < 44 // no room for the word Cuejack beside the counts
  const note = v.note ? <Box key="note" paddingX={1}><Text color={c.fail}>{v.note}</Text></Box> : null
  if (v.rows.length === 0) {
    const none = { face: 'canceled', harness: '', finalizer: false, mark: '–', tone: 't3', needs: false }
    return (
      <Box key="pane" flexDirection="column">
        <Box key="head" flexDirection="row" paddingX={1}>
          {cards(E, [none], c, v.form)}
          <Box flexDirection="column" marginLeft={1}>
            <Text bold>Cuejack</Text>
            <Text color={c.t3}>{!v.fresh ? 'The tasks could not be read.' : v.known ? 'No open tasks from this session.' : 'Reading the tasks…'}</Text>
          </Box>
          {v.ask ? askCell(E) : null}
        </Box>
        {note}
      </Box>
    )
  }
  const task = v.task
  const isDone = a => cardOf(a).group === 'done'
  const inPlay = v.agents.filter(a => !isDone(a))
  const done = v.agents.filter(isDone)
  const high = !low && inPlay.length > 0
  const head = high ? 2 : 1
  const chosen = task ? detail(E, v, task, { inner, low, between }) : null

  // The lists have the rows that the selected task leaves.
  const tasks = task ? tasksOf(v.rows, task.contextId) : []
  const mine = list => list.findIndex(a => a.contextId === task?.contextId)
  const rule = !low && done.length ? (inPlay.length ? 2 : 1) : 0
  const fixed = head + between + (note ? 1 : 0) + rule
  const place = placeOf({
    room: rows - fixed - (chosen ? between + chosen.least : 0), low, most: Math.max(6, Math.floor(rows / 3)),
    live: inPlay.length, needs: inPlay.filter(a => cardOf(a, v.fresh).needs).length, done: done.length, tasks: tasks.length,
    sel: { live: mine(inPlay), done: mine(done), task: tasks.findIndex(t => t.id === v.selected) }, from: v.page,
  })
  const shownLive = place.live.places.map(i => inPlay[i])
  const shownDone = place.done.places.map(i => done[i])
  const several = tasks.length > 1
  const nameCells = Math.min(inner < 60 ? 12 : NAME, Math.max(0, ...[...shownLive, ...shownDone].map(a => cellsOf(whoIs(a)))))

  // A row's Button keeps one column at its left for the focus bar: the
  // pane's own margin.
  const row = (key, t, on, onPress, label, isAgent) => {
    const { mark: sign, tone, word } = cardOf(t, v.fresh)
    const since = v.fresh ? age(t.since, v.now) : ''
    return (
      <Button key={key} plain label={label} onPress={onPress}>
        <Box flexDirection="row" width={inner}>
          <Box width={isAgent ? 3 : 5} flexShrink={0}>
            <Text><Text color={c.brand}>{on ? '▌' : ' '}</Text>{isAgent ? '' : '  '}<Text color={c[tone]} bold>{sign + ' '}</Text></Text>
          </Box>
          {isAgent ? <Box width={nameCells + 2} flexShrink={0}>{name(E, t, c, nameCells, t.contextId === task?.contextId)}</Box> : null}
          <Box flexGrow={1} flexShrink={1} minWidth={0}><Text key="title" wrap="truncate-end" color={on ? undefined : c.muted}>{t.title}</Text></Box>
          {word && word !== 'working' ? <Box flexShrink={0} marginLeft={2}><Text key="word" color={c[tone]} bold={tone !== 't3'}>{word}</Text></Box> : null}
          <Box width={6} flexShrink={0} justifyContent="flex-end"><Text key="age" color={c.t3}>{since}</Text></Box>
        </Box>
      </Button>
    )
  }
  // How many rows a part leaves out after it, or the way back; the numbers are
  // only a read's that answered, plus marks a list that goes on.
  const start = { live: place.live.start, done: place.done.start, task: place.task.start }
  const more = (key, which) => {
    const p = place[which]
    if (!p.more) return null
    const plus = v.more ? '+' : ''
    const text = (p.next ? (v.fresh ? p.rest + plus + ' ' : '') + 'more' : 'back to the first') + (p.start && v.fresh ? ' (' + (p.start + 1) + '-' + p.end + ' of ' + p.total + plus + ')' : '')
    return <Button key={key} plain onPress={() => v.onPage({ ...start, [which]: p.next })}><Text color={c.t3}>{(which === 'task' ? '    ▸ ' : '  ▸ ') + text}</Text></Button>
  }
  const agent = a => {
    const own = a.contextId === task?.contextId
    return [
      row('row-' + a.id, a, own && !several, () => v.onAgent(a), a.who, true),
      ...(own && several ? place.task.places.map(i => tasks[i]).map(t => row('task-' + t.id, t, t.id === v.selected, () => v.onSelect(t), t.title, false)) : []),
      own && several ? more('more-tasks', 'task') : null,
    ]
  }

  // The counts that find no room beside the hand and the pile go, from the last.
  const counts = COUNTS.filter(([k]) => v.counts[k]).map(([k, word, tone]) => ({ tone, text: v.counts[k] + ' ' + word, bold: k === 'needs' }))
  const sign = toSign(E, done, v.counts.done, v, ' to sign', inner >= 60)
  const handCells = n => (v.form === 'tile' ? n * 4 - 1 : handWidth(n))
  let held = Math.min(inPlay.length, 8)
  while (held > 1 && handCells(held) > inner / 3) held--
  const across = inner - (high ? handCells(held) + 3 : tiny ? 3 : 13) - (sign?.cells ?? 0) - 2
  while (counts.length > 1 && cellsOfFigures(counts) > across) counts.pop()
  const figures = v.fresh ? <Text key="counts" wrap="truncate-end">{dots(E, counts, c)}</Text> : <Text key="counts" color={c.caution}>The last read failed.</Text>
  return (
    <Box key="pane" flexDirection="column" minHeight={rows}>
      <Box key="head" flexDirection="row" paddingX={1} flexShrink={0}>
        {high ? cards(E, inPlay.map(a => cardOf(a, v.fresh)), c, v.form, { most: held, whole: true }) : mark(E, v)}
        <Box flexDirection={high ? 'column' : 'row'} flexGrow={1} flexShrink={1} minWidth={0} marginLeft={high ? 3 : 0}>
          {tiny && !high ? <Text> </Text> : <Text bold>{(high ? '' : gapOf(v)) + 'Cuejack'}</Text>}
          {high || tiny ? null : <Text>   </Text>}
          {figures}
        </Box>
        <Box flexDirection="column" justifyContent="flex-end" flexShrink={0} marginLeft={1}>{sign?.body}</Box>
        {v.ask ? askCell(E) : null}
      </Box>
      <Box key="list" flexDirection="column" marginTop={between} flexShrink={0}>
        {shownLive.map(agent)}
        {more('more-rows', 'live')}
        {rule ? (
          <Box key="sign-head" paddingX={1} marginTop={inPlay.length ? 1 : 0}>
            <Text color={c.t3} wrap="truncate-end">{'To sign ' + (v.fresh ? v.counts.done + ' ' : '')}<Text color={c.rule}>{'─'.repeat(Math.max(0, inner - 9 - (v.fresh ? cellsOf(v.counts.done) : 0)))}</Text></Text>
          </Box>
        ) : null}
        {shownDone.map(agent)}
        {more('more-done', 'done')}
      </Box>
      {chosen ? chosen.draw(rows - fixed - between - place.used) : null}
      {note}
    </Box>
  )
}

// detail is the selected task beside its card: who does it, with which
// settings, its title; its open request as a block; then its report, or its
// transcript (an ended task's behind a press), and the input. least is the
// rows it needs; draw gives it at least those.
function detail(E, v, task, { inner, low, between }) {
  const { Box, Button, Input, Text } = E
  const { c } = v
  const width = inner - 4
  const air = low ? 0 : 1 // the blank rows of a high pane
  const card = cardOf(task, v.fresh)
  const state = stateCard(task)
  const ended = ENDED.includes(task.state)
  const report = ended && !v.activity ? task.report : null
  const feeds = !ended || v.activity
  const ask = task.request ? asked(E, v, task, width, air) : null
  // A task that works while the list could not read whom it waits for.
  const unread = !ask && task.wait === 'unknown'
  const writable = v.fields && OPEN_STATES.includes(task.state)
  const box = writable ? (low ? 1 : 4) : 0
  // Its row in the list has the title too: a low pane keeps the rows for the
  // requests.
  const headed = low ? Number(!ask) : Math.min(2, linesOf(task.title, width))
  const fixed = 1 + headed + (ask ? ask.rows + air : 0) + Number(unread) + box
  const least = fixed + (ended && !v.activity ? (low ? 2 : 6) : ask ? 0 : low ? 3 : 6)

  const since = v.fresh && !ask ? age(task.since, v.now) : ''
  const settings = [task.model, task.effort].filter(Boolean).join(' · ')
  const facts = report ? [
    ...report.counts.map(text => ({ tone: 'fail', text })),
    ...(report.commits ? [{ tone: 't3', text: report.commits + (report.commits === 1 ? ' commit' : ' commits') }] : []),
    ...took(task, report),
    ...(report.signed ? [{ tone: 't3', text: 'signed' }] : []),
  ] : []
  const place = [report?.head && 'head ' + report.head, task.profile, task.workspace].filter(Boolean).map(text => ({ tone: 't3', text }))
  const beside = low && report ? facts : settings ? [{ tone: 't3', text: settings }] : []
  const word = ask && !ended ? '' : state.word
  const left = Math.min(NAME, cellsOf(whoIs(task))) + (word ? 2 + cellsOf(word) : 0) + 8
  const toggle = <Button key="activity" label={v.activity ? 'Close activity' : 'Open activity'} onPress={() => v.onActivity(task.id, !v.activity)} />

  const draw = room => {
    const body = Math.max(least, room) - fixed
    const parts = []
    if (ended && !v.activity) {
      // A high pane's report: a blank row, the summary, its findings, a blank
      // row, the figures, a blank row, the button.
      const findings = low || !report ? [] : report.findings.slice(0, Math.max(0, Math.min(4, body - 8)))
      const hidden = report ? report.findings.length + report.more - findings.length : 0
      const all = [...(findings.length && hidden > 0 ? [{ tone: 't3', text: '+' + hidden + ' findings' }] : []), ...facts, ...(since ? [{ tone: 't3', text: since + ' ago' }] : []), ...place]
      const lines = Math.max(1, low ? body - 1 : body - 5 - (findings.length ? findings.length + 1 : 0) - (cellsOfFigures(all) > width ? 1 : 0))
      parts.push(
        <Box key="report" marginTop={air}><Text key="summary" wrap="wrap" color={report?.summary ? undefined : c.t3} maxLines={lines}>{report?.summary || 'No report.'}</Text></Box>,
        findings.length ? <Box key="findings" flexDirection="column" marginTop={1}>{findings.map((f, i) => findingLine(E, f, c, 'finding-' + i, true))}</Box> : null,
        low ? null : <Box key="figures" marginTop={1}><Text maxLines={2}>{dots(E, all, c)}</Text></Box>,
        <Box key="actions" flexDirection="row" marginTop={air}>{toggle}<Box flexGrow={1} />{low && settings && 19 + cellsOf(settings) <= width ? <Text key="settings" color={c.t3}>{settings}</Text> : null}</Box>,
      )
    }
    if (feeds && body > 0) {
      const above = [
        ended ? toggle : null,
        !low && place.length ? <Text key="place" color={c.t3} wrap="truncate-end">{place.map(p => p.text).join(' · ')}</Text> : null,
      ].filter(Boolean)
      const gap = above.length || ask ? air : 0
      const lead = above.length && ask ? air : 0
      const rest = Math.max(0, body - above.length - gap - lead)
      // The newest rows of a long transcript show.
      parts.push(
        <Box key="feed" flexDirection="column" height={body} overflow="hidden">
          {above.length ? <Box flexDirection="column" flexShrink={0} marginTop={lead}>{above}</Box> : null}
          <Box flexDirection="column" justifyContent="flex-end" overflow="hidden" height={rest} marginTop={gap}>
            <Box flexDirection="column" flexShrink={0} minHeight={rest}>{transcript(E, v.blocks, width, v.watchError, c)}</Box>
          </Box>
        </Box>,
      )
    }
    return (
      <Box key="detail" flexDirection="column" marginTop={between} paddingX={1} flexShrink={0}>
        <Box key="who" flexDirection="row">
          {cards(E, [card], c, v.form, { key: 'card' })}
          <Box flexDirection="column" marginLeft={1} flexGrow={1} flexShrink={1} minWidth={0}>
            <Box flexDirection="row">
              {name(E, task, c, NAME)}
              {word ? <Text key="state" color={c[state.tone]} bold>{'  ' + word}</Text> : null}
              {!ended && since ? <Text key="since" color={c.t3}>{' ' + since}</Text> : null}
              <Box flexGrow={1} />
              {beside.length && left + cellsOfFigures(beside) <= width ? <Text key="beside">{dots(E, beside, c)}</Text> : null}
            </Box>
            {headed ? <Text key="title" bold maxLines={headed}>{task.title}</Text> : null}
            {ask?.body}
            {unread ? <Text key="unread" color={c.t3} wrap="truncate-end">Whether it asks for something is not known.</Text> : null}
            {parts}
          </Box>
        </Box>
        {writable ? (
          <Box key="steer-box" borderStyle={low ? undefined : 'round'} borderColor={low ? undefined : c.rule} paddingX={low ? 0 : 1} marginTop={air}>
            <Input key="steer" label="› " placeholder={'message ' + task.who} submitLabel="send" onSubmit={text => v.onSend(task.id, text)} />
          </Box>
        ) : null}
      </Box>
    )
  }
  return { least, draw }
}

// took is how long a reported task ran.
function took(task, report) {
  const from = timeOf(task.createdAt)
  const to = timeOf(report.at)
  return from !== null && to !== null && to >= from ? [{ tone: 't3', text: duration(to - from) }] : []
}
