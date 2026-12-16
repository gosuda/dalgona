//go:build gui

package shell

import (
	"cmp"
	"fmt"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

type Tag struct {
	Word    uilanguage.State
	Text    string
	Reason  string
	Started time.Time
	Retry   time.Time
	Point   bool
}

func (t Tag) Name() string {
	if t.Word == uilanguage.Unknown {
		return cmp.Or(t.Text, "Unknown")
	}
	return t.Word.Label().Word
}

func (t Tag) Label() string {
	if t.Reason == "" {
		return t.Name()
	}
	return t.Name() + " · " + t.Reason
}

func ItemTag(status string) Tag {
	if w := uilanguage.Status(status); w != uilanguage.Unknown {
		return Tag{Word: w}
	}
	return Tag{Text: status}
}

func turnWord(status string) uilanguage.State {
	switch status {
	case "inProgress", "completed", "failed", "interrupted":
		return uilanguage.Status(status)
	}
	return uilanguage.Unknown
}

func waitText(reason state.WaitReason) string {
	switch reason {
	case state.ApprovalWait:
		return uilanguage.NeedsApproval
	case state.AnswerWait:
		return uilanguage.NeedsAnswer
	case state.NoWait:
	}
	return ""
}

func pendingReason(tv *state.ThreadView) (string, bool) {
	var pending bool
	for i := range tv.Requests {
		r := &tv.Requests[i]
		if r.Answered {
			continue
		}
		if reason := waitText(state.RequestWait(r.Method)); reason != "" {
			return reason, true
		}
		pending = true
	}
	return "", pending
}

func threadTag(tv *state.ThreadView, phase client.Phase) Tag {
	if phase == client.PhaseOffline || tv.Offline {
		return Tag{Word: recordedOutcome(tv)}
	}
	if reason, ok := pendingReason(tv); ok {
		return Tag{Word: uilanguage.Waiting, Reason: reason}
	}
	if len(tv.Turns) == 0 {
		return summaryTag(tv.Thread.Status)
	}
	last := tv.Turns[len(tv.Turns)-1]
	if tv.ActiveTurn != "" || last.Status == "inProgress" {
		return workingTag(tv, last)
	}
	if w := turnWord(last.Status); w != uilanguage.Unknown {
		return Tag{Word: w}
	}
	return Tag{Text: last.Status}
}

func recordedOutcome(tv *state.ThreadView) uilanguage.State {
	if _, pending := pendingReason(tv); pending || tv.ActiveTurn != "" || len(tv.Turns) == 0 {
		return uilanguage.Offline
	}
	if w := turnWord(tv.Turns[len(tv.Turns)-1].Status); w == uilanguage.Done || w == uilanguage.Failed || w == uilanguage.Stopped {
		return w
	}
	return uilanguage.Offline
}

func workingTag(tv *state.ThreadView, last state.TurnView) Tag {
	if reason := waitText(tv.Thread.Status.Wait); reason != "" {
		return Tag{Word: uilanguage.Waiting, Reason: reason}
	}
	t := Tag{Word: uilanguage.Working}
	if last.StartedAt > 0 {
		t.Started = time.Unix(last.StartedAt, 0)
	}
	if last.RetryWait > 0 {
		t.Retry = last.RetryWaitAt.Add(last.RetryWait)
	}
	return t
}

func summaryTag(status state.ThreadStatus) Tag {
	switch status.Type {
	case "active":
		if reason := waitText(status.Wait); reason != "" {
			return Tag{Word: uilanguage.Waiting, Reason: reason}
		}
		return Tag{Word: uilanguage.Working}
	case "idle", "notLoaded":
		return Tag{Word: uilanguage.Ready}
	case "systemError":
		return Tag{Word: uilanguage.Failed}
	}
	return Tag{Text: status.Type}
}

func rowTag(t state.ThreadSummary, tv *state.ThreadView, phase client.Phase) Tag {
	if tv != nil && (len(tv.Turns) > 0 || len(tv.Requests) > 0) {
		tag := threadTag(tv, phase)
		tag.Started, tag.Retry = time.Time{}, time.Time{}
		return tag
	}
	if phase == client.PhaseOffline || tv != nil && tv.Offline {
		return Tag{Word: uilanguage.Offline}
	}
	return summaryTag(t.Status)
}

func formatDuration(d time.Duration) string {
	ms := d.Milliseconds()
	switch {
	case d < time.Second:
		return fmt.Sprintf("%d ms", ms)
	case d < time.Minute:
		return fmt.Sprintf("%ds", ms/1000)
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", ms/60000, ms/1000%60)
	}
	return fmt.Sprintf("%dh %02dm", ms/3600000, ms/60000%60)
}

func formatRetry(d time.Duration) string {
	ms := max(0, d.Milliseconds())
	return fmt.Sprintf("rate limited · retrying in %dm %02ds · esc stops", ms/60000, ms/1000%60)
}
