package local

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestHTTPErrorLinesAreBounded(t *testing.T) {
	t.Parallel()
	var log strings.Builder
	for _, s := range []*http.Server{federationServer(context.Background(), http.NotFoundHandler(), &log),
		remoteServer(context.Background(), http.NotFoundHandler(), &log)} {
		s.ErrorLog.Printf("http: TLS handshake error from 100.64.0.1:60001: %s\xff\nsecond line", strings.Repeat("é\x1b", 300))
	}
	lines := strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines: %q", len(lines), log.String())
	}
	for _, line := range lines {
		body, cut := strings.CutSuffix(line, " (cut)")
		if !cut || len(body) > maxErrorLine || !utf8.ValidString(line) || strings.ContainsFunc(line, unicode.IsControl) ||
			!strings.Contains(line, "TLS handshake error from 100.64.0.1:60001") {
			t.Fatalf("line %q", line)
		}
	}
	log.Reset()
	federationServer(context.Background(), http.NotFoundHandler(), &log).ErrorLog.Printf("http2: short")
	if log.String() != "cuejack federation: http2: short\n" {
		t.Fatalf("%q", log.String())
	}
}
