package connector

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The keeper of a room and a synthetic device against the Cloudflare relay
// (relay/) run by `wrangler dev` on loopback in temporary state. `make
// relay-test` sets CUEJACK_RELAY_WORKER_DIR to relay/ after `npm ci`;
// without it the test skips, so `make test` needs no Node.
func TestCloudflareWorker(t *testing.T) {
	dir := os.Getenv("CUEJACK_RELAY_WORKER_DIR")
	if dir == "" {
		t.Skip("CUEJACK_RELAY_WORKER_DIR is not set (make relay-test sets it)")
	}
	r := &rig{t: t}
	r.keep(startWrangler(t, dir))

	a := r.open()
	send(t, a, call(1, "status"))
	if resp, err := recv(t, a); err != nil || resp.ID != 1 || resp.Status != 200 || string(resp.Body) != `"status"` {
		t.Fatalf("answer %+v, %v", resp, err)
	}
	// A large answer crosses the relay in full-size frames.
	send(t, a, call(2, "large"))
	if resp, err := recv(t, a); err != nil || resp.Status != 200 || len(resp.Body) != relay.MaxMessage/2 {
		t.Fatalf("large answer %d %d, %v", resp.Status, len(resp.Body), err)
	}
	b := r.open()

	// A third channel is busy; a device that leaves frees its slot (the
	// relay's end frame).
	third := newDevice(t)
	r.h.allow(third)
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	tr, err := dialPlayer(dctx, r.room)
	if err != nil {
		t.Fatal(err)
	}
	var rej *relay.RejectError
	if _, err := relay.Dial(dctx, tr, relay.ClientConfig{Key: third, MacKey: r.key.Public()}); !errors.As(err, &rej) || rej.Code != relay.RejectBusy {
		t.Fatalf("third channel: %v", err)
	}
	tr.Close()
	b.Close(context.Background(), relay.CloseNormal)
	c, err := r.dial(third)
	if err != nil {
		t.Fatalf("after a slot is free: %v", err)
	}
	send(t, c, call(1, "x"))
	if resp, err := recv(t, c); err != nil || resp.Status != 200 {
		t.Fatalf("third answer %+v, %v", resp, err)
	}
	c.Close(context.Background(), relay.CloseNormal)
	if _, err := r.dial(newDevice(t)); !errors.As(err, &rej) || rej.Code != relay.RejectUnknownKey {
		t.Fatalf("unknown key: %v", err)
	}

	// A second host socket replaces the keeper's and ends its channels;
	// the keeper dials again and replaces it in turn.
	ws, err := dialHost(dctx, r.url, r.key)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := recvEnd(t, a); err == nil {
		t.Fatal("the channel survived the socket")
	}
	if _, _, err := ws.Read(dctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("the other host socket: %v", err)
	}
	d := r.open()
	send(t, d, call(1, "again"))
	if resp, err := recv(t, d); err != nil || resp.Status != 200 {
		t.Fatalf("after redial %+v, %v", resp, err)
	}
}

// startWrangler runs `wrangler dev` of the relay in dir on a free
// loopback port, with HOME and the persistence directory in temporary state, and returns its ws:// base URL once it answers.
func startWrangler(t *testing.T, dir string) string {
	t.Helper()
	// wrangler builds the worker from these.
	testenv.ChildInputs(t, filepath.Join(dir, "src"), filepath.Join(dir, "wrangler.jsonc"), filepath.Join(dir, "package-lock.json"))
	tmp := t.TempDir()
	port, inspector := freePort(t), freePort(t)
	cmd := exec.Command(filepath.Join(dir, "node_modules", ".bin", "wrangler"), "dev",
		"--ip", "127.0.0.1", "--port", port, "--inspector-ip", "127.0.0.1", "--inspector-port", inspector,
		"--persist-to", filepath.Join(tmp, "state"),
		"--show-interactive-dev-session=false", "--log-level", "warn")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "XDG_CONFIG_HOME=" + filepath.Join(tmp, "config"),
		"WRANGLER_SEND_METRICS=false", "NO_UPDATE_NOTIFIER=1", "CI=1", "TMPDIR=" + tmp}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-exited
		}
		if t.Failed() {
			t.Logf("wrangler dev:\n%s", out.String())
		}
	})
	addr := "127.0.0.1:" + port
	deadline := time.Now().Add(60 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/unknown")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("wrangler dev answered %d to an unknown path", resp.StatusCode)
			}
			return "ws://" + addr
		}
		select {
		case <-exited:
			t.Fatalf("wrangler dev exited:\n%s", out.String())
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("wrangler dev did not answer: %v\n%s", err, out.String())
		}
	}
}

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return strings.TrimPrefix(l.Addr().String(), "127.0.0.1:")
}

// rawUpgrade sends a WebSocket upgrade over plain TCP and returns the
// connection and the relay's answer, so that a test can act as a peer
// that a WebSocket library would not be: one that never answers Close,
// or never reads.
func rawUpgrade(t *testing.T, base, path, auth string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(base, "ws://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(15 * time.Second))
	req := "GET " + path + " HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n" +
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"
	if auth != "" {
		req += "Authorization: " + auth + "\r\n"
	}
	if _, err := io.WriteString(c, req+"\r\n"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, r, resp
}

// readRawFrame reads one unmasked server frame: its opcode and payload.
func readRawFrame(t *testing.T, r *bufio.Reader) (byte, []byte) {
	t.Helper()
	h := make([]byte, 2)
	if _, err := io.ReadFull(r, h); err != nil {
		t.Fatal(err)
	}
	size := uint64(h[1] & 127)
	switch size {
	case 126:
		b := make([]byte, 2)
		io.ReadFull(r, b)
		size = uint64(binary.BigEndian.Uint16(b))
	case 127:
		b := make([]byte, 8)
		io.ReadFull(r, b)
		size = binary.BigEndian.Uint64(b)
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r, b); err != nil {
		t.Fatal(err)
	}
	return h[0] & 15, b
}

// Player sockets of one room that never answer the relay's Close.
func TestCloudflareWorkerClosingCap(t *testing.T) {
	dir := os.Getenv("CUEJACK_RELAY_WORKER_DIR")
	if dir == "" {
		t.Skip("CUEJACK_RELAY_WORKER_DIR is not set (make relay-test sets it)")
	}
	key, base := newMacKey(t), startWrangler(t, dir)
	secret := RoomSecret(key, label)
	path := "/v1/table/" + RoomID(secret)
	if _, _, resp := rawUpgrade(t, base, path+"/host", "Bearer "+secret); resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("host upgrade: %d", resp.StatusCode)
	}
	for i := range devrelay.RoomMaxPlayers + 4 {
		c, r, resp := rawUpgrade(t, base, path, "")
		if i >= devrelay.RoomMaxPlayers {
			if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
				t.Fatalf("device %d: %d, Retry-After %q", i, resp.StatusCode, resp.Header.Get("Retry-After"))
			}
			continue
		}
		if resp.StatusCode != http.StatusSwitchingProtocols {
			t.Fatalf("device %d: %d", i, resp.StatusCode)
		}
		// A masked text frame "bad": the relay closes with 1003.
		c.Write([]byte{0x81, 0x83, 0, 0, 0, 0, 'b', 'a', 'd'})
		if op, _ := readRawFrame(t, r); op != 8 {
			t.Fatalf("device %d: opcode %d, want Close", i, op)
		}
		// The peer never answers; its socket stays open.
		c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		var ne net.Error
		if _, err := r.ReadByte(); !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("device %d: %v, want an open socket", i, err)
		}
	}
}

// A player sends a hello and 150 full-size data frames and is closed (a
// text frame) before the Mac reads anything.
func TestCloudflareWorkerSlowReader(t *testing.T) {
	dir := os.Getenv("CUEJACK_RELAY_WORKER_DIR")
	if dir == "" {
		t.Skip("CUEJACK_RELAY_WORKER_DIR is not set (make relay-test sets it)")
	}
	key, base := newMacKey(t), startWrangler(t, dir)
	secret := RoomSecret(key, label)
	path := "/v1/table/" + RoomID(secret)
	_, mac, resp := rawUpgrade(t, base, path+"/host", "Bearer "+secret)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("host upgrade: %d", resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d, _, err := websocket.Dial(ctx, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.CloseNow()
	f := make([]byte, relay.MaxFrame)
	f[0], f[1], f[2] = relay.Version, relay.KindClientHello, 1
	if err := d.Write(ctx, websocket.MessageBinary, f); err != nil {
		t.Fatal(err)
	}
	f[1] = relay.KindData
	for i := range 150 {
		if err := d.Write(ctx, websocket.MessageBinary, f); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	d.Write(ctx, websocket.MessageText, []byte("bad"))
	if _, _, err := d.Read(ctx); websocket.CloseStatus(err) != websocket.StatusUnsupportedData {
		t.Fatalf("device close before the Mac reads: %v", err)
	}
	frames := 0
	for {
		_, b := readRawFrame(t, mac)
		if len(b) > 1 && b[1] == relay.KindEnd {
			break
		}
		frames++
	}
	if frames != 151 {
		t.Fatalf("the Mac read %d frames, want 151", frames)
	}
}
