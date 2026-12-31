package codex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExcludeEnv(t *testing.T) {
	names := []string{"ALPHA_TOKEN", "BETA_KEY"}
	cases := []struct {
		name, in, want string
		added          []string
	}{
		{"empty", "", "[shell_environment_policy]\nexclude = [\"ALPHA_TOKEN\", \"BETA_KEY\"]\n", names},
		{"no table", "model = \"x\"\n", "model = \"x\"\n\n[shell_environment_policy]\nexclude = [\"ALPHA_TOKEN\", \"BETA_KEY\"]\n", names},
		{"table", "[shell_environment_policy]\ninherit = \"all\"\n[other]\n",
			"[shell_environment_policy]\nexclude = [\"ALPHA_TOKEN\", \"BETA_KEY\"]\ninherit = \"all\"\n[other]\n", names},
		{"dotted", "shell_environment_policy.inherit = \"all\"\n",
			"shell_environment_policy.exclude = [\"ALPHA_TOKEN\", \"BETA_KEY\"]\nshell_environment_policy.inherit = \"all\"\n", names},
		{"merge", "[shell_environment_policy]\nexclude = [\"FOO\"] # mine\n",
			"[shell_environment_policy]\nexclude = [\"FOO\", \"ALPHA_TOKEN\", \"BETA_KEY\"] # mine\n", names},
		{"empty array", "[shell_environment_policy]\nexclude = []\n",
			"[shell_environment_policy]\nexclude = [\"ALPHA_TOKEN\", \"BETA_KEY\"]\n", names},
		{"multi-line", "[shell_environment_policy]\nexclude = [\n  'FOO', # mine\n]\n",
			"[shell_environment_policy]\nexclude = [\n  'FOO', \"ALPHA_TOKEN\", \"BETA_KEY\", # mine\n]\n", names},
		{"pattern covers", "[shell_environment_policy]\nexclude = [\"*token*\"]\n",
			"[shell_environment_policy]\nexclude = [\"*token*\", \"BETA_KEY\"]\n", []string{"BETA_KEY"}},
		{"current", "[shell_environment_policy]\nexclude = [\"alpha_token\", \"BETA_?EY\"]\n",
			"[shell_environment_policy]\nexclude = [\"alpha_token\", \"BETA_?EY\"]\n", nil},
	}
	for _, c := range cases {
		got, added, err := excludeEnv(c.in, names)
		if err != nil || got != c.want || !slices.Equal(added, c.added) {
			t.Errorf("%s: %q %v %v\nwant %q %v", c.name, got, added, err, c.want, c.added)
		}
		if _, err := scanTOML(got); err != nil {
			t.Errorf("%s: result does not scan: %v", c.name, err)
		}
	}
	for _, in := range []string{
		"[shell_environment_policy.filters]\nFOO = \"exclude\"\n",
		"[shell_environment_policy]\nfilters = { FOO = \"exclude\" }\n",
		"shell_environment_policy = { inherit = \"all\" }\n",
		"[shell_environment_policy]\nexclude = \"FOO\"\n",
		"[shell_environment_policy]\nexclude = [1]\n",
		"[shell_environment_policy]\nexclude = [\"\"\"FOO\"\"\"]\n",
		"[shell_environment_policy]\n[shell_environment_policy]\n",
		"[[shell_environment_policy]]\n",
	} {
		if got, _, err := excludeEnv(in, names); err == nil {
			t.Errorf("%q accepted: %q", in, got)
		}
	}
	if _, _, err := excludeEnv("", []string{"bad name"}); err == nil {
		t.Error("a bad name was accepted")
	}
}

func TestWildMatch(t *testing.T) {
	for _, c := range []struct {
		p, n string
		want bool
	}{
		{"*TOKEN*", "CLAUDE_CODE_OAUTH_TOKEN", true}, {"*KEY", "OPENAI_API_KEY", true},
		{"KEY", "OPENAI_API_KEY", false}, {"A?C", "ABC", true}, {"A?C", "AC", false},
		{"*", "", true}, {"A*B*C", "AXXBYYC", true}, {"A*B*C", "AXXBYY", false},
	} {
		if got := wildMatch(c.p, c.n); got != c.want {
			t.Errorf("%q %q = %v", c.p, c.n, got)
		}
	}
}

func TestInstallExcludesEnv(t *testing.T) {
	home := t.TempDir()
	e := Entry{Command: "/bin/cuejack", StateDir: "/state", CodexHome: home, ExcludeEnv: []string{"ALPHA_TOKEN"}}
	if missing, err := MissingExcludes(home, e.ExcludeEnv); err != nil || !slices.Equal(missing, e.ExcludeEnv) {
		t.Fatalf("before: %v %v", missing, err)
	}
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	if missing, err := MissingExcludes(home, e.ExcludeEnv); err != nil || len(missing) != 0 {
		t.Fatalf("after: %v %v", missing, err)
	}
	if changed, err := Install(e); err != nil || changed {
		t.Fatalf("again: %v %v", changed, err)
	}
	if _, err := Uninstall(home); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil || !strings.Contains(string(b), "exclude = [\"ALPHA_TOKEN\"]") || strings.Contains(string(b), "mcp_servers") {
		t.Fatalf("after removal: %q %v", b, err)
	}
}

func TestSetOverrides(t *testing.T) {
	names := []string{"ALPHA_TOKEN", "BETA_KEY"}
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"[shell_environment_policy]\nexclude = [\"ALPHA_TOKEN\"]\n", nil},
		{"[shell_environment_policy.set]\nALPHA_TOKEN = \"synthetic\"\nOTHER = \"x\"\n", []string{"ALPHA_TOKEN"}},
		{"[shell_environment_policy]\nset.BETA_KEY = \"synthetic\"\n", []string{"BETA_KEY"}},
		{"shell_environment_policy.set.\"ALPHA_TOKEN\" = \"synthetic\"\n", []string{"ALPHA_TOKEN"}},
		{"[shell_environment_policy]\nset = { BETA_KEY = \"synthetic\", 'ALPHA_TOKEN' = \"s\" }\n", names},
		{"[shell_environment_policy]\nset = {}\n", nil},
		{"[profiles.x]\nset = { ALPHA_TOKEN = \"s\" }\n", nil},
	} {
		got, err := setOverrides(c.in, names)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%q: %v %v, want %v", c.in, got, err, c.want)
		}
	}
	if _, err := setOverrides("[shell_environment_policy]\nset = \"x\"\n", names); err == nil {
		t.Error("a set that is not a table passed")
	}
}
