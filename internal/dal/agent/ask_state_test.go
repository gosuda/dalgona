package agent

import (
	"slices"
	"strings"
	"testing"
	"time"

	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func TestAskTimeoutUsesOnlyExplicitRecommendations(t *testing.T) {
	t.Parallel()
	const args = `{"questions":[
		{"header":"Database","question":"Which database?","options":[{"label":"SQLite","description":"Embedded."},{"label":"Postgres","description":"Server."}]},
		{"header":"Theme","question":"Which theme?","options":[{"label":"Dark","description":"Low light."},{"label":"Light","description":"Daylight.","recommended":true}]},
		{"header":"Features","question":"Which features?","multi_select":true,"options":[{"label":"Search","description":"Find records."},{"label":"Export","description":"Save records."}]}
	]}`
	h := newHarness(t)
	h.model.push(calls(call{id: "q", name: "ask", args: args}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	h.submit(thread, "ask me")
	prompt := nextQuestionUpdate(t, updates, false)
	late := asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{"Postgres"}, {"Dark"}, {"Export"}}}
	if err := askErr(t.Context(), thread, func(a *actor) error {
		a.questions[prompt.RequestID].prompt.ExpiresAt = time.Now()
		a.resolveQuestion(prompt.RequestID, late)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	got := callOutputs(h.model.request(1))["q"]
	if !strings.Contains(got, "Light") || strings.Contains(got, `"answers"`) {
		t.Fatalf("want the marked default, not a user answer: %q", got)
	}
	for _, unmarked := range []string{"SQLite", "Postgres", "Dark", "Search", "Export"} {
		if strings.Contains(got, unmarked) {
			t.Errorf("timeout selected unmarked %q: %q", unmarked, got)
		}
	}
}

func TestAskTerminalOrders(t *testing.T) {
	ends := []asktool.Outcome{asktool.OutcomeAnswered, asktool.OutcomeTimedOut, asktool.OutcomeInterrupted, asktool.OutcomeNoClient, asktool.OutcomeCancelled}
	var visit func([]asktool.Outcome, []asktool.Outcome)
	visit = func(order, rest []asktool.Outcome) {
		if len(rest) == 0 {
			checkTerminalOrder(t, order)
			return
		}
		for i, end := range rest {
			visit(append(order, end), slices.Delete(slices.Clone(rest), i, i+1))
		}
	}
	visit(nil, ends)
}

func checkTerminalOrder(t *testing.T, order []asktool.Outcome) {
	t.Helper()
	ch := make(chan Update, 8)
	a := actor{t: &Thread{}, subs: map[chan Update]struct{}{ch: {}}, questions: map[string]*pendingQuestion{}}
	replies := make(chan asktool.Reply, len(order))
	a.offerQuestion(QuestionPrompt{RequestID: "r"}, replies)
	offer := <-ch
	if offer.Question.ExpiresAt.IsZero() {
		t.Fatal("deadline missing")
	}
	for _, end := range order {
		applyQuestionEnd(&a, ch, end)
	}
	if len(replies) != 1 || len(a.questions) != 0 {
		t.Fatalf("%v: %d resolutions, %d open", order, len(replies), len(a.questions))
	}
	if got := (<-replies).Outcome; got != order[0] {
		t.Fatalf("%v: got %v", order, got)
	}
}

func applyQuestionEnd(a *actor, ch chan Update, end asktool.Outcome) {
	switch end {
	case asktool.OutcomeNoClient:
		a.unsubscribe(ch)
	case asktool.OutcomeTimedOut:
		if p := a.questions["r"]; p != nil {
			p.prompt.ExpiresAt = time.Now()
			a.resolveQuestion("r", asktool.Reply{Outcome: asktool.OutcomeAnswered})
		}
	case asktool.OutcomeAnswered, asktool.OutcomeCancelled, asktool.OutcomeInterrupted, asktool.OutcomeFailed:
		a.resolveQuestion("r", asktool.Reply{Outcome: end})
	}
}
