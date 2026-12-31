package oauth

import (
	"runtime"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

func TestApproveIn(t *testing.T) {
	const code = "K7Q-49M"
	const command = "in a terminal on the computer that runs Cuejack, only if you started this sign-in: cuejack remote approve " + code
	for _, c := range []struct {
		mac, phone bool
		want       string
	}{
		{true, true, "Approve it on your iPhone or in the Mac menu bar. Check that this code is the same there."},
		{true, false, "Approve it in the Mac menu bar. Check that this code is the same there."},
		{false, true, "Approve it on your iPhone, if this code is the same there, or " + command},
		{false, false, "Approve it " + command},
	} {
		if got := approveIn(c.mac, c.phone, code); got != c.want {
			t.Errorf("mac %v, phone %v: %q", c.mac, c.phone, got)
		}
	}
	s := &Server{relayHost: "relay.example"}
	if got := s.waiting("A", code, "r", "https://a.example/cb").Text; got != approveIn(runtime.GOOS == "darwin", service.PhoneApp, code) {
		t.Errorf("the page says %q", got)
	}
}
