package acp

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// ProtocolVersion is the ACP major version this package speaks.
const ProtocolVersion = 1

const (
	MethodInitialize        = "initialize"
	MethodSessionNew        = "session/new"
	MethodSessionLoad       = "session/load"
	MethodSessionPrompt     = "session/prompt"
	MethodSessionCancel     = "session/cancel"
	MethodSessionDelete     = "session/delete"
	MethodSessionResume     = "session/resume"
	MethodSessionClose      = "session/close"
	MethodSessionSetMode    = "session/set_mode"
	MethodSessionSetConfig  = "session/set_config_option"
	MethodSessionSetTitle   = "session/set_title"
	MethodSessionUpdate     = "session/update"
	MethodRequestPermission = "session/request_permission"
	// MethodElicitation asks the user a question (a form or a URL to open);
	// MethodElicitationComplete says a URL elicitation finished.
	MethodElicitation         = "elicitation/create"
	MethodElicitationComplete = "elicitation/complete"
	MethodCancelRequest       = "$/cancel_request"
	// MethodSteering is the steering extension both official adapters
	// implement: it puts a prompt into the turn that runs now.
	MethodSteering = "_session/steering"
)

type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ClientCapabilities advertises elicitation (questions as forms and URLs)
// and nothing else beyond the protocol core: the host serves no file system
// or terminal requests.
type ClientCapabilities struct {
	Fs          FsCapabilities           `json:"fs"`
	Terminal    bool                     `json:"terminal"`
	Elicitation *ElicitationCapabilities `json:"elicitation,omitempty"`
}

// ElicitationCapabilities: a mode counts only when its key is present.
type ElicitationCapabilities struct {
	Form *struct{} `json:"form,omitempty"`
	URL  *struct{} `json:"url,omitempty"`
}

// Advertised is what Initialize sends: form and URL elicitation.
func Advertised() ClientCapabilities {
	return ClientCapabilities{Elicitation: &ElicitationCapabilities{Form: &struct{}{}, URL: &struct{}{}}}
}

type FsCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
}

type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	Raw               json.RawMessage   `json:"-"`
}

// SteeringSupported reports whether an InitializeResponse (raw) advertises
// the steering extension in `_meta.steering.supported`.
func SteeringSupported(raw json.RawMessage) bool {
	var v struct {
		Meta struct {
			Steering struct {
				Supported bool `json:"supported"`
			} `json:"steering"`
		} `json:"_meta"`
	}
	return json.Unmarshal(raw, &v) == nil && v.Meta.Steering.Supported
}

// DeleteSupported reports whether an InitializeResponse (raw) advertises
// session/delete in `agentCapabilities.sessionCapabilities.delete`.
func DeleteSupported(raw json.RawMessage) bool { return sessionCapability(raw, "delete") }

// ResumeSupported reports whether an InitializeResponse (raw) advertises
// session/resume in `agentCapabilities.sessionCapabilities.resume`.
func ResumeSupported(raw json.RawMessage) bool { return sessionCapability(raw, "resume") }

// TitleSupported reports whether an InitializeResponse (raw) advertises
// session/set_title (stable from ACP schema v1.37.0) in `agentCapabilities.sessionCapabilities.title`.
func TitleSupported(raw json.RawMessage) bool { return sessionCapability(raw, "title") }

// CloseSupported reports whether an InitializeResponse (raw) advertises
// session/close in `agentCapabilities.sessionCapabilities.close`.
func CloseSupported(raw json.RawMessage) bool { return sessionCapability(raw, "close") }

func sessionCapability(raw json.RawMessage, name string) bool {
	var v struct {
		AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	d, ok := v.AgentCapabilities.SessionCapabilities[name]
	return ok && string(d) != "null"
}

// AgentCapabilities decodes what the host acts on and keeps the rest raw.
type AgentCapabilities struct {
	LoadSession         bool                       `json:"loadSession"`
	SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities,omitempty"`
	PromptCapabilities  json.RawMessage            `json:"promptCapabilities,omitempty"`
	McpCapabilities     json.RawMessage            `json:"mcpCapabilities,omitempty"`
}

type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// StdioServer is an ACP stdio MCP server entry. Args and Env always encode as
// arrays, never null.
type StdioServer struct {
	Name    string
	Command string
	Args    []string
	Env     []EnvVariable
}

func (s StdioServer) MarshalJSON() ([]byte, error) {
	args, env := s.Args, s.Env
	if args == nil {
		args = []string{}
	}
	if env == nil {
		env = []EnvVariable{}
	}
	return json.Marshal(struct {
		Name    string        `json:"name"`
		Command string        `json:"command"`
		Args    []string      `json:"args"`
		Env     []EnvVariable `json:"env"`
	}{s.Name, s.Command, args, env})
}

func (s *StdioServer) UnmarshalJSON(b []byte) error {
	var v struct {
		Name    string        `json:"name"`
		Command string        `json:"command"`
		Args    []string      `json:"args"`
		Env     []EnvVariable `json:"env"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*s = StdioServer{Name: v.Name, Command: v.Command, Args: v.Args, Env: v.Env}
	return nil
}

func servers(list []StdioServer) []StdioServer {
	if list == nil {
		return []StdioServer{}
	}
	return list
}

type NewSessionRequest struct {
	Cwd        string          `json:"cwd"`
	McpServers []StdioServer   `json:"mcpServers"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

type LoadSessionRequest struct {
	SessionID  string          `json:"sessionId"`
	Cwd        string          `json:"cwd"`
	McpServers []StdioServer   `json:"mcpServers"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

// ResumeSessionRequest continues a session without replaying its history.
type ResumeSessionRequest struct {
	SessionID  string          `json:"sessionId"`
	Cwd        string          `json:"cwd"`
	McpServers []StdioServer   `json:"mcpServers"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

// SessionSetup is the shared part of session/new, session/load and
// session/resume responses.
type SessionSetup struct {
	SessionID     string          `json:"sessionId,omitempty"`
	Modes         *ModeState      `json:"modes,omitempty"`
	ConfigOptions []ConfigOption  `json:"configOptions,omitempty"`
	Raw           json.RawMessage `json:"-"`
}

type ModeState struct {
	CurrentModeID  string `json:"currentModeId"`
	AvailableModes []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
	} `json:"availableModes"`
}

// ConfigOption is a session configuration option. Category ("mode", "model",
// "thought_level", ...) identifies its meaning; ID is what set_config_option takes.
type ConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type,omitempty"`
	CurrentValue json.RawMessage `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
}

// Values flattens a select option's values, plain or grouped.
func (o ConfigOption) Values() []string {
	var items []struct {
		Value   string          `json:"value"`
		Options json.RawMessage `json:"options"`
	}
	if json.Unmarshal(o.Options, &items) != nil {
		return nil
	}
	var out []string
	for _, item := range items {
		if item.Value != "" {
			out = append(out, item.Value)
		}
		if len(item.Options) > 0 {
			out = append(out, ConfigOption{Options: item.Options}.Values()...)
		}
	}
	return out
}

// ChoiceName is the display name a select option gives value, plain or
// grouped, or "" when it lists no such value or names it not.
func (o ConfigOption) ChoiceName(value string) string {
	var items []struct {
		Value   string          `json:"value"`
		Name    string          `json:"name"`
		Options json.RawMessage `json:"options"`
	}
	if value == "" || json.Unmarshal(o.Options, &items) != nil {
		return ""
	}
	for _, item := range items {
		if item.Value == value {
			return item.Name
		}
		if len(item.Options) > 0 {
			if name := (ConfigOption{Options: item.Options}).ChoiceName(value); name != "" {
				return name
			}
		}
	}
	return ""
}

type SetConfigOptionRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type SetModeRequest struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// Data and MimeType are an image block's base64 bytes and type.
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

func TextBlock(s string) ContentBlock { return ContentBlock{Type: "text", Text: s} }

// ImageBlock is an image content block of raw bytes.
func ImageBlock(data []byte, mime string) ContentBlock {
	return ContentBlock{Type: "image", Data: base64.StdEncoding.EncodeToString(data), MimeType: mime}
}

// ImageSupported reports whether an InitializeResponse (raw) declares image
// prompt content in `agentCapabilities.promptCapabilities.image`.
func ImageSupported(raw json.RawMessage) bool {
	var v struct {
		AgentCapabilities struct {
			PromptCapabilities struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
		} `json:"agentCapabilities"`
	}
	return json.Unmarshal(raw, &v) == nil && v.AgentCapabilities.PromptCapabilities.Image
}

type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

type PromptResponse struct {
	StopReason string          `json:"stopReason"`
	Raw        json.RawMessage `json:"-"`
}

// SteerRequest is a `_session/steering` request. Meta carries
// `steering.idleBehavior: "promptRequired"`, so an adapter that has no turn
// running changes nothing and says so (the Claude adapter; codex-acp ignores
// it and starts a new turn).
type SteerRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
	Meta      *SteerMeta     `json:"_meta,omitempty"`
}

type SteerMeta struct {
	Steering struct {
		IdleBehavior string `json:"idleBehavior,omitempty"`
	} `json:"steering"`
}

// Steering outcomes. Failed is codex-acp's: nothing was delivered.
const (
	SteerInjected       = "injected"
	SteerStartedNewTurn = "startedNewTurn"
	SteerPromptRequired = "promptRequired"
	SteerFailed         = "failed"
)

type SteerResponse struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

type CancelNotification struct {
	SessionID string `json:"sessionId"`
}

// ToolCallRef is the part of a tool call the host summarizes. Name is the
// adapter's tool name where it sends one (the Claude adapter does in
// permission requests); Title is display text and may come from the model.
type ToolCallRef struct {
	ToolCallID string `json:"toolCallId"`
	Name       string `json:"name,omitempty"`
	Title      string `json:"title,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Status     string `json:"status,omitempty"`
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// PermissionRequest is an inbound session/request_permission. ID is its
// JSON-RPC id: the request stays open until AnswerPermission uses it. Raw is
// the request params verbatim, including the operation an approver must see
// (rawInput, diff or terminal content, _meta).
type PermissionRequest struct {
	ID        json.RawMessage    `json:"-"`
	Raw       json.RawMessage    `json:"-"`
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallRef        `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// PermissionOutcome is either a selected option or cancelled.
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

func Selected(optionID string) PermissionOutcome {
	return PermissionOutcome{Outcome: "selected", OptionID: optionID}
}

func Cancelled() PermissionOutcome { return PermissionOutcome{Outcome: "cancelled"} }

// ElicitationRequest is an inbound elicitation/create: a question for the
// user, as a form (RequestedSchema) or a URL to open. ID is its JSON-RPC
// id: the request stays open until AnswerQuestion or RefuseQuestion uses
// it. Raw is the params verbatim. Invalid is why the params did not decode;
// the request is still surfaced so the host can record its refusal.
type ElicitationRequest struct {
	ID              json.RawMessage `json:"-"`
	Raw             json.RawMessage `json:"-"`
	Invalid         string          `json:"-"`
	SessionID       string          `json:"sessionId,omitempty"`
	RequestID       json.RawMessage `json:"requestId,omitempty"`
	ToolCallID      string          `json:"toolCallId,omitempty"`
	Mode            string          `json:"mode"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
	URL             string          `json:"url,omitempty"`
	ElicitationID   string          `json:"elicitationId,omitempty"`
}

// Elicitation modes.
const (
	ModeForm = "form"
	ModeURL  = "url"
)

// Elicitation actions.
const (
	ActionAccept  = "accept"
	ActionDecline = "decline"
	ActionCancel  = "cancel"
)

// ElicitationResponse answers an elicitation: Content only with accept.
type ElicitationResponse struct {
	Action  string          `json:"action"`
	Content json.RawMessage `json:"content,omitempty"`
}

// CodeRequestCancelled answers a request its sender withdrew with
// $/cancel_request.
const CodeRequestCancelled = -32800

// Update is one session/update, classified only by its raw sessionUpdate
// string. Raw is the update object verbatim, including unknown kinds.
type Update struct {
	SessionID string
	Kind      string
	Raw       json.RawMessage
}

// KnownKinds lists the update kinds this package interprets or has seen from
// the official adapters. Others pass through unchanged.
var KnownKinds = map[string]bool{
	"user_message_chunk": true, "agent_message_chunk": true, "agent_thought_chunk": true,
	"tool_call": true, "tool_call_update": true, "plan": true,
	"available_commands_update": true, "current_mode_update": true,
	"config_option_update": true, "session_info_update": true, "usage_update": true,
}

// SessionTitle reads a session_info_update title. An absent or null title
// leaves the previous name unchanged; an empty title removes it.
func (u Update) SessionTitle() (string, bool) {
	if u.Kind != "session_info_update" {
		return "", false
	}
	var v struct {
		Title *string `json:"title"`
	}
	if json.Unmarshal(u.Raw, &v) != nil || v.Title == nil {
		return "", false
	}
	return *v.Title, true
}

func (u Update) Known() bool { return KnownKinds[u.Kind] }

// Text returns the text of a message chunk with text content.
func (u Update) Text() (string, bool) {
	if !strings.HasSuffix(u.Kind, "_message_chunk") && u.Kind != "agent_thought_chunk" {
		return "", false
	}
	var v struct {
		Content ContentBlock `json:"content"`
	}
	if json.Unmarshal(u.Raw, &v) != nil || v.Content.Type != "text" {
		return "", false
	}
	return v.Content.Text, true
}

// MessageID returns the update's messageId, if any.
func (u Update) MessageID() string {
	var v struct {
		MessageID string `json:"messageId"`
	}
	_ = json.Unmarshal(u.Raw, &v)
	return v.MessageID
}

// ToolCall returns the summary of a tool_call or tool_call_update.
func (u Update) ToolCall() (ToolCallRef, bool) {
	if u.Kind != "tool_call" && u.Kind != "tool_call_update" {
		return ToolCallRef{}, false
	}
	var v ToolCallRef
	if json.Unmarshal(u.Raw, &v) != nil || v.ToolCallID == "" {
		return ToolCallRef{}, false
	}
	return v, true
}

func parseUpdate(params json.RawMessage) (Update, error) {
	var v struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if err := json.Unmarshal(params, &v); err != nil {
		return Update{}, err
	}
	var k struct {
		Kind string `json:"sessionUpdate"`
	}
	if err := json.Unmarshal(v.Update, &k); err != nil {
		return Update{}, err
	}
	return Update{SessionID: v.SessionID, Kind: k.Kind, Raw: v.Update}, nil
}
