package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

type otherCreds struct{ Plugin }

func (otherCreds) Name() string            { return "other" }
func (otherCreds) CredentialEnv() []string { return []string{"OTHER_TOKEN"} }

// The spawned process records only whether each name is set.
func TestOwnAppServersGetTheLaunchEnv(t *testing.T) {
	plugins, err := harness.NewRegistry(Plugin{}, otherCreds{})
	if err != nil {
		t.Fatal(err)
	}
	bin, record := t.TempDir(), filepath.Join(t.TempDir(), "env.jsonl")
	script := `#!/usr/bin/env python3
import json, os, sys
with open(os.environ['ENV_RECORD'], 'a') as f:
 f.write(json.dumps({'foreign': 'OTHER_TOKEN' in os.environ, 'own': 'OPENAI_API_KEY' in os.environ}) + '\n')
for line in sys.stdin:
 r = json.loads(line)
 if 'id' not in r:
  continue
 if r['method'] == 'initialize':
  print(json.dumps({'id': r['id'], 'result': {}}), flush=True)
 else:
  print(json.dumps({'id': r['id'], 'error': {'code': -32601, 'message': 'synthetic'}}), flush=True)
`
	codexBin := filepath.Join(bin, "codex")
	if err := os.WriteFile(codexBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ENV_RECORD", record)
	t.Setenv("OTHER_TOKEN", "synthetic-other")
	t.Setenv("OPENAI_API_KEY", "synthetic-own")

	p := newPrivate(func() (string, error) { return codexBin, nil }, func() []string { return plugins.Environ(Name, os.Environ()) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	home := t.TempDir()
	c, err := p.lease(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	s := p.homes[home]
	c.Close()
	p.expire(s, s.gen)
	CheckApps(ctx, integration.Env{ForeignCredentials: plugins.ForeignCredentials(Name)}.Environ(), t.TempDir(), []AppTool{{"join", "j"}, {"leave", "l"}, {"delegate", "d"}})

	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d app-servers started, want 2", len(lines))
	}
	for i, line := range lines {
		var got struct{ Foreign, Own bool }
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatal(err)
		}
		if got.Foreign || !got.Own {
			t.Errorf("app-server %d: foreign set %v, own set %v", i, got.Foreign, got.Own)
		}
	}
}
