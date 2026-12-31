package task

import (
	"testing"
)

func TestIdleDetailToolFailure(t *testing.T) {
	t.Parallel()
	cases := []struct {
		v    IdleView
		want string
	}{
		{IdleView{ToolsFailed: 2},
			"The turn ended without a report. Every tool call in this turn failed (2 of 2). The task's activity shows the error. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."},
		{IdleView{ToolsFailed: 1, HarnessError: "h", Background: 1},
			"The turn ended without a report. Harness error: h. Every tool call in this turn failed (1 of 1). The task's activity shows the error. 1 background process still runs. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."},
		{IdleView{}, ""},
	}
	for _, c := range cases {
		if got := IdleDetail(c.v); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.v, got, c.want)
		}
	}
}
