package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/acp"
)

// The MCP skills extension (mcp-skills.md): the originator
// servers serve the Cuejack skill, the one embedded SKILL.md, by
// skills/list, skills/get and resources/read, in the modern era only.

// strictSkillMethods are the extension's methods; their frames are read
// strictly (strictFrame).
var strictSkillMethods = []string{"skills/list", "skills/get", "resources/list", "resources/read"}

// SkillsExtension is the extension's identifier.
const SkillsExtension = "io.modelcontextprotocol/skills"

// skillURI is the skill's one file: skill://<name>/SKILL.md.
var skillURI = "skill://" + skill.Name + "/SKILL.md"

// skillEntry is the skills/list and skills/get entry: the frontmatter as
// JSON and a manifest of the bytes served.
func skillEntry() (map[string]any, error) {
	front, err := skill.Frontmatter()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(skill.Text)
	return map[string]any{
		"uri":         skillURI,
		"frontmatter": front,
		"resources": []map[string]any{{
			"uri":    skillURI,
			"digest": "sha256:" + hex.EncodeToString(sum[:]),
			"size":   len(skill.Text),
		}},
	}, nil
}

// skillMethods are the extension's methods and capabilities. Their lists
// carry ttlMs 0 and cacheScope private, as every list of a relayed or
// remote server: a daemon update can change the text under the
// same connection.
func skillMethods() (map[string]Extension, map[string]any) {
	cacheable := func(out map[string]any) map[string]any {
		out["ttlMs"], out["cacheScope"] = 0, "private"
		return out
	}
	entry := func() (map[string]any, *acp.RPCError) {
		e, err := skillEntry()
		if err != nil {
			return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "internal error: " + err.Error()}
		}
		return e, nil
	}
	// uriOf reads params.uri by its exact name (mirroredParams; the frame
	// is strict, so no member is named twice, and a case variant was
	// refused before dispatch): a missing uri, one that is not a string,
	// or one this server does not serve is invalid params (the
	// extension's "unknown skill or file").
	uriOf := func(params json.RawMessage) *acp.RPCError {
		p, alias := mirroredParams(params)
		if alias != nil {
			return alias.invalidParams()
		}
		var uri string
		if json.Unmarshal(p.URI, &uri) != nil {
			return &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params: uri must be a string"}
		}
		if uri != skillURI {
			return &acp.RPCError{Code: acp.CodeInvalidParams, Message: fmt.Sprintf("invalid params: this server serves no skill or file at %q; it serves %s", uri, skillURI)}
		}
		return nil
	}
	// firstPage checks a list's params: absent or an object without
	// cursor is the first page; this server issues no cursor, so any
	// cursor (null too) is invalid params, as the pagination spec asks.
	firstPage := func(params json.RawMessage) *acp.RPCError {
		var m map[string]json.RawMessage
		if len(params) > 0 && string(params) != "null" && json.Unmarshal(params, &m) != nil {
			return &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params: params must be an object"}
		}
		if _, set := m["cursor"]; set {
			return &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params: this server issues no cursor; omit cursor for the first and only page"}
		}
		return nil
	}
	methods := map[string]Extension{
		"skills/list": func(_ context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			if err := firstPage(r.Params); err != nil {
				return nil, err
			}
			e, err := entry()
			if err != nil {
				return nil, err
			}
			return cacheable(map[string]any{"skills": []map[string]any{e}}), nil
		},
		"skills/get": func(_ context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			if err := uriOf(r.Params); err != nil {
				return nil, err
			}
			e, err := entry()
			if err != nil {
				return nil, err
			}
			return cacheable(map[string]any{"skill": e}), nil
		},
		"resources/list": func(_ context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			if err := firstPage(r.Params); err != nil {
				return nil, err
			}
			e, err := entry()
			if err != nil {
				return nil, err
			}
			front := e["frontmatter"].(map[string]any)
			return cacheable(map[string]any{"resources": []map[string]any{{
				"uri": skillURI, "name": front["name"], "description": front["description"],
				"mimeType": "text/markdown", "size": len(skill.Text),
			}}}), nil
		},
		"resources/read": func(_ context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			if err := uriOf(r.Params); err != nil {
				return nil, err
			}
			return cacheable(map[string]any{"contents": []map[string]any{{
				"uri": skillURI, "mimeType": "text/markdown", "text": string(skill.Text),
			}}}), nil
		},
	}
	return methods, map[string]any{"resources": map[string]any{}, "extensions": map[string]any{SkillsExtension: map[string]any{}}}
}

// extend adds methods and capabilities to the server's extensions. A
// method of the same name is replaced; capabilities merge key by key, and
// the extensions maps merge by extension.
func (s *Server) extend(methods map[string]Extension, caps map[string]any) {
	if len(methods) > 0 && s.Extensions == nil {
		s.Extensions = map[string]Extension{}
	}
	for k, v := range methods {
		s.Extensions[k] = v
	}
	if len(caps) > 0 && s.Capabilities == nil {
		s.Capabilities = map[string]any{}
	}
	for k, v := range caps {
		have, _ := s.Capabilities[k].(map[string]any)
		add, ok := v.(map[string]any)
		if k != "extensions" || have == nil || !ok {
			s.Capabilities[k] = v
			continue
		}
		merged := map[string]any{}
		for id, c := range have {
			merged[id] = c
		}
		for id, c := range add {
			merged[id] = c
		}
		s.Capabilities[k] = merged
	}
}
