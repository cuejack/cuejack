// Command cuejack-devrelay runs the local relay service of package
// devrelay on a loopback address, for development. It is not shipped or
// installed.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/cuejack/cuejack/internal/relay/devrelay"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "loopback IP:PORT to listen on")
	flag.Parse()
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		fail("-addr must be a loopback IP:PORT")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		fail(err.Error())
	}
	fmt.Printf("cuejack-devrelay: ws://%s\n", l.Addr())
	srv := &http.Server{Handler: &devrelay.Server{}, ReadHeaderTimeout: 5 * time.Second}
	fail(srv.Serve(l).Error())
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "cuejack-devrelay:", msg)
	os.Exit(2)
}
