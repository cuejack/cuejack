package menubar

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

func TestKeepActivityAction(t *testing.T) {
	for _, raw := range []string{`{"action":"keep-activity","days":-1,"revision":1}`, `{"action":"keep-activity","days":3651,"revision":1}`,
		`{"action":"keep-activity","revision":1}`, `{"action":"keep-activity","days":7}`, `{"action":"keep-activity","days":7,"revision":1,"value":true}`} {
		if _, err := DecodeAction([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	var patches []service.SettingsPatch
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/settings" || r.Method != "PATCH" {
			t.Error("unexpected route", r.Method, r.URL.Path)
			return
		}
		var in service.SettingsPatch
		_ = json.NewDecoder(r.Body).Decode(&in)
		patches = append(patches, in)
		json.NewEncoder(w).Encode(service.Settings{})
	}), Plugins: plugins}

	ui := &fakeUI{}
	// From the default 7 days to 3: confirmed first.
	seven := []byte(`{"action":"keep-activity","days":3,"revision":3}`)
	if err := c.Handle(t.Context(), seven, ui); err != nil || len(patches) != 0 || !strings.Contains(ui.body, "3 days") {
		t.Fatal("wrote before confirmation", err, patches, ui.body)
	}
	ui.confirmed = true
	if err := c.Handle(t.Context(), seven, ui); err != nil || len(patches) != 1 || *patches[0].ActivityRetentionDays != 3 || *patches[0].Revision != 3 {
		t.Fatal(err, patches)
	}
	// Longer, or forever, deletes nothing more: no confirmation.
	ui.confirmed, ui.body = false, ""
	for i, raw := range []string{`{"action":"keep-activity","days":90,"revision":4}`, `{"action":"keep-activity","days":0,"revision":5}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil || len(patches) != i+2 || ui.body != "" {
			t.Fatal(raw, err, patches, ui.body)
		}
	}
	// From forever to any number of days: confirmed first.
	zero := 0
	c.Model.Settings.ActivityRetentionDays = &zero
	if err := c.Handle(t.Context(), []byte(`{"action":"keep-activity","days":365,"revision":6}`), ui); err != nil || len(patches) != 3 || ui.body == "" {
		t.Fatal("forever to 365", err, patches, ui.body)
	}
}
