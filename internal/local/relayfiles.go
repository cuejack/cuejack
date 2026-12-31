package local

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/cuejack/cuejack/internal/service"
)

// attachFiles reads the files a tool call names and replaces their paths
// with upload tokens: the relay is the caller-side
// reader of an originator, so the daemon never opens an agent's path
// (I10). It acts only on a call whose arguments carry files as a list of
// strings, whatever the tool: the relay holds no tool. Anything else goes
// unchanged; the daemon refuses what it does not take. The rewritten
// frame keeps every other member's bytes as they were, the id included.
// refused is the tool error to answer with instead: nothing was sent.
func (r *relay) attachFiles(ctx context.Context, params json.RawMessage, line []byte) (_ []byte, refused string) {
	var p map[string]json.RawMessage
	if json.Unmarshal(params, &p) != nil {
		return line, ""
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(p["arguments"], &args) != nil {
		return line, ""
	}
	var paths []string
	if raw, ok := args["files"]; !ok || json.Unmarshal(raw, &paths) != nil || len(paths) == 0 {
		return line, ""
	}
	tokens, err := NewClient(r.o.Dir, service.Agent).UploadFiles(ctx, paths)
	if err != nil {
		return nil, err.Error()
	}
	var frame map[string]json.RawMessage
	if json.Unmarshal(line, &frame) != nil {
		return line, ""
	}
	// Encoded without HTML escaping, as the relay writes (encode), and
	// without its newline: frameLine adds one.
	var err2 error
	set := func(m map[string]json.RawMessage, key string, v any) {
		if err2 != nil {
			return
		}
		b, err := encode(v)
		m[key], err2 = bytes.TrimSuffix(b, []byte("\n")), err
	}
	set(args, "files", tokens)
	set(p, "arguments", args)
	set(frame, "params", p)
	if err2 != nil {
		return nil, err2.Error()
	}
	out, err := encode(frame)
	if err != nil {
		return nil, err.Error()
	}
	return bytes.TrimSuffix(out, []byte("\n")), ""
}

// toolError answers a tool call with a tool error result: the call ran no
// tool, and its text says why.
func (l *lineWriter) toolError(id json.RawMessage, text string) {
	l.respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": true})
}
