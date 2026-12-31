package host

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// fastOption is claude-agent-acp's speed option at value.
func fastOption(value string) []acp.ConfigOption {
	raw, _ := json.Marshal(value)
	return []acp.ConfigOption{{ID: "fast", Category: "model_config", Type: "select", CurrentValue: raw,
		Options: json.RawMessage(`[{"value":"off","name":"Off"},{"value":"on","name":"On"}]`)}}
}

// speedAdapter answers each set_config_option with the value set, counting
// them, over a pipe client.
func speedAdapter(t *testing.T) (*acp.Client, *atomic.Int32) {
	t.Helper()
	r, w := io.Pipe()
	reqr, reqw := io.Pipe()
	t.Cleanup(func() { r.Close(); reqr.Close() })
	var sets atomic.Int32
	go func() {
		dec := json.NewDecoder(reqr)
		for {
			var req struct {
				ID     json.RawMessage            `json:"id"`
				Params acp.SetConfigOptionRequest `json:"params"`
			}
			if dec.Decode(&req) != nil {
				return
			}
			sets.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"configOptions": fastOption(req.Params.Value)}})
		}
	}()
	return acp.NewClient(r, reqw, nil), &sets
}

// claude-agent-acp seeds its speed from the SDK and the owner's settings, and
// only its setter installs the session's own flag.
func TestSpeedIsSetEvenWhenInEffect(t *testing.T) {
	speed := speedOption(plugins, "claude")
	for tier, value := range map[string]string{harness.SpeedNormal: "off", harness.SpeedFast: "on"} {
		c, sets := speedAdapter(t)
		in, unv, _, _, err := setSettings(context.Background(), c, "s", fastOption(value), nil,
			settingsCall{set: map[string]string{"speed": tier}, required: map[string]string{"speed": tier}, speed: speed})
		if err != nil || in["speed"] != tier || len(unv) != 0 || sets.Load() != 1 {
			t.Fatalf("%s: in effect %v unverified %v, %d sets, %v", tier, in, unv, sets.Load(), err)
		}
	}
	// A model that lists no speed option runs at normal: nothing to set.
	c, sets := speedAdapter(t)
	in, _, _, _, err := setSettings(context.Background(), c, "s", []acp.ConfigOption{}, nil,
		settingsCall{set: map[string]string{"speed": harness.SpeedNormal}, required: map[string]string{"speed": harness.SpeedNormal}, speed: speed})
	if err != nil || in["speed"] != harness.SpeedNormal || sets.Load() != 0 {
		t.Fatalf("no option: %v, %d sets, %v", in, sets.Load(), err)
	}
}

// frames are what a scripted adapter writes, in one write, after a
// set_config_option request: its answer and updates in wire order.
type frame struct {
	answer  string // "on", "off", "error" (an RPC error), "empty" (no configOptions)
	update  string // an update's fast option value
	isReply bool
}

func answerFrame(v string) frame { return frame{answer: v, isReply: true} }
func updateFrame(v string) frame { return frame{update: v} }

// scriptedHost is a host whose current adapter p is connected through the
// real Peer, Client and host sink to an adapter that answers the first
// request with frames. done closes once the reader has passed them all.
func scriptedHost(t *testing.T, frames []frame) (h *Host, p *adapterProc, done <-chan struct{}) {
	t.Helper()
	j, _, err := OpenJournal(filepath.Join(t.TempDir(), JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	p = &adapterProc{ready: true, settled: true}
	h = &Host{plugins: plugins, prof: Profile{Provider: "claude"}, j: j, st: NewState(), ad: p}
	r, w := io.Pipe()
	reqr, reqw := io.Pipe()
	t.Cleanup(func() { r.Close(); w.Close(); reqr.Close(); reqw.Close() })
	all := make(chan struct{})
	seen, sink := 0, h.sink(p)
	p.client = acp.NewClient(r, reqw, func(in acp.Inbound) error {
		if err := sink(in); err != nil {
			return err
		}
		if seen++; seen == len(frames) {
			close(all)
		}
		return nil
	})
	go func() {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		if json.NewDecoder(reqr).Decode(&req) != nil {
			return
		}
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		for _, f := range frames {
			switch {
			case !f.isReply:
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s",
					"update": map[string]any{"sessionUpdate": "config_option_update", "configOptions": fastOption(f.update)}}})
			case f.answer == "error":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32603, "message": "rejected"}})
			case f.answer == "empty":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			default:
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"configOptions": fastOption(f.answer)}})
			}
		}
		_, _ = w.Write(b.Bytes())
	}()
	return h, p, all
}

// adjust applies an adjustment to speed target through p as
// adjustBeforeTurn does and commits it, after the reader passed every
// scripted frame.
func adjust(t *testing.T, h *Host, p *adapterProc, done <-chan struct{}, from, target string) error {
	t.Helper()
	h.mu.Lock()
	h.st.Settings = map[string]string{"speed": from}
	p.applying = true
	h.mu.Unlock()
	values := map[string]string{"speed": target}
	in, unv, required, latest, applyErr := setSettings(context.Background(), p.client, "s", fastOption(map[string]string{"normal": "off", "fast": "on"}[from]), nil,
		settingsCall{set: values, required: values, speed: speedOption(plugins, "claude"), observe: h.answerObserver(p)})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not pass every frame")
	}
	rec := settingsAdjusted{Revision: 1, Effective: in, Unverified: unv, TargetSet: TargetSet{Values: required}, ConfigOptions: latest}
	if applyErr != nil {
		rec.Error, rec.TargetSet = applyErr.Error(), TargetSet{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.commitLocked(RecSettingsAdjusted, 0, rec); err != nil {
		t.Fatal(err)
	}
	if err := h.settledLocked(p, true); err != nil {
		t.Fatal(err)
	}
	return applyErr
}

func TestCommitComparesTheLatestAdapterState(t *testing.T) {
	for _, c := range []struct {
		name         string
		from, target string
		frames       []frame
		failed       bool
		want         string
		changed      bool
	}{
		{"update after the answer", "normal", "fast", []frame{answerFrame("on"), updateFrame("off")}, false, "normal", true},
		{"update after a failed answer", "normal", "normal", []frame{answerFrame("on"), updateFrame("off")}, true, "normal", true},
		{"echo after the answer", "normal", "fast", []frame{answerFrame("on"), updateFrame("on")}, false, "fast", false},
		{"update before the answer", "normal", "fast", []frame{updateFrame("off"), answerFrame("on")}, false, "fast", false},
		{"update before an error answer", "fast", "fast", []frame{updateFrame("off"), answerFrame("error")}, true, "normal", true},
		{"update before an answer without a read-back", "fast", "fast", []frame{updateFrame("off"), answerFrame("empty")}, true, "normal", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, p, done := scriptedHost(t, c.frames)
			if err := adjust(t, h, p, done, c.from, c.target); (err != nil) != c.failed {
				t.Fatalf("adjustment: %v", err)
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.st.Settings["speed"] != c.want || h.st.Unverified["speed"] != c.changed {
				t.Fatalf("recorded %v unverified %v", h.st.Settings, h.st.Unverified)
			}
			changes := 0
			for _, r := range readRecords(t, h.j) {
				if r.Type == RecSettingsChanged {
					changes++
				}
			}
			if (changes == 1) != c.changed || changes > 1 {
				t.Fatalf("%d changes journaled", changes)
			}
		})
	}
}

// Frames of an adapter that is no longer the current one change nothing: a
// stopped adapter's late answer, whose caller stopped waiting, cannot
// replace what the new adapter showed.
func TestOldAdapterAnswerIsIgnored(t *testing.T) {
	h, newer, done := scriptedHost(t, []frame{answerFrame("on"), updateFrame("off")})
	old := &adapterProc{ready: true, settled: true}
	r, w := io.Pipe()
	reqr, reqw := io.Pipe()
	t.Cleanup(func() { r.Close(); w.Close(); reqr.Close(); reqw.Close() })
	old.client = acp.NewClient(r, reqw, h.sink(old))
	hooked, observe := make(chan struct{}), h.answerObserver(old)
	ctx, cancel := context.WithCancel(context.Background())
	waited := make(chan error, 1)
	go func() {
		_, err := old.client.SetConfigOption(ctx, acp.SetConfigOptionRequest{SessionID: "s", ConfigID: "fast", Value: "on"},
			func(result json.RawMessage) { observe(result); close(hooked) })
		waited <- err
	}()
	var req struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.NewDecoder(reqr).Decode(&req); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-waited; err != context.Canceled {
		t.Fatal(err)
	}
	// The new adapter answers on, then shows off.
	if err := adjust(t, h, newer, done, "normal", "fast"); err != nil {
		t.Fatal(err)
	}
	// The old adapter's answer arrives last.
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"configOptions": fastOption("on")}})
	if _, err := w.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hooked:
	case <-time.After(5 * time.Second):
		t.Fatal("the old answer's hook did not run")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.st.Settings["speed"] != "normal" || !h.st.Unverified["speed"] || current(newer.observed, nil, speedOption(plugins, "claude"))["speed"] != "normal" {
		t.Fatalf("recorded %v unverified %v", h.st.Settings, h.st.Unverified)
	}
}

// readRecords is the journal's records.
func readRecords(t *testing.T, j *Journal) []Record {
	t.Helper()
	raw, _ := j.Read(0, 1000, 1<<20)
	out := make([]Record, len(raw))
	for i, b := range raw {
		if err := json.Unmarshal(b, &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// The adapter starts on, shows off, then refuses the explicit fast set.
func TestFailedSetupObservesState(t *testing.T) {
	for _, restore := range []bool{false, true} {
		name := "setup"
		if restore {
			name = "restore"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
			if err != nil {
				t.Fatal(err)
			}
			defer j.Close()
			h := &Host{plugins: plugins, dir: dir, prof: Profile{Name: "speed", Provider: "claude", Speed: "fast"}, j: j, st: NewState(), spec: Spec{Cwd: dir}}
			p := &adapterProc{}
			h.ad = p
			if restore {
				h.st.ACPSessionID = "s"
				h.st.Settings = map[string]string{"speed": "fast"}
				h.st.Targets = TargetSet{Values: map[string]string{"speed": "fast"}}
				h.st.ConfigOptions = fastOption("on")
			}
			r, w := io.Pipe()
			reqr, reqw := io.Pipe()
			defer r.Close()
			defer w.Close()
			defer reqr.Close()
			defer reqw.Close()
			p.client = acp.NewClient(r, reqw, h.sink(p))
			go func() {
				dec := json.NewDecoder(reqr)
				for {
					var f acp.Frame
					if dec.Decode(&f) != nil {
						return
					}
					response := map[string]any{"jsonrpc": "2.0", "id": f.ID}
					switch f.Method {
					case acp.MethodInitialize:
						response["result"] = map[string]any{"protocolVersion": acp.ProtocolVersion, "agentCapabilities": map[string]any{"loadSession": true}}
					case acp.MethodSessionNew:
						response["result"] = map[string]any{"sessionId": "s", "configOptions": fastOption("on")}
					case acp.MethodSessionLoad:
						response["result"] = map[string]any{"configOptions": fastOption("on")}
					case acp.MethodSessionSetConfig:
						var b bytes.Buffer
						enc := json.NewEncoder(&b)
						_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": "config_option_update", "configOptions": fastOption("off")}}})
						response["error"] = map[string]any{"code": -32603, "message": "SDK rejected the set"}
						_ = enc.Encode(response)
						_, _ = w.Write(b.Bytes())
						return
					default:
						return
					}
					_ = json.NewEncoder(w).Encode(response)
				}
			}()
			err = h.setupSession(p, nil, "", nil)
			if err == nil {
				t.Fatal("expected refused setup")
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			count := 0
			for _, r := range readRecords(t, j) {
				if r.Type == RecSettingsChanged {
					count++
				}
			}
			if h.st.Settings["speed"] != "normal" || !h.st.Unverified["speed"] || count != 1 {
				t.Fatalf("settings %v unverified %v, %d changes", h.st.Settings, h.st.Unverified, count)
			}
		})
	}
}

func TestReplyCarriesCurrentSettingsOnly(t *testing.T) {
	dir := t.TempDir()
	j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	p := &adapterProc{settled: true}
	h := &Host{plugins: plugins, prof: Profile{Provider: "claude"}, ad: p, j: j, st: NewState()}
	before := map[string]string{"model": "a", "thought_level": "high", "speed": "fast"}
	after := map[string]string{"model": "b", "thought_level": "low", "speed": "fast"}
	h.mu.Lock()
	if err = h.commitLocked(RecSettingsAdjusted, 0, settingsAdjusted{Revision: 1, Before: before, Requested: map[string]string{"model": "b"}, Effective: after}); err != nil {
		t.Fatal(err)
	}
	h.mu.Unlock()
	u := update("config_option_update", map[string]any{"configOptions": fastOption("off")})
	if err = h.sink(p)(acp.Inbound{Update: &u}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	b, _ := json.Marshal(h.viewLocked(&Turn{N: 1}))
	var v map[string]json.RawMessage
	_ = json.Unmarshal(b, &v)
	if _, ok := v["settingsBefore"]; ok || string(v["settings"]) != `{"model":"b","speed":"normal","thought_level":"low"}` || string(v["settingsRevision"]) != "1" {
		t.Fatalf("reply %s", b)
	}
}

// codexSpeed is codex-acp 2.16.0's speed select at value, offering every tier
// as a model with the ultrafast tier does.
func codexSpeed(value string) []acp.ConfigOption {
	raw, _ := json.Marshal(value)
	return []acp.ConfigOption{
		{ID: "model", Category: "model", Type: "select", CurrentValue: json.RawMessage(`"m"`), Options: json.RawMessage(`[{"value":"m","name":"M"}]`)},
		{ID: "fast-mode", Category: "speed", Type: "select", CurrentValue: raw,
			Options: json.RawMessage(`[{"value":"off","name":"Standard"},{"value":"fast","name":"Fast"},{"value":"ultrafast","name":"Ultrafast"}]`)},
	}
}

// A current speed value without a tier (codex-acp's ultrafast) is unknown,
// never normal, in the settings in effect and in what the adapter shows
// later: a speed verified before cannot stand. Only an absent speed option
// is normal.
func TestUnmappedSpeedIsUnknown(t *testing.T) {
	speed := speedOption(plugins, "codex")
	if got := current(codexSpeed("ultrafast"), nil, speed)["speed"]; got != harness.SpeedUnknown {
		t.Fatalf("ultrafast in effect = %q", got)
	}
	if got := OfferedSpeeds(plugins, "codex", mustJSON(t, map[string]any{"configOptions": codexSpeed("ultrafast")})); len(got) != 2 || got[0] != "normal" || got[1] != "fast" {
		t.Fatalf("offered = %v", got)
	}
	if got := current(codexSpeed("fast"), nil, speed)["speed"]; got != harness.SpeedFast {
		t.Fatalf("fast in effect = %q", got)
	}
	if got := current(codexSpeed("ultrafast")[:1], nil, speed)["speed"]; got != harness.SpeedNormal {
		t.Fatalf("no speed option = %q", got)
	}
	if SpeedError(plugins, "codex", harness.SpeedUnknown) == nil {
		t.Fatal("unknown is a speed tier")
	}
	for _, c := range []struct {
		name, was string
		shown     []acp.ConfigOption
		now       string // "" when nothing is journaled
	}{
		{"ultrafast after normal", harness.SpeedNormal, codexSpeed("ultrafast"), harness.SpeedUnknown},
		{"ultrafast after fast", harness.SpeedFast, codexSpeed("ultrafast"), harness.SpeedUnknown},
		{"no option after fast", harness.SpeedFast, codexSpeed("off")[:1], harness.SpeedNormal},
		{"no option after normal", harness.SpeedNormal, codexSpeed("off")[:1], ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
			if err != nil {
				t.Fatal(err)
			}
			defer j.Close()
			h := &Host{plugins: plugins, dir: dir, prof: Profile{Name: "speed", Provider: "codex"}, j: j, st: NewState(), spec: Spec{Cwd: dir}}
			p := &adapterProc{settled: true}
			h.ad = p
			h.st.Settings = map[string]string{"speed": c.was, "model": "m"}
			h.mu.Lock()
			err = h.observeLocked(p, c.shown)
			h.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			var changed []map[string]string
			for _, r := range readRecords(t, j) {
				if r.Type == RecSettingsChanged {
					var d settingsChanged
					if err := json.Unmarshal(r.Data, &d); err != nil {
						t.Fatal(err)
					}
					changed = append(changed, d.Changed)
				}
			}
			if c.now == "" {
				if len(changed) != 0 || h.st.Settings["speed"] != c.was || h.st.Unverified["speed"] {
					t.Fatalf("changes %v, settings %v unverified %v", changed, h.st.Settings, h.st.Unverified)
				}
				return
			}
			if len(changed) != 1 || changed[0]["speed"] != c.now || h.st.Settings["speed"] != c.now || !h.st.Unverified["speed"] {
				t.Fatalf("changes %v, settings %v unverified %v", changed, h.st.Settings, h.st.Unverified)
			}
		})
	}
}
