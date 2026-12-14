package rpc

import (
	"testing"
)

func TestSettingsReadResponseEncodesIntegersAndValidatesSchema(t *testing.T) {
	const version = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	raw, err := Marshal(SettingsReadResponse{
		Version: version,
		Settings: []Setting{
			{Key: "approval", Value: "auto", Default: "auto", Options: []any{"auto", "yolo", "ask"}},
			{Key: "usage_reserve_pct", Value: 15, Default: int64(10), Options: []any{0, 5, 10, 15, 20, 25, 30, 50}},
			{Key: "statusHide", Value: []string{"cost"}, Default: []string{}, Options: []any{"cost", "context"}},
			{Key: "notifications", Value: true, Default: true, Options: []any{true, false}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":"` + version + `","settings":[{"key":"approval","value":"auto","defaultValue":"auto","options":["auto","yolo","ask"]},{"key":"usage_reserve_pct","value":15,"defaultValue":10,"options":[0,5,10,15,20,25,30,50]},{"key":"statusHide","value":["cost"],"defaultValue":[],"options":["cost","context"]},{"key":"notifications","value":true,"defaultValue":true,"options":[true,false]}]}`
	if string(raw) != want {
		t.Fatalf("encoded = %s, want %s", raw, want)
	}
	if err := validateDalgona(t, "dalgona.settings.read.result.json", raw); err != nil {
		t.Fatalf("schema rejected encoded settings: %v", err)
	}
}
