package cli

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/push"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// p8 writes a generated P-256 key as a .p8 file and returns its path and
// a piece of its body. No real key is in a test.
func p8(t *testing.T) (path, body string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "AuthKey_TEST.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, base64.StdEncoding.EncodeToString(der)[:32]
}

func TestAdminPushKey(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path, body := p8(t)

	// Every refusal comes before a write.
	for _, args := range [][]string{
		{"--key-id", "ABC123DEFG", "--team-id", "TEAM456XYZ"},
		{"--file", path, "--team-id", "TEAM456XYZ"},
		{"--file", path, "--key-id", "ABC123DEFG"},
		{"--file", path, "--key-id", "short", "--team-id", "TEAM456XYZ"},
		{"--file", filepath.Join(dir, "missing.p8"), "--key-id", "ABC123DEFG", "--team-id", "TEAM456XYZ"},
		{"--file", dir, "--key-id", "ABC123DEFG", "--team-id", "TEAM456XYZ"},
	} {
		out, stderr, err := run(dir, append([]string{"admin", "push-key"}, args...)...)
		if err == nil || strings.Contains(out+stderr+err.Error(), body) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	notKey := filepath.Join(t.TempDir(), "notes.p8")
	if err := os.WriteFile(notKey, []byte("PRIVATE-NOTES not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, stderr, err := run(dir, "admin", "push-key", "--file", notKey, "--key-id", "ABC123DEFG", "--team-id", "TEAM456XYZ"); err == nil ||
		strings.Contains(out+stderr+err.Error(), "PRIVATE-NOTES") {
		t.Fatalf("a file that is no key: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, push.KeyDir, "apns.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused import wrote a key file: %v", err)
	}

	// Without a daemon the import stands.
	out, stderr, err := run(dir, "admin", "push-key", "--file", path, "--key-id", "ABC123DEFG", "--team-id", "TEAM456XYZ")
	if err != nil || !strings.Contains(out, "APNs key ABC123DEFG imported (team TEAM456XYZ, topic "+push.DefaultTopic+").") ||
		!strings.Contains(out, "No daemon answered. It reads the key when it starts.") || !strings.Contains(out, "Delete "+path+" now") {
		t.Fatalf("import without a daemon: %v\n%s\n%s", err, out, stderr)
	}
	if strings.Contains(out+stderr, body) || strings.Contains(out+stderr, "PRIVATE KEY") {
		t.Fatalf("the command printed the key:\n%s", out)
	}
	if info, err := os.Stat(filepath.Join(dir, push.KeyDir, "apns.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the key file: %v %v", info, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the command removed the owner's file: %v", err)
	}

	// A running daemon read it at its start; a second import is read at once.
	freshPath(t, filepath.Join(dir, "tasks.db"))
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return local.ServeWithOptions(ctx, dir, ready, local.Options{})
	})
	defer stop()
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	health := func() service.PushHealth {
		t.Helper()
		r, err := c.Runtime(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return r.Push
	}
	testenv.Eventually(t, "the daemon reads the key at its start", 10*time.Second, func() bool { return health().State == service.PushReady })
	if h := health(); h.KeyID != "ABC123DEFG" || h.Devices != 0 {
		t.Fatalf("health = %+v", h)
	}
	other, _ := p8(t)
	out, _, err = run(dir, "admin", "push-key", "--file", other, "--key-id", "ZZZ999ZZZ9", "--team-id", "TEAM456XYZ", "--topic", "dev.example.app", "--json")
	var got pushKeyResult
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.KeyID != "ZZZ999ZZZ9" || got.TeamID != "TEAM456XYZ" || got.Topic != "dev.example.app" ||
		got.Daemon == nil || *got.Daemon != (service.PushReload{Loaded: true, KeyID: "ZZZ999ZZZ9", State: service.PushReady}) {
		t.Fatalf("a second import: %v\n%s", err, out)
	}
	// The text says "uses it now" for this acknowledgment.
	third, _ := p8(t)
	if out, _, err = run(dir, "admin", "push-key", "--file", third, "--key-id", "YYY888YYY8", "--team-id", "TEAM456XYZ"); err != nil ||
		!strings.Contains(out, "APNs key YYY888YYY8 imported") || !strings.Contains(out, "The daemon uses it now.") {
		t.Fatalf("a third import: %v\n%s", err, out)
	}
	if h := health(); h.State != service.PushReady || h.KeyID != "YYY888YYY8" {
		t.Fatalf("health after the second import = %+v", h)
	}
	// The agent socket does not reload the key.
	agent := local.NewClient(dir, service.Agent)
	defer agent.Close()
	if _, err := agent.ReloadPush(context.Background()); err == nil {
		t.Fatal("the agent socket reloaded the key")
	}
}

func TestPushReloadLine(t *testing.T) {
	t.Parallel()
	const uses = "The daemon uses it now."
	for name, c := range map[string]struct {
		r    *service.PushReload
		want string
	}{
		"no daemon":            {nil, "No daemon answered. It reads the key when it starts."},
		"loaded and ready":     {&service.PushReload{Loaded: true, KeyID: "ABC123DEFG", State: service.PushReady}, uses},
		"not read, old key":    {&service.PushReload{Loaded: false, KeyID: "OLD000OLD0", State: service.PushReady}, "The daemon has not read the key yet"},
		"not read, same id":    {&service.PushReload{Loaded: false, KeyID: "ABC123DEFG", State: service.PushReady}, "The daemon has not read the key yet"},
		"loaded, another key":  {&service.PushReload{Loaded: true, KeyID: "OLD000OLD0", State: service.PushReady}, `its push state is "ready"`},
		"loaded, not readable": {&service.PushReload{Loaded: true, State: service.PushKeyUnreadable}, `its push state is "key unreadable"`},
		"no worker":            {&service.PushReload{State: service.PushOff}, "The daemon runs no push worker."},
	} {
		got := pushReloadLine("ABC123DEFG", c.r)
		if !strings.Contains(got, c.want) || (c.want != uses && strings.Contains(got, uses)) {
			t.Fatalf("%s: %q", name, got)
		}
	}
}

// A FIFO without a writer would hold a blocking open for ever.
func TestPushKeySourceMustBeARegularFile(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "key.p8")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no FIFO here:", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readKeyFile(fifo)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "is not a key file") {
			t.Fatalf("a FIFO: %v", err)
		}
	case <-time.After(testenv.Scale(20 * time.Second)):
		// Let the reader go, so the test process can end.
		if w, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			w.Close()
		}
		t.Fatal("the read of a FIFO without a writer did not return")
	}
	if _, err := readKeyFile(filepath.Dir(fifo)); err == nil {
		t.Fatal("a directory was read as a key file")
	}
}

func TestServiceStatusPushLine(t *testing.T) {
	t.Parallel()
	for want, h := range map[string]service.PushHealth{
		"push: no key": {State: service.PushNoKey},
		"push: ready (key ABC123DEFG), 2 devices, last sent 2026-11-12T09:00:00.000000000Z": {State: service.PushReady, KeyID: "ABC123DEFG", Devices: 2,
			LastSentAt: "2026-11-12T09:00:00.000000000Z"},
		"push: key refused by Apple (InvalidProviderToken), 1 devices; last error 2026-11-12T09:00:00.000000000Z: Apple answered 403 InvalidProviderToken": {
			State: service.PushKeyRefused, KeyID: "ABC123DEFG", Reason: "InvalidProviderToken", Devices: 1,
			LastError: "Apple answered 403 InvalidProviderToken", LastErrorAt: "2026-11-12T09:00:00.000000000Z"},
		"push: key not usable (the file fails its checks), 0 devices": {State: service.PushKeyUnreadable, Reason: "the file fails its checks"},
	} {
		if got := pushLine(h); got != want {
			t.Fatalf("line %q, want %q", got, want)
		}
	}
	if got := pushLine(service.PushHealth{State: service.PushOff}); got != "" {
		t.Fatalf("a daemon without a worker: %q", got)
	}
	var b strings.Builder
	printRuntime(&b, service.RuntimeHealth{Push: service.PushHealth{State: service.PushNoKey}})
	if !strings.Contains(b.String(), "\npush: no key\n") {
		t.Fatalf("runtime:\n%s", b.String())
	}
}
