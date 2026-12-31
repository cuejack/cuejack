package testenv_test

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/testenv"
)

// echo is a loopback server that sends back what it gets, and never ends a
// connection by itself.
func echo(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

// tunnel asks the proxy for a tunnel, with "first bytes" in the same write
// as the CONNECT, and reads them back through it.
func tunnel(t *testing.T, proxy string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(testenv.Scale(10 * time.Second)))
	if _, err := io.WriteString(c, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\nfirst bytes"); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	res, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT = %+v %v", res, err)
	}
	got := make([]byte, len("first bytes"))
	if n, err := io.ReadFull(r, got); err != nil || string(got) != "first bytes" {
		t.Fatalf("the tunnel carried %q: %v", got[:n], err)
	}
	return c, r
}

// The tunnel carries every byte the client sends, also those that the
// proxy's server read together with the CONNECT, as it usually does with
// bytes sent in one write. It does not test when the proxy answers.
func TestConnectProxyKeepsTheFirstBytes(t *testing.T) {
	asked := make(chan string, 1)
	proxy := testenv.ConnectProxy(t, echo(t), func(host string) { asked <- host })
	c, _ := tunnel(t, proxy.Listener.Addr().String())
	defer c.Close()
	if host := testenv.Await(t, "the proxy's seen", 10*time.Second, asked); host != "example.com:443" {
		t.Fatalf("asked for %q", host)
	}
}

// A tunnel that both peers leave open and idle ends with the proxy's test.
func TestConnectProxyEndsItsTunnels(t *testing.T) {
	upstream := echo(t)
	var c net.Conn
	var r *bufio.Reader
	if !t.Run("proxy", func(t *testing.T) {
		c, r = tunnel(t, testenv.ConnectProxy(t, upstream, nil).Listener.Addr().String())
	}) {
		return
	}
	defer c.Close()
	if _, err := r.ReadByte(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the tunnel outlived its proxy: %v", err)
	}
}
