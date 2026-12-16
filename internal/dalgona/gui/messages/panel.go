package messages

import (
	"strings"
	"unicode/utf8"
)

const (
	SettingsSaved           = "Settings saved"
	SettingsSaveUnconfirmed = "Settings save not confirmed. Open Settings to check the saved values."
	ModelSaveUnconfirmed    = "Model change not confirmed. Check the selected model before saving again."
)

func SettingsSaveFailed(cause string) string {
	return saveFailure(cause, "Could not save settings: {cause}. Open Settings and save again.")
}

func ModelSaveFailed(cause string) string {
	return saveFailure(cause, "Could not save: {cause}. Select Use model again.")
}

func saveFailure(cause, message string) string {
	cause = strings.TrimSpace(cause)
	if cause == "" {
		cause = "no cause was reported"
	}
	last, _ := utf8.DecodeLastRuneInString(strings.TrimRight(cause, "\"'”’»"))
	if strings.ContainsRune(".!?…。！？", last) {
		message = strings.Replace(message, "{cause}.", "{cause}", 1)
	}
	return strings.Replace(message, "{cause}", cause, 1)
}

func LoginRequired(provider string) string {
	if strings.TrimSpace(provider) == "" {
		return "Log in"
	}
	return strings.Replace("Log in with /login {provider}", "{provider}", provider, 1)
}
