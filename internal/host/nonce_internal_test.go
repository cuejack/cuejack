package host

import (
	"strings"
	"testing"
)

func TestNonceScanStreams(t *testing.T) {
	needle := nonceLine("n_0123456789abcdef")
	scan := func(chunks ...string) *nonceScan {
		s := &nonceScan{needle: needle}
		for _, c := range chunks {
			s.write(c)
			if len(s.tail) > len(needle)-1 {
				t.Fatalf("kept %d bytes, bound %d", len(s.tail), len(needle)-1)
			}
		}
		return s
	}
	text := "earlier prompt\n" + needle + "\nlater text"
	at := strings.Index(text, needle)
	for name, chunks := range map[string][]string{
		"one chunk":    {text},
		"two chunks":   {text[:at+5], text[at+5:]},
		"three chunks": {text[:at+3], text[at+3 : at+9], text[at+9:]},
		"byte by byte": strings.Split(text, ""),
	} {
		if !scan(chunks...).found {
			t.Errorf("%s: nonce not found", name)
		}
	}
	for name, chunks := range map[string][]string{
		"no match":      {"earlier prompt\n", nonceLine("n_other"), "\nlater"},
		"prefix only":   {"x" + needle[:len(needle)-1]},
		"split, broken": {needle[:7], "#", needle[7:]},
	} {
		if scan(chunks...).found {
			t.Errorf("%s: found", name)
		}
	}
	// A long replay: 8 MiB of user text in 64 KiB chunks, the nonce last.
	s := &nonceScan{needle: needle}
	chunk := strings.Repeat("a", 64<<10)
	for range 128 {
		s.write(chunk)
		if len(s.tail) != len(needle)-1 || s.found {
			t.Fatalf("kept %d bytes after a long chunk, found %v", len(s.tail), s.found)
		}
	}
	s.write(needle[:4])
	s.write(needle[4:])
	if !s.found || s.tail != "" {
		t.Fatalf("long replay: found %v, kept %d", s.found, len(s.tail))
	}
	s.reset()
	if s.found || s.tail != "" {
		t.Fatal("reset keeps state")
	}
}
