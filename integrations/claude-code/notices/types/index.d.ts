// The state the notice rows keep in $.state (hooks/register.js): the
// contract `claude plugin validate` checks the module's state reads against.
// The places, in its digest, of the notices a click opened.
export type OpenNotices = number[]
// A quiet turn that is drawn small: its number, the note of its
// no_reply_needed, the ids of all its rows, and whether a click opened it.
export type QuietTurn = { n: number; note: string; ids: string[]; open: boolean } | null

declare module 'claude-code' {
  interface PluginState {
    'cuejack-notices': {
      // Whether this terminal paints pictures: true once it said so.
      pictures: boolean
      // Per digest id.
      open: StateFamily<OpenNotices>
      // The followed digests: those with an open request, and whether one
      // waits for the owner by the daemon's newest answer.
      live: { id: string; owner: boolean }[]
      // By the turn's place, of 200; kept with the conversation.
      quiet: StateFamily<QuietTurn>
      // How often such values came back: after a restart, a resume or a rewind.
      back: number
    }
  }
}
