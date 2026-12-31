// Cuejack's cards as pictures (docs/modules/claude-code-notice-rows.md):
// sprites of the island's card (cards.js, generated from its drawing), put
// together here into one PNG for one card or for a hand. Pure.
import { CARDS } from './cards.js'

// A sprite is a card on 3 x 2 cells at two pixels a point (48 x 64 px); a
// picture is 68 px high, so a card has 2 px of air above and below.
const [CARD_W, CARD_H] = CARDS.card
const HIGH = 68
// A hand shows each card but the last by its left two and a half cells: its
// mark whole, with room before the next card. That card's edge would cut the
// frame's right line and the lower right star, so a covered card has neither.
const STEP = 40
const STARRED = new Set(['ok', 'nogo', 'question', 'query', 'working'])
// The least corner of the star and its gap in the frame, the first column to
// go in the rows above, and past the star. A card at work has them further in,
// and its edge behind them.
const CUT = { x: 34, y: 46, right: STEP - 1, end: 45 }
const WORK_CUT = { x: 32, y: 48, right: 37, end: 43 }
// An approval's card is bound by a briar and smaller: what lies under it shows
// at its clear margin. Under the next card it has a face of its own (-under).
const BOUND = new Set(['approval', 'ask'])
const CELL_W = 16
const GAP = 4
const [LOGO_X, LOGO_Y, LOGO_SIDE] = CARDS.box // the logo's box in a card

// HAND bounds the cards of one picture.
export const HAND = 8

// cellsFor is how many columns a picture of n cards fills.
export const cellsFor = n => Math.ceil((CARD_W + (Math.min(n, HAND) - 1) * STEP) / CELL_W)

// The faces with a harness logo, by the ground its box is drawn on; the
// faces with a finalizer's rim.
const GROUND = { ok: 'ok', go: 'ok', nogo: 'ok', working: 'working', queued: 'queued' }
const RIMMED = new Set(['ok', 'go', 'nogo', 'idle'])

const bytes = text => Uint8Array.fromBase64(text)
const palette = bytes(CARDS.palette)
const TRANSPARENT = 0

function unpack(sprite) {
  const runs = bytes(sprite)
  const out = []
  for (let i = 0; i < runs.length; i += 2) for (let n = 0; n < runs[i]; n++) out.push(runs[i + 1])
  return Uint8Array.from(out)
}

// artOf is the logo a card shows: Claude Code's is on the faces; another
// known harness's, or an unknown one's initial, replaces it.
function artOf(harness) {
  if (harness === 'claude' || 'ok ' + harness in CARDS.logos) return harness
  const initial = String(harness ?? '').slice(0, 1).toLowerCase()
  return 'ok ' + initial in CARDS.logos ? initial : '?'
}

const faces = new Map() // key -> pixels, at most one per face, art and rim
function face(card) {
  const ground = GROUND[card.face]
  const art = ground ? artOf(card.harness) : 'claude'
  const name = card.face + (card.finalizer && RIMMED.has(card.face) ? '+' : '')
  const key = name + ' ' + art
  const known = faces.get(key)
  if (known) return known
  const px = unpack(CARDS.faces[name])
  if (art !== 'claude') {
    const box = unpack(CARDS.logos[ground + ' ' + art])
    // A NOGO card is reversed: the logo's box, symmetric in the card, turns.
    if (card.face === 'nogo') box.reverse()
    for (let y = 0; y < LOGO_SIDE; y++) px.set(box.subarray(y * LOGO_SIDE, (y + 1) * LOGO_SIDE), (LOGO_Y + y) * CARD_W + LOGO_X)
  }
  faces.set(key, px)
  return px
}

// over is the palette's colour nearest to colour a over colour b.
const blends = new Map()
function over(a, b) {
  const alpha = palette[a * 4 + 3]
  if (alpha === 255 || b === TRANSPARENT) return alpha === 0 ? b : a
  if (alpha === 0) return b
  const key = a * 256 + b
  const known = blends.get(key)
  if (known !== undefined) return known
  const under = palette[b * 4 + 3] / 255
  const top = alpha / 255
  const whole = top + under * (1 - top)
  const want = [0, 1, 2].map(i => (palette[a * 4 + i] * top + palette[b * 4 + i] * under * (1 - top)) / whole)
  want.push(whole * 255)
  let best = 0
  let least = Infinity
  for (let i = 0; i < palette.length / 4; i++) {
    const d = want.reduce((sum, v, k) => sum + (v - palette[i * 4 + k]) ** 2, 0)
    if (d < least) [best, least] = [i, d]
  }
  blends.set(key, best)
  return best
}

const CRC = Uint32Array.from({ length: 256 }, (_, n) => {
  for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1
  return n >>> 0
})

function chunk(type, data) {
  const out = new Uint8Array(12 + data.length)
  const view = new DataView(out.buffer)
  view.setUint32(0, data.length)
  for (let i = 0; i < 4; i++) out[4 + i] = type.charCodeAt(i)
  out.set(data, 8)
  let crc = 0xffffffff
  for (let i = 4; i < 8 + data.length; i++) crc = CRC[(crc ^ out[i]) & 255] ^ (crc >>> 8)
  view.setUint32(8 + data.length, (crc ^ 0xffffffff) >>> 0)
  return out
}

function join(parts) {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0))
  let at = 0
  for (const p of parts) {
    out.set(p, at)
    at += p.length
  }
  return out
}

// png is a palette PNG of at most 65535 bytes of pixels: one stored block,
// as the module has no compressor. HAND cards are 22916 bytes.
function png(px, wide) {
  const used = [...new Set(px)]
  const place = new Map(used.map((c, i) => [c, i]))
  const high = px.length / wide
  const raw = new Uint8Array(high * (wide + 1))
  px.forEach((c, i) => { raw[i + Math.floor(i / wide) + 1] = place.get(c) })
  let a = 1
  let b = 0
  for (const v of raw) {
    a = (a + v) % 65521
    b = (b + a) % 65521
  }
  const n = raw.length
  const data = join([Uint8Array.of(0x78, 1, 1, n & 255, n >> 8, ~n & 255, (~n >> 8) & 255), raw, Uint8Array.of(b >> 8, b & 255, a >> 8, a & 255)])
  const head = new Uint8Array(13)
  const view = new DataView(head.buffer)
  view.setUint32(0, wide)
  view.setUint32(4, high)
  head.set([8, 3], 8)
  return join([
    Uint8Array.of(0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a),
    chunk('IHDR', head),
    chunk('PLTE', Uint8Array.from(used.flatMap(c => [...palette.subarray(c * 4, c * 4 + 3)]))),
    chunk('tRNS', Uint8Array.from(used.map(c => palette[c * 4 + 3]))),
    chunk('IDAT', data),
    chunk('IEND', new Uint8Array(0)),
  ])
}

// covered is a card's pixels in a hand under the next card: the last columns
// it shows repeat the one before, the star's columns the frame beside it;
// beside a bound card, whose clear margin shows more, all to the star's end. The
// card's round corner stays.
const OUTLINES = new Set(['queued', 'canceled', 'unreadable', 'was-approval', 'was-question', 'was-uncertain'])
function covered(card, next) {
  if (BOUND.has(card.face)) return face({ face: card.face + '-under' })
  if (OUTLINES.has(card.face)) return face(card)
  const cut = card.face === 'working' ? WORK_CUT : CUT
  const px = face(card).slice()
  for (let y = 0; y < CARD_H; y++) {
    const from = STARRED.has(card.face) && y >= cut.y ? cut.x : cut.right
    const to = BOUND.has(next.face) ? cut.end : STEP
    for (let x = from; x < to; x++) if (palette[px[y * CARD_W + x] * 4 + 3] > 200) px[y * CARD_W + x] = px[y * CARD_W + from - 1]
  }
  return px
}

// lowCells is how many columns a picture of n cards one row high fills.
export const lowCells = n => Math.ceil(cellsFor(n) / 2)

// picture is one PNG (base64) of cards side by side, each on the one
// before it, with the cells it fills: two rows, or one when it is low (the
// same pixels at half the size). A card is { face, harness, finalizer, up };
// up lifts it. At most HAND cards; the pictures drawn last are kept.
const PICTURES = 64
const pictures = new Map()
export function picture(cards, low = false) {
  const shown = cards.slice(0, HAND)
  const key = low + JSON.stringify(shown.map(c => [c.face, GROUND[c.face] ? artOf(c.harness) : '', !!c.finalizer, !!c.up]))
  const known = pictures.get(key)
  if (known) return known
  const columns = low ? lowCells(shown.length) : cellsFor(shown.length)
  const wide = columns * CELL_W * (low ? 2 : 1)
  // The odd cell of a low picture is shared by its two sides.
  const left = low ? (wide - CARD_W - (shown.length - 1) * STEP) >> 1 : 0
  const px = new Uint8Array(wide * HIGH)
  // A card hides what lies under it, also where it is only an outline; a bound
  // one only where it is drawn.
  const solid = face({ face: 'fail' })
  shown.forEach((card, i) => {
    const top = low || shown.length === 1 ? 2 : card.up ? 0 : 4
    const sprite = i < shown.length - 1 ? covered(card, shown[i + 1]) : face(card)
    const hides = BOUND.has(card.face) ? sprite : solid
    for (let y = 0; y < CARD_H; y++) {
      // At half the size the thin edges are gone: a gap parts the cards.
      for (let x = low && i ? -GAP : 0; x < 0; x++) px[(y + top) * wide + left + i * STEP + x] = TRANSPARENT
      for (let x = 0; x < CARD_W; x++) {
        const at = (y + top) * wide + left + i * STEP + x
        const under = palette[hides[y * CARD_W + x] * 4 + 3] > 127 ? TRANSPARENT : px[at]
        px[at] = over(sprite[y * CARD_W + x], under)
      }
    }
  })
  const out = { png: png(px, wide).toBase64(), columns, rows: low ? 1 : 2 }
  pictures.set(key, out)
  while (pictures.size > PICTURES) pictures.delete(pictures.keys().next().value)
  return out
}

// PROBE is a transparent pixel: the Image that asks whether the terminal
// paints pictures, seen by nobody.
export const PROBE = png(Uint8Array.of(TRANSPARENT), 1).toBase64()
