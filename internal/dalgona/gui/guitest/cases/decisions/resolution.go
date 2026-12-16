//go:build gui

package decisions

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type review struct {
	action, header, summary, reply string
}

func submitReview(t *testing.T, r *guitest.Rig, page review) {
	t.Helper()
	before, replied := r.Fixture.Response(requestID)
	activate(t, r, page.action)
	left := "5:00"
	if replied {
		left = "4:30"
	}
	askHeading(t, r, "Review", "Review · "+left)
	if got := r.Access.Find(t, "Draft for "+page.header, platform.RoleDocument); got.Value != page.summary || got.Bounds.Empty() {
		t.Fatalf("review for %s: got %q, want %q", page.header, got.Value, page.summary)
	}
	if got, sent := r.Fixture.Response(requestID); sent != replied || !reflect.DeepEqual(got, before) {
		t.Fatal("navigation submitted the draft before Submit")
	}
	r.Access.Request(t, r.Access.Find(t, "Submit", platform.RoleButton), platform.ActionActivate)
	sent(t, r, page.reply)
	checkSent(t, r, left)
}

func checkSent(t *testing.T, r *guitest.Rig, left string) {
	t.Helper()
	heading := askHeading(t, r, "Answer sent", "Answer sent · "+left)
	for _, n := range r.Access.Nodes {
		if strings.HasPrefix(string(n.ID), string(heading.Parent)+"/") && (n.Action != "" || n.Value != "") {
			t.Fatalf("pending answer still exposes a value or action: %q", n.Name)
		}
	}
	if r.HasLabel("Winter") || r.HasLabel("BSD") {
		t.Fatal("pending answer exposed private text")
	}
}

func submitText(t *testing.T, r *guitest.Rig) {
	typeAnswer(t, r)
	submitReview(t, r, review{action: "Review", header: "Release", summary: "Edited\n" + draft, reply: `{"answers":{"q1":{"text":"  Winter\npreview  "}}}`})
}

func skipAnswer(t *testing.T, r *guitest.Rig) {
	typeAnswer(t, r)
	activate(t, r, "Dismiss")
	askHeading(t, r, "Dismiss questions?", "Dismiss · 5:00")
	if r.Access.Find(t, "Confirm dismissal", platform.RoleButton).Disabled {
		t.Fatal("dirty dismissal cannot be confirmed")
	}
	unanswered(t, r)
	activate(t, r, "Keep editing")
	if r.Access.Find(t, answerField, platform.RoleTextField).Value != draft {
		t.Fatal("cancelling dismissal lost the draft")
	}
	submitReview(t, r, review{action: "Skip", header: "Release", summary: "Skipped", reply: `{"answers":{"q1":{}}}`})
}

func correction(t *testing.T, r *guitest.Rig) {
	submitText(t, r)
	v, _ := r.View.Thread(thread)
	received := v.Requests[0].ReceivedAt
	require(t, r.Advance(30*time.Second))
	warning := rpc.WarningNotification{
		ThreadID: guitest.ThreadID, RequestID: requestID, Field: "answers.q1.text",
		Reason: "invalid_answer", Message: "Remove the line break from the release name.",
	}
	require(t, r.Fixture.Notify("warning", warning))
	req := waitFor(t, r, "correction for the submitted answer", func(q state.RequestView) bool {
		return q.Actionable && !q.Answered && q.Warning != nil && q.Warning.Field == warning.Field && q.Warning.Reason == warning.Reason
	})
	if !bytes.Equal(req.Params, r.Fixture.Contents[requestID]) || req.Method != questionMethod || !req.ReceivedAt.Equal(received) {
		t.Fatal("correction changed the request or its deadline")
	}
	checkReopenedField(t, r, warning.Message)
}

func checkReopenedField(t *testing.T, r *guitest.Rig, message string) {
	t.Helper()
	askHeading(t, r, "Release", "1 of 1 · 4:30")
	field := r.Access.Find(t, answerField, platform.RoleTextField)
	if field.Disabled || field.Value != draft || field.Description != message || r.Access.Tree.Snapshot().Focus() != field.ID || r.Access.Find(t, "Review", platform.RoleButton).Disabled {
		t.Fatalf("correction did not reopen the invalid field with its answer: %+v", field)
	}
}

func correctAnswer(t *testing.T, r *guitest.Rig) {
	correction(t, r)
	enter(t, r, answerField, "Winter preview")
	if field := r.Access.Find(t, answerField, platform.RoleTextField); field.Description != "" {
		t.Fatalf("corrected field retained an error: %+v", field)
	}
	submitReview(t, r, review{action: "Review", header: "Release", summary: "Edited\nWinter preview", reply: `{"answers":{"q1":{"text":"Winter preview"}}}`})
}

type completion struct {
	announcements []platform.Announcement
	focus         platform.NodeID
}

func (c *completion) SnapshotChanged(_, next *platform.SemanticSnapshot) {
	c.focus = next.Focus()
}

func (c *completion) Announced(n platform.Announcement) {
	if n.Kind == platform.AnnounceCompletion {
		c.announcements = append(c.announcements, n)
	}
}

func (c *completion) checkDismissal(t *testing.T, r *guitest.Rig, dialog platform.NodeID, announcement string) {
	t.Helper()
	if _, present := r.Access.Tree.Snapshot().Node(dialog); present || c.focus == dialog || strings.HasPrefix(string(c.focus), string(dialog)+"/") {
		t.Fatal("the resolved question still owns the card or focus")
	}
	if !slices.Contains(c.announcements, platform.Announcement{Kind: platform.AnnounceCompletion, Text: announcement + " on Local"}) {
		t.Fatalf("%s announced %+v", announcement, c.announcements)
	}
}

func confirmAnswer(t *testing.T, r *guitest.Rig) {
	submitText(t, r)
	resolved("answered", "Question resolved as answered")(t, r)
}

func timeout(t *testing.T, r *guitest.Rig) {
	typeAnswer(t, r)
	v, _ := r.View.Thread(thread)
	deadline := v.Requests[0].ReceivedAt.Add(5 * time.Minute)
	require(t, r.Advance(deadline.Sub(r.Now)))
	askHeading(t, r, "Release", "Waiting for dalgona · 0:00")
	field := r.Access.Find(t, answerField, platform.RoleTextField)
	if !field.Disabled || field.Value != draft || !r.Access.Find(t, "Review", platform.RoleButton).Disabled {
		t.Fatal("countdown expiry lost the draft or allowed submission")
	}
	unanswered(t, r)
	resolved("timedOut", "Question timed out")(t, r)
}

func resolved(outcome, announcement string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		_, local := r.Fixture.Response(requestID)
		dialog := r.Access.Find(t, "Answer this question", platform.RoleDialog)
		observed := new(completion)
		t.Cleanup(r.Access.Tree.Observe(observed))
		require(t, r.Fixture.Notify("serverRequest/resolved", rpc.ServerRequestResolvedNotification{
			ThreadID: guitest.ThreadID, RequestID: requestID, Resolution: outcome,
		}))
		want := state.ResolvedRequest{
			Key: state.RequestKey{Thread: thread, Request: requestID}, Method: questionMethod,
			Turn: turnID, Item: itemID, QuestionCount: 1, Resolution: outcome,
		}
		require(t, r.Until("closed question: "+outcome, func() bool {
			v, ok := r.View.Thread(thread)
			return ok && len(v.Requests) == 0 && len(v.Resolved) == 1 && v.Resolved[0] == want
		}))
		observed.checkDismissal(t, r, dialog.ID, announcement)
		if _, replied := r.Fixture.Response(requestID); replied != local {
			t.Fatal("server resolution generated a local reply")
		}
		checkTranscript(t, r, outcome)
	}
}

func checkTranscript(t *testing.T, r *guitest.Rig, outcome string) {
	t.Helper()
	status := map[string]string{"answered": "Answered", "timedOut": "Timed out", "interrupted": "Stopped"}[outcome]
	if !r.HasLabel("Ask") {
		require(t, r.ScrollTranscriptUp())
	}
	require(t, r.Wait("Ask", "1 question", status))
}
