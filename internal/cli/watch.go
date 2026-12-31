package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(
		command{"task", "watch", "Follow a task live: a snapshot, then its timeline as it happens (TASK; --full, --limit, --once)", taskWatch},
		command{"session", "watch", "Follow every task of a context live (CONTEXT; --full, --limit, --once)", sessionWatch},
	)
}

// watchWait is one long-poll; Ctrl-C ends the watch at once.
const watchWait = 20 * time.Second

// watchGiveUp is how long a watch keeps retrying an unreachable daemon: long
// enough to ride out a restart, so a watch left open never retries forever.
var watchGiveUp = time.Minute

func taskWatch(ctx context.Context, e *env, args []string) error {
	return watch(ctx, e, "task watch", "task", args)
}

func sessionWatch(ctx context.Context, e *env, args []string) error {
	return watch(ctx, e, "session watch", "context", args)
}

// watch prints a task's or a context's progress for a human: the current
// snapshot, then deltas as they come; with --full, the transcript. It reads
// only, and exits on Ctrl-C, when a watched task ends, when a watched
// context closes, or when the daemon stays unreachable for watchGiveUp. A
// watcher that falls behind, or reconnects to a restarted daemon, starts
// again from a fresh snapshot.
func watch(ctx context.Context, e *env, name, scope string, args []string) error {
	f := e.flags(name, agentOrOwner)
	id := f.idFlag(scope, scope+" id")
	limit := f.Int("limit", 0, "most new lines per read (default 50, at most 100); more drops the backlog for a fresh snapshot")
	once := f.Bool("once", false, "print the snapshot and exit")
	full := f.Bool("full", false, "show the full transcript: messages, thinking, plans, tool input and output, permissions, reports")
	noColor := f.Bool("no-color", false, "no ANSI styling (it is used only on a terminal, and never with NO_COLOR set)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, scope); err != nil {
		return err
	}
	in := service.WatchRequest{Originator: f.originator, Limit: *limit, Full: *full}
	if scope == "context" {
		in.ContextID = *id
	} else {
		in.TaskID = *id
	}
	client := f.client()
	defer client.Close()
	p := &printer{out: e.stdout, context: in.ContextID != "", full: *full, seen: map[string]service.WatchTask{}}
	tty, _ := terminalOutput(e.stdout)
	p.color = tty && !*noColor && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	defer p.endBody()
	var downSince time.Time
	for {
		page, err := client.Watch(ctx, in)
		if ctx.Err() != nil {
			return nil // Ctrl-C
		}
		_, p.width = terminalOutput(e.stdout)
		var se *service.Error
		switch {
		case errors.As(err, &se) && se.Code != service.Unavailable:
			return err
		case err != nil:
			// Reconnect later and join again from a fresh snapshot.
			if downSince.IsZero() {
				p.endBody()
				fmt.Fprintf(e.stdout, "-- daemon unreachable; retrying for up to %s\n", watchGiveUp)
				downSince = time.Now()
			} else if time.Since(downSince) >= watchGiveUp {
				return fmt.Errorf("the daemon has been unreachable for %s; watch ends (%s, then watch again)", watchGiveUp, local.StartHint(e.dir, !f.owner))
			}
			in.Cursor, in.Wait = "", 0
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
			continue
		}
		downSince = time.Time{}
		if f.json {
			if err := json.NewEncoder(e.stdout).Encode(page); err != nil {
				return err
			}
			for _, t := range append(page.Tasks, snapshotTasks(page)...) {
				p.seen[t.TaskID] = t
			}
		} else {
			p.page(page)
		}
		ended := (in.TaskID != "" && terminal(p.seen[in.TaskID].State)) || page.Closed
		if *once || (ended && !page.More) {
			return nil
		}
		in.Cursor, in.Wait = page.Cursor, watchWait
	}
}

func snapshotTasks(page service.WatchPage) []service.WatchTask {
	if page.Snapshot == nil {
		return nil
	}
	return page.Snapshot.Tasks
}

func terminal(state string) bool {
	switch state {
	case "completed", "failed", "canceled", "rejected":
		return true
	}
	return false
}

// printer renders watch pages as plain lines. Everything from the daemon is
// made one terminal-safe line first: summaries and timeline text come from
// the executor.
type printer struct {
	out     io.Writer
	context bool
	seen    map[string]service.WatchTask
	// full renders entries (transcript.go), styled when color is set and
	// wrapped to width (0: no wrapping).
	full  bool
	color bool
	width int
	body  body // an open entry body
	// closed: the context's closing was printed.
	closed bool
	// tools is what each tool call last showed, for folding.
	tools map[toolKey]toolShown
	// msg is a streamed message's line, open for its next part.
	msg msgLine
	// sent is the delivery state last printed for each send.
	sent map[string]string
}

// msgLine is a streamed message's printed line, left open so that the
// message's next part continues it. It keeps its display state explicitly
// and never reads it back from the printed text: the line's key (task and
// kind), its label, the joined preview with its cut, the bytes of the line
// written, and done once the cut line ended with its ellipsis.
type msgLine struct {
	open    bool
	key     string
	label   string
	preview host.Preview
	written int
	done    bool
}

// write prints what the line now shows beyond what was written. While the
// line stays open it holds back the last bytes that the ellipsis would need,
// so a later cut still ends within host.LineLimit; end (or a cut) writes the
// line in full. What is written is always a prefix of the line's final
// form: a joined preview only extends the line.
func (m *msgLine) write(out io.Writer, end bool) {
	if m.done {
		return
	}
	line, cut := m.preview.Line(m.label)
	if !cut && !end {
		line = host.Clip(line, host.LineLimit-len("…"))
	}
	if len(line) > m.written {
		io.WriteString(out, line[m.written:])
		m.written = len(line)
	}
	m.done = cut
}

type toolKey struct{ task, id string }

// toolShown is a tool call's status as last reported and the state last
// printed for it.
type toolShown struct{ status, state string }

func (p *printer) page(page service.WatchPage) {
	// A streamed message's body stays open across pages; its last word is
	// shown now.
	defer p.body.flushWord()
	if page.Reset {
		p.endBody()
		fmt.Fprintf(p.out, "-- %d lines dropped (more than one read holds); fresh snapshot\n", page.Dropped)
	}
	if s := page.Snapshot; s != nil {
		p.tools = nil
		p.sent = nil
		for _, t := range s.Tasks {
			p.status(t)
			p.sends(t)
		}
		p.lines(s.Lines)
		p.endBody()
		fmt.Fprintln(p.out, "-- watching; Ctrl-C to stop")
	}
	p.lines(page.Lines)
	for _, t := range page.Tasks {
		if !sameStatus(p.seen[t.TaskID], t) {
			p.status(t)
		}
		p.seen[t.TaskID] = t
		p.sends(t)
	}
	if page.Closed && !p.closed {
		p.closed = true
		p.endBody()
		fmt.Fprintln(p.out, "-- context closed")
	}
}

func (p *printer) status(t service.WatchTask) {
	p.endBody()
	p.seen[t.TaskID] = t
	state := t.State
	if t.Reason != "" {
		state += "/" + t.Reason
	}
	if t.CancelRequested {
		state += " (cancel requested)"
	}
	if t.Turn != "" {
		state += " (" + t.Turn + ")"
	}
	line := fmt.Sprintf("== %s %s, generation %d", t.TaskID, state, t.Generation)
	if t.Outcome != "" {
		line += ": " + t.Outcome + ": " + t.Summary
	}
	if t.HostUnreachable != "" {
		line += "; host unreachable: " + t.HostUnreachable
	}
	fmt.Fprintln(p.out, host.OneLine(line, 400))
}

// sameStatus reports whether two statuses of a task print the same line:
// its sends are printed apart (sends).
func sameStatus(a, b service.WatchTask) bool {
	a.Sends, b.Sends, a.SendCount, b.SendCount = nil, nil, 0, 0
	return reflect.DeepEqual(a, b)
}

// sends prints each send of a task the first time it is seen, and then
// each change of its delivery state.
func (p *printer) sends(t service.WatchTask) {
	for _, v := range t.Sends {
		last, seen := p.sent[v.MessageID]
		if seen && last == v.State {
			continue
		}
		if p.sent == nil {
			p.sent = map[string]string{}
		}
		p.sent[v.MessageID] = v.State
		p.endBody()
		prefix := "   " + clock(v.At) + " "
		if p.context {
			prefix += shortID(t.TaskID) + " "
		}
		line := "send " + v.MessageID + ": " + v.State
		if !seen {
			line = fmt.Sprintf("send to %s (%s, %s): %s", sendTarget(v), v.AttemptID, v.State, v.Text)
		}
		fmt.Fprintln(p.out, prefix+host.OneLine(line, 400))
	}
}

// sendTarget names a send's target: the originator, or a sibling's handle.
func sendTarget(v service.Send) string {
	if v.Sibling {
		return "sibling " + v.To
	}
	return "originator " + v.To
}

// lines prints one read's lines; without --full each tool call shows once
// per state.
func (p *printer) lines(lines []service.WatchLine) {
	for i, l := range lines {
		if !p.full && l.Tool != nil {
			var next *service.WatchLine
			if i+1 < len(lines) {
				next = &lines[i+1]
			}
			var ok bool
			if l.Text, ok = p.tool(l, next); !ok {
				continue
			}
		}
		p.line(l)
	}
}

// tool folds a tool call's lines into one per state: an update without a
// status keeps the call's last one, and a line is printed only when its
// state (title and status) differs from the last printed for the call. A
// line followed at once by another of the same call is folded into it, and
// a pending call without input (an adapter announces a call before its
// input is complete) is not printed: its next update shows it. The line is
// composed from the call's title and status, cutting the title so the status
// always shows within the line limit; a line without a title (an old
// entry) keeps the host's text.
func (p *printer) tool(l service.WatchLine, next *service.WatchLine) (string, bool) {
	k := toolKey{l.TaskID, l.Tool.ID}
	shown := p.tools[k]
	if l.Tool.Status != "" {
		shown.status = l.Tool.Status
	}
	text, state := l.Text, l.Tool.Title
	if l.Tool.Title != "" {
		text = toolLine(l.Tool.Title, shown.status)
	} else {
		base := l.Text
		if l.Tool.Status != "" {
			base = strings.TrimSuffix(base, " ("+l.Tool.Status+")")
		} else if shown.status != "" {
			text = host.OneLine(text+" ("+shown.status+")", host.LineLimit)
		}
		state = base
	}
	state += "\x00" + shown.status
	show := state != shown.state && !(l.Tool.NoInput && shown.status == "pending") &&
		(next == nil || next.Tool == nil || toolKey{next.TaskID, next.Tool.ID} != k)
	if show {
		shown.state = state
	}
	if p.tools == nil {
		p.tools = map[toolKey]toolShown{}
	}
	p.tools[k] = shown
	return text, show
}

// toolLine is "tool: TITLE (STATUS)" within host.LineLimit: the title is cut,
// never the status.
func toolLine(title, status string) string {
	const label = "tool: "
	suffix := ""
	if status != "" {
		suffix = " (" + host.OneLine(status, 40) + ")"
	}
	return label + host.OneLine(title, host.LineLimit-len(label)-len(suffix)) + suffix
}

func (p *printer) line(l service.WatchLine) {
	if p.full && l.Entry != nil {
		p.entry(l)
		return
	}
	part := l.Part
	if part != nil && !p.full && part.Cont && p.msg.open && p.msg.key == l.TaskID+"/"+part.Kind {
		p.msg.preview = p.msg.preview.Join(host.NewPreview(part.Text, part.Cut))
		p.msg.write(p.out, false)
		return
	}
	p.endBody()
	prefix := "   " + clock(l.At) + " "
	if p.context {
		prefix += shortID(l.TaskID) + " "
	}
	if part == nil || p.full {
		fmt.Fprintln(p.out, prefix+host.OneLine(l.Text, 400))
		return
	}
	// The line stays open: the message's next part continues it. The
	// printer draws it from the part's preview (made safe again), not from
	// the service's text.
	fmt.Fprint(p.out, prefix)
	p.msg = msgLine{open: true, key: l.TaskID + "/" + part.Kind, label: host.OneLine(part.Kind, 40),
		preview: host.NewPreview(part.Text, part.Cut)}
	p.msg.write(p.out, false)
}

func clock(at string) string {
	if ts, err := time.Parse(time.RFC3339Nano, at); err == nil {
		return ts.Local().Format("15:04:05")
	}
	return "--:--:--"
}

// shortID keeps the prefix and 8 characters of an id.
func shortID(id string) string {
	if prefix, rest, ok := strings.Cut(id, "_"); ok && len(rest) > 8 {
		return prefix + "_" + rest[:8]
	}
	return id
}
