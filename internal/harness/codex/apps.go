package codex

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// AppTool is Cuejack's public tool signature. Names and full descriptions
// together identify Cuejack; an app's display name never proves its identity.
type AppTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// appInventoryTool keeps the public MCP tool metadata that binds a tool to
// its connector. Do not infer an app id from its display name or map key.
type appInventoryTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Meta        *struct {
		ConnectorID *string `json:"connector_id"`
		Apps        *struct {
			ConnectorID *string `json:"connector_id"`
		} `json:"_codex_apps"`
	} `json:"_meta"`
}

// AppCheck describes only the per-app settings in this local CODEX_HOME.
// Unknown discovery is never reported as disabled.
type AppCheck struct {
	State  string   `json:"state"`
	IDs    []string `json:"ids,omitempty"`
	Detail string   `json:"detail"`
	// unrecorded: the config was read and records no Cuejack app.
	unrecorded bool
}

var appID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// AppHelp is also printed when discovery cannot prove an app's identity.
// The placeholder must be replaced with the id from Codex, never its name.
const AppHelp = "Find the app id in Codex app-server mcpServerStatus/list with serverName=codex_apps and detail=toolsAndAuthOnly. Read each tool's _meta.connector_id or _meta._codex_apps.connector_id. Confirm Cuejack's join, leave and delegate tool name suffixes and full descriptions. In config.toml, add or edit:\n[apps.<id>]\nenabled = false"

// The time covers the start of an app-server and an inventory that reads every
// connector of the account over the network, which takes seconds when there are many.
const appDiscoveryBudget = 15 * time.Second

// This comment belongs immediately before the enabled definition. The TOML
// scanner supplies its app id, so a comment inside a string is not a record.
const appSettingMarker = "# cuejack: verified ChatGPT Cuejack app"

// InspectApps reads only integrate's recorded settings in the owner's config.
// It does not prove that the account's current app catalog has no other matches.
func InspectApps(home string) AppCheck {
	unknown := func(reason string) AppCheck {
		return AppCheck{State: "unverified", Detail: reason + "; run cuejack integrate codex to check."}
	}
	snap, err := readConfig(home)
	if err != nil {
		return unknown("Cannot read recorded Cuejack app settings: " + err.Error())
	}
	defs, err := scanTOML(snap.content)
	if err != nil {
		return unknown("Cannot read recorded Cuejack app settings: " + err.Error())
	}
	lines := strings.Split(snap.content, "\n")
	ids := []string{}
	for _, d := range defs {
		if !d.header && len(d.path) == 3 && d.path[0] == "apps" && d.path[2] == "enabled" &&
			d.line > 1 && strings.TrimSuffix(lines[d.line-2], "\r") == appSettingMarker {
			ids = append(ids, d.path[1])
		}
	}
	if len(ids) == 0 {
		none := unknown("No recorded Cuejack app setting")
		none.unrecorded = true
		return none
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	next, err := disableApps(snap.content, ids)
	if err != nil {
		return unknown("Cannot verify recorded Cuejack app settings: " + err.Error())
	}
	if next != snap.content {
		return AppCheck{State: "enabled", IDs: ids, Detail: "Recorded ChatGPT Cuejack apps need enabled = false: " + strings.Join(ids, ", ") + "; run cuejack integrate codex to check."}
	}
	return AppCheck{State: "disabled", IDs: ids, Detail: "Recorded ChatGPT Cuejack apps disabled in this Codex config: " + strings.Join(ids, ", ")}
}

// CheckApps reads Codex's public codex_apps MCP tool inventory. A temporary
// stdio app-server is closed before return; no thread or tool is started.
// environ is the environment it starts from (integration.Env.Environ).
// It does not read private caches or credentials itself.
func CheckApps(ctx context.Context, environ []string, home string, signature []AppTool) AppCheck {
	ctx, cancel := context.WithTimeout(ctx, appDiscoveryBudget)
	defer cancel()
	unknown := func(err error) AppCheck {
		return AppCheck{State: "unverified", Detail: "Cuejack app settings unchanged: " + err.Error() + ". " + AppHelp}
	}
	c, err := dial(ctx, "unix://"+SocketPath(home), experimental)
	if err != nil {
		if ctx.Err() != nil {
			return unknown(ctx.Err())
		}
		c, err = ownServer(ctx, environ, home, experimental)
	}
	if err != nil {
		return unknown(err)
	}
	defer c.Close()
	ids, err := cuejackApps(ctx, c, signature)
	if err != nil {
		return unknown(err)
	}
	if len(ids) == 0 {
		return AppCheck{State: "not-found", Detail: "No verified ChatGPT Cuejack app found in codex_apps tools; app settings unchanged. " + AppHelp}
	}
	st := AppCheck{State: "enabled", IDs: ids}
	snap, err := readConfig(home)
	if err != nil {
		return unknown(err)
	}
	next, err := disableApps(snap.content, ids)
	if err != nil {
		st.State, st.Detail = "unverified", "Cuejack app settings unchanged: "+err.Error()+". "+AppHelp
		return st
	}
	if next == snap.content {
		st.State, st.Detail = "disabled", "ChatGPT Cuejack apps already off in this Codex config: "+strings.Join(ids, ", ")
	} else {
		st.Detail = "ChatGPT Cuejack apps need enabled = false: " + strings.Join(ids, ", ") + "; run cuejack integrate codex"
	}
	return st
}

// unsetApps gives the ids for which content, which scanTOML reads, has no enabled setting.
func unsetApps(content string, ids []string) []string {
	defs, _ := scanTOML(content)
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
		return slices.ContainsFunc(defs, func(d definition) bool {
			return len(d.path) > 2 && slices.Equal(d.path[:3], []string{"apps", id, "enabled"})
		})
	})
}

func cuejackApps(ctx context.Context, c *Client, signature []AppTool) ([]string, error) {
	if len(signature) < 3 {
		return nil, errors.New("Cuejack tool signature is incomplete")
	}
	groups := map[string][]AppTool{}
	cursors := map[string]bool{}
	cursor, found := "", false
	for {
		var out struct {
			Data *[]struct {
				Name       string                       `json:"name"`
				Tools      *map[string]appInventoryTool `json:"tools"`
				ToolsError *string                      `json:"toolsError"`
			} `json:"data"`
			Next string `json:"nextCursor"`
		}
		params := map[string]any{"serverName": "codex_apps", "detail": "toolsAndAuthOnly"}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := c.Call(ctx, "mcpServerStatus/list", params, &out); err != nil {
			return nil, err
		}
		if out.Data == nil {
			return nil, errors.New("mcpServerStatus/list returned no list")
		}
		for _, server := range *out.Data {
			if server.Name != "codex_apps" || found {
				return nil, errors.New("mcpServerStatus/list returned unexpected or repeated servers")
			}
			found = true
			if server.ToolsError != nil || server.Tools == nil || len(*server.Tools) == 0 {
				return nil, errors.New("codex_apps tool inventory is unavailable or empty")
			}
			for _, tool := range *server.Tools {
				if tool.Name == "" || tool.Meta == nil {
					return nil, errors.New("codex_apps tool has no name or connector metadata")
				}
				id := tool.Meta.ConnectorID
				if tool.Meta.Apps != nil && tool.Meta.Apps.ConnectorID != nil {
					nested := tool.Meta.Apps.ConnectorID
					if id != nil && *id != *nested {
						return nil, errors.New("codex_apps tool has conflicting connector ids")
					}
					id = nested
				}
				if id == nil || !appID.MatchString(*id) || *id == "_default" {
					return nil, errors.New("codex_apps tool has no valid connector id")
				}
				groups[*id] = append(groups[*id], AppTool{Name: tool.Name, Description: tool.Description})
			}
		}
		if out.Next == "" {
			break
		}
		if cursors[out.Next] {
			return nil, errors.New("mcpServerStatus/list repeated its cursor")
		}
		cursors[out.Next], cursor = true, out.Next
	}
	if !found {
		return nil, errors.New("mcpServerStatus/list returned no codex_apps server")
	}
	matches := []string{}
	for id, tools := range groups {
		n, hint := 0, false
		for _, tool := range tools {
			hint = hint || strings.Contains(strings.ToLower(tool.Name), "cuejack")
		}
		for _, want := range signature {
			count := 0
			for _, tool := range tools {
				suffix := tool.Name[strings.LastIndexByte(tool.Name, '.')+1:]
				if suffix == want.Name && tool.Description == want.Description {
					count++
				}
			}
			if count > 1 {
				return nil, errors.New("codex_apps returned repeated Cuejack tool signatures")
			}
			n += count
		}
		if n == len(signature) {
			matches = append(matches, id)
		} else if n > 0 || hint {
			return nil, errors.New("a possible Cuejack app has an incomplete tool signature")
		}
	}
	slices.Sort(matches)
	return matches, nil
}

// disableRecordedApps makes the same byte-preserving edit and records its
// provenance in config.toml, in the same atomic transaction as the setting.
func disableRecordedApps(content string, ids []string) (string, error) {
	content, err := disableApps(content, ids)
	if err != nil || len(ids) == 0 {
		return content, err
	}
	defs, err := scanTOML(content)
	if err != nil {
		return "", err
	}
	lines := strings.Split(content, "\n")
	for _, d := range slices.Backward(defs) {
		if d.header || len(d.path) != 3 || d.path[0] != "apps" || d.path[2] != "enabled" || !slices.Contains(ids, d.path[1]) {
			continue
		}
		if d.line > 1 && strings.TrimSuffix(lines[d.line-2], "\r") == appSettingMarker {
			continue
		}
		pos := lineStart(content, d.line)
		content = content[:pos] + appSettingMarker + "\n" + content[pos:]
	}
	return content, nil
}

// disableApps replaces only an enabled boolean or inserts its missing key
// or table. Unsafe TOML shapes refuse the whole edit, including all app ids.
func disableApps(content string, ids []string) (string, error) {
	for _, id := range ids {
		if !appID.MatchString(id) || id == "_default" {
			return "", fmt.Errorf("invalid app id %q", id)
		}
		defs, err := scanTOML(content)
		if err != nil {
			return "", err
		}
		path := []string{"apps", id}
		key := append(slices.Clone(path), "enabled")
		if err := overlaps(defs, path); err != nil {
			return "", err
		}
		var enabled, table, dotted *definition
		parentHeaders := 0
		for i := range defs {
			d := &defs[i]
			if len(d.path) == 0 || d.path[0] != "apps" {
				continue
			}
			if d.header && len(d.path) == 1 {
				parentHeaders++
				if parentHeaders > 1 {
					return "", errors.New("apps has repeated table headers")
				}
			}
			if len(d.path) >= 3 && slices.Equal(d.path[:3], key) && (d.header || len(d.path) > 3) {
				return "", fmt.Errorf("app %s enabled is a table", id)
			}
			if slices.Equal(d.path, key) && !d.header {
				if enabled != nil {
					return "", fmt.Errorf("app %s has repeated enabled keys", id)
				}
				enabled = d
			} else if slices.Equal(d.path, path) && d.header && !d.array {
				table = d
			} else if len(d.path) <= 2 && slices.Equal(d.path, path[:len(d.path)]) && (!d.header || d.array) {
				return "", fmt.Errorf("app %s uses an inline value or array that integrate cannot extend", id)
			}
			if len(d.path) > 2 && slices.Equal(d.path[:2], path) && !d.header && len(d.table) < 2 {
				dotted = d
			}
		}
		switch {
		case enabled != nil:
			v := content[enabled.valueStart:enabled.valueEnd]
			if v != "false" && v != "true" {
				return "", fmt.Errorf("app %s enabled is not a boolean", id)
			}
			content = content[:enabled.valueStart] + "false" + content[enabled.valueEnd:]
		case table != nil:
			pos := lineStart(content, table.line+1)
			sep := ""
			if pos > 0 && content[pos-1] != '\n' {
				sep = "\n"
			}
			content = content[:pos] + sep + "enabled = false\n" + content[pos:]
		case dotted != nil:
			pos := lineStart(content, dotted.line)
			parts := key[len(dotted.table):]
			content = content[:pos] + strings.Join(parts, ".") + " = false\n" + content[pos:]
		default:
			sep := "\n"
			// Keep a separator outside the MCP block too: removal takes
			// away the newline it added before that block. The original
			// owner file may have had no final newline.
			if content == "" {
				sep = ""
			}
			content += sep + "[apps." + id + "]\nenabled = false\n"
		}
	}
	return content, nil
}
