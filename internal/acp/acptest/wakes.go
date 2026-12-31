package acptest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

// Background work as claude-agent-acp 0.86.0 reports it (raw SDK messages
// as `_claude/sdkMessage`, sent only to a session whose session/new or
// session/load asked for them) and as codex-acp reports thread status. The
// order is the one the authorized probe recorded:
//
//	fake:wake-task=<kind>:<ms>  a background task (kind shell, monitor or agent: a Bash,
//	                     Monitor or Agent tool call declaring timeout ms), then the
//	                     background set listing it, then task_started; repeatable
//	fake:wakeup=<s>      a ScheduleWakeup call whose response schedules s seconds on
//	fake:cycle           once State/cycle exists (up to 60 s) and any wakeup is due,
//	                     the session wakes by itself: per task task_updated,
//	                     task_notification and the set without it, the first task's
//	                     end followed by running (later ends come after it), tool
//	                     calls, then one idle; fake:cycle-report reports in it,
//	                     fake:cycle-stop calls ScheduleWakeup stop in it,
//	                     fake:cycle-permit requests a permission in it and goes on
//	                     after any answer, fake:cycle-ask asks a form question in
//	                     it likewise, and fake:cycle-hang never ends it (it
//	                     ignores session/cancel, as a stuck harness would)
//	fake:codex-status    once State/cycle exists, codex-acp's thread status active,
//	                     a tool call, then idle
//	fake:watch=<n>       a watcher: n cycles, each started when State/cycle appears
//	                     (up to 60 s; the cycle removes it, and ignores any due);
//	                     a cycle before the last sends "finding <i>" to the handle of
//	                     fake:watch-to=<to> (if any) and schedules a new wakeup; the
//	                     last cycle reports, then sends "after the end"
//	fake:open-call=<n>   an agent that leaves work running past its turn, as
//	                     Antigravity's IsDaemon command: n execute
//	                     tool calls in_progress and one that completes, then the turn
//	                     ends; once State/cycle exists (up to 60 s) each open call ends
//	                     completed, then, with fake:open-report, the agent reports
//	                     outside any turn; no cycle edge either way. fake:open-stale
//	                     never ends them (a stale call): the agent exits instead; with
//	                     fake:open-end-after-response they end completed in the
//	                     frames right after the prompt response instead
//
// A session that asked for raw messages also gets running when a prompt
// starts and idle after its answer.

var (
	wakeTaskArg = regexp.MustCompile(`fake:wake-task=(shell|monitor|agent):(\d+)`)
	wakeupArg   = regexp.MustCompile(`fake:wakeup=(\d+)`)
	watchArg    = regexp.MustCompile(`fake:watch=(\d+)`)
	watchToArg  = regexp.MustCompile(`fake:watch-to=(\S+)`)
	openCallArg = regexp.MustCompile(`fake:open-call=(\d+)`)
)

// rawRequested reports whether session/new or session/load params ask for
// raw SDK messages.
func rawRequested(params json.RawMessage) bool {
	var p struct {
		Meta struct {
			ClaudeCode struct {
				Emit json.RawMessage `json:"emitRawSDKMessages"`
			} `json:"claudeCode"`
		} `json:"_meta"`
	}
	return json.Unmarshal(params, &p) == nil && len(p.Meta.ClaudeCode.Emit) > 0 && string(p.Meta.ClaudeCode.Emit) != "false"
}

// metaOptions is the `_meta.claudeCode.options` of a session setup, nil
// for none.
func metaOptions(params json.RawMessage) map[string]json.RawMessage {
	var p struct {
		Meta struct {
			ClaudeCode struct {
				Options map[string]json.RawMessage `json:"options"`
			} `json:"claudeCode"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	return p.Meta.ClaudeCode.Options
}

// optionServer is one stdio entry of `options.mcpServers`.
type optionServer struct {
	Type       string            `json:"type"`
	Command    string            `json:"command"`
	Args       []string          `json:"args"`
	Env        map[string]string `json:"env"`
	AlwaysLoad bool              `json:"alwaysLoad"`
}

// sessionServers is what claude-agent-acp gives Claude Code: the stdio
// servers of `_meta.claudeCode.options.mcpServers`, by name, with the ACP
// mcpServers spread over them (dist/v1/acp-agent.js:7475-7478).
func sessionServers(acpServers []acp.StdioServer, params json.RawMessage) []acp.StdioServer {
	var byName map[string]optionServer
	_ = json.Unmarshal(metaOptions(params)["mcpServers"], &byName)
	out := slices.Clone(acpServers)
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		o := byName[name]
		if (o.Type != "" && o.Type != "stdio") || slices.ContainsFunc(acpServers, func(s acp.StdioServer) bool { return s.Name == name }) {
			continue
		}
		srv := acp.StdioServer{Name: name, Command: o.Command, Args: o.Args}
		for _, k := range slices.Sorted(maps.Keys(o.Env)) {
			srv.Env = append(srv.Env, acp.EnvVariable{Name: k, Value: o.Env[k]})
		}
		out = append(out, srv)
	}
	return out
}

// logOptions appends the `_meta.claudeCode.options` of a session/new,
// session/resume or session/load to options.log, "METHOD JSON" ("null"
// for none), without `mcpServers`, so a test sees what each setup carried.
// servers.log gets "METHOD acp=NAMES options=NAMES", each option server
// with "+alwaysLoad" when it asks for it.
func (a *Agent) logOptions(method string, params json.RawMessage) {
	opts := metaOptions(params)
	var p struct {
		McpServers []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal(params, &p)
	var acpNames, optNames []string
	for _, s := range p.McpServers {
		acpNames = append(acpNames, s.Name)
	}
	var byName map[string]optionServer
	_ = json.Unmarshal(opts["mcpServers"], &byName)
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		if byName[name].AlwaysLoad {
			name += "+alwaysLoad"
		}
		optNames = append(optNames, name)
	}
	a.logLine("servers.log", method+" acp="+strings.Join(acpNames, ",")+" options="+strings.Join(optNames, ","))
	delete(opts, "mcpServers")
	o := "null"
	if len(opts) > 0 {
		b, _ := json.Marshal(opts)
		o = string(b)
	}
	a.logLine("options.log", method+" "+o)
}

func (a *Agent) setRaw(sessionID string, params json.RawMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.raw[sessionID] = rawRequested(params)
}

// sdk sends one raw SDK system message if the session asked for them.
func (a *Agent) sdk(sessionID string, msg map[string]any) {
	a.mu.Lock()
	raw := a.raw[sessionID]
	a.mu.Unlock()
	if !raw {
		return
	}
	msg["type"], msg["session_id"] = "system", sessionID
	_ = a.peer.Notify("_claude/sdkMessage", map[string]any{"sessionId": sessionID, "message": msg})
}

func (a *Agent) sessionState(sessionID, state string) {
	a.sdk(sessionID, map[string]any{"subtype": "session_state_changed", "state": state})
}

type bgTask struct{ id, tool, label string }

func taskSet(tasks []bgTask) []any {
	out := []any{}
	for _, t := range tasks {
		out = append(out, map[string]any{"task_id": t.id, "task_type": "local_bash", "description": t.label})
	}
	return out
}

// backgroundWork starts what the prompt's directives name and, for
// fake:cycle or fake:codex-status, the cycle that follows the turn.
func (a *Agent) backgroundWork(s *session, body string) {
	var tasks []bgTask
	for i, m := range wakeTaskArg.FindAllStringSubmatch(body, -1) {
		ms, _ := strconv.Atoi(m[2])
		t := bgTask{id: fmt.Sprintf("task%d", i), tool: fmt.Sprintf("wt%d", i), label: fmt.Sprintf("fake %s %d", m[1], i)}
		name, input, response := "Bash", map[string]any{"command": "sleep 60", "run_in_background": true, "timeout": ms, "description": t.label},
			map[string]any{"backgroundTaskId": t.id}
		switch m[1] {
		case "monitor":
			name, input, response = "Monitor", map[string]any{"command": "sleep 60", "description": t.label, "timeout_ms": ms},
				map[string]any{"taskId": t.id, "timeoutMs": ms, "persistent": false}
		case "agent":
			name, input, response = "Agent", map[string]any{"description": t.label, "prompt": "work", "run_in_background": true}, map[string]any{}
		}
		meta := map[string]any{"claudeCode": map[string]any{"toolName": name}}
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": t.tool, "name": name, "rawInput": map[string]any{}, "status": "pending", "title": name, "_meta": meta})
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": t.tool, "rawInput": input, "_meta": meta})
		tasks = append(tasks, t)
		a.sdk(s.ID, map[string]any{"subtype": "background_tasks_changed", "tasks": taskSet(tasks)})
		a.sdk(s.ID, map[string]any{"subtype": "task_started", "task_id": t.id, "tool_use_id": t.tool, "description": t.label, "is_backgrounded": true, "task_type": "local_bash"})
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": t.tool,
			"_meta": map[string]any{"claudeCode": map[string]any{"toolName": name, "toolResponse": response}}})
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": t.tool, "status": "completed", "_meta": meta})
	}
	var due time.Time
	if m := wakeupArg.FindStringSubmatch(body); m != nil {
		sec, _ := strconv.Atoi(m[1])
		due = time.Now().Add(time.Duration(sec) * time.Second)
		a.scheduleWakeup(s.ID, "wakeup", map[string]any{"delaySeconds": sec, "reason": "fake wakeup"},
			map[string]any{"scheduledFor": due.UnixMilli(), "clampedDelaySeconds": sec, "wasClamped": false})
	}
	if m := watchArg.FindStringSubmatch(body); m != nil {
		n, _ := strconv.Atoi(m[1])
		go a.watch(s, body, n)
		return
	}
	cycle, codex := strings.Contains(body, "fake:cycle"), strings.Contains(body, "fake:codex-status")
	if !cycle && !codex {
		return
	}
	go func() {
		start := filepath.Join(a.State, "cycle")
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				return
			}
			if _, err := os.Stat(start); err == nil && !time.Now().Before(due) {
				break
			}
		}
		if codex {
			a.threadStatus(s.ID, map[string]any{"type": "active", "activeFlags": []any{}})
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "codex-woke", "title": "woke up", "status": "completed"})
			a.threadStatus(s.ID, map[string]any{"type": "idle"})
			return
		}
		left := tasks
		for i, t := range tasks {
			a.sdk(s.ID, map[string]any{"subtype": "task_updated", "task_id": t.id, "patch": map[string]any{"status": "completed"}})
			a.sdk(s.ID, map[string]any{"subtype": "task_notification", "task_id": t.id, "tool_use_id": t.tool, "status": "completed", "summary": t.label + " completed"})
			left = left[1:]
			a.sdk(s.ID, map[string]any{"subtype": "background_tasks_changed", "tasks": taskSet(left)})
			if i == 0 {
				a.sessionState(s.ID, "running")
				a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "woke", "title": "woke up", "status": "completed"})
			}
		}
		if len(tasks) == 0 {
			a.sessionState(s.ID, "running")
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "woke", "title": "woke up", "status": "completed"})
		}
		if strings.Contains(body, "fake:cycle-permit") {
			pending, err := a.peer.Start(acp.MethodRequestPermission, map[string]any{"sessionId": s.ID,
				"toolCall": map[string]any{"toolCallId": "cycle-call", "title": "fixture command", "kind": "execute"},
				"options":  []map[string]string{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}, {"optionId": "reject", "name": "Reject", "kind": "reject_once"}}})
			if err == nil {
				_, _ = pending.Wait(context.Background())
			}
		}
		if strings.Contains(body, "fake:cycle-ask") {
			_, _ = a.question(map[string]any{"sessionId": s.ID, "mode": "form", "message": "Which color?", "requestedSchema": askForm()})
		}
		if strings.Contains(body, "fake:cycle-hang") {
			select {} // until the process ends
		}
		if strings.Contains(body, "fake:cycle-stop") {
			a.scheduleWakeup(s.ID, "wakeup-stop", map[string]any{"stop": true},
				map[string]any{"scheduledFor": 0, "clampedDelaySeconds": 0, "wasClamped": false, "stopped": true, "cancelledWakeups": 0})
		}
		if strings.Contains(body, "fake:cycle-report") {
			if err := a.report(s, body, "report in a cycle the session started by itself"); err != nil {
				a.logLine("cycle.log", err.Error())
			}
		}
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "woke2", "title": "still working", "status": "completed"})
		a.sessionState(s.ID, "idle")
	}()
}

func (a *Agent) scheduleWakeup(sessionID, id string, input, response map[string]any) {
	meta := map[string]any{"claudeCode": map[string]any{"toolName": "ScheduleWakeup"}}
	a.update(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "name": "ScheduleWakeup", "rawInput": map[string]any{}, "status": "pending", "_meta": meta})
	a.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "rawInput": input, "_meta": meta})
	a.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id,
		"_meta": map[string]any{"claudeCode": map[string]any{"toolName": "ScheduleWakeup", "toolResponse": response}}})
	a.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed", "_meta": meta})
}

func (a *Agent) threadStatus(sessionID string, status map[string]any) {
	a.update(sessionID, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"codex": map[string]any{"threadStatus": status}}})
}

// watch runs a watcher's n cycles (fake:watch): each waits for State/cycle
// and removes it, so each file starts one cycle. Every send's result is
// logged to sends.log.
func (a *Agent) watch(s *session, body string, n int) {
	var attempt, to string
	if m := attemptLine.FindStringSubmatch(body); m != nil {
		attempt = m[1]
	}
	if m := watchToArg.FindStringSubmatch(body); m != nil {
		to = m[1]
	}
	send := func(text string) {
		if to == "" || attempt == "" {
			return
		}
		result, err := a.callBridge(s, attempt, "send", map[string]any{"to": to, "text": text})
		a.logLine("sends.log", fmt.Sprintf("%s %v", result, err))
	}
	start := filepath.Join(a.State, "cycle")
	for i := 1; i <= n; i++ {
		for deadline := time.Now().Add(time.Minute); os.Remove(start) != nil; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				return
			}
		}
		a.sessionState(s.ID, "running")
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fmt.Sprintf("check%d", i), "title": fmt.Sprintf("check %d", i), "status": "completed"})
		if i < n {
			send(fmt.Sprintf("finding %d", i))
			due := time.Now().Add(600 * time.Second)
			a.scheduleWakeup(s.ID, fmt.Sprintf("rearm%d", i), map[string]any{"delaySeconds": 600, "reason": "fake watch"},
				map[string]any{"scheduledFor": due.UnixMilli(), "clampedDelaySeconds": 600, "wasClamped": false})
		} else {
			if err := a.report(s, body, fmt.Sprintf("the watch ended after %d checks", n)); err != nil {
				a.logLine("cycle.log", err.Error())
			}
			send("after the end")
		}
		a.sessionState(s.ID, "idle")
	}
}

// openCalls starts fake:open-call's tool calls and what follows the turn.
func (a *Agent) openCalls(s *session, body string) {
	m := openCallArg.FindStringSubmatch(body)
	n, _ := strconv.Atoi(m[1])
	for i := range n {
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fmt.Sprintf("open%d", i), "title": fmt.Sprintf("fake command %d", i),
			"kind": "execute", "status": "in_progress"})
	}
	a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "early", "title": "fake check", "kind": "execute", "status": "pending"})
	a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "early", "status": "completed"})
	if strings.Contains(body, "fake:open-end-after-response") {
		return // endOpenCallsAfterResponse
	}
	stale := strings.Contains(body, "fake:open-stale")
	go func() {
		start := filepath.Join(a.State, "cycle")
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				return
			}
			if _, err := os.Stat(start); err == nil {
				break
			}
		}
		if stale {
			a.Exit(0)
			return
		}
		for i := range n {
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": fmt.Sprintf("open%d", i), "status": "completed"})
		}
		if strings.Contains(body, "fake:open-report") {
			a.chunk(s.ID, "the command ended")
			if err := a.report(s, body, "report after the background command ended"); err != nil {
				a.logLine("cycle.log", err.Error())
			}
		}
	}()
}

// endOpenCallsAfterResponse ends fake:open-call's calls in the frames that
// follow the prompt response, with fake:open-end-after-response.
func (a *Agent) endOpenCallsAfterResponse(sessionID, params string) {
	m := openCallArg.FindStringSubmatch(params)
	if m == nil || !strings.Contains(params, "fake:open-end-after-response") {
		return
	}
	n, _ := strconv.Atoi(m[1])
	for i := range n {
		a.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": fmt.Sprintf("open%d", i), "status": "completed"})
	}
}
