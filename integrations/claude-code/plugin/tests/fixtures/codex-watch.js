// Synthetic full watch pages after the host normalizes Codex ACP updates
// (agent_message_chunk, agent_thought_chunk, tool_call/update and plan).
// This is the service wire shape, not raw Codex app-server notifications.
const line = (entry, at) => ({ taskId: 't1', at: '2026-10-11T00:00:0' + at + 'Z', text: '', entry })

export const CODEX_SNAPSHOT = {
  cursor: 'w1.7.fixture', lines: [],
  snapshot: {
    tasks: [{ taskId: 't1', state: 'working', generation: 1, attemptId: 'att_fixture' }],
    lines: [
      line({ kind: 'turn', text: 'Fix the Mod view' }, 1),
      line({ kind: 'thought', text: 'Compare working ' }, 2),
      line({ kind: 'thought', text: 'and queued tasks', cont: true }, 3),
      line({ kind: 'tool', tool: { id: 'call_1', kind: 'execute', title: 'rg agentsOf', status: 'in_progress', input: 'command: rg agentsOf' } }, 4),
      line({ kind: 'tool', tool: { id: 'call_1', status: 'completed', output: 'view.js: agentsOf' } }, 5),
      line({ kind: 'plan', plan: [{ content: 'Read the view tests', status: 'in_progress', priority: 'high' }] }, 6),
      line({ kind: 'message', text: 'Inspecting **agent state**.' }, 7),
    ],
  },
}

export const CODEX_DELTA = {
  cursor: 'w1.8.fixture',
  lines: [line({ kind: 'message', text: ' Found the request limit.', cont: true }, 8)],
}
