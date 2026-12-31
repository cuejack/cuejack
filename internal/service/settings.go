package service

import (
	"context"
	"encoding/json"

	"github.com/cuejack/cuejack/internal/task"
)

// SettingField is one setting and its class. Start fields also carry the value
// this daemon read at start, and whether to restart.
type SettingField struct {
	Class               string          `json:"class"`
	Stored              json.RawMessage `json:"stored"`
	Running             json.RawMessage `json:"running,omitempty"`
	AppliesAfterRestart bool            `json:"appliesAfterRestart,omitempty"`
}

type SettingsView struct {
	Revision int64                   `json:"revision"`
	Fields   map[string]SettingField `json:"fields"`
}

// SetRunningSettings records the settings read at this daemon's start,
// before it serves requests. Later writes do not change this snapshot.
func (s *Service) SetRunningSettings(settings Settings) { s.runningSettings = &settings }

func settingValues(s Settings) (map[string]json.RawMessage, error) {
	// Show effective defaults too, including optional fields omitted by JSON.
	body, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(body, &values); err != nil {
		return nil, err
	}
	defaults := map[string]any{
		"priceRefresh":         task.Settings(s).RefreshesPrices(),
		"keepExecutorSessions": s.KeepExecutorSessions, "executorSleepAfter": task.Settings(s).SleepAfter(),
		"activityRetentionDays": s.ActivityRetention(), "keepAwake": s.KeepAwake, "orbit": task.Settings(s).ShowsOrbit(), "menuBarMotion": task.Settings(s).MenuBarMotionMode(),
		"remoteMCPPort": s.RemoteMCPPort, "ownerWebPort": s.OwnerWebPort, "ownerWebHosts": s.OwnerWebHosts,
		"relayURL": task.Settings(s).Relay(), "cloudIngress": s.CloudIngress, "machineNames": s.MachineNames,
	}
	if s.KeepAwake == "" {
		defaults["keepAwake"] = "onPower"
	}
	for key, value := range defaults {
		values[key], err = json.Marshal(value)
		if err != nil {
			return nil, err
		}
	}
	delete(values, "revision")
	delete(values, "leaveOutNotApplied") // a fact of this Mac's sessions, no setting

	return values, nil
}

// OwnerSettings reads every setting with its class; Start fields also
// show the running value. It is available only to the owner.
func (s *Service) OwnerSettings(ctx context.Context, role Role) (SettingsView, error) {
	if err := require(role, Owner, "reading owner settings"); err != nil {
		return SettingsView{}, err
	}
	settings, err := s.Settings(ctx, role)
	if err != nil {
		return SettingsView{}, err
	}
	values, err := settingValues(settings)
	if err != nil {
		return SettingsView{}, translate(err, messages{})
	}
	var running map[string]json.RawMessage
	if s.runningSettings != nil {
		running, err = settingValues(*s.runningSettings)
		if err != nil {
			return SettingsView{}, translate(err, messages{})
		}
	}
	out := SettingsView{Revision: settings.Revision, Fields: map[string]SettingField{}}
	for key, value := range values {
		class := "This Mac"
		if task.OwnerSetting(key) {
			class = "Owner"
		}
		field := SettingField{Class: class, Stored: value}
		switch key {
		case "priceRefresh", "remoteMCPPort", "ownerWebPort", "ownerWebHosts", "relayURL", "cloudIngress":
			// Only the ingress reads the relay at the start.
			if key == "relayURL" && string(running["cloudIngress"]) != "true" {
				break
			}
			field.Running = running[key]
			if field.Running == nil {
				field.Running = json.RawMessage("null")
			} else {
				field.AppliesAfterRestart = string(value) != string(field.Running)
			}
		}
		out.Fields[key] = field
	}
	return out, nil
}
