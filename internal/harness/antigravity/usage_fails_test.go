package antigravity

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestUsageFailsClosed(t *testing.T) {
	turn := `{"conversation_id":"c-synthetic","status":"SUCCESS","num_turns":1,"command":"usage"}`
	diag := strings.Repeat("echo 'note: synthetic'; ", 8)
	for name, c := range map[string]struct{ usage, credits string }{
		"command is a string":    {"echo '" + turn + "'", ""},
		"ninth line":             {diag + "echo '" + turn + "'", ""},
		"text":                   {"echo 'Sure! Here is your usage.'", ""},
		"exit 1, text on stdout": {"echo 'Sure! Here is your usage.'; exit 1", ""},
		"status FAILED":          {`echo '{"status":"FAILED","command":{"name":"usage","data":{"groups":[]}}}'`, ""},
		"diagnostic, then quota": {"echo 'note: synthetic'; cat " + fixture(t, "usage.json"), ""},
		"two documents":          {"cat " + fixture(t, "usage.json") + "; cat " + fixture(t, "usage.json"), ""},
	} {
		credits := c.credits
		if credits == "" {
			credits = "cat " + fixture(t, "credits.json")
		}
		stubAgy(t, "case \"$2\" in /usage) "+c.usage+";; *) "+credits+";; esac")
		_, err := stubbed.ReadUsage(context.Background(), "")
		if err == nil || !strings.Contains(err.Error(), "not an answer Cuejack reads") || strings.Contains(err.Error(), "Sure") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUsageCappedOutputFails(t *testing.T) {
	big := "head -c 70000 /dev/zero | tr '\\0' ' ' >&2"
	stubAgy(t, "case \"$2\" in /usage) cat "+fixture(t, "usage.json")+"; "+big+"; exit 2;; *) cat "+fixture(t, "credits.json")+";; esac")
	if _, err := stubbed.ReadUsage(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "no account quota") {
		t.Fatalf("exit 2 with a long stderr: %v", err)
	}
	stubAgy(t, "case \"$2\" in /usage) cat "+fixture(t, "usage.json")+"; "+big+"; exit 0;; *) cat "+fixture(t, "credits.json")+";; esac")
	if _, err := stubbed.ReadUsage(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("exit 0 with a long stderr: %v", err)
	}
}

func TestUsageVersionRefusalIsFixed(t *testing.T) {
	args := stubAgyVersion(t, "echo 'agy version 1.1.10-SyntheticPrivateMarker'", answers(t, "usage.json", "credits.json"))
	_, err := stubbed.ReadUsage(context.Background(), "")
	if err == nil || strings.Contains(err.Error(), "Synthetic") || !strings.Contains(err.Error(), "1.1.10") {
		t.Fatalf("refusal: %v", err)
	}
	if raw, _ := os.ReadFile(args); strings.TrimSpace(string(raw)) != "--version" {
		t.Fatalf("calls = %q", raw)
	}
}

func TestUsageExitWithoutAnswer(t *testing.T) {
	for name, body := range map[string]string{
		"exit 1":              "exit 1",
		"exit 1, stderr only": "echo 'ya29.SYNTHETIC_SECRET panic' >&2; exit 1",
		"killed":              "kill -9 $$",
	} {
		stubAgy(t, "case \"$2\" in /usage) "+body+";; *) cat "+fixture(t, "credits.json")+";; esac")
		_, err := stubbed.ReadUsage(context.Background(), "")
		if err == nil || !strings.HasSuffix(err.Error(), "printed nothing") ||
			strings.Contains(err.Error(), "restart") || strings.Contains(err.Error(), "again") || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v", name, err)
		}
	}
	stubAgy(t, "case \"$2\" in /usage) cat "+fixture(t, "usage.json")+";; *) exit 1;; esac")
	u, err := stubbed.ReadUsage(context.Background(), "")
	if err != nil || len(u.Windows) == 0 || u.Credits != nil {
		t.Fatalf("credits exit 1: %+v, %v", u, err)
	}
}
