package claude

import (
	"encoding/json"
	"regexp"
)

// Claude Code's own notifications in a conversation: a user row it submitted
// itself, known by the row's origin kind, never by its text. The one exception
// is its interrupt marker (interruptedOf), which has no other record.

var summaryTag = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)

// noticeOf is the short line of a user row that Claude Code submitted
// itself: a task-notification row (a background task or agent ended)
// gives its <summary>, a peer row (another session's message, a
// subagent's hand-back) "Message from <name>". Any other origin, the
// user's words included, gives "".
func noticeOf(raw json.RawMessage, text string) string {
	var o origin
	if json.Unmarshal(raw, &o) != nil {
		return ""
	}
	switch o.Kind {
	case "task-notification":
		if m := summaryTag.FindStringSubmatch(text); m != nil && m[1] != "" {
			return m[1]
		}
		return "Task notification"
	case "peer":
		if o.Name != "" {
			return "Message from " + o.Name
		}
		return "Message from another session"
	}
	return ""
}

// isPeer says a row's origin is another session's message: Claude Code
// keeps it as an isMeta row, which is shown only as a notice.
func isPeer(raw json.RawMessage) bool {
	var o origin
	return json.Unmarshal(raw, &o) == nil && o.Kind == "peer"
}

// interruptMarkers are the user rows Claude Code writes when the user
// stops a turn (Esc), with no origin: the whole content of the row.
var interruptMarkers = map[string]bool{
	"[Request interrupted by user]":              true,
	"[Request interrupted by user for tool use]": true,
}

// interruptedOf is the text of a user row that is only Claude Code's interrupt
// marker: a row with no origin whose content is exactly one marker, a string or
// one text block. Any other row, a marker with other text or content included,
// gives "".
func interruptedOf(raw json.RawMessage, content json.RawMessage) string {
	if len(raw) > 0 && string(raw) != "null" {
		return ""
	}
	var text string
	if json.Unmarshal(content, &text) != nil {
		var blocks []contentBlock
		if json.Unmarshal(content, &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
			return ""
		}
		text = blocks[0].Text
	}
	if !interruptMarkers[text] {
		return ""
	}
	return text
}
