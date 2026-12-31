package task

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAgentNamePrecedence(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	tk := f.delegate("first", "brief", func(d *Delegate) { d.Title = "Task title" })
	ses := f.session(tk)
	handle := f.executor(tk.ContextID)
	check := func(name, source, auto string) {
		t.Helper()
		a, err := f.s.AgentByHandle(f.ctx, handle)
		if err != nil || a.Name.Name != name || a.Name.Source != source || a.AutoName != auto {
			t.Fatalf("agent = %+v %v", a, err)
		}
	}
	set := func(name, source string) {
		t.Helper()
		if err := f.s.SetAgentName(f.ctx, handle, name, source); err != nil {
			t.Fatal(err)
		}
	}
	set("Preview", NamePreview)
	check("Preview", NamePreview, "")
	auto := "Adapter title"
	f.observe(ses, Observation{Kind: ObsName, AutoName: &auto}) // session-level, before a turn
	check(auto, NameAuto, auto)
	a := f.start(ses)
	check("Task title", NameTask, auto)
	set("Human title", NameUser)
	set("Owner title", NameOwner)
	auto = "New adapter title"
	f.observe(ses, Observation{Kind: ObsName, AutoName: &auto})
	set("Lower automatic title", NameAuto)
	set("Lower preview", NamePreview)
	check("Owner title", NameOwner, auto)
	set("", NameOwner)
	check("Human title", NameUser, auto)
	f.report(ses, a, "succeeded", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	second := f.delegate("second", "\n  Next task line\nDetails", func(d *Delegate) { d.ContextID = tk.ContextID })
	if f.start(ses) == nil {
		t.Fatal("next task did not start")
	}
	check("Human title", NameUser, auto)
	var taskName string
	if err := f.s.db.QueryRow(`SELECT task_name FROM agents WHERE handle=?`, handle).Scan(&taskName); err != nil || taskName != TaskName(second) {
		t.Fatal(taskName, err)
	}
	if err := f.s.Import(f.ctx, ses, 0, 1, []Observation{{Kind: ObsName, AutoName: &auto}}); err != ErrConflict {
		t.Fatalf("stale page = %v", err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rec, err := reopened.AgentByHandle(context.Background(), handle)
	if err != nil || rec.Name.Name != "Human title" || rec.AutoName != auto {
		t.Fatal(rec, err)
	}
}

func TestTaskNameIsOneBoundedLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		task Task
		want string
	}{
		{Task{Title: "Explicit", Brief: "Ignored"}, "Explicit"},
		{Task{Brief: "\n \t\n  Fix\t the parser\nOther line"}, "Fix the parser"},
		{Task{Brief: "\u202e\x1b\n Name"}, "Name"},
	} {
		if got := TaskName(c.task); got != c.want {
			t.Errorf("%+v: %q", c.task, got)
		}
	}
	got := TaskName(Task{Title: strings.Repeat("标题", 80)})
	if utf8.RuneCountInString(got) > 128 || !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Fatal(got)
	}
}
