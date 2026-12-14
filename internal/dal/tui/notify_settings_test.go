package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestSavedNotificationsControlNextAlert(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.BlurMsg{})
	for _, enabled := range []bool{true, false} {
		reply := &settingsReply{Settings: []settingValue{{Key: "notifications", Value: enabled}}}
		m, _ = drive(t, m, resultMsg{op: "settings", value: reply})
		if got := m.notify("Done") != nil; got != enabled {
			t.Fatalf("alert after reading notifications=%t: sent=%t", enabled, got)
		}
	}
}
