package service

import "testing"

func TestQuestionShownState(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ state, action, want string }{
		{"pending", "", "pending"},
		{"pending", "accept", QuestionDelivering},
		{"pending", "decline", QuestionDelivering},
		{"answered", "accept", "answered"},
		{"withdrawn", "", "withdrawn"},
	} {
		if got := (Question{State: c.state, Action: c.action}).Shown(); got != c.want {
			t.Errorf("%s/%s: %s, want %s", c.state, c.action, got, c.want)
		}
	}
}
