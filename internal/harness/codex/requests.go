package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/cuejack/cuejack/internal/harness"
)

// The Codex server requests a session prompt maps. Each becomes a
// harness.Prompt with exactly the choices the Codex TUI offers for it
// (codex-rs/tui at rust-v0.164.0: bottom_pane/approval_overlay.rs,
// request_user_input, mcp_server_elicitation.rs) and a reply that is the
// TUI's own answer for that choice.
const (
	methodExecApproval = "item/commandExecution/requestApproval"
	methodFileApproval = "item/fileChange/requestApproval"
	methodPermissions  = "item/permissions/requestApproval"
	methodUserInput    = "item/tool/requestUserInput"
	methodElicitation  = "mcpServer/elicitation/request"
)

// reply builds the result of a Codex server request for a choice that
// harness.CheckChoice accepted for its prompt.
type reply func(c harness.PromptChoice) (any, error)

// mapRequest is the prompt of a server request of thread, and its reply;
// ok is false for a method the plugin does not map or another thread's
// request. A nil reply means no device may answer it (the prompt's note).
func mapRequest(thread, method string, params json.RawMessage) (p harness.Prompt, answer reply, ok bool) {
	var head struct {
		ThreadID    string `json:"threadId"`
		StartedAtMs int64  `json:"startedAtMs"`
	}
	if json.Unmarshal(params, &head) != nil || head.ThreadID != thread {
		return p, nil, false
	}
	switch method {
	case methodExecApproval:
		p, answer = execPrompt(params)
	case methodFileApproval:
		p, answer = filePrompt(params)
	case methodPermissions:
		p, answer = permissionsPrompt(params)
	case methodUserInput:
		p, answer = userInputPrompt(params)
	case methodElicitation:
		p, answer = elicitationPrompt(params)
	default:
		return p, nil, false
	}
	if answer == nil {
		// Where the thread runs now is not known: the TUI or the Codex app.
		p.Options, p.Questions, p.Actions, p.Note = nil, nil, nil, harness.WhereItRuns
	}
	p.Created = time.Now()
	if head.StartedAtMs > 0 {
		p.Created = time.UnixMilli(head.StartedAtMs)
	}
	return p, answer, true
}

// byOption replies with the result listed for the chosen option id.
func byOption(results map[string]any) reply {
	return func(c harness.PromptChoice) (any, error) {
		r, ok := results[c.Option]
		if !ok {
			return nil, harness.ErrBadChoice
		}
		return r, nil
	}
}

// execPrompt maps a command approval: one option per entry of
// availableDecisions, in order, with the TUI's label; the reply is that entry
// as Codex sent it. A request without the list, or with an entry the TUI does
// not show this way, is not answerable: "No, and block this host in the
// future" persists a denial, a kind (reject_always) a prompt does not have.
func execPrompt(params json.RawMessage) (harness.Prompt, reply) {
	var r struct {
		Command                *string                `json:"command"`
		Reason                 *string                `json:"reason"`
		NetworkApprovalContext *struct{ Host string } `json:"networkApprovalContext"`
		AdditionalPermissions  json.RawMessage        `json:"additionalPermissions"`
		AvailableDecisions     []json.RawMessage      `json:"availableDecisions"`
	}
	p := harness.Prompt{Kind: harness.PermissionPrompt}
	if json.Unmarshal(params, &r) != nil {
		p.Title = "Run a command"
		return p, nil
	}
	network := r.NetworkApprovalContext != nil
	switch {
	case network:
		p.Title = "Network access to " + r.NetworkApprovalContext.Host
	case r.Command != nil:
		p.Title = "Run " + *r.Command
	default:
		p.Title = "Run a command"
	}
	if r.Reason != nil {
		p.Detail = *r.Reason
	}
	if len(r.AvailableDecisions) == 0 {
		return p, nil
	}
	results := map[string]any{}
	for i, raw := range r.AvailableDecisions {
		label, kind, show := execDecision(raw, network, len(r.AdditionalPermissions) > 0 && string(r.AdditionalPermissions) != "null")
		if kind == "" {
			return p, nil
		}
		if !show {
			continue
		}
		id := decisionName(raw)
		if _, taken := results[id]; taken {
			id = fmt.Sprintf("%s-%d", id, i)
		}
		p.Options = append(p.Options, harness.PromptOption{ID: id, Label: label, Kind: kind})
		results[id] = map[string]any{"decision": raw}
	}
	return p, byOption(results)
}

// decisionName names a command decision for its option id (and so the
// daemon's log line): the name of a plain decision, the key of one with a
// rule (acceptWithExecpolicyAmendment, applyNetworkPolicyAmendment).
func decisionName(raw json.RawMessage) string {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		return name
	}
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(raw, &obj)
	for k := range obj {
		return k
	}
	return "decision"
}

// execDecision is the TUI's label and the option kind of one command
// decision (approval_overlay.rs exec_options); kind "" is a decision a
// prompt cannot offer, show false one the TUI leaves out.
func execDecision(raw json.RawMessage, network, permissions bool) (label, kind string, show bool) {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		switch name {
		case "accept":
			if network {
				return "Yes, just this once", harness.OptionAllowOnce, true
			}
			return "Yes, proceed", harness.OptionAllowOnce, true
		case "acceptForSession":
			switch {
			case network:
				return "Yes, and allow this host for this conversation", harness.OptionAllowAlways, true
			case permissions:
				return "Yes, and allow these permissions for this session", harness.OptionAllowAlways, true
			}
			return "Yes, and don't ask again for this command in this session", harness.OptionAllowAlways, true
		case "decline":
			return "No, continue without running it", harness.OptionRejectOnce, true
		case "cancel":
			return "No, and tell Codex what to do differently", harness.OptionRejectOnce, true
		}
		return "", "", false
	}
	var amend struct {
		// An exec policy amendment is a plain list of words (serde
		// transparent; e2e probe).
		Exec *struct {
			Amendment []string `json:"execpolicy_amendment"`
		} `json:"acceptWithExecpolicyAmendment"`
		Network *struct {
			Amendment struct {
				Action string `json:"action"`
			} `json:"network_policy_amendment"`
		} `json:"applyNetworkPolicyAmendment"`
	}
	if json.Unmarshal(raw, &amend) != nil {
		return "", "", false
	}
	switch {
	case amend.Exec != nil:
		prefix := commandLine(amend.Exec.Amendment)
		if strings.ContainsAny(prefix, "\r\n") {
			return "", harness.OptionAllowAlways, false
		}
		return "Yes, and don't ask again for commands that start with `" + prefix + "`", harness.OptionAllowAlways, true
	case amend.Network != nil && amend.Network.Amendment.Action == "allow":
		return "Yes, and allow this host in the future", harness.OptionAllowAlways, true
	}
	return "", "", false
}

// commandLine shows an argv as the TUI does: the script of a `bash -lc`
// style command, else the words joined, those with spaces or quotes quoted.
func commandLine(argv []string) string {
	if len(argv) == 3 && slices.Contains([]string{"bash", "zsh", "sh"}, filepath.Base(argv[0])) && (argv[1] == "-lc" || argv[1] == "-c") {
		return argv[2]
	}
	words := make([]string, len(argv))
	for i, w := range argv {
		if w == "" || strings.ContainsAny(w, " \t'\"\\$`") {
			w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
		words[i] = w
	}
	return strings.Join(words, " ")
}

// filePrompt maps a file change approval to the TUI's three options
// (approval_overlay.rs patch_options).
func filePrompt(params json.RawMessage) (harness.Prompt, reply) {
	var r struct {
		Reason    *string `json:"reason"`
		GrantRoot *string `json:"grantRoot"`
	}
	_ = json.Unmarshal(params, &r)
	p := harness.Prompt{Kind: harness.PermissionPrompt, Title: "Edit files"}
	if r.GrantRoot != nil {
		p.Title = "Allow writes under " + *r.GrantRoot
	}
	if r.Reason != nil {
		p.Detail = *r.Reason
	}
	p.Options = []harness.PromptOption{
		{ID: "accept", Label: "Yes, proceed", Kind: harness.OptionAllowOnce},
		{ID: "acceptForSession", Label: "Yes, and don't ask again for these files", Kind: harness.OptionAllowAlways},
		{ID: "cancel", Label: "No, and tell Codex what to do differently", Kind: harness.OptionRejectOnce},
	}
	results := map[string]any{}
	for _, o := range p.Options {
		results[o.ID] = map[string]any{"decision": o.ID}
	}
	return p, byOption(results)
}

// permissionsPrompt maps a permissions request to the TUI's four options
// (approval_overlay.rs permissions_options): a grant returns the requested
// profile as Codex sent it, a denial an empty one. The title names every
// scope the grant gives (permissionsLine); a profile it cannot name in
// full is not answerable here, so the owner never approves a partial
// summary.
func permissionsPrompt(params json.RawMessage) (harness.Prompt, reply) {
	var r struct {
		Reason      *string         `json:"reason"`
		Permissions json.RawMessage `json:"permissions"`
	}
	p := harness.Prompt{Kind: harness.PermissionPrompt, Title: "Grant permissions"}
	if json.Unmarshal(params, &r) != nil || len(r.Permissions) == 0 || r.Permissions[0] != '{' {
		return p, nil
	}
	if r.Reason != nil {
		p.Detail = *r.Reason
	}
	line, ok := permissionsLine(r.Permissions)
	if !ok {
		return p, nil
	}
	if line != "" {
		p.Title += ": " + line
	}
	p.Options = []harness.PromptOption{
		{ID: "turn", Label: "Yes, grant these permissions for this turn", Kind: harness.OptionAllowOnce},
		{ID: "strict", Label: "Yes, grant for this turn with strict auto review", Kind: harness.OptionAllowOnce},
		{ID: "session", Label: "Yes, grant these permissions for this session", Kind: harness.OptionAllowAlways},
		{ID: "deny", Label: "No, continue without permissions", Kind: harness.OptionRejectOnce},
	}
	return p, byOption(map[string]any{
		"turn":    map[string]any{"permissions": r.Permissions, "scope": "turn"},
		"strict":  map[string]any{"permissions": r.Permissions, "scope": "turn", "strictAutoReview": true},
		"session": map[string]any{"permissions": r.Permissions, "scope": "session"},
		"deny":    map[string]any{"permissions": map[string]any{}, "scope": "turn"},
	})
}

// maxGrantLine bounds the summary, below the title's bound in the daemon
// (512 bytes), so the summary is never cut.
const maxGrantLine = 480

// permissionsLine names a requested permission profile as the TUI does
// (format_requested_permissions_rule): "network", then "read", "write" and
// "deny read" with their paths, a glob as glob `p`, a special path as
// :root, :minimal, :workspace_roots[/sub], :tmpdir or /tmp. As Codex reads
// the profile, entries, when present, replace the legacy read and write
// lists. ok is false for a field, path form or access it does not know,
// a path with a control character, or a summary too long to show whole.
func permissionsLine(raw json.RawMessage) (string, bool) {
	type special struct {
		Kind    string  `json:"kind"`
		Subpath *string `json:"subpath"`
		Path    string  `json:"path"`
	}
	var prof struct {
		Network *struct {
			Enabled *bool `json:"enabled"`
		} `json:"network"`
		FileSystem *struct {
			Read             []string        `json:"read"`
			Write            []string        `json:"write"`
			GlobScanMaxDepth json.RawMessage `json:"globScanMaxDepth"`
			Entries          *[]struct {
				Access string `json:"access"`
				Path   struct {
					Type    string   `json:"type"`
					Path    string   `json:"path"`
					Pattern string   `json:"pattern"`
					Value   *special `json:"value"`
				} `json:"path"`
			} `json:"entries"`
		} `json:"fileSystem"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&prof) != nil {
		return "", false
	}
	var parts []string
	if prof.Network != nil && prof.Network.Enabled != nil && *prof.Network.Enabled {
		parts = append(parts, "network")
	}
	if fs := prof.FileSystem; fs != nil {
		var read, write, deny []string
		quote := func(p string) string { return "`" + p + "`" }
		if fs.Entries == nil {
			for _, p := range fs.Read {
				read = append(read, quote(p))
			}
			for _, p := range fs.Write {
				write = append(write, quote(p))
			}
		} else {
			for _, e := range *fs.Entries {
				var shown string
				switch e.Path.Type {
				case "path":
					shown = quote(e.Path.Path)
				case "glob_pattern":
					shown = "glob " + quote(e.Path.Pattern)
				case "special":
					v := e.Path.Value
					if v == nil {
						return "", false
					}
					sub := func(base string) string {
						if v.Subpath != nil {
							return base + "/" + *v.Subpath
						}
						return base
					}
					switch v.Kind {
					case "root":
						shown = ":root"
					case "minimal":
						shown = ":minimal"
					case "project_roots", "current_working_directory":
						shown = sub(":workspace_roots")
					case "tmpdir":
						shown = ":tmpdir"
					case "slash_tmp":
						shown = "/tmp"
					case "unknown":
						shown = sub(v.Path)
					default:
						return "", false
					}
					shown = quote(shown)
				default:
					return "", false
				}
				switch e.Access {
				case "read":
					read = append(read, shown)
				case "write":
					write = append(write, shown)
				case "deny":
					deny = append(deny, shown)
				default:
					return "", false
				}
			}
		}
		for _, g := range []struct {
			verb  string
			paths []string
		}{{"read", read}, {"write", write}, {"deny read", deny}} {
			if len(g.paths) > 0 {
				parts = append(parts, g.verb+" "+strings.Join(g.paths, ", "))
			}
		}
	}
	line := strings.Join(parts, "; ")
	if len(line) > maxGrantLine || strings.ContainsFunc(line, unicode.IsControl) {
		return "", false
	}
	return line, true
}

// otherLabel is the TUI's extra label of a question that allows another
// answer (request_user_input OTHER_OPTION_LABEL); userNote prefixes typed
// text, as the TUI sends its notes.
const (
	otherLabel = "None of the above"
	userNote   = "user_note: "
)

// userInputPrompt maps request_user_input: each question with its labels,
// plus "None of the above" where isOther allows it; free text answers any
// question (the TUI's notes, and the input of a question without labels);
// any question may stay unanswered, as the TUI submits it after a
// confirmation. A secret question's typed text is masked on the device, as
// the TUI masks it.
func userInputPrompt(params json.RawMessage) (harness.Prompt, reply) {
	var r struct {
		Questions []struct {
			ID       string `json:"id"`
			Header   string `json:"header"`
			Question string `json:"question"`
			IsOther  bool   `json:"isOther"`
			IsSecret bool   `json:"isSecret"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	p := harness.Prompt{Kind: harness.QuestionPrompt, Title: "Codex asks a question"}
	if json.Unmarshal(params, &r) != nil || len(r.Questions) == 0 {
		return p, nil
	}
	p.Title = r.Questions[0].Question
	ids := make([]string, len(r.Questions))
	for i, q := range r.Questions {
		pq := harness.PromptQuestion{Text: q.Question, Header: q.Header, Other: true, Optional: true, Secret: q.IsSecret, Options: []harness.PromptLabel{}}
		for _, o := range q.Options {
			pq.Options = append(pq.Options, harness.PromptLabel{Label: o.Label, Description: o.Description})
		}
		if q.IsOther && len(q.Options) > 0 {
			pq.Options = append(pq.Options, harness.PromptLabel{Label: otherLabel})
		}
		if q.ID == "" || slices.Contains(ids[:i], q.ID) || duplicateLabels(pq.Options) {
			return p, nil
		}
		ids[i] = q.ID
		p.Questions = append(p.Questions, pq)
	}
	return p, func(c harness.PromptChoice) (any, error) {
		if len(c.Answers) != len(ids) {
			return nil, harness.ErrBadChoice
		}
		answers := map[string]any{}
		for i, a := range c.Answers {
			list := slices.Clone(a.Labels)
			if a.Text != "" {
				list = append(list, userNote+a.Text)
			}
			if list == nil {
				list = []string{}
			}
			answers[ids[i]] = map[string]any{"answers": list}
		}
		return map[string]any{"answers": answers}, nil
	}
}

func duplicateLabels(labels []harness.PromptLabel) bool {
	for i, l := range labels {
		if slices.ContainsFunc(labels[:i], func(o harness.PromptLabel) bool { return o.Label == l.Label }) {
			return true
		}
	}
	return false
}

// Keys of an MCP elicitation's _meta that the TUI reads
// (codex_protocol::mcp_approval_meta).
const (
	metaKind           = "codex_approval_kind"
	metaToolCall       = "mcp_tool_call"
	metaToolSuggestion = "tool_suggestion"
	metaPersist        = "persist"
	metaCancelReason   = "codex_approval_cancellation_reason"
)

// elicitationPrompt maps an MCP elicitation in form mode, as the TUI shows
// it (mcp_server_elicitation.rs): a form without fields is an approval
// with the TUI's options; a form with fields is a question per field with
// Submit and Cancel. A tool suggestion, a field the TUI cannot show
// (number, multi-select), a URL or user verification request is not
// answerable here.
func elicitationPrompt(params json.RawMessage) (harness.Prompt, reply) {
	var r struct {
		ServerName string         `json:"serverName"`
		Mode       string         `json:"mode"`
		Message    string         `json:"message"`
		Title      string         `json:"title"`
		Meta       map[string]any `json:"_meta"`
		Schema     *struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		} `json:"requestedSchema"`
	}
	p := harness.Prompt{Kind: harness.QuestionPrompt}
	if json.Unmarshal(params, &r) != nil {
		p.Title = "An MCP server asks for input"
		return p, nil
	}
	p.Title, p.Detail = r.Message, "MCP server "+r.ServerName
	if r.Mode != "form" {
		if r.Title != "" {
			p.Title = r.Title
		}
		if p.Title == "" {
			p.Title = "An MCP server asks for input"
		}
		return p, nil
	}
	if p.Title == "" {
		p.Title = "MCP server " + r.ServerName + " asks for input"
	}
	kind, _ := r.Meta[metaKind].(string)
	toolCall := kind == metaToolCall
	if kind == metaToolSuggestion || r.Schema == nil || r.Schema.Type != "object" {
		return p, nil
	}
	cancel := map[string]any{"action": "cancel", "content": nil, "_meta": nil}
	if toolCall {
		cancel["_meta"] = map[string]any{metaCancelReason: "user"}
	}
	if len(r.Schema.Properties) == 0 {
		return elicitationApproval(p, r.Meta, toolCall, cancel)
	}
	keys := make([]string, 0, len(r.Schema.Properties))
	for k := range r.Schema.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fields := make([]formField, len(keys))
	for i, k := range keys {
		f, ok := parseField(k, r.Schema.Properties[k], slices.Contains(r.Schema.Required, k))
		if !ok || duplicateLabels(f.q.Options) {
			return p, nil
		}
		fields[i] = f
		p.Questions = append(p.Questions, f.q)
	}
	p.Actions = []harness.PromptOption{
		{ID: harness.ActionSubmit, Label: "Submit", Kind: harness.ActionSubmit},
		{ID: harness.ActionCancel, Label: "Cancel", Kind: harness.ActionCancel},
	}
	return p, func(c harness.PromptChoice) (any, error) {
		if c.Action == harness.ActionCancel {
			return cancel, nil
		}
		if c.Action != harness.ActionSubmit || len(c.Answers) != len(fields) {
			return nil, harness.ErrBadChoice
		}
		content := map[string]any{}
		for i, a := range c.Answers {
			v, ok := fields[i].value(a)
			if !ok {
				return nil, harness.ErrBadChoice
			}
			if v != nil {
				content[fields[i].id] = v
			}
		}
		return map[string]any{"action": "accept", "content": content, "_meta": nil}, nil
	}
}

// elicitationApproval is a form without fields: Allow, Allow for this
// session and Always allow where _meta.persist offers them, then Cancel
// for a tool call, else Deny and Cancel.
func elicitationApproval(p harness.Prompt, meta map[string]any, toolCall bool, cancel map[string]any) (harness.Prompt, reply) {
	p.Kind = harness.PermissionPrompt
	results := map[string]any{"accept": map[string]any{"action": "accept", "content": nil, "_meta": nil}}
	p.Options = []harness.PromptOption{{ID: "accept", Label: "Allow", Kind: harness.OptionAllowOnce}}
	for _, mode := range []struct{ value, id, label string }{
		{"session", "accept_session", "Allow for this session"},
		{"always", "accept_always", "Always allow"},
	} {
		if persists(meta, mode.value) {
			p.Options = append(p.Options, harness.PromptOption{ID: mode.id, Label: mode.label, Kind: harness.OptionAllowAlways})
			results[mode.id] = map[string]any{"action": "accept", "content": nil, "_meta": map[string]any{metaPersist: mode.value}}
		}
	}
	if !toolCall {
		p.Options = append(p.Options, harness.PromptOption{ID: "decline", Label: "Deny", Kind: harness.OptionRejectOnce})
		results["decline"] = map[string]any{"action": "decline", "content": nil, "_meta": nil}
	}
	p.Options = append(p.Options, harness.PromptOption{ID: "cancel", Label: "Cancel", Kind: harness.OptionRejectOnce})
	results["cancel"] = cancel
	return p, byOption(results)
}

// persists reports whether _meta.persist (one value or a list) offers mode.
func persists(meta map[string]any, mode string) bool {
	switch v := meta[metaPersist].(type) {
	case string:
		return v == mode
	case []any:
		return slices.Contains(v, any(mode))
	}
	return false
}

// formField is one field of an elicitation form as a question, and the
// content value of an answer to it (nil: left out).
type formField struct {
	id     string
	q      harness.PromptQuestion
	values map[string]any // label to value, for listed labels
}

func (f formField) value(a harness.PromptAnswer) (any, bool) {
	switch {
	case a.Text != "":
		return a.Text, f.q.Other
	case len(a.Labels) == 1:
		v, ok := f.values[a.Labels[0]]
		return v, ok
	case len(a.Labels) == 0:
		return nil, f.q.Optional
	}
	return nil, false
}

// parseField maps the field kinds the TUI shows (parse_field): a string is
// free text, a boolean True or False, an enum its titles or values; ok is
// false for any other schema.
func parseField(id string, raw json.RawMessage, required bool) (formField, bool) {
	var s struct {
		Type        string   `json:"type"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Enum        []string `json:"enum"`
		EnumNames   []string `json:"enumNames"`
		OneOf       []struct {
			Const string `json:"const"`
			Title string `json:"title"`
		} `json:"oneOf"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return formField{}, false
	}
	f := formField{id: id, values: map[string]any{}}
	f.q = harness.PromptQuestion{Text: s.Description, Header: s.Title, Optional: !required, Options: []harness.PromptLabel{}}
	if f.q.Header == "" {
		f.q.Header = id
	}
	if f.q.Text == "" {
		f.q.Text = f.q.Header
	}
	add := func(label string, v any) {
		f.q.Options = append(f.q.Options, harness.PromptLabel{Label: label})
		f.values[label] = v
	}
	switch {
	case s.Type == "boolean":
		add("True", true)
		add("False", false)
	case s.Type == "string" && len(s.OneOf) > 0:
		for _, o := range s.OneOf {
			add(o.Title, o.Const)
		}
	case s.Type == "string" && len(s.Enum) > 0:
		for i, v := range s.Enum {
			label := v
			if i < len(s.EnumNames) {
				label = s.EnumNames[i]
			}
			add(label, v)
		}
	case s.Type == "string":
		f.q.Other = true
	default:
		return formField{}, false
	}
	return f, true
}
