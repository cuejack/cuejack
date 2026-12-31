package redact_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
)

const canary = "canary-Rc5v-token"

type described struct{}

func (described) Error() string    { return "raw " + canary }
func (described) Describe() string { return "fixed words" }

func TestCauseKeepsNoText(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:1/hooks/"+canary, nil)
	_, urlErr := http.DefaultClient.Do(req)
	refused, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/hooks/"+canary, nil)
	_, dialErr := (&http.Client{Timeout: 5 * time.Second}).Do(refused)
	exit := exec.Command("/bin/sh", "-c", "echo "+canary+" >&2; exit 3").Run()
	_, notFound := exec.LookPath("cuejack-missing-" + canary)
	_, missing := os.Open("/nonexistent/" + canary)
	var syntax error = json.Unmarshal([]byte(`{"`+canary), &struct{}{})
	for _, c := range []struct {
		err  error
		want string
	}{
		{urlErr, "timeout"},
		{dialErr, "network dial: connection refused"},
		{exit, "exit status 3"},
		{notFound, "executable not found"},
		{missing, "open: no such file or directory"},
		{syntax, "decode error"},
		{fmt.Errorf("wrap %s: %w", canary, described{}), "fixed words"},
		{context.Canceled, "canceled"},
		{errors.New(canary), "*errors.errorString"},
	} {
		if got := redact.Cause(c.err); got != c.want || strings.Contains(got, canary) {
			t.Errorf("Cause(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	if redact.Cause(nil) != "" {
		t.Fatal("nil")
	}
}

func TestOpNamesTheStage(t *testing.T) {
	err := redact.Op("initialize", fmt.Errorf("%s: %w", canary, context.DeadlineExceeded))
	if err.Error() != "initialize: timeout" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if redact.Op("x", nil) != nil {
		t.Fatal("a nil error is named")
	}
	if got := redact.Cause(fmt.Errorf("outer: %w", err)); got != "initialize: timeout" {
		t.Fatal(got)
	}
}
