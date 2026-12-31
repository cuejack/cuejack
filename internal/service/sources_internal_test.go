package service

import (
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

func TestTurnSourceReadsTheRequest(t *testing.T) {
	t.Parallel()
	f := task.OptionFacts{TaskID: "task_this", LaunchTaskID: "task_this", Call: task.Options{Model: "b"}, Options: task.Options{Model: "b", Effort: "high"},
		Config: []byte(`{"model":"b","effort":"high","mode":"plan","modeSource":"owner"}`)}
	later := f
	later.TaskID = "task_later" // its own call names b again: no revision, the origin stays the launch
	p := host.Profile{Model: "b", Effort: "high", Mode: "plan", ModeSource: host.ModeFromOwner}
	launch := task.TargetOrigin{Request: task.OriginLaunch}
	rev := task.TargetOrigin{Request: task.OriginRevision, Revision: 2}
	for _, c := range []struct {
		name  string
		later bool
		turn  task.TurnSettings
		k     string
		want  string
	}{
		{"launch, the launching task", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{"model": launch}}, "model", SourceCall},
		{"launch, a later task naming the same value", true, task.TurnSettings{Origins: map[string]task.TargetOrigin{"model": launch}}, "model", SourceContext},
		{"launch, a later task", true, task.TurnSettings{Origins: map[string]task.TargetOrigin{"thought_level": launch}}, "thought_level", SourceContext},
		{"launch, the snapshot's mode", true, task.TurnSettings{Origins: map[string]task.TargetOrigin{"mode": launch}}, "mode", host.ModeFromOwner},
		{"revision by this task", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{"model": rev}, Adjust: task.Adjustment{Model: "c", By: task.AdjustBy{Model: "task_this"}}}, "model", SourceCall},
		{"revision by another task", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{"model": rev}, Adjust: task.Adjustment{Model: "c", By: task.AdjustBy{Model: "task_other"}}}, "model", SourceAdjust},
		{"revision by adjust", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{"model": rev}, Adjust: task.Adjustment{Model: "c", By: task.AdjustBy{Model: task.AdjustByRequest}}}, "model", SourceAdjust},
		{"revision without by", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{"model": rev}, Adjust: task.Adjustment{Model: "c"}}, "model", SourceNotRecorded},
		{"cleared speed", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{"speed": {Request: task.OriginLaunch, Cleared: true}}}, "speed", SourceSpeedCleared},
		{"target with no request", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{"model": {}}}, "model", SourceNotRecorded},
		{"no origin", false, task.TurnSettings{Origins: map[string]task.TargetOrigin{}}, "model", SourceHarness},
		{"turn from before", false, task.TurnSettings{}, "model", SourceNotRecorded},
	} {
		c.turn.Effective = map[string]string{c.k: "x"}
		facts := f
		if c.later {
			facts = later
		}
		if got := wireTurn(facts, p, c.turn).Sources[optionName(c.k)]; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
