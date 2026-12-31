package antigravity

import (
	"context"
	"strings"
	"testing"
)

func TestUsageErrorAnswerIsPlain(t *testing.T) {
	errorAnswer := "cat " + fixture(t, "error.json")
	for _, c := range []struct {
		name, usage, want string
	}{
		{"exit 1", errorAnswer + "; exit 1", "agy /usage answered with an error"},
		{"exit 0", errorAnswer, "agy /usage answered with an error"},
		{"rate limited", errorAnswer + "; cat " + fixture(t, "agy-error-429.txt") + " >&2; exit 1", "agy /usage answered with an error (rate limited)"},
		{"server error", errorAnswer + `; echo 'AGY_ERROR: {"status":"UNAVAILABLE","error_code":503}' >&2; exit 1`, "agy /usage answered with an error (server error)"},
		{"no access", errorAnswer + `; echo 'AGY_ERROR: {"status":"PERMISSION_DENIED","error_code":403}' >&2; exit 1`, "agy /usage answered with an error (no access)"},
		{"unknown class", errorAnswer + `; echo 'AGY_ERROR: {"status":"SYNTHETIC","error_code":418}' >&2; exit 1`, "agy /usage answered with an error"},
		{"untyped stderr line", errorAnswer + `; echo 'AGY_ERROR: {"status":429}' >&2; exit 1`, "agy /usage answered with an error"},
		{"nothing printed, class", "cat " + fixture(t, "agy-error-429.txt") + " >&2; exit 1", "agy /usage exited 1 and printed nothing (rate limited)"},
		{"two documents", "cat " + fixture(t, "error.json") + "; cat " + fixture(t, "error.json") + "; exit 1", "(not one complete JSON document), then exited 1, not an answer Cuejack reads"},
		{"status not ERROR", `echo '{"status":"FAILED","synthetic":1}'; exit 1`, "(one complete JSON document), then exited 1, not an answer Cuejack reads"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stubAgy(t, "case \"$2\" in /usage) "+c.usage+";; *) cat "+fixture(t, "credits.json")+";; esac")
			_, err := stubbed.ReadUsage(context.Background(), "")
			if err == nil || !strings.HasSuffix(err.Error(), c.want) || strings.Contains(err.Error(), "synthetic") {
				t.Fatalf("error = %v, want %q", err, c.want)
			}
		})
	}
	// Of /credits, any failure: the windows stay without credits.
	for _, credits := range []string{errorAnswer, "echo 'Sure! Here is your usage.'"} {
		stubAgy(t, "case \"$2\" in /usage) cat "+fixture(t, "usage.json")+";; *) "+credits+"; exit 1;; esac")
		if u, err := stubbed.ReadUsage(context.Background(), ""); err != nil || len(u.Windows) == 0 || u.Credits != nil {
			t.Fatalf("credits error answer %q: %+v, %v", credits, u, err)
		}
	}
}

func TestUsageAgyErrorUnauthenticated(t *testing.T) {
	for name, line := range map[string]string{
		"captured shape": "cat " + fixture(t, "agy-error-401.txt") + " >&2",
		"code only":      `echo 'AGY_ERROR: {"error_code":401}' >&2`,
	} {
		for _, slash := range []string{"/usage", "/credits"} {
			stubAgy(t, "case \"$2\" in "+slash+") cat "+fixture(t, "error.json")+"; "+line+"; exit 1;; /usage) cat "+fixture(t, "usage.json")+";; *) cat "+fixture(t, "credits.json")+";; esac")
			_, err := stubbed.ReadUsage(context.Background(), "")
			if err == nil || !strings.Contains(err.Error(), "sign in with agy") {
				t.Errorf("%s, %s: %v", name, slash, err)
			}
		}
	}
	// A line past the bound is not read.
	long := `echo "AGY_ERROR: {\"error_code\":401,\"pad\":\"$(head -c 5000 /dev/zero | tr '\0' x)\"}" >&2`
	stubAgy(t, "case \"$2\" in /usage) cat "+fixture(t, "error.json")+"; "+long+"; exit 1;; *) cat "+fixture(t, "credits.json")+";; esac")
	if _, err := stubbed.ReadUsage(context.Background(), ""); err == nil || strings.Contains(err.Error(), "sign in") {
		t.Fatalf("line past the bound: %v", err)
	}
}
