package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/local"
)

// wireObject decodes one JSON object by its exact keys and checks that it
// has exactly the keys want: a case variant or a missing key fails.
func wireObject(t *testing.T, what string, raw json.RawMessage, want ...string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v: %s", what, err, raw)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		t.Fatalf("%s: keys %v, want %v: %s", what, keys, want, raw)
	}
	return m
}

// wireString is the exact JSON string a key holds.
func wireString(t *testing.T, what string, raw json.RawMessage) string {
	t.Helper()
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: not a string: %s", what, raw)
	}
	return v
}

// skillResult checks the fields every result of the extension carries
// (resultType, ttlMs 0, cacheScope private, _meta) and returns the one
// member named body.
func skillResult(t *testing.T, method string, m map[string]json.RawMessage, body string) json.RawMessage {
	t.Helper()
	if m["error"] != nil {
		t.Fatalf("%s: %s", method, frame(m))
	}
	r := wireObject(t, method, m["result"], body, "resultType", "ttlMs", "cacheScope", "_meta")
	if string(r["resultType"]) != `"complete"` || string(r["ttlMs"]) != "0" || string(r["cacheScope"]) != `"private"` {
		t.Fatalf("%s: %s", method, frame(m))
	}
	return r[body]
}

// wantFrontmatter is the frontmatter as JSON, kept by hand beside
// SKILL.md, not made by skill.Frontmatter.
func wantFrontmatter(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../integrations/skill/testdata/frontmatter.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	return want
}

// checkSkillEntry checks an entry against the embedded SKILL.md by its
// exact keys: its URI, the frontmatter as written, and a manifest of
// exactly the served bytes.
func checkSkillEntry(t *testing.T, raw json.RawMessage) {
	t.Helper()
	e := wireObject(t, "entry", raw, "uri", "frontmatter", "resources")
	front := wireObject(t, "frontmatter", e["frontmatter"], "name", "description")
	want := wantFrontmatter(t)
	for k, v := range want {
		if got := wireString(t, k, front[k]); got != v {
			t.Fatalf("frontmatter %s = %q, want %q", k, got, v)
		}
	}
	var files []json.RawMessage
	if wireString(t, "uri", e["uri"]) != "skill://cuejack/SKILL.md" || json.Unmarshal(e["resources"], &files) != nil || len(files) != 1 {
		t.Fatalf("entry: %s", raw)
	}
	f := wireObject(t, "manifest", files[0], "uri", "digest", "size")
	sum := sha256.Sum256(skill.Text)
	if wireString(t, "uri", f["uri"]) != "skill://cuejack/SKILL.md" || wireString(t, "digest", f["digest"]) != "sha256:"+hex.EncodeToString(sum[:]) ||
		string(f["size"]) != strconv.Itoa(len(skill.Text)) {
		t.Fatalf("manifest: %s", files[0])
	}
}

// skillsOver runs the extension's methods on one modern connection, by
// request(method, params).
func skillsOver(t *testing.T, request func(method string, params map[string]any) map[string]json.RawMessage) {
	t.Helper()
	meta := func(p map[string]any) map[string]any { p["_meta"] = modernMeta("Claude Code"); return p }
	var discover struct {
		Capabilities struct {
			Resources  map[string]any            `json:"resources"`
			Extensions map[string]map[string]any `json:"extensions"`
			Tools      map[string]any            `json:"tools"`
		} `json:"capabilities"`
	}
	m := request("server/discover", meta(map[string]any{}))
	if json.Unmarshal(m["result"], &discover) != nil || discover.Capabilities.Resources == nil || discover.Capabilities.Tools == nil ||
		discover.Capabilities.Extensions[SkillsExtension] == nil || len(discover.Capabilities.Extensions[SkillsExtension]) != 0 {
		t.Fatalf("server/discover: %s", frame(m))
	}
	var list []json.RawMessage
	if json.Unmarshal(skillResult(t, "skills/list", request("skills/list", meta(map[string]any{})), "skills"), &list) != nil || len(list) != 1 {
		t.Fatal("skills/list: not one entry")
	}
	checkSkillEntry(t, list[0])
	checkSkillEntry(t, skillResult(t, "skills/get", request("skills/get", meta(map[string]any{"uri": skillURI})), "skill"))

	var contents []json.RawMessage
	if json.Unmarshal(skillResult(t, "resources/read", request("resources/read", meta(map[string]any{"uri": skillURI})), "contents"), &contents) != nil || len(contents) != 1 {
		t.Fatal("resources/read: not one content")
	}
	c := wireObject(t, "content", contents[0], "uri", "mimeType", "text")
	if wireString(t, "uri", c["uri"]) != skillURI || wireString(t, "mimeType", c["mimeType"]) != "text/markdown" || wireString(t, "text", c["text"]) != string(skill.Text) {
		t.Fatalf("resources/read: %s", contents[0])
	}

	var resources []json.RawMessage
	if json.Unmarshal(skillResult(t, "resources/list", request("resources/list", meta(map[string]any{})), "resources"), &resources) != nil || len(resources) != 1 {
		t.Fatal("resources/list: not one resource")
	}
	res := wireObject(t, "resource", resources[0], "uri", "name", "description", "mimeType", "size")
	want := wantFrontmatter(t)
	if wireString(t, "uri", res["uri"]) != skillURI || wireString(t, "name", res["name"]) != want["name"] ||
		wireString(t, "description", res["description"]) != want["description"] ||
		wireString(t, "mimeType", res["mimeType"]) != "text/markdown" || string(res["size"]) != strconv.Itoa(len(skill.Text)) {
		t.Fatalf("resources/list: %s", resources[0])
	}

	// The lists issue no cursor: an absent one is the first page, any
	// cursor (null too) is invalid params.
	for _, method := range []string{"skills/list", "resources/list"} {
		for _, cursor := range []any{nil, 1, "c1", ""} {
			if code, _ := eventError(t, request(method, meta(map[string]any{"cursor": cursor}))); code != acp.CodeInvalidParams {
				t.Errorf("%s cursor %v: code %d", method, cursor, code)
			}
		}
	}

	for _, c := range []struct{ method, uri string }{
		{"skills/get", "skill://other/SKILL.md"}, {"resources/read", "skill://cuejack/references/x.md"}, {"skills/get", ""},
	} {
		p := map[string]any{"uri": c.uri}
		if c.uri == "" {
			p = map[string]any{}
		}
		if code, _ := eventError(t, request(c.method, meta(p))); code != acp.CodeInvalidParams {
			t.Errorf("%s %q: code %d", c.method, c.uri, code)
		}
	}
}

// The originator servers serve the Cuejack skill by the skills extension
// in the modern era: the joined, explicit and harness connections, beside
// events where they have them; the legacy handshake declares no extension
// and serves no skills method; an executor connection has none.
func TestSkillsOverMCP(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	for _, d := range []local.RelayDescriptor{{Join: true}, {Originator: "orch"}, {Client: "claude"}, {Client: "codex", Home: "/codex/home"}} {
		c := startRelay(t, dir, d, 0)
		n := 0
		skillsOver(t, func(method string, params map[string]any) map[string]json.RawMessage {
			n++
			return c.request(strings.Repeat("1", n), method, params)
		})
		m := c.request("2", "server/discover", map[string]any{"_meta": modernMeta("probe")})
		if events := strings.Contains(string(m["result"]), events.ExtensionID); events != (d.Join || d.Originator != "") {
			t.Errorf("%+v: events %v beside skills: %s", d, events, frame(m))
		}
	}

	legacy := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	hello := legacy.initialize("codex", false)
	if caps, _ := hello["capabilities"].(map[string]any); caps["extensions"] != nil || caps["resources"] != nil {
		t.Fatalf("legacy capabilities: %v", hello)
	}
	for _, method := range []string{"skills/list", "skills/get", "resources/read"} {
		if code, _ := eventError(t, legacy.request("3", method, map[string]any{"uri": skillURI})); code != acp.CodeMethodNotFound {
			t.Errorf("legacy %s: code %d", method, code)
		}
	}

	exec := startRelay(t, dir, local.RelayDescriptor{Originator: "child", Executor: true}, 0)
	m := exec.request("1", "server/discover", map[string]any{"_meta": modernMeta("probe")})
	if strings.Contains(string(m["result"]), SkillsExtension) {
		t.Fatalf("an executor connection offers skills: %s", frame(m))
	}
	if code, _ := eventError(t, exec.request("2", "skills/list", map[string]any{"_meta": modernMeta("probe")})); code != acp.CodeMethodNotFound {
		t.Fatalf("executor skills/list: code %d", code)
	}
}

// Where the originator tools are hidden (an executor session with nested
// delegation off), so is the skill that teaches them.
func TestHiddenToolsHideTheSkill(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	c := agentOf(t, dir)
	off := func(ctx context.Context) (bool, error) {
		s, err := c.Settings(ctx)
		return s.NestedDelegation, err
	}
	p := originatorPeerLog(t, dir, Nested{Inner: Explicit("me"), Allowed: off}, nil)
	discover := call(t, p, "server/discover", map[string]any{"_meta": modernMeta("Claude Code")})
	if b, _ := json.Marshal(discover); strings.Contains(string(b), SkillsExtension) {
		t.Fatalf("server/discover: %s", b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var rpcErr *acp.RPCError
	if err := p.Call(ctx, "skills/list", map[string]any{"_meta": modernMeta("Claude Code")}, nil); !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeMethodNotFound {
		t.Fatalf("skills/list: %v", err)
	}
}

// The remote endpoint serves the skill too; resources/read carries the
// URI in Mcp-Name (remote.md).
func TestRemoteSkills(t *testing.T) {
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true})
	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	cloud := newRemote(t, url, token, "dot")
	skillsOver(t, func(method string, params map[string]any) map[string]json.RawMessage {
		_, m := cloud.request(method, params, func(h http.Header) {
			if uri, ok := params["uri"].(string); ok && method == "resources/read" {
				h.Set("Mcp-Name", uri)
			}
		})
		return m
	})
}

// A skills request names its URI once, under its exact name: a missing
// uri, one named twice, and a case variant (alone, or beside another
// exact uri) are refused on both transports, never served. Locally each
// is -32602; on the remote endpoint the strict frame is -32602 and 400,
// a case variant is refused at the header stage (-32020, 400), and a
// missing uri is -32020 where Mcp-Name mirrors it (resources/read), else
// the handler's -32602 with 200.
func TestSkillsRequestsAreUnambiguous(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true})
	meta, _ := json.Marshal(modernMeta("probe"))
	good := `"uri":"` + skillURI + `"`
	type want struct {
		local, remote, status int
	}
	cases := []struct {
		name, method, params string
		want                 want
	}{
		{"missing uri", "skills/get", `{"_meta":` + string(meta) + `}`, want{-32602, -32602, 200}},
		{"missing uri", "resources/read", `{"_meta":` + string(meta) + `}`, want{-32602, -32020, 400}},
		{"uri twice", "skills/get", `{"uri":null,` + good + `,"_meta":` + string(meta) + `}`, want{-32602, -32602, 400}},
		{"uri twice", "resources/read", `{"uri":null,` + good + `,"_meta":` + string(meta) + `}`, want{-32602, -32602, 400}},
		{"URI alone", "skills/get", `{"URI":"` + skillURI + `","_meta":` + string(meta) + `}`, want{-32602, -32020, 400}},
		{"URI alone", "resources/read", `{"URI":"` + skillURI + `","_meta":` + string(meta) + `}`, want{-32602, -32020, 400}},
		{"uri and URI", "skills/get", `{"uri":"other","URI":"` + skillURI + `","_meta":` + string(meta) + `}`, want{-32602, -32020, 400}},
		{"uri and URI", "resources/read", `{"uri":"other","URI":"` + skillURI + `","_meta":` + string(meta) + `}`, want{-32602, -32020, 400}},
		{"cursor twice", "skills/list", `{"cursor":null,"cursor":null,"_meta":` + string(meta) + `}`, want{-32602, -32602, 400}},
	}

	local := startRelay(t, dir, local.RelayDescriptor{Join: true}, 0)
	for i, c := range cases {
		id := strconv.Itoa(100 + i)
		local.send(`{"jsonrpc":"2.0","id":` + id + `,"method":"` + c.method + `","params":` + c.params + `}`)
		m := local.next()
		if code, _ := eventError(t, m); code != c.want.local {
			t.Errorf("local %s %s: %s", c.method, c.name, frame(m))
		}
	}
	// A case variant of params at the top of the frame is refused too.
	local.send(`{"jsonrpc":"2.0","id":200,"method":"skills/get","params":{"uri":"other","_meta":` + string(meta) + `},"Params":{` + good + `,"_meta":` + string(meta) + `}}`)
	if code, _ := eventError(t, local.next()); code != -32602 {
		t.Errorf("local Params beside params: code %d", code)
	}

	url := remoteURL(t, dir)
	_, token := newGrant(t, dir, "dot")
	cloud := newRemote(t, url, token, "dot")
	for i, c := range cases {
		body := `{"jsonrpc":"2.0","id":` + strconv.Itoa(300+i) + `,"method":"` + c.method + `","params":` + c.params + `}`
		status, m := cloud.raw([]byte(body), func(h http.Header) {
			if c.method == "resources/read" {
				h.Set("Mcp-Name", skillURI)
			}
		})
		if code, _ := eventError(t, m); code != c.want.remote || status != c.want.status {
			t.Errorf("remote %s %s: %d %s", c.method, c.name, status, frame(m))
		}
	}
}
