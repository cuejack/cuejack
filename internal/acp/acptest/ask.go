package acptest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

var (
	asksArg     = regexp.MustCompile(`fake:asks=(\d+)`)
	withdrawArg = regexp.MustCompile(`fake:ask-withdraw=(\d+)`)
)

// askForm is a form as the Claude adapter builds one for AskUserQuestion:
// one choice and a free-text field.
func askForm() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"question_0": map[string]any{"type": "string", "title": "Color", "oneOf": []any{
			map[string]any{"const": "red", "title": "red"}, map[string]any{"const": "blue", "title": "blue"}}},
		"question_0_custom": map[string]any{"type": "string", "title": "Other"},
	}}
}

// secretForm is a form as codex-acp builds one for request_user_input with
// a secret question. FAKE_ACP_SECRET_KEY spells the mark's key in another
// case.
func secretForm() map[string]any {
	key := "isSecret"
	if k := os.Getenv("FAKE_ACP_SECRET_KEY"); k != "" {
		key = k
	}
	return map[string]any{"type": "object", "required": []any{"token"}, "properties": map[string]any{
		"token": map[string]any{"type": "string", "title": "API token", "_meta": map[string]any{"codex": map[string]any{"isOther": false, key: true}}},
		"note":  map[string]any{"type": "string", "title": "Note"},
	}}
}

// kindsForm has a field of each kind of control. Two names look the same,
// and the second is secret.
const kindsForm = `{"type":"object","required":["port"],"properties":{
"name":{"type":"string","title":"Name","default":"main"},
"\u00e9":{"type":"string","title":"Note"},
"e\u0301":{"type":"string","title":"Key","format":"password"},
"port":{"type":"integer","title":"Port","minimum":1024,"maximum":65535},
"big":{"type":"number","title":"Big"},
"db":{"type":"string","title":"Database","oneOf":[{"const":"lite","title":"SQLite","description":"One file."},{"const":"pg","title":"Postgres"}]},
"checks":{"type":"array","title":"Checks","items":{"enum":["unit","race","ios"]}},
"go":{"type":"boolean","title":"Continue","default":true},
"day":{"type":"string","title":"Day","format":"date"},
"tags":{"type":"array","title":"Tags","items":{"type":"string"}}}}`

// ask runs the question scenarios (see the package comment). Each answer
// is appended to State/answers.log as the JSON the agent received, or as
// "error <code>" for an error answer.
func (a *Agent) ask(s *session, t *turn, body string) (any, error) {
	has := func(d string) bool { return strings.Contains(body, "fake:"+d) }
	finish := func(text string) (any, error) {
		a.chunk(s.ID, text)
		return acp.PromptResponse{StopReason: "end_turn"}, nil
	}
	switch {
	case has("ask-refused"):
		_, nested := a.question(map[string]any{"sessionId": s.ID, "mode": "form", "message": "Nested?", "requestedSchema": map[string]any{
			"type": "object", "properties": map[string]any{"addr": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}}}}})
		_, big := a.question(map[string]any{"sessionId": s.ID, "mode": "form", "message": strings.Repeat("m", 2<<20), "requestedSchema": askForm()})
		return finish("asked: " + errText(nested) + ", " + errText(big))
	case has("ask-abandon"):
		// A request-scoped form that stays open while the turn ends (it
		// belongs to other work of the adapter); the answer is logged.
		schema := askForm()
		if has("ask-abandon-secret") {
			schema = secretForm()
		}
		pending, err := a.peer.Start(acp.MethodElicitation, map[string]any{"requestId": "background-setup", "mode": "form",
			"message": "Codex needs your input to continue.", "requestedSchema": schema})
		if err != nil {
			return nil, err
		}
		go func() { _, _ = a.awaitAnswer(pending) }()
		return finish("turn ended with the question open")
	case has("ask-url"):
		// A URL question that outlives the turn, as MCP OAuth does: the
		// turn ends at once; an accept is followed by elicitation/complete.
		pending, err := a.peer.Start(acp.MethodElicitation, map[string]any{"sessionId": s.ID, "mode": "url", "message": "Sign in to the fixture server",
			"url": "https://example.invalid/oauth", "elicitationId": "fixture-oauth"})
		if err != nil {
			return nil, err
		}
		go func() {
			r, err := a.awaitAnswer(pending)
			if err == nil && r.Action == acp.ActionAccept {
				_ = a.peer.Notify(acp.MethodElicitationComplete, map[string]any{"elicitationId": "fixture-oauth"})
			}
		}()
		return finish("url question sent")
	case has("ask-withdraw="):
		// The adapter gives up after a delay, as codex-acp does when
		// Codex's autoResolutionMs expires (0: at once).
		ms, _ := strconv.Atoi(withdrawArg.FindStringSubmatch(body)[1])
		pending, err := a.peer.Start(acp.MethodElicitation, map[string]any{"sessionId": s.ID, "toolCallId": "item-1", "mode": "form",
			"message": "Codex needs your input to continue.", "requestedSchema": askForm()})
		if err != nil {
			return nil, err
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
		if err := a.peer.Notify(acp.MethodCancelRequest, map[string]any{"requestId": pending.ID}); err != nil {
			return nil, err
		}
		_, err = a.awaitAnswer(pending)
		return finish("withdrawn: " + errText(err))
	case has("asks="):
		n, _ := strconv.Atoi(asksArg.FindStringSubmatch(body)[1])
		var waits []*acp.Pending
		for i := range n {
			p, err := a.peer.Start(acp.MethodElicitation, map[string]any{"sessionId": s.ID, "toolCallId": fmt.Sprintf("ask-%d", i), "mode": "form",
				"message": fmt.Sprintf("Question %d", i), "requestedSchema": askForm()})
			if err != nil {
				return nil, err
			}
			waits = append(waits, p)
		}
		cancelled := false
		for _, p := range waits {
			r, err := a.awaitAnswer(p)
			if err != nil {
				return nil, err
			}
			cancelled = cancelled || r.Action == acp.ActionCancel
		}
		if cancelled {
			return acp.PromptResponse{StopReason: "cancelled"}, nil
		}
		return finish("questions answered")
	}
	// fake:ask, fake:ask-secret, fake:ask-permit: one form question, as a
	// tool call; with ask-permit a permission request waits beside it.
	schema, message := askForm(), "Which color?"
	if has("ask-secret") {
		schema, message = secretForm(), "Codex needs your input to continue."
	}
	if has("ask-secret-int") {
		schema["properties"].(map[string]any)["token"].(map[string]any)["type"] = "integer"
	}
	var requested any = schema
	if has("ask-kinds") {
		requested, message = json.RawMessage(kindsForm), "Every kind?"
	}
	a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "ask", "title": "AskUserQuestion", "kind": "other", "status": "pending"})
	pending, err := a.peer.Start(acp.MethodElicitation, map[string]any{"sessionId": s.ID, "toolCallId": "ask", "mode": "form", "message": message, "requestedSchema": requested})
	if err != nil {
		return nil, err
	}
	if has("ask-permit") {
		go func() { _, _ = a.permit(s, t, false, false, false) }()
	}
	r, err := a.awaitAnswer(pending)
	if err != nil {
		return finish("question failed: " + err.Error())
	}
	if r.Action == acp.ActionCancel {
		return acp.PromptResponse{StopReason: "cancelled"}, nil
	}
	if has("ask-secret-echo") {
		// The tool fails and its error shows the answer, as a tool may.
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "ask", "status": "failed",
			"content": []any{map[string]any{"type": "content", "content": acp.TextBlock("rejected: " + string(r.Content))}}})
	}
	return finish("answered " + r.Action)
}

// question sends one elicitation and waits for its answer.
func (a *Agent) question(params map[string]any) (acp.ElicitationResponse, error) {
	pending, err := a.peer.Start(acp.MethodElicitation, params)
	if err != nil {
		return acp.ElicitationResponse{}, err
	}
	return a.awaitAnswer(pending)
}

// awaitAnswer waits for an elicitation's answer and logs it.
func (a *Agent) awaitAnswer(p *acp.Pending) (acp.ElicitationResponse, error) {
	f, err := p.Wait(context.Background())
	if err != nil {
		return acp.ElicitationResponse{}, err
	}
	var r acp.ElicitationResponse
	if err := acp.Decode(f, &r); err != nil {
		a.logLine("answers.log", errText(err))
		return r, err
	}
	b, _ := json.Marshal(r)
	a.logLine("answers.log", string(b))
	return r, nil
}

func errText(err error) string {
	var e *acp.RPCError
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &e):
		return fmt.Sprintf("error %d", e.Code)
	}
	return err.Error()
}
