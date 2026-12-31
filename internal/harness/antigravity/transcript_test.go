package antigravity

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

const pingCall = `{"name":"call_mcp_tool","args":{"Arguments":{"note":"n"},"ServerName":"cuejack_cuejack","ToolName":"no_reply_needed"}}`

func brief(items []harness.ConversationItem) (out []string) {
	for _, it := range items {
		s := it.Kind + ":" + it.Text
		if it.Tool != nil {
			s = "tool:" + it.Tool.Name + "=" + it.Tool.Status
		}
		out = append(out, s)
	}
	return out
}

func TestConversationItems(t *testing.T) {
	h, p, ctx := newHome(t), Plugin{}, context.Background()
	digest := "dgt_" + strings.Repeat("c", 32)
	h.transcript(convA,
		userLine(0, "Look at <b>this</b>"),
		callLine(1, "I look.", `{"name":"run_command","args":{"CommandLine":"ls -l"}}`, `{"name":"read_file","args":{"Path":"/x/y.go"}}`),
		resultLine(2, "DONE", "file list"), resultLine(3, "ERROR", "no such file"),
		stepLine(4, "SYSTEM_SDK", "SYSTEM_MESSAGE", "DONE", "", ""),
		messageLine(5, "Cuejack: 1 notice(s).\n(digest "+digest+")"),
		callLine(6, "", pingCall), resultLine(7, "DONE", `{"text":"Noted."}`),
		messageLine(8, "a helper ended"), "not json",
		callLine(9, "", `{"name":"run_command","args":{"CommandLine":"make"}}`, `{"name":"run_command","args":{"CommandLine":"sleep 9"}}`),
		resultLine(10, "RUNNING", "it runs in the background"))
	page, err := p.Tail(ctx, h.target(convA), harness.ConversationQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"user:Look at <b>this</b>", "agent:I look.", "tool:run_command=completed", "tool:read_file=failed",
		"user:Cuejack: 1 notice(s).\n(digest " + digest + ")", "tool:no_reply_needed=completed", "user:a helper ended",
		"tool:run_command=completed", "tool:run_command=in_progress"}
	if got := brief(page.Items); !slices.Equal(got, want) {
		t.Fatalf("items\n%q\nwant\n%q", got, want)
	}
	it := page.Items
	if it[2].Tool.Summary != "ls -l" || it[2].Tool.Step.Kind != harness.StepRun || it[3].Tool.Summary != "/x/y.go" || !it[3].Tool.Error {
		t.Errorf("calls: %+v, %+v", it[2].Tool, it[3].Tool)
	}
	if it[4].Digest != digest || it[0].Digest != "" || it[6].Notice == "" || it[4].Notice != "" {
		t.Errorf("marks: digest %q, notice %q", it[4].Digest, it[6].Notice)
	}
	if c := it[5].Tool; c.Cuejack != "no_reply_needed" || c.Input != `{"note":"n"}` || c.Result != `{"text":"Noted."}` {
		t.Errorf("the Cuejack call: %+v", c)
	}
	// No window tells the state: no turn is claimed.
	if page.Turn != nil || page.Before != "" || page.After == "" {
		t.Errorf("page %+v", page)
	}
	if c, ok, err := p.Item(ctx, h.target(convA), harness.ConversationQuery{}, it[2].ID); err != nil || !ok || c.Output != "file list" || c.Input != `{"CommandLine":"ls -l"}` {
		t.Errorf("opened call: %+v, %v, %v", c, ok, err)
	}
	for _, id := range []string{it[0].ID, "r3.0", "r-1.0", "r99999999.0", "x"} {
		if _, ok, _ := p.Item(ctx, h.target(convA), harness.ConversationQuery{}, id); ok {
			t.Errorf("%s is no tool", id)
		}
	}
	h.window("tok", convA).set(convA, "RUN_STATE_RUNNING")
	if page, _ = p.Tail(ctx, h.target(convA), harness.ConversationQuery{Limit: 50}); page.Turn == nil || !page.Turn.Running || page.Turn.ID != it[6].ID {
		t.Errorf("turn %+v, want %s running", page.Turn, it[6].ID)
	}
}

// Older pages and the newest one together hold every item once, and a call is
// never on another page than its result.
func TestConversationPages(t *testing.T) {
	h, p, ctx := newHome(t), Plugin{}, context.Background()
	for i := range 12 {
		h.transcript(convA, userLine(4*i, fmt.Sprint("u", i)),
			callLine(4*i+1, "", `{"name":"a","args":{}}`, `{"name":"b","args":{}}`), resultLine(4*i+2, "DONE", "1"), resultLine(4*i+3, "DONE", "2"))
	}
	whole, _ := p.Tail(ctx, h.target(convA), harness.ConversationQuery{Limit: 100})
	if len(whole.Items) != 36 {
		t.Fatalf("%d items", len(whole.Items))
	}
	for _, limit := range []int{1, 2, 5} {
		page, err := p.Tail(ctx, h.target(convA), harness.ConversationQuery{Limit: limit})
		got := page.Items
		for n := 0; page.Before != "" && err == nil && n < 100; n++ {
			page, err = p.Before(ctx, h.target(convA), harness.ConversationQuery{Limit: limit, Cursor: page.Before})
			got = append(slices.Clone(page.Items), got...)
		}
		if err != nil || !slices.Equal(brief(got), brief(whole.Items)) {
			t.Errorf("limit %d: %v\n%q", limit, err, brief(got))
		}
	}
	for _, c := range []string{"", "b", "l1.x", "b1.-4"} {
		if _, err := p.Before(ctx, h.target(convA), harness.ConversationQuery{Cursor: c}); err == nil {
			t.Errorf("cursor %q was taken", c)
		}
	}
	if page, err := p.Before(ctx, h.target(convA), harness.ConversationQuery{Limit: 3, Cursor: "b1.5"}); err != nil || !page.Reset {
		t.Errorf("another file's cursor: %+v, %v", page, err)
	}
}

// A line too long to show leaves a note in its place.
func TestALineTooLongLeavesANote(t *testing.T) {
	h, p, ctx := newHome(t), Plugin{}, context.Background()
	h.transcript(convA, userLine(0, "go"))
	start, err := p.Tail(ctx, h.target(convA), harness.ConversationQuery{Limit: 9})
	if err != nil {
		t.Fatal(err)
	}
	h.transcript(convA, "["+strings.Repeat("1,", 700<<10)+"1]", agentLine(2, "done"))
	want := []string{"note:A line of 1.4 MiB is not shown.", "agent:done"}
	if page, err := p.Tail(ctx, h.target(convA), harness.ConversationQuery{Limit: 9}); err != nil || !slices.Equal(brief(page.Items), append([]string{"user:go"}, want...)) {
		t.Errorf("%v, %q", err, brief(page.Items))
	}
	if page, err := p.After(ctx, h.target(convA), harness.ConversationQuery{Limit: 9, Cursor: start.After}); err != nil || !slices.Equal(brief(page.Items), want) {
		t.Errorf("live: %v, %q", err, brief(page.Items))
	}
}

func TestConversationLive(t *testing.T) {
	h, p, ctx := newHome(t), Plugin{}, context.Background()
	h.transcript(convA, userLine(0, "go"), callLine(1, "", `{"name":"a","args":{}}`, `{"name":"b","args":{}}`), resultLine(2, "DONE", "1"))
	page, _ := p.Tail(ctx, h.target(convA), harness.ConversationQuery{Limit: 10})
	call := page.Items[2]
	next := func(limit int) harness.ConversationPage {
		t.Helper()
		got, err := p.After(ctx, h.target(convA), harness.ConversationQuery{Limit: limit, Cursor: page.After})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := next(10); len(got.Items) != 0 || got.After != page.After {
		t.Errorf("nothing new: %+v", got)
	}
	// The result of an older call gives that call again, whole.
	h.transcript(convA, resultLine(3, "DONE", "2"), agentLine(4, "done"))
	got := next(10)
	if want := []string{"tool:a=completed", "tool:b=completed", "agent:done"}; !slices.Equal(brief(got.Items), want) || got.Items[1].ID != call.ID || got.Reset {
		t.Errorf("live %q", brief(got.Items))
	}
	// More than the limit gives a fresh tail.
	if got := next(1); !got.Reset || !slices.Equal(brief(got.Items), []string{"agent:done"}) {
		t.Errorf("over the limit: %+v", got)
	}
	if got, _ := p.Tail(ctx, h.target(convB), harness.ConversationQuery{}); got.Unavailable == "" {
		t.Error("a missing transcript was read")
	}
}

// An idle conversation whose newest turn has no closing words was stopped.
func TestTurnWithoutAnEnd(t *testing.T) {
	h := newHome(t)
	if cutTurn(h.data(), convA) {
		t.Error("a conversation without a transcript")
	}
	for i, c := range []struct {
		line string
		cut  bool
	}{
		{userLine(0, "go"), true},
		{callLine(1, "I look.", `{"name":"a","args":{}}`), true},
		{resultLine(2, "CANCELED", "Step was canceled"), true},
		{callLine(3, "All done."), false},
		{stepLine(4, "MODEL", "PLANNER_RESPONSE", "CANCELED", "Once upon", ""), true},
		{callLine(5, "All done."), false},
		{stepLine(6, "SYSTEM", "ERROR_MESSAGE", "DONE", "x", ""), false},
		{messageLine(7, "a helper ended"), true},
	} {
		h.transcript(convA, c.line)
		if got := cutTurn(h.data(), convA); got != c.cut {
			t.Errorf("line %d: cut %v", i, got)
		}
	}
}
