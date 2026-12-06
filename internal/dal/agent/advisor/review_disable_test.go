package advisor

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestComplete_stopsDeliveringNotesWhenDisabledBetweenNotes(t *testing.T) {
	h := newHarness(t, nil)
	h.model.push(roleAdvisor,
		calls(advise("n1", "first nit", "nit"), advise("n2", "second nit", "nit")),
		text("done"))
	thread, rt := h.start()
	a := rt.advisors[0]

	read, err := rt.primary.ReadAfter(0)
	if err != nil {
		t.Fatal(err)
	}
	child, err := a.ensureChild(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.submit(t.Context(), reviewInput{text: reviewPrompt(read.Head, "review the change"), head: read.Head}); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(child)

	a.mu.Lock()
	current := a.current
	a.mu.Unlock()

	testHook = func() { a.setEnabled(false, read.Head) }
	defer func() { testHook = nil }()

	if err := a.complete(t.Context(), current); err != nil {
		t.Fatalf("complete = %v, want a clean stop that records no failure", err)
	}
	notes := notesIn(journalEvents(t, h.store, thread.ID()))
	if len(notes) != 1 || notes[0].Note != "first nit" {
		t.Fatalf("notes = %+v, want only the note delivered before the disable", notes)
	}
}

func TestAdmitBlocker_discardsAfterAdmissionWhenDisabled(t *testing.T) {
	h := newHarness(t, nil)
	_, rt := h.start()
	a := rt.advisors[0]
	if _, err := a.ensureChild(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.guard.BeginReview()

	testHook = func() { a.setEnabled(false, 0) }
	defer func() { testHook = nil }()

	verdict, err := a.admitBlocker(t.Context(), advice{note: "drop the column", severity: SeverityBlocker})
	if err != nil {
		t.Fatal(err)
	}
	if verdict != verdictDiscarded {
		t.Fatalf("verdict = %q, want %q", verdict, verdictDiscarded)
	}
	if notes := notesIn(journalEvents(t, h.store, rt.primary.ID())); len(notes) != 0 {
		t.Fatalf("notes = %+v, want none delivered after the disable", notes)
	}
}

func TestAdmitBlocker_discardsWhenReviewCannotBeRead(t *testing.T) {
	h := newHarness(t, nil)
	_, rt := h.start()
	a := rt.advisors[0]
	child, err := a.ensureChild(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a.guard.BeginReview()
	if err = child.Close(); err != nil {
		t.Fatal(err)
	}

	verdict, err := a.admitBlocker(t.Context(), advice{note: "drop the column", severity: SeverityBlocker})
	if err != nil {
		t.Fatalf("admitBlocker = %v, want a discarded verdict with no error", err)
	}
	if verdict != verdictDiscarded {
		t.Fatalf("verdict = %q, want %q", verdict, verdictDiscarded)
	}
}

func TestAdmitBlocker_failedDeliveryWithdrawsTheAdmission(t *testing.T) {
	h := newHarness(t, nil)
	_, rt := h.start()
	a := rt.advisors[0]
	if _, err := a.ensureChild(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.guard.BeginReview()
	if err := rt.primary.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.admitBlocker(t.Context(), advice{note: "drop the column", severity: SeverityBlocker}); err == nil {
		t.Fatal("admitBlocker to a closed primary = nil error, want the delivery failure")
	}
	if got := a.guard.Admit("drop the column", SeverityBlocker).Verdict; got != VerdictAccepted {
		t.Fatalf("re-raise verdict = %q, want %q after the failed delivery", got, VerdictAccepted)
	}
}

func TestSetEnabled_offInterruptsTheRunningReviewWithoutCountingAFailure(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) { cfg.Advisor.Review = config.AdvisorReviewAgentEnd })
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	thread, rt := h.start()
	for i := range maxFailures {
		if err := rt.SetEnabled(true); err != nil {
			t.Fatal(err)
		}
		h.model.push(roleAdvisor, gated(calls(advise("n", "never delivered", "nit")), hang))
		h.submit(thread, "task")
		h.model.waitRequests(roleAdvisor, i+1)
		if err := rt.SetEnabled(false); err != nil {
			t.Fatal(err)
		}
		childID := childOf(t, h.host, thread.ID())
		h.waitFor("the interrupted review", func() bool { return len(turnEnds(journalEvents(t, h.store, childID))) == i+1 })
		if ends := turnEnds(journalEvents(t, h.store, childID)); ends[i].Status != "interrupted" {
			t.Fatalf("review %d ended %q, want interrupted", i, ends[i].Status)
		}
		h.waitFor("the review to settle", func() bool {
			a := rt.advisors[0]
			a.mu.Lock()
			defer a.mu.Unlock()
			return !a.reviewing
		})
		h.waitIdle(thread)
		if got := advisorState(t, rt); got != StateDisabled {
			t.Fatalf("state after disable %d = %s, want disabled", i, got)
		}
	}
	if err := rt.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if got := advisorState(t, rt); got != StateIdle {
		t.Fatalf("state after %d interrupted reviews = %s, want idle", maxFailures, got)
	}
	if notes := notesIn(journalEvents(t, h.store, thread.ID())); len(notes) != 0 {
		t.Fatalf("notes = %+v, want none from interrupted reviews", notes)
	}
}

func TestSetEnabled_onKeepsAnEntryWithEnabledFalseDisabled(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Advisor.Enabled = false
		on := config.AdvisorSpec{Review: config.AdvisorReviewTurn, Interval: 1, Sync: config.AdvisorSyncOff, Enabled: true}
		off := on
		off.Enabled = false
		cfg.Advisors = map[string]config.AdvisorSpec{"on": on, "off": off}
	})
	_, rt := h.start()
	requireAdvisorStates(t, rt, map[string]State{"on": StateDisabled, "off": StateDisabled})
	if err := rt.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	requireAdvisorStates(t, rt, map[string]State{"on": StateIdle, "off": StateDisabled})
}
