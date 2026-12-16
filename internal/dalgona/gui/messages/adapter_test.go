package messages_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

func TestActivityLabelSeparatesMarkFromSpeech(t *testing.T) {
	for _, tc := range []struct {
		state  uilanguage.State
		mark   string
		spoken string
	}{
		{uilanguage.Ready, ":", "Ready"},
		{uilanguage.Working, "▪", "Working"},
		{uilanguage.Waiting, "?", "Waiting"},
		{uilanguage.Done, "+", "Done"},
		{uilanguage.Failed, "x", "Failed"},
		{uilanguage.Declined, "-", "Declined"},
		{uilanguage.Stopped, "/", "Stopped"},
		{uilanguage.TimedOut, "~", "Timed out"},
		{uilanguage.Offline, "!", "Offline"},
	} {
		mark, spoken := messages.Activity{State: tc.state}.Label()
		if mark != tc.mark || spoken != tc.spoken {
			t.Errorf("state %d: got (%q, %q), want (%q, %q)", tc.state, mark, spoken, tc.mark, tc.spoken)
		}
	}
}

func TestActivityLabelReportedStateAndReason(t *testing.T) {
	const reported = "검토: 'cafe\u0301' — \"진행?\"!"
	for _, tc := range []struct {
		name     string
		activity messages.Activity
		mark     string
		spoken   string
	}{
		{"missing state", messages.Activity{State: uilanguage.Status("")}, "", "Unknown"},
		{"invisible state", messages.Activity{Reported: "\u200b\ufeff"}, "", "Unknown"},
		{"invisible reason", messages.Activity{State: uilanguage.Waiting, Reason: "\u2060\u200b"}, "?", "Waiting"},
		{"visible sequence", messages.Activity{Reported: "\u200b완료\u2060"}, "", "\u200b완료\u2060"},
		{"unfamiliar state", messages.Activity{State: uilanguage.Status(reported), Reported: reported}, "", reported},
		{"padded reported", messages.Activity{State: uilanguage.Unknown, Reported: "  " + reported + "  "}, "", "  " + reported + "  "},
		{"blank reported", messages.Activity{State: uilanguage.Unknown, Reported: " \t\u00a0\u2003\u3000\n"}, "", "Unknown"},
		{"approval", messages.Activity{State: uilanguage.Waiting, Reason: uilanguage.NeedsApproval}, "?", "Waiting · needs approval"},
		{"question", messages.Activity{State: uilanguage.Waiting, Reason: uilanguage.NeedsAnswer}, "?", "Waiting · needs an answer"},
		{"unknown request", messages.Activity{State: uilanguage.Status("waitingOnRequest"), Reported: "waitingOnRequest"}, "?", "Waiting"},
		{"verbatim reason", messages.Activity{State: uilanguage.Waiting, Reason: reported}, "?", "Waiting · 검토: 'cafe\u0301' — \"진행?\"!"},
		{"padded reason", messages.Activity{State: uilanguage.Waiting, Reason: "  " + reported + "\u00a0"}, "?", "Waiting ·   " + reported + "\u00a0"},
		{"blank reason", messages.Activity{State: uilanguage.Waiting, Reason: " \t\u00a0\u2003\u3000\n"}, "?", "Waiting"},
		{"stale reason", messages.Activity{State: uilanguage.Failed, Reason: uilanguage.NeedsApproval}, "x", "Failed"},
	} {
		mark, spoken := tc.activity.Label()
		if mark != tc.mark || spoken != tc.spoken {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", tc.name, mark, spoken, tc.mark, tc.spoken)
		}
	}
}
