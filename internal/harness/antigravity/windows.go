package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
	"github.com/cuejack/cuejack/internal/procrun"
)

// Each agy process serves its window on 127.0.0.1 and writes how to reach it,
// with a token, to daemon/cli_<port>.json. The window that has a conversation
// holds presence/<conversation id>.lock open; old lock files stay, so only the
// holder counts. A server takes a message for any conversation, also one that
// another window has: Cuejack asks only the holder. Port and token are read
// again for each use and never stored, printed or logged.

// Bounds of one read of the windows.
const (
	maxWindows  = 64
	maxRead     = 1 << 20
	filesWait   = 3 * time.Second
	callWait    = 3 * time.Second
	sendWait    = 10 * time.Second
	presenceDir = "presence"
)

// window is one running agy process.
type window struct {
	pid     int
	port    int
	token   string
	version string
	cwd     string
	// held are the conversations whose lock the process holds.
	held []string
}

// openFiles are a process's working directory and the files it has open.
type openFiles struct {
	cwd   string
	paths []string
}

// errRemoved: the agy home does not have Cuejack's plugin, so its
// conversations are not Cuejack's to list or to wake.
var errRemoved = errors.New("Cuejack's plugin is not installed in this agy home; cuejack integrate antigravity installs it.")

// errPartial: some of agy's windows could not be read, those with it could.
var errPartial = errors.New("some windows of agy could not be read")

// readWindows lists the running agy processes of the data directory data and
// what each holds. An error means that the list is not complete; with
// errPartial what it has is right.
func readWindows(ctx context.Context, data string) ([]window, error) {
	if _, err := os.Stat(pluginDir(filepath.Dir(data))); errors.Is(err, os.ErrNotExist) {
		return nil, errRemoved
	}
	files, err := filepath.Glob(filepath.Join(data, "daemon", "*.json"))
	if err != nil {
		return nil, err
	}
	var partial error
	if len(files) > maxWindows {
		files, partial = files[:maxWindows], errPartial
	}
	var out []window
	var pids []int
	for _, f := range files {
		raw, err := readRecord(f)
		if errors.Is(err, os.ErrNotExist) {
			continue // the window closed meanwhile
		}
		var d struct {
			Pid   int    `json:"pid"`
			Port  int    `json:"httpPort"`
			Token string `json:"csrfToken"`
			Ver   string `json:"lsVersion"`
		}
		if err != nil || json.Unmarshal(raw, &d) != nil || d.Pid <= 1 || d.Port <= 0 || d.Port > 65535 || d.Token == "" {
			partial = errPartial
			continue
		}
		if errors.Is(syscall.Kill(d.Pid, 0), syscall.ESRCH) {
			continue // a window that was killed leaves its file
		}
		out, pids = append(out, window{pid: d.Pid, port: d.Port, token: d.Token, version: d.Ver}), append(pids, d.Pid)
	}
	if len(out) == 0 {
		return nil, partial
	}
	// The system names open files by their real paths.
	root, err := filepath.EvalSymlinks(data)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, filesWait)
	defer cancel()
	open, err := processFiles(ctx, pids)
	if err != nil {
		return nil, fmt.Errorf("the open files of agy could not be read: %w", err)
	}
	for i := range out {
		o := open[out[i].pid]
		out[i].cwd = o.cwd
		for _, p := range o.paths {
			if id, ok := strings.CutSuffix(filepath.Base(p), ".lock"); ok && harness.IsUUID(id) && filepath.Dir(p) == filepath.Join(root, presenceDir) {
				out[i].held = append(out[i].held, id)
			}
		}
	}
	return out, partial
}

// readRecord reads a window's small file.
func readRecord(path string) ([]byte, error) {
	f, err := jsonl.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxRead))
}

// errClosed: no agy window has the conversation, on proof.
var errClosed = errors.New("No agy window has this conversation open. Task results for it wait until the user opens it again.")

// errHolder: a window has the conversation, or may have it, and Cuejack cannot
// tell which one.
var errHolder = errors.New("Cuejack cannot tell which agy window has this conversation.")

// holderOf is the window that holds the conversation: errClosed when its lock
// is free, errHolder when nothing proves either. why is readWindows' error: with
// a partial list only a found holder is known.
func holderOf(list []window, why error, data, id string) (window, error) {
	removed := errors.Is(why, errRemoved)
	var found []window
	for _, w := range list {
		for _, h := range w.held {
			if h == id {
				found = append(found, w)
				break
			}
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) == 0 && (why == nil || removed) && lockFree(filepath.Join(data, presenceDir, id+".lock")):
		return window{}, errClosed
	case removed:
		return window{}, errRemoved
	}
	return window{}, errHolder
}

// findHolder reads the windows now and gives the one that has the conversation.
func findHolder(ctx context.Context, data, id string) (window, error) {
	if !harness.IsUUID(id) {
		return window{}, errors.New("This is not the id of an agy conversation.")
	}
	list, err := readWindows(ctx, data)
	return holderOf(list, err, data, id)
}

// conversation is what agy's ConversationService says of one: the shipped
// "conversations" skill documents the call.
type conversation struct {
	ID          string `json:"id"`
	Annotations struct {
		Title string `json:"title"`
	} `json:"annotations"`
	State struct {
		Summary    string    `json:"summary"`
		RunState   string    `json:"runState"`
		UpdateTime time.Time `json:"updateTime"`
	} `json:"state"`
}

func (c conversation) idle() bool { return c.State.RunState == "RUN_STATE_IDLE" }

// loopback never goes through a proxy that the environment names, and follows no
// redirect: the token is for this window alone.
var loopback = &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: callWait,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// misfit says that this agy version does not answer in the form Cuejack knows.
func (w window) misfit(what string) error {
	v := w.version
	if v == "" {
		v = "of an unknown version"
	}
	return fmt.Errorf("This agy (%s) %s. Cuejack cannot see its state or wake it: messages come with its next turn.", v, what)
}

// read asks the window's server for the conversation. A state that Cuejack does
// not know is an error, never idle.
func (w window) read(ctx context.Context, id string) (conversation, error) {
	body, _ := json.Marshal(map[string]string{"conversationId": id})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://127.0.0.1:"+strconv.Itoa(w.port)+"/product.v1.ConversationService/GetConversation", bytes.NewReader(body))
	if err != nil {
		return conversation{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-antigravity-csrf-token", w.token)
	resp, err := loopback.Do(req)
	if err != nil {
		return conversation{}, w.misfit("does not answer")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRead))
	var c conversation
	if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &c) != nil || c.ID != id {
		return conversation{}, w.misfit("gave an answer that Cuejack does not know (HTTP " + strconv.Itoa(resp.StatusCode) + ")")
	}
	switch c.State.RunState {
	case "RUN_STATE_IDLE", "RUN_STATE_RUNNING", "RUN_STATE_CANCELLING":
		return c, nil
	}
	return conversation{}, w.misfit("gave a state that Cuejack does not know")
}

// send gives the conversation a message with agy's own command, which starts a
// turn when it is idle. agy answers "sent" also for a conversation it does not
// have, so only the transcript is a receipt. An error that does not wrap
// harness.ErrRejected leaves the outcome unknown.
func (w window) send(ctx context.Context, environ []string, id, text string) error {
	bin, err := lookAgy()
	if err != nil {
		return fmt.Errorf("%w: agy is not on Cuejack's PATH", harness.ErrRejected)
	}
	ctx, cancel := context.WithTimeout(ctx, sendWait)
	defer cancel()
	var out capped
	cmd := command(ctx, append(environ[:len(environ):len(environ)],
		"ANTIGRAVITY_LS_ADDRESS=127.0.0.1:"+strconv.Itoa(w.port), "ANTIGRAVITY_CSRF_TOKEN="+w.token),
		bin, "agentapi", "send-message", id, text)
	cmd.Stdout = &out
	if err := procrun.RunGroup(ctx, cmd); err != nil {
		return errors.New("agy agentapi send-message did not confirm the message")
	}
	var a struct {
		Response struct {
			SendMessage struct {
				RecipientID string `json:"recipientId"`
			} `json:"sendMessage"`
		} `json:"response"`
	}
	if json.Unmarshal(out.buf.Bytes(), &a) != nil || a.Response.SendMessage.RecipientID != id {
		return errors.New("agy agentapi send-message gave an answer that Cuejack does not know")
	}
	return nil
}
