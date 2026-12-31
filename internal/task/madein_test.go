package task

import (
	"context"
	"errors"
	"regexp"
	"testing"
)

func codexAgent(thread string) AgentRegistration {
	return AgentRegistration{Harness: "codex", NativeKey: thread}
}

func TestMadeInMovesTheSurfaceOnce(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	a, err := s.RegisterAgent(ctx, codexAgent("thr-1"))
	if err != nil || a.Surface != "cli" || a.MadeIn != "" || !regexp.MustCompile(`^codex-cli-[0-9a-f]{6}$`).MatchString(a.Handle) {
		t.Fatal(a, err)
	}
	if ok, err := s.SetMadeIn(ctx, a.Handle, "desktop", "Codex Desktop"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	again, err := s.RegisterAgent(ctx, codexAgent("thr-1"))
	if err != nil || again.Handle != a.Handle || again.Surface != "desktop" || again.MadeIn != "Codex Desktop" {
		t.Fatal(again, err)
	}
	enumerated := codexAgent("thr-1")
	enumerated.Enumerated = true
	if e, err := s.RegisterAgent(ctx, enumerated); err != nil || e.Handle != a.Handle {
		t.Fatal(e, err)
	}
	if ok, err := s.SetMadeIn(ctx, a.Handle, "cli", "codex-tui"); err != nil || ok {
		t.Fatal("a second record changed the entry", ok, err)
	}
	for _, bad := range [][2]string{{"Desktop", "x"}, {"cli", ""}, {"cli", "a\nb"}, {"cli", string(make([]byte, MaxMadeIn+1))}} {
		if _, err := s.SetMadeIn(ctx, a.Handle, bad[0], bad[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// A session that reports its surface keeps the exact identity.
	c, err := s.RegisterAgent(ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "thr-1"})
	if err != nil || c.Handle == a.Handle {
		t.Fatal("an explicit surface found the entry of another surface", c, err)
	}
}

// Another entry of the same harness and native key holds the surface.
func TestMadeInKeepsTheIdentityUnique(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	cli, err := s.RegisterAgent(ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "thr-2"})
	if err != nil {
		t.Fatal(err)
	}
	desk, err := s.RegisterAgent(ctx, AgentRegistration{Harness: "codex", Surface: "desktop", NativeKey: "thr-2"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetMadeIn(ctx, cli.Handle, "desktop", "Codex Desktop"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if got, err := s.AgentByHandle(ctx, cli.Handle); err != nil || got.Surface != "cli" || got.MadeIn != "" || desk.Handle == cli.Handle {
		t.Fatal(got, err)
	}
}
