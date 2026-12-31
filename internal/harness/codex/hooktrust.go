package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
)

// consent is what the owner agrees to with an install, said before it writes.
const consent = "the trust in Cuejack's hooks. This setup is your consent, so Codex should not ask. Cuejack does not change the trust in other hooks"

// hookTrust is the outcome of trustHooks. State is "trusted",
// "unrecorded" (Detail says why; what Codex trusts is then not known), or in a dry
// run "planned".
type hookTrust struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
	saved  bool
}

// trustPlan is a dry run's line: it starts no app-server, so it does not know what is missing.
const trustPlan = "the install also asks Codex to record the trust in Cuejack's hooks where it is missing"

// hookTrustBudget bounds the app-server and all the calls to it.
var hookTrustBudget = 15 * time.Second

// ownServer starts a stdio app-server of Cuejack's own for home, never the shared
// one, from environ. The caller closes it.
func ownServer(ctx context.Context, environ []string, home string, caps map[string]any) (*Client, error) {
	bin, err := exec.LookPath(Name)
	if err != nil {
		return nil, err
	}
	env := append(withoutEnv(withoutEnv(environ, "CODEX_HOME"), "CODEX_SQLITE_HOME"), "CODEX_HOME="+home)
	return stdioServer(ctx, bin, []string{"app-server"}, env, caps)
}

// listedHook is a hook as hooks/list describes it. hookShape is its definition
// there, without the input of an mcp_tool.
type listedHook struct {
	Key         string `json:"key"`
	EventName   string `json:"eventName"`
	SourcePath  string `json:"sourcePath"`
	Source      string `json:"source"`
	CurrentHash string `json:"currentHash"`
	TrustStatus string `json:"trustStatus"`
	hookShape
}

type hookShape struct {
	HandlerType            string  `json:"handlerType"`
	Server                 string  `json:"server"`
	Tool                   string  `json:"tool"`
	Command                string  `json:"command"`
	Async                  bool    `json:"async"`
	TimeoutSec             int     `json:"timeoutSec"`
	Matcher                *string `json:"matcher"`
	StatusMessage          *string `json:"statusMessage"`
	AdditionalContextLimit *int    `json:"additionalContextLimit"`
}

// trustHooks records Codex's trust in the hooks of e's block, the last step of an
// install: Codex lists its hooks with their hashes, saves the hashes of ours, and
// lists them again. Cuejack computes no hash.
func trustHooks(ctx context.Context, environ []string, e Entry) hookTrust {
	events, saved, err := trustEach(ctx, environ, e)
	if errors.Is(err, harness.ErrRejected) {
		err = errors.New("Codex refused the call; it can be too old for it, or its config is managed")
	}
	if err != nil {
		return hookTrust{State: "unrecorded", Detail: "Cuejack could not record Codex's trust in its hooks: " + err.Error() +
			". If Codex asks at its next start, review the hooks there and allow Cuejack's.", saved: saved}
	}
	return hookTrust{State: "trusted", Detail: "Codex trusts Cuejack's hooks: " + strings.Join(events, ", "), saved: saved}
}

func trustEach(ctx context.Context, environ []string, e Entry) (events []string, saved bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, hookTrustBudget)
	defer cancel()
	c, err := ownServer(ctx, environ, e.CodexHome, nil)
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	hooks, err := blockHooksOf(ctx, c, e)
	if err != nil {
		return nil, false, err
	}
	// One edit for each hook, not one for the table: Codex then leaves the other entries alone.
	var edits []map[string]any
	for _, h := range hooks {
		if events = append(events, h.EventName); h.TrustStatus != "trusted" {
			key, _ := delivery.Marshal(h.Key) // a string always encodes
			edits = append(edits, map[string]any{"keyPath": "hooks.state." + string(key) + ".trusted_hash", "value": h.CurrentHash, "mergeStrategy": "replace"})
		}
	}
	if len(edits) == 0 {
		return events, false, nil
	}
	if err := c.Call(ctx, "config/batchWrite", map[string]any{"edits": edits}, &struct{}{}); err != nil {
		return nil, false, err
	}
	now, err := blockHooksOf(ctx, c, e)
	if err != nil {
		return nil, true, err
	}
	trusted := map[string]string{}
	for _, h := range now {
		if h.TrustStatus == "trusted" {
			trusted[h.Key] = h.CurrentHash
		}
	}
	for _, h := range hooks {
		if trusted[h.Key] != h.CurrentHash {
			return nil, true, fmt.Errorf("Codex did not keep it for %s", h.EventName)
		}
	}
	return events, true, nil
}

// blockHooksOf lists the hooks of e's block, while the file holds exactly that block:
// the list leaves out the input of an mcp_tool. An event that this Codex does not know
// is not in the list, and Codex asks nothing about it.
func blockHooksOf(ctx context.Context, c *Client, e Entry) ([]listedHook, error) {
	before, err := readConfig(e.CodexHome)
	if err != nil {
		return nil, err
	}
	got, _, err := inspect(before.content, e)
	if err != nil || !got.Current {
		return nil, errors.New("config.toml does not hold Cuejack's block as written")
	}
	var out struct {
		Data []struct {
			Hooks  []listedHook `json:"hooks"`
			Errors []struct{}   `json:"errors"`
		} `json:"data"`
	}
	if err := c.Call(ctx, "hooks/list", map[string]any{"cwds": []string{e.CodexHome}}, &out); err != nil {
		return nil, err
	}
	if after, err := readConfig(e.CodexHome); err != nil || !after.same(before) {
		return nil, errors.New("config.toml changed meanwhile")
	}
	if len(out.Data) != 1 || len(out.Data[0].Errors) > 0 {
		return nil, errors.New("Codex could not read all of its hooks")
	}
	config, err := os.Stat(before.target)
	if err != nil {
		return nil, err
	}
	var ours []listedHook
	for _, event := range e.chosen(got).hookEvents() {
		name, shape := strings.ToLower(event[:1])+event[1:], e.chosen(got).shape(event)
		var same []listedHook
		listed, untrusted := false, false
		for _, h := range out.Data[0].Hooks {
			if from, err := os.Stat(h.SourcePath); h.EventName != name || h.Source != "user" || err != nil || !os.SameFile(from, config) {
				continue
			}
			listed = true
			if h.hookShape == shape {
				same = append(same, h)
				untrusted = untrusted || h.TrustStatus != "trusted"
			}
		}
		if listed && len(same) == 0 || len(same) > 1 && untrusted {
			return nil, fmt.Errorf("which %s hook is Cuejack's is not clear", name)
		}
		ours = append(ours, same...)
	}
	if len(ours) == 0 {
		return nil, errors.New("Codex does not list Cuejack's hooks")
	}
	return ours, nil
}

// shape is the block's handler for event as Codex lists it.
func (e Entry) shape(event string) hookShape {
	if event == TokenHookEvent {
		return hookShape{HandlerType: "command", Command: e.tokenHookCommand(), Async: true, TimeoutSec: tokenHookTimeout}
	}
	return hookShape{HandlerType: "mcpTool", Server: ServerName, Tool: HookTool, TimeoutSec: timeoutOf(event)}
}
