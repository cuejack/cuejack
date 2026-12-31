package acptest

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The peer reads at once, so a frame already waiting when Serve starts is
// handled while Serve still publishes the peer. Under -race this shows any
// unsynchronised read of the peer.
func TestServeAnswersAFrameWaitingAtStart(t *testing.T) {
	for i := 0; i < 20; i++ {
		in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n")
		r, w := io.Pipe()
		a := Serve(in, w, t.TempDir(), func(int) {})
		line, err := bufio.NewReader(r).ReadString('\n')
		if err != nil || !strings.Contains(line, `"id":1`) || !strings.Contains(line, "cuejack-fake-agent") {
			t.Fatalf("answer = %q %v", line, err)
		}
		<-a.Done()
		w.Close()
	}
}

// Only a set_title whose params decode in full, with a session id and a
// title, reaches titles.log; the others are answered with an error.
func TestSetTitleLogsOnlyValidParams(t *testing.T) {
	t.Setenv("FAKE_ACP_TITLE", "1")
	state := t.TempDir()
	frames := []string{
		`{"title":"valid","title":7,"sessionId":"s"}`,
		`{"sessionId":"s"}`,
		`null`,
		`{"sessionId":7,"title":"t"}`,
		`{"sessionId":"s","title":"named"}`,
	}
	var in strings.Builder
	for i, p := range frames {
		in.WriteString(`{"jsonrpc":"2.0","id":` + strconv.Itoa(i+1) + `,"method":"session/set_title","params":` + p + "}\n")
	}
	r, w := io.Pipe()
	a := Serve(strings.NewReader(in.String()), w, state, func(int) {})
	rd := bufio.NewReader(r)
	errs := 0
	for range frames {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(line, `"error"`) {
			errs++
		}
	}
	<-a.Done()
	w.Close()
	b, _ := os.ReadFile(filepath.Join(state, "titles.log"))
	if got := strings.TrimSpace(string(b)); got != "s named prompts=0" || errs != len(frames)-1 {
		t.Fatalf("titles.log %q, %d errors", got, errs)
	}
}
