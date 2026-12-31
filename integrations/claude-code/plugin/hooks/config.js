// `cuejack integrate claude` writes this file in the installed copy with the
// daemon's agent socket, the plugin tools the Mod pre-approves, every
// originator tool, the Claude Code configuration directory it installed
// into and the command that takes a token usage item. This source
// copy is what `claude plugin test` loads: its socket is a path no daemon
// serves, so tests answer the Mod's requests with a
// mocked $.http.fetch (a session loading it reports the daemon unreachable).
// It pre-approves nothing and, in an executor session, refuses every
// originator tool unless a test's mocked daemon allows nested delegation.
export const agentSocket = '/nonexistent/cuejack-plugin-test/agent.sock'
export const preapproved = []
export const originatorTools = ["delegate","tasks","task","notices","accept","cancel","claim","respond","providers","usage","agents","send","report","no_reply_needed"]
export const configDir = '/nonexistent/cuejack-plugin-test/claude'
export const usageHook = ['/nonexistent/cuejack-plugin-test/cuejack', '--state-dir', '/nonexistent/cuejack plugin test/state', '__usage-hook', '--client', 'claude']
