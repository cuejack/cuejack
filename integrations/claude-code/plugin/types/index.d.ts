// The state the Cuejack view keeps in $.state (hooks/register.js): the
// contract `claude plugin validate` checks the Mod's state reads against.
export type CuejackReport = {
  summary: string
  at: string
  counts: string[]
  more: number
  signed: boolean
  commits: number
  head: string
  findings: { severity: string; location: string; scenario: string }[]
}

export type CuejackRow = {
  id: string
  contextId: string
  state: string
  reason: string
  request: { kind: string; id: string; at: string } | null
  wait: string
  requestsMore: number
  remote: boolean
  title: string
  who: string
  machine: string
  harness: string
  finalizer: boolean
  verdict: string
  workspace: string
  model: string
  effort: string
  profile: string
  createdAt: string
  since: string
  report: CuejackReport | null
}

export type CuejackItem =
  | { kind: 'message' | 'thought' | 'line'; text: string }
  | { kind: 'tool'; id: string; title: string; status: string }
  | { kind: 'plan'; items: { content: string; status: string }[] }

// What the selected task's open request asks, as its own read gives it.
export type CuejackAsked = { id: string; error: string } | { id: string; text: string; detail: string; mode: string; escalated: boolean; settled: boolean }

declare module 'claude-code' {
  interface PluginState {
    cuejack: {
      view: { rows: CuejackRow[]; asked: CuejackAsked | null; note: string; sid: string; failed: boolean; more: boolean; now: number }
      pictures: boolean
      selected: { id: string | null; contextId: string; activity: boolean } | null
      feed: { taskId: string; items: CuejackItem[]; error?: string } | null
      page: { live: number; done: number; task: number }
    }
  }
}
