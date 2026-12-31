package rc_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A phone's message with files, over its channel: parts of one frame each, a lost
// connection in the middle, the rest on another channel from what the Mac has, a
// prompt's answer between two parts, then one input. The input before its files is
// refused as files_missing and records nothing; an exact repeat is the same input.
// A revocation in the middle of another upload ends the channel and its part.
func TestPhoneSendsFiles(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, rigOptions{plugins: plugins})
	fs, err := files.Open(testenv.StateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	r.st.SetFiles(fs)
	r.svc.SetDeviceChannels(r.server)
	p, key := r.device("phone")
	ses, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("0123456789abcdef"), 10_000)
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	const part = 48_000
	push := func(p *peer, at int) federation.FileHeld {
		t.Helper()
		args := fmt.Sprintf(`{"sha256":%q,"size":%d,"offset":%d,"data":%q}`, sha, len(data), at, base64.StdEncoding.EncodeToString(data[at:min(at+part, len(data))]))
		msg, err := relay.Call{ID: 1 << 40, Op: "files.push", Args: []byte(args)}.Encode()
		if err != nil || len(msg) > relay.MaxFragment {
			t.Fatalf("a part is %d bytes, over one frame: %v", len(msg), err)
		}
		var h federation.FileHeld
		if err := json.Unmarshal([]byte(p.expect("push", "files.push", args, 200)), &h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	have := func(p *peer) federation.FileHeld {
		t.Helper()
		var h federation.FilesHeld
		if err := json.Unmarshal([]byte(p.expect("have", "files.have", fmt.Sprintf(`{"files":[{"name":"","sha256":%q,"size":%d}]}`, sha, len(data)), 200)), &h); err != nil || len(h.Files) != 1 {
			t.Fatal(h, err)
		}
		return h.Files[0]
	}
	input := fmt.Sprintf(`{"handle":%q,"text":"","key":"k1","files":[{"name":"log.bin","sha256":%q,"size":%d}]}`, ses.Handle, sha, len(data))

	if h := push(p, 0); h.Offset != part || h.Complete {
		t.Fatal(h)
	}
	var missing struct{ Error, Reason string }
	if err := json.Unmarshal([]byte(p.expect("too early", "agent.input", input, 409)), &missing); err != nil || missing.Reason != federation.ReasonFilesMissing || missing.Error == "" {
		t.Fatal(missing, err)
	}
	p.conn.Close(context.Background(), relay.CloseNormal)

	p = r.connect(key)
	if h := have(p); h.Offset != part || h.Complete {
		t.Fatal("after the cut", h)
	}
	push(p, part)
	// Another call goes between two parts, and gets its answer.
	p.expect("a prompt's answer", "prompt.answer", `{"handle":"`+ses.Handle+`","promptId":"none","choice":{"option":"allow"}}`, 404)
	push(p, 2*part)
	if h := push(p, 3*part); !h.Complete {
		t.Fatal(h)
	}
	if n := r.count(`SELECT count(*) FROM owner_inputs`); n != 0 {
		t.Fatal("an input before its files", n)
	}
	var first, again service.InputView
	if err := json.Unmarshal([]byte(p.expect("input", "agent.input", input, 200)), &first); err != nil || len(first.Files) != 1 || first.Files[0].Name != "log.bin" {
		t.Fatal(first, err)
	}
	if err := json.Unmarshal([]byte(p.expect("repeat", "agent.input", input, 200)), &again); err != nil || again.ID != first.ID || !again.Deduplicated {
		t.Fatal(again, err)
	}
	if in, uses := r.count(`SELECT count(*) FROM owner_inputs`), r.count(`SELECT count(*) FROM file_uses WHERE owner_kind='input'`); in != 1 || uses != 1 {
		t.Fatal("inputs, uses", in, uses)
	}

	for _, bad := range []string{`{"sha256":"` + sha + `","size":1,"offset":0,"data":"!"}`, `{"sha256":"` + sha + `","size":1,"offset":0,"data":"YQ==","path":"/x"}`,
		`{"sha256":"../x","size":1,"offset":0,"data":"YQ=="}`, `{"sha256":"` + sha + `","size":9000000,"offset":0,"data":"YQ=="}`} {
		p.expect("bad "+bad, "files.push", bad, 400)
	}

	data[0] = 'x'
	sum = sha256.Sum256(data)
	sha = hex.EncodeToString(sum[:])
	push(p, 0)
	if _, err := r.svc.RevokeDevice(context.Background(), service.Owner, r.deviceID("phone")); err != nil {
		t.Fatal(err)
	}
	p.closed(relay.CloseRevoked)
	if n, err := fs.Usage(); err != nil || n != int64(len(data)) {
		t.Fatal("the revoked device's part stays", n, err)
	}
}

// Four parts at once are taken in their order: none has to come again.
func TestPhonePartsRunInOrder(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	fs, err := files.Open(testenv.StateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	r.st.SetFiles(fs)
	p, _ := r.device("phone")
	const part, rounds = 1000, 20
	data := bytes.Repeat([]byte("part"), part*rounds)
	sum := sha256.Sum256(data)
	for at := 0; at < len(data); at += 4 * part {
		for n := range 4 {
			from := at + n*part
			p.callID("files.push", fmt.Sprintf(`{"sha256":"%x","size":%d,"offset":%d,"data":%q}`, sum, len(data), from, base64.StdEncoding.EncodeToString(data[from:from+part])))
		}
		var most int64
		for range 4 {
			reply, ok := p.recv(20 * time.Second).(relay.Reply)
			var h federation.FileHeld
			if err := json.Unmarshal(reply.Body, &h); !ok || reply.Status != 200 || err != nil {
				t.Fatal(ok, reply.Status, string(reply.Body), err)
			}
			if h.Complete {
				h.Offset = int64(len(data))
			}
			most = max(most, h.Offset)
		}
		if want := int64(at + 4*part); most != want {
			t.Fatalf("the Mac holds %d after the parts to %d", most, want)
		}
	}
}
