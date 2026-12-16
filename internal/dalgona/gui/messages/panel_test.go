package messages_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func TestPanelSaveFeedback(t *testing.T) {
	for _, tc := range []struct {
		got  string
		want string
	}{
		{messages.SettingsSaved, "Settings saved"},
		{messages.SettingsSaveFailed("configuration is read-only"), "Could not save settings: configuration is read-only. Open Settings and save again."},
		{messages.SettingsSaveFailed("disk full."), "Could not save settings: disk full. Open Settings and save again."},
		{messages.SettingsSaveFailed(`"disk full."`), `Could not save settings: "disk full." Open Settings and save again.`},
		{messages.ModelSaveFailed("settings changed"), "Could not save: settings changed. Select Use model again."},
		{messages.ModelSaveFailed(`모델 "A..." $1 %s {cause} 不可。`), `Could not save: 모델 "A..." $1 %s {cause} 不可。 Select Use model again.`},
		{messages.SettingsSaveFailed(""), "Could not save settings: no cause was reported. Open Settings and save again."},
		{messages.ModelSaveFailed(" \t\u3000"), "Could not save: no cause was reported. Select Use model again."},
		{messages.SettingsSaveFailed("unknown field: retry_count"), "Could not save settings: unknown field: retry_count. Open Settings and save again."},
		{messages.SettingsSaveUnconfirmed, "Settings save not confirmed. Open Settings to check the saved values."},
		{messages.ModelSaveUnconfirmed, "Model change not confirmed. Check the selected model before saving again."},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}

func TestLoginRequiredPreservesProvider(t *testing.T) {
	if got := messages.LoginRequired(""); got != "Log in" {
		t.Errorf("LoginRequired(\"\") = %q, want %q: incomplete login command", got, "Log in")
	}
	got := messages.LoginRequired(`模型/한글 "A..."… $1 %s {provider}`)
	if want := `Log in with /login 模型/한글 "A..."… $1 %s {provider}`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
