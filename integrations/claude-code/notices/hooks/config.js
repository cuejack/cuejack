// `cuejack integrate claude` writes this file in the installed copy with the
// daemon's agent socket. This source copy is what `claude plugin test`
// loads: its socket is a path no daemon serves, so tests answer the reads
// with a mocked $.http.fetch.
export const agentSocket = '/nonexistent/cuejack-plugin-test/agent.sock'
