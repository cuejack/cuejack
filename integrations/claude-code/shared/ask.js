// Whether this terminal paints pictures, asked of Claude Code itself. Pure
// but for its one question: a plugin's register.js gives what a drawing can do.
import { PROBE } from './card.js'

// ASK is the key of the 1 x 1 Image that asks, and probe its next source.
export const ASK = 'cuejack-pictures'
export const probe = { png: PROBE }

// askPictures puts the question through a drawing: at is { sleep(ms), ask()
// (a blit of the mounted Image), current(), yes() }. The blit is taken where
// pictures are painted and denied where the Image draws its alt. Only a taken
// blit says yes, once for the session; a denied one also means "not mounted
// yet", so the question is put a few times. It always goes to the drawing
// made last, with that drawing's own $: one the engine replaced can neither
// answer nor end the asking.
const ASK_AFTER = [30, 70, 200, 700, 2000]
let target = null
let asking = false
export function askPictures(at) {
  target = at
  if (!asking) void asks()
}

// dropQuestion ends the asking: its session ended.
export function dropQuestion() {
  target = null
}

async function asks() {
  asking = true
  while (target) {
    const at = target
    try {
      for (const ms of ASK_AFTER) {
        await at.sleep(ms)
        if (at !== target) break
        const answer = await at.ask()
        // Nothing awaits between this check and the yes: a drawing made or a
        // session ended meanwhile has another target, or none.
        if (answer && !answer.deny && await at.current() && at === target) {
          target = null
          await at.yes()
        }
        if (at !== target) break
      }
    } catch {
      // This drawing is gone; a newer one is asked, if there is one.
    }
    if (at === target) target = null
  }
  asking = false
}
