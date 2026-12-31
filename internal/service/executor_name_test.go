package service

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

func TestTaskViewsCarryTheExecutorNickname(t *testing.T) {
	t.Parallel()
	const handle = "worker-a1b2c3"
	nick := task.Nickname(handle)
	if got := wireTask(task.Task{ID: "task_1", Profile: "worker", Executor: handle}, Agent); got.Executor != nick || got.Profile != "worker" {
		t.Fatalf("task view %+v, want executor %q", got, nick)
	}
	if got := wireTask(task.Task{ID: "task_1", Assignee: "codex-peer"}, Agent); got.Executor != "" {
		t.Fatalf("a peer task has no executor: %+v", got)
	}
	if got := wireNotice(task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "task_1", Executor: handle, Profile: "worker"}, false); got.Executor != nick || got.Profile != "worker" {
		t.Fatalf("notice %+v, want executor %q", got, nick)
	}
	if got := wireNotice(task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "task_1", Machine: "b", Profile: "worker"}, false); got.Executor != "" || got.Profile != "" {
		t.Fatalf("a notice without an executor names none: %+v", got)
	}
	// The machine wire: the detail and its snapshot, as an answer carries them.
	d := TaskDetail{Task: wireTask(task.Task{ID: "task_1", Profile: "worker", Executor: handle}, Agent), Attempts: []Attempt{}, Messages: []Message{}}
	out, err := fitTask(federation.Task{TaskID: "task_1"}, d)
	if err != nil || bytes.Contains(out.Detail, []byte(nick)) || bytes.Contains(out.Detail, []byte(`"executor"`)) {
		t.Fatalf("the answer to another machine carries the nickname: %v %s", err, out.Detail)
	}
	if raw, _ := json.Marshal(snapshot(d)); bytes.Contains(raw, []byte(`"executor"`)) {
		t.Fatalf("the snapshot carries the nickname: %s", raw)
	}
	// A reference whose stored detail has one (no build sends it) shows none.
	raw, _ := json.Marshal(d)
	if got := remoteDetail(task.RemoteTask{Detail: raw}, "b", nil); got.Executor != "" || got.Machine != "b" || got.ID != "task_1" {
		t.Fatalf("a task on another machine shows an executor: %+v", got.Task)
	}
}
