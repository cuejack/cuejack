package host

import (
	"reflect"
	"testing"
)

func TestTargetOriginsFollowTheRequest(t *testing.T) {
	launch := TargetOrigin{Request: OriginLaunch}
	rev := func(n int64) TargetOrigin { return TargetOrigin{Request: OriginRevision, Revision: n} }
	set := func(v map[string]string, o map[string]TargetOrigin) TargetSet {
		return TargetSet{Values: v, Origins: o}
	}
	m := func(kv ...string) map[string]string {
		out := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	for _, c := range []struct {
		name                 string
		prev                 TargetSet
		revision             int64
		named, in, committed map[string]string
		want                 map[string]TargetOrigin
	}{
		{"first setup", TargetSet{}, 0, nil, m("model", "b", "mode", "plan", "speed", "fast"), m("model", "fake-b", "mode", "plan", "speed", "normal"),
			map[string]TargetOrigin{"model": launch, "mode": launch, "speed": {Request: OriginLaunch, Cleared: true}}},
		{"restore resolves again", set(m("model", "fake-b"), map[string]TargetOrigin{"model": launch}), 0, nil, m("model", "fake-b"), m("model", "fake-b-resolved"),
			map[string]TargetOrigin{"model": launch}},
		{"revision names the model", set(m("model", "fake-b", "mode", "plan"), map[string]TargetOrigin{"model": launch, "mode": launch}), 3,
			m("model", "c"), m("model", "c", "mode", "plan"), m("model", "fake-c", "mode", "plan"),
			map[string]TargetOrigin{"model": rev(3), "mode": launch}},
		{"deferred model kept", set(m("model", "fake-b", "mode", "plan"), map[string]TargetOrigin{"model": rev(1), "mode": launch}), 0,
			nil, m("model", "fake-b", "mode", "plan"), m("model", "fake-b", "mode", "plan"),
			map[string]TargetOrigin{"model": rev(1), "mode": launch}},
		{"revision clears a speed it does not name", set(m("model", "fake-b", "speed", "fast"), map[string]TargetOrigin{"model": launch, "speed": rev(1)}), 2,
			m("model", "fake-c"), m("model", "fake-c", "speed", "fast"), m("model", "fake-c", "speed", "normal"),
			map[string]TargetOrigin{"model": rev(2), "speed": {Request: OriginRevision, Revision: 1, Cleared: true}}},
		{"old targets stay unknown", set(m("model", "fake-b", "mode", "plan"), nil), 0, nil, m("model", "fake-b", "mode", "plan"), m("model", "fake-b-resolved", "mode", "plan"),
			map[string]TargetOrigin{"model": {}, "mode": {}}},
		{"a revision sets an old target", set(m("model", "fake-b", "mode", "plan"), nil), 4, m("mode", "default"), m("model", "fake-b", "mode", "default"), m("model", "fake-b", "mode", "default"),
			map[string]TargetOrigin{"model": {}, "mode": rev(4)}},
		{"the adapter moved the effort", set(m("model", "fake-a", "thought_level", "low"), map[string]TargetOrigin{"model": launch, "thought_level": launch}), 2,
			m("model", "fake-b"), m("model", "fake-b", "thought_level", "low"), m("model", "fake-b", "thought_level", "high"),
			map[string]TargetOrigin{"model": rev(2), "thought_level": {Request: OriginAdapter}}},
		{"the effort stayed", set(m("model", "fake-a", "thought_level", "low"), map[string]TargetOrigin{"model": launch, "thought_level": launch}), 2,
			m("model", "fake-b"), m("model", "fake-b", "thought_level", "low"), m("model", "fake-b", "thought_level", "low"),
			map[string]TargetOrigin{"model": rev(2), "thought_level": launch}},
	} {
		got := c.prev.next(c.revision, c.named, c.in, c.committed)
		if !reflect.DeepEqual(got.Origins, c.want) || !reflect.DeepEqual(got.Values, c.committed) {
			t.Errorf("%s: %+v, want %+v", c.name, got.Origins, c.want)
		}
	}
}
