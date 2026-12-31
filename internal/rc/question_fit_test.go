package rc

import (
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
)

// The controls never make a question unreadable that fits without them.
func TestQuestionReplyFits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		request, label     int
		controls, answered bool
	}{{100, 100, true, true}, {700 << 10, 400 << 10, false, true}, {100, 1 << 20, false, true}} {
		q := fitQuestion(service.Question{ID: "q", Message: strings.Repeat("m", c.request), Controls: []acp.Control{{Kind: "text", Label: strings.Repeat("l", c.label)}},
			Answered: []acp.Answered{{Text: "x"}}})
		if n := len(encodeBody(q)); n > relay.MaxMessage-replyHeader || (q.Controls != nil) != c.controls || (q.Answered != nil) != c.answered {
			t.Errorf("%+v: %d bytes, controls %v", c, n, q.Controls != nil)
		}
	}
	long := []acp.Answered{{Text: strings.Repeat("x", 600<<10)}}
	if q := fitQuestion(service.Question{Message: strings.Repeat("m", 600<<10), Answered: long}); q.Answered != nil || q.Message == "" {
		t.Error("the recorded words made the question unreadable")
	}
}
