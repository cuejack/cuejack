package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
)

// Inbound is one frame from the agent with its classification. Exactly one
// of Update, Permission, Question, Completed and Withdrawn is set for those
// message kinds; other
// frames (responses, unknown requests, extension notifications, invalid lines)
// carry only Frame.
type Inbound struct {
	Frame      Frame
	Update     *Update
	Permission *PermissionRequest
	// Question is an elicitation/create, set for every one, also when its
	// params do not decode (Invalid says why).
	Question *ElicitationRequest
	// Completed is the elicitationId of an elicitation/complete.
	Completed string
	// Withdrawn is the JSON-RPC id named by an agent's $/cancel_request.
	Withdrawn json.RawMessage
}

// Sink receives every inbound frame in wire order, before the client acts on
// it. It runs on the reader goroutine: it may answer permissions but must not
// wait for any client call. An error stops the connection.
type Sink func(Inbound) error

// Client is the ACP client role over one agent connection.
type Client struct {
	peer *Peer
	sink Sink
}

func NewClient(r io.Reader, w io.Writer, sink Sink) *Client {
	c := &Client{sink: sink}
	c.peer = NewPeer(r, w, c.handle)
	return c
}

// Done is closed when the client stops reading: after the last frame it
// read has passed the sink.
func (c *Client) Done() <-chan struct{} { return c.peer.Done() }

func (c *Client) handle(f Frame) error {
	in := Inbound{Frame: f}
	switch {
	case f.IsNotification() && f.Method == MethodSessionUpdate:
		if u, err := parseUpdate(f.Params); err == nil {
			in.Update = &u
		}
	case f.IsNotification() && f.Method == MethodCancelRequest:
		var v struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(f.Params, &v) == nil && len(v.RequestID) > 0 {
			in.Withdrawn = v.RequestID
		}
	case f.IsRequest() && f.Method == MethodRequestPermission:
		var p PermissionRequest
		if err := json.Unmarshal(f.Params, &p); err == nil && len(p.Options) > 0 && distinctIDs(p.Options) {
			p.ID, p.Raw = f.ID, f.Params
			in.Permission = &p
		}
	case f.IsRequest() && f.Method == MethodElicitation:
		q := ElicitationRequest{}
		if err := json.Unmarshal(f.Params, &q); err != nil {
			q = ElicitationRequest{Invalid: err.Error()}
		}
		q.ID, q.Raw = f.ID, f.Params
		in.Question = &q
	case f.IsNotification() && f.Method == MethodElicitationComplete:
		var v struct {
			ElicitationID string `json:"elicitationId"`
		}
		if json.Unmarshal(f.Params, &v) == nil {
			in.Completed = v.ElicitationID
		}
	}
	if c.sink != nil {
		if err := c.sink(in); err != nil {
			return err
		}
	}
	// Act only after the sink has seen the frame. The host serves no file
	// system or terminal methods and answers malformed permission requests
	// as invalid; extension notifications are ignored. A question is never
	// answered here: the sink answers or holds it.
	if f.IsRequest() && in.Permission == nil && in.Question == nil {
		code, msg := CodeMethodNotFound, "method not supported by this client: "+f.Method
		if f.Method == MethodRequestPermission {
			code, msg = CodeInvalidParams, "invalid permission request: it needs options, each with its own optionId"
		}
		// A failed write means the agent is gone; the reader sees that next.
		_ = c.peer.RespondError(f.ID, &RPCError{Code: code, Message: msg})
	}
	return nil
}

// distinctIDs reports whether each option has its own id. A decision names only
// the id: with two options under one, nobody can say which one was chosen.
func distinctIDs(options []PermissionOption) bool {
	seen := map[string]bool{}
	for _, o := range options {
		if seen[o.OptionID] {
			return false
		}
		seen[o.OptionID] = true
	}
	return true
}

func (c *Client) Initialize(ctx context.Context, info Implementation) (InitializeResponse, error) {
	var raw json.RawMessage
	err := c.peer.Call(ctx, MethodInitialize, InitializeRequest{ProtocolVersion: ProtocolVersion, ClientCapabilities: Advertised(), ClientInfo: &info}, &raw)
	if err != nil {
		return InitializeResponse{}, err
	}
	var out InitializeResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return InitializeResponse{}, fmt.Errorf("acp: initialize result: %w", err)
	}
	out.Raw = raw
	return out, nil
}

func (c *Client) setup(ctx context.Context, method string, params any) (SessionSetup, error) {
	var raw json.RawMessage
	if err := c.peer.Call(ctx, method, params, &raw); err != nil {
		return SessionSetup{}, err
	}
	var out SessionSetup
	if string(raw) != "null" {
		if err := json.Unmarshal(raw, &out); err != nil {
			return SessionSetup{}, fmt.Errorf("acp: %s result: %w", method, err)
		}
	}
	out.Raw = raw
	return out, nil
}

func (c *Client) NewSession(ctx context.Context, req NewSessionRequest) (SessionSetup, error) {
	req.McpServers = servers(req.McpServers)
	out, err := c.setup(ctx, MethodSessionNew, req)
	if err == nil && out.SessionID == "" {
		err = fmt.Errorf("acp: session/new returned no sessionId")
	}
	return out, err
}

// LoadSession returns after the agent answered; every replayed update sent
// before the answer has already passed through the sink.
func (c *Client) LoadSession(ctx context.Context, req LoadSessionRequest) (SessionSetup, error) {
	req.McpServers = servers(req.McpServers)
	return c.setup(ctx, MethodSessionLoad, req)
}

// ResumeSession continues a session without a replay of its history.
func (c *Client) ResumeSession(ctx context.Context, req ResumeSessionRequest) (SessionSetup, error) {
	req.McpServers = servers(req.McpServers)
	return c.setup(ctx, MethodSessionResume, req)
}

// SetConfigOption sets a session config option. A non-nil at is a hook
// the reader runs with a successful answer's result, after the sink has
// seen it and before any later frame (Peer.StartAt). An error answer does
// not run it.
func (c *Client) SetConfigOption(ctx context.Context, req SetConfigOptionRequest, at func(result json.RawMessage)) (json.RawMessage, error) {
	var hook func(Frame)
	if at != nil {
		hook = func(f Frame) {
			if f.Error == nil && f.Invalid == nil {
				at(f.Result)
			}
		}
	}
	call, err := c.peer.StartAt(MethodSessionSetConfig, req, hook)
	if err != nil {
		return nil, err
	}
	f, err := call.Wait(ctx)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	return raw, Decode(f, &raw)
}

func (c *Client) SetMode(ctx context.Context, req SetModeRequest) error {
	return c.peer.Call(ctx, MethodSessionSetMode, req, nil)
}

// PromptCall is a session/prompt in flight.
type PromptCall struct{ *Pending }

// StartPrompt writes the request and returns; the caller decides when, and
// whether, to wait. Nothing cancels the turn except an explicit Cancel. A
// non-nil at runs in the reader with the response, error or not, after
// every frame before it and before any after it (Peer.StartAt); it must not
// wait for a response.
func (c *Client) StartPrompt(req PromptRequest, at func()) (PromptCall, error) {
	var hook func(Frame)
	if at != nil {
		hook = func(Frame) { at() }
	}
	p, err := c.peer.StartAt(MethodSessionPrompt, req, hook)
	return PromptCall{p}, err
}

func (c PromptCall) Wait(ctx context.Context) (PromptResponse, error) {
	f, err := c.Pending.Wait(ctx)
	if err != nil {
		return PromptResponse{}, err
	}
	return DecodePrompt(f)
}

// DecodePrompt reads a session/prompt response frame.
func DecodePrompt(f Frame) (PromptResponse, error) {
	var out PromptResponse
	if err := Decode(f, &out); err != nil {
		return PromptResponse{}, err
	}
	out.Raw = f.Result
	return out, nil
}

// SteerCall is a `_session/steering` request in flight.
type SteerCall struct{ *Pending }

// StartSteer writes `_session/steering` with idleBehavior promptRequired
// and returns; the caller decides how long to wait. Ending a wait sends
// nothing: the request stays open until the agent answers or the
// connection ends.
func (c *Client) StartSteer(sessionID, text string) (SteerCall, error) {
	req := SteerRequest{SessionID: sessionID, Prompt: []ContentBlock{TextBlock(text)}, Meta: &SteerMeta{}}
	req.Meta.Steering.IdleBehavior = SteerPromptRequired
	p, err := c.peer.Start(MethodSteering, req)
	return SteerCall{p}, err
}

func (c SteerCall) Wait(ctx context.Context) (SteerResponse, error) {
	var out SteerResponse
	f, err := c.Pending.Wait(ctx)
	if err == nil {
		err = Decode(f, &out)
	}
	return out, err
}

// DeleteSession sends session/delete and waits for its answer.
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	return c.peer.Call(ctx, MethodSessionDelete, struct {
		SessionID string `json:"sessionId"`
	}{sessionID}, nil)
}

// StartSetTitle writes session/set_title and returns at once;
// the caller waits for the answer (Pending.Wait, Decode) or not.
func (c *Client) StartSetTitle(sessionID, title string) (*Pending, error) {
	return c.peer.Start(MethodSessionSetTitle, struct {
		SessionID string `json:"sessionId"`
		Title     string `json:"title"`
	}{sessionID, title})
}

// CloseSessionIf sends session/close only while ok holds up to its first
// byte, in the write order (ErrNotWritten when it did not); sent runs once
// that byte is out (Peer.StartIf). Then it waits for the answer.
func (c *Client) CloseSessionIf(ctx context.Context, sessionID string, ok func() bool, sent func()) error {
	call, err := c.peer.StartIf(MethodSessionClose, struct {
		SessionID string `json:"sessionId"`
	}{sessionID}, ok, sent)
	if err != nil {
		return err
	}
	f, err := call.Wait(ctx)
	if err != nil {
		return err
	}
	return Decode(f, nil)
}

// CloseInputIf closes the agent's input, w, in the write order and only
// when ok holds then (Peer.CloseIf).
func (c *Client) CloseInputIf(w io.Closer, ok func() bool) (bool, error) {
	return c.peer.CloseIf(w, ok)
}

// Cancel sends session/cancel. It is the only way this client cancels a turn.
func (c *Client) Cancel(sessionID string) error {
	return c.peer.Notify(MethodSessionCancel, CancelNotification{SessionID: sessionID})
}

// AnswerPermission answers a held request by its JSON-RPC id.
func (c *Client) AnswerPermission(id json.RawMessage, outcome PermissionOutcome) error {
	return c.peer.Respond(id, struct {
		Outcome PermissionOutcome `json:"outcome"`
	}{outcome})
}

// AnswerQuestion answers a held elicitation by its JSON-RPC id.
func (c *Client) AnswerQuestion(id json.RawMessage, r ElicitationResponse) error {
	return c.peer.Respond(id, r)
}

// RefuseQuestion answers an elicitation with a JSON-RPC error: a protocol
// refusal (invalid params) or a withdrawn request (CodeRequestCancelled).
func (c *Client) RefuseQuestion(id json.RawMessage, code int, message string) error {
	return c.peer.RespondError(id, &RPCError{Code: code, Message: message})
}
