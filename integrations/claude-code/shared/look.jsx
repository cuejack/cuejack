// What the notice rows, the band and the pane draw alike: the colours, a card as a picture, a tile or a mark, and texts
// measured in cells. Pure: trees from a surface's element table (E). The one
// source is shared/; the installed copy has it in the hooks/ of both plugins.
import { ASK, probe } from './ask.js'
import { HAND, cellsFor, picture } from './card.js'

// The colour roles that a row uses, dark and
// light. ink, paper and onRule are the flat tile's, gold is the bright gold of a
// card in both (its text beside it is `needs`).
const CARD = { gold: '#e8c35a', ink: '#14171c' }
export const PALETTE = {
  dark: { ...CARD, muted: '#a9aeb0', t3: '#8c9a93', rule: '#4b5054', onRule: '#edebe4', live: '#7fb8a8', needs: '#e8c35a', caution: '#c98a3e', fail: '#de5d7a', info: '#8fb3c7',
    brand: '#ec6e4e', paper: '#edebe4', on: '#111614', check: '#2b725f', cross: '#b8325a' },
  light: { ...CARD, muted: '#5f6462', t3: '#5b6861', rule: '#c4c7c2', onRule: '#14171c', live: '#2b725f', needs: '#856000', caution: '#945414', fail: '#b8325a', info: '#2c6086',
    brand: '#ad3c19', paper: '#dedbcf', on: '#ffffff', check: '#225f4e', cross: '#a32650' },
}

// colorsOf picks the palette for the session's theme name: `light` or
// `light-*` is light; any other name, or none, is dark (as markOf).
export function colorsOf(theme) {
  return typeof theme === 'string' && /^light(?:-|$)/.test(theme) ? PALETTE.light : PALETTE.dark
}

const SEVERITY = /^P(\d+)$/
export const rank = s => Number(SEVERITY.exec(s)?.[1] ?? 1e9)

// Cuejack writes nanoseconds; cut to milliseconds before Date.parse.
export function timeOf(value) {
  if (typeof value !== 'string' || value === '') return null
  const ms = Date.parse(value.replace(/(\.\d{3})\d+/, '$1'))
  return Number.isFinite(ms) ? ms : null
}

export function duration(ms) {
  const minutes = Math.floor(ms / 60_000)
  if (minutes < 1) return '<1m'
  if (minutes < 60) return minutes + 'm'
  const hours = Math.floor(minutes / 60)
  return minutes % 60 ? hours + 'h ' + (minutes % 60) + 'm' : hours + 'h'
}

// first and last keep the ends of a text of at most n characters, the cut
// marked; whole characters, never half of a wide one.
export function first(t, n) {
  const all = [...t]
  return all.length > n ? all.slice(0, Math.max(0, n - 1)).join('') + '…' : t
}
export function last(t, n) {
  const all = [...t]
  return all.length > n ? '…' + all.slice(1 - n).join('') : t
}

// plain is a typed text on one line, control characters removed.
export function plain(text) {
  return String(text ?? '').replace(/\s+/g, ' ').replace(/[\u0000-\u001f\u007f-\u009f]/g, '').trim()
}

// A request's faces and mark: for the owner, for anyone else, settled.
export const ASKS = {
  approval: { gold: 'approval', calm: 'ask', was: 'was-approval', mark: '!', word: 'Approval' },
  question: { gold: 'question', calm: 'query', was: 'was-question', mark: '?', word: 'Question' },
  uncertain: { gold: 'uncertain', calm: 'unsure', was: 'was-uncertain', mark: '…', word: 'Uncertain' },
}

// findingCounts names a review's findings by severity, highest first
// ("1 P1", "2 P2"), and the ones the read left out.
export function findingCounts(report) {
  const counts = new Map()
  for (const f of report?.findings ?? []) counts.set(f.severity || '?', (counts.get(f.severity || '?') ?? 0) + 1)
  const parts = [...counts].sort((a, b) => rank(a[0]) - rank(b[0]) || a[0].localeCompare(b[0])).map(([s, n]) => n + ' ' + s)
  if (report?.findingsOmitted > 0) parts.push('+' + report.findingsOmitted + ' more')
  return parts
}

// tileOf are a card's two rows as flat cells: [text, colour, background].
function tileOf(m, c) {
  const dashed = mark => [[['▏' + mark + '▕', c.t3]], [['▏▁▕', c.t3]]]
  const two = (bg, ink) => [[[' ' + m.mark + ' ', ink, bg]], [['   ', ink, bg]]]
  switch (m.face) {
    case 'ok': return two(c.paper, c.check)
    case 'go': return [[[' ✓ ', c.check, c.paper]], [['   ', c.on, c.live]]]
    case 'nogo': return [[['   ', c.on, c.fail]], [[' ✕ ', c.cross, c.paper]]]
    case 'idle': return two(c.brand, c.on)
    case 'canceled': return dashed('▔')
    case 'unreadable': return dashed('?')
    case 'was-approval':
    case 'was-question':
    case 'was-uncertain': return dashed(m.mark)
    case 'queued': return two(c.rule, c.onRule)
    default: return m.needs ? two(c.gold, c.ink) : two(c[m.tone], c.on)
  }
}

function tile(E, m, c, key) {
  const { Box, Text } = E
  return (
    <Box key={key} flexDirection="column" width={3} flexShrink={0}>
      {tileOf(m, c).map((row, i) => <Text key={'t' + i}>{row.map(([t, ink, bg], k) => <Text key={'c' + k} color={ink} backgroundColor={bg} bold>{t}</Text>)}</Text>)}
    </Box>
  )
}

// A drawing's form: `picture` (a terminal that said it paints them), `tile`
// (any other terminal, or not answered yet) or `mark` (the desktop app, VS
// Code and the phone: a sign in its colour, no cells there).

// handWidth is the columns the cards of a hand of n take: two cards keep
// room for two tiles.
export const handWidth = n => Math.max(cellsFor(n), n > 1 ? 7 : 3)

// cards is the card of one item or the hand of several, at most `most`: one
// picture, or the tiles that fit in the picture's cells, side by side, so the
// text beside them stands still when a picture takes their place; whole shows
// every tile, however wide. The picture's alt is its marks; key is the only
// one of its drawing.
export function cards(E, list, c, form, { key = 'cards', most = HAND, whole = false } = {}) {
  const { Box, Text, Image } = E
  if (form === 'mark') return <Text key={key} color={c[list[0].tone]} bold>{list.length === 1 ? list[0].mark : '✱'}</Text>
  const shown = list.slice(0, most)
  const width = whole && form === 'tile' ? shown.length * 4 - 1 : handWidth(shown.length)
  if (form === 'picture') return <Box key={key} width={width} flexShrink={0}>{painted(Image, shown, false, key)}</Box>
  return <Box key={key} flexDirection="row" columnGap={1} width={width} flexShrink={0}>{shown.slice(0, Math.floor((width + 1) / 4)).map((m, i) => tile(E, m, c, 'tile-' + i))}</Box>
}

function painted(Image, shown, low, key) {
  const p = picture(shown.map(m => ({ face: m.face, harness: m.harness, finalizer: m.finalizer, up: m.needs })), low)
  return <Image key={key} source={{ png: p.png }} columns={p.columns} rows={p.rows} alt={shown.map(m => m.mark).join(' ')} />
}

// lowCards is a card, or a pile of at most three, one row high: LOW or
// PILE columns in both forms. A pile's tile is its first card's.
export const LOW = 3
export const PILE = 4
export function lowCards(E, list, c, form, key) {
  const { Box, Text, Image } = E
  if (form === 'mark') return <Text key={key} color={c[list[0].tone]} bold>{list[0].mark}</Text>
  const shown = list.slice(0, 3)
  const width = list.length > 1 ? PILE : LOW
  if (form === 'picture') return <Box key={key} width={width} flexShrink={0} justifyContent="flex-end">{painted(Image, shown, true, key)}</Box>
  const m = shown[0]
  const [text, ink, bg] = m.face === 'nogo' ? [' ✕ ', c.cross, c.paper] : tileOf(m, c)[0][0]
  return <Box key={key} width={width} flexShrink={0}><Text key="t"><Text key="c" color={ink} backgroundColor={bg} bold>{text}</Text>{shown.length > 1 ? <Text key="under" color={bg ?? c.t3}>▐</Text> : ''}</Text></Box>
}

export const dots = (E, list, c) => {
  const { Text } = E
  return list.flatMap(({ tone, text, bold }, i) => [i ? <Text key={'d' + i} color={c.t3}> · </Text> : '', <Text key={'f' + i} color={c[tone]} bold={bold}>{text}</Text>])
}

// cellsOf is how many cells t takes: two for a wide character.
export const cellsOf = t => [...t].reduce((n, ch) => n + (/[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6\u{1f300}-\u{1faff}\u{20000}-\u{3fffd}]/u.test(ch) ? 2 : 1), 0)
export const cellsOfFigures = list => list.reduce((n, f, i) => n + (i ? 3 : 0) + cellsOf(f.text), 0)

// fit is t in at most n cells, a cut marked.
export function fit(t, n) {
  if (cellsOf(t) <= n) return t
  let out = ''
  let used = 1
  for (const ch of t) {
    used += cellsOf(ch)
    if (used > n) break
    out += ch
  }
  return n < 1 ? '' : out.trimEnd() + '…'
}

// linesOf is how many rows of n cells t takes, its words wrapped as the
// terminal wraps them.
export function linesOf(t, n) {
  let rows = 0
  for (const line of String(t).split('\n')) {
    let used = 0
    rows++
    for (const word of line.split(/(?<= )/)) {
      const cells = cellsOf(word.trimEnd())
      if (used && used + cells > n) {
        rows++
        used = 0
      }
      if (cells > n) rows += Math.ceil(cells / n) - 1
      used = cells > n ? cells % n || n : used + cellsOf(word)
    }
  }
  return rows
}

// askCell is the Image that asks for pictures, seen by nobody. Its column
// is kept free in every form, so the answer moves nothing.
export const askCell = ({ Image }) => <Image key={ASK} source={probe} columns={1} rows={1} alt=" " />

export function findingLine(E, f, c, key, cut) {
  const { Text } = E
  return (
    <Text key={key} wrap={cut ? 'truncate-end' : 'wrap'}>
      <Text color={rank(f.severity) <= 1 ? c.fail : c.caution} bold>{f.severity || '?'}</Text>
      {f.location ? <Text color={c.t3}>{' ' + plain(f.location)}</Text> : ''}
      <Text color={c.muted}>{'  ' + plain(f.scenario)}</Text>
    </Text>
  )
}
