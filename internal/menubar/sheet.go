package menubar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Sheet is one question to the owner inside the popover. Its words come from
// what the program read for it, never from the page.
type Sheet struct {
	// ID is given when it is asked, for one answer.
	ID string `json:"id"`
	// Title is the question, Text its consequence, Act the button's word.
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
	Act   string `json:"act"`
	// Danger: yes loses something for good. Lasting: yes also counts for
	// later requests. Neither has the brand button.
	Danger  bool `json:"danger,omitempty"`
	Lasting bool `json:"lasting,omitempty"`
	// Facts are what the owner must read, never cut. Record is all that they
	// come from, folded; Open: it has more than they show.
	Facts  []Fact `json:"facts,omitempty"`
	Record string `json:"record,omitempty"`
	Open   bool   `json:"open,omitempty"`
}

// Fact is one named value of a sheet's details, under the heading Group. Form
// says that the value is not a text: "JSON", or "empty" for a text of nothing.
type Fact struct {
	Group string `json:"group,omitempty"`
	Name  string `json:"name"`
	Value string `json:"value"`
	Form  string `json:"form,omitempty"`
}

// The bounds of a sheet's title, sentence and button: names in them are the
// agents' words, and must not push the details or the buttons out of the
// popover. The details have no bound here (wholeRecord refuses instead).
const (
	sheetName  = 80
	sheetTitle = 200
	sheetText  = 480
	sheetAct   = 32
	maxWhole   = 65536
)

// ask is the one way to a question: it makes control and format characters
// visible and bounds the short texts.
func ask(ui UI, s Sheet) bool {
	s.Title = short(ReviewText(s.Title), sheetTitle)
	s.Text = short(ReviewText(s.Text), sheetText)
	s.Act = short(ReviewText(s.Act), sheetAct)
	s.Record = ReviewText(s.Record)
	facts := make([]Fact, 0, len(s.Facts))
	for _, f := range s.Facts {
		if f.Value != "" || f.Form != "" {
			f.Name, f.Value = ReviewText(f.Name), ReviewText(f.Value)
			facts = append(facts, f)
		}
	}
	s.Facts = facts
	return ui.Ask(s)
}

// short is s in at most n characters, the cut shown.
func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// quoted is a name inside a title or a sentence: quoted, on one line.
func quoted(s string) string {
	return "“" + short(strings.Join(strings.Fields(s), " "), sheetName) + "”"
}

// dated says when something came, to the minute: names repeat.
func dated(verb, at string) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return ""
	}
	return "It was " + verb + " on " + t.Local().Format("Jan 2, 2006 at 15:04") + ". "
}

// wholeRecord is v as indented JSON, with <, > and & as they are; one that is
// too large is refused, never cut, with the command that shows it.
func wholeRecord(v any, command string) (string, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		return "", err
	}
	if b.Len() > maxWhole {
		return "", errors.New("this is too large for the menu bar; use " + command)
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

func installSheet(plan string) Sheet {
	return Sheet{Title: "Install the background service?", Act: "Install", Text: "Cuejack then starts when you log in.", Facts: []Fact{{Name: "What it does", Value: plan}}}
}

func linkSheet(who, message, link string) Sheet {
	return Sheet{Title: "Open this link?", Act: "Open link", Text: "Cuejack opens it and answers yes to the question.",
		Facts: []Fact{{Name: "Link", Value: link}, {Name: "Question", Value: message}, {Name: "Asked by", Value: who}}}
}

func stopSheet(title string, members int) Sheet {
	if members > 0 {
		return Sheet{Title: "Stop all " + ownerview.Plural(members, "member") + " of " + quoted(title) + "?", Text: "Cuejack asks each member to stop. Work already done stays.", Act: "Stop swarm", Danger: true}
	}
	return Sheet{Title: "Stop " + quoted(title) + "?", Text: "Cuejack asks the executor to stop. Work already done stays.", Act: "Stop task", Danger: true}
}

func acceptSheet(title string, members int) Sheet {
	return Sheet{Title: "Accept the report of " + quoted(title) + "?", Text: "This closes its " + ownerview.Plural(members, "member context") + ".", Act: "Accept"}
}

func resolveSheet(title, evidence string, stopped bool, record string) Sheet {
	confirm := "No"
	if stopped {
		confirm = "Yes"
	}
	return Sheet{Title: "Did the work of " + quoted(title) + " stop?", Act: "Resolve",
		Text:  "Cuejack records your evidence and asks the host to confirm. It does not run the work again.",
		Facts: []Fact{{Name: "Your evidence", Value: evidence}, {Name: "You confirm it stopped", Value: confirm}}, Record: record}
}

func relayKeySheet(r service.RelayKeyRequest) Sheet {
	return Sheet{Title: "Is this key from " + quoted(r.Name) + "?", Act: "Confirm key",
		Text:  "Confirm only if this is your device and it shows the same fingerprint. The key then reaches this Mac through the relay until you revoke the device.",
		Facts: []Fact{{Name: "Fingerprint", Value: r.Fingerprint}, {Name: "Device", Value: r.Name + " (" + r.DeviceID + ")"}, {Name: "Asked", Value: r.CreatedAt}}}
}

// revokeSheet asks before a paired device or a connected agent loses its
// access. again says how it comes back, id which one it is among equal names.
func revokeSheet(name, came, again, id string) Sheet {
	s := Sheet{Title: "Revoke " + quoted(name) + "?", Text: came + "Its next request is refused. To use it again, " + again + ".", Act: "Revoke", Danger: true}
	if id != "" {
		s.Facts = []Fact{{Name: "Its id", Value: id}}
	}
	return s
}

// idAmong is the end of an id when one more of the names reads the same as
// its own, else "".
func idAmong(names []string, name, id string) string {
	n := 0
	for _, v := range names {
		if quoted(v) == quoted(name) {
			n++
		}
	}
	if n < 2 {
		return ""
	}
	return "…" + id[max(0, len(id)-8):]
}

func connectionSheet(n service.Connection, allMacs bool, risky string) Sheet {
	where := "This Mac only"
	if allMacs {
		where = "All my Macs"
	}
	return Sheet{Title: "Let " + quoted(n.Client) + " use Cuejack?", Act: "Approve",
		Text:  "Approve only if you started this and the browser shows the same code.",
		Facts: []Fact{{Name: "Code", Value: n.Code}, {Name: "Answer to", Value: n.ClientHost}, {Name: "Through", Value: where}, {Name: "Risky steps", Value: riskyLevels[risky]}}}
}

func openSheet() Sheet {
	return Sheet{Title: "Let agents outside this Mac ask to connect?", Act: "Open",
		Text: "You approve each one by its code. The relay can read the traffic. It opens when the daemon restarts."}
}

func activitySheet(days int) Sheet {
	return Sheet{Title: "Delete activity " + ownerview.Plural(days, "day") + " after its work closes?", Act: "Delete activity", Danger: true,
		Text: "What is older goes now and does not come back. Tasks, reports and messages stay."}
}

// removeSheet: the removal takes what is there at its moment, not only what
// was counted for the question.
func removeSheet(name, branch string, k *worktree.Kept) Sheet {
	s := Sheet{Title: "Remove the worktree " + quoted(name) + "?", Act: "Remove worktree", Danger: true, Text: "This deletes all uncommitted files"}
	if k != nil && k.Files > 0 {
		s.Text += fmt.Sprintf(", %d now", k.Files)
	}
	if k != nil && k.StrayCommits > 0 {
		s.Text += ", and " + strayCommits(k)
	}
	s.Text += "."
	if branch != "" {
		s.Text += " The branch " + short(branch, sheetName) + " stays unless the base has it."
	}
	return s
}

func joinSheet(v table.View, person string, now time.Time) Sheet {
	var names []string
	for _, p := range v.Players {
		names = append(names, p.Name)
	}
	left, _ := ownerview.TimeLeft(v.ExpiresAt, now)
	return Sheet{Title: "Join " + quoted(v.Name) + "?", Act: "Join table",
		Text: fmt.Sprintf("The table sees your name, and the names and status of the agents you seat. Check the host key with %s if you are not sure.", quoted(v.Host.Name)),
		Facts: []Fact{{Name: "Host", Value: v.Host.Name}, {Name: "Host key", Value: groupFingerprint(v.Host.Fingerprint)}, {Name: "There", Value: strings.Join(names, ", ")},
			{Name: "Breaks up in", Value: left}, {Name: "You join as", Value: person}}}
}

func closeTableSheet(v table.View) Sheet {
	who := "Nobody else is there."
	if n := len(v.Players); n == 1 {
		who = "1 other person leaves."
	} else if n > 1 {
		who = fmt.Sprintf("%d other people leave.", n)
	}
	return Sheet{Title: "Close " + quoted(v.Name) + " for everyone?", Text: who + " Its seats and messages are deleted on every Mac.", Act: "Close table", Danger: true}
}

func leaveTableSheet(v table.View) Sheet {
	return Sheet{Title: "Leave " + quoted(v.Name) + "?", Act: "Leave table", Danger: true,
		Text: "Your seats and its messages on this Mac are deleted. To come back you need a new invitation."}
}

// executorOf names the executor of a task in a question, from the last status
// read; display only.
func (c *Controller) executorOf(taskID string) string {
	for _, r := range c.Model.Presentation.Repositories {
		for _, w := range r.Workspaces {
			lists := [][]ownerview.TaskRow{w.SwarmRows}
			if w.Card != nil {
				lists = append(lists, w.Card.Rows)
			}
			for _, rows := range lists {
				for _, row := range rows {
					if row.TaskID == taskID && row.Nickname != "" {
						return short(row.Nickname, sheetName)
					}
				}
			}
		}
	}
	return "the executor"
}
