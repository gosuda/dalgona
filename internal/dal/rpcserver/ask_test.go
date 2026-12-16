package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func TestStructuredAskNegotiation(t *testing.T) {
	r := newDalgonaRig(t)
	basic := r.connect()
	thread := startQuestionThread(t, r, basic)
	c := r.connect()
	c.ok("initialize", map[string]any{"capabilities": map[string]bool{"structuredAsk": true}}, nil)
	c.ok("thread/resume", map[string]string{"threadId": thread.ID()}, nil)
	questions, err := asktool.Parse([]byte(`{"questions":[{"header":"H","question":"Which?","input":"boolean","options":[{"label":"Y","description":"yes"},{"label":"N","description":"no","recommended":true}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	questions[0].ModelAsk = true
	other := r.connect()
	other.ok("initialize", map[string]any{"capabilities": map[string]bool{"structuredAsk": true}}, nil)
	other.ok("thread/resume", map[string]string{"threadId": thread.ID()}, nil)
	out := make(chan askOutcome, 1)
	before := time.Now()
	go func() {
		reply, err := thread.Ask(t.Context(), "call-q", questions)
		out <- askOutcome{reply: reply, err: err}
	}()
	req := awaitInputRequest(t, c)
	checkDecisionOffer(t, req.Params, before)
	c.respond(req.ID, `{"answers":{"q1":{"picks":["o1"],"optionNotes":{"o2":"wrong"}}}}`)
	c.await("warning", func(m message) bool { return fieldOf(t, m.Params, "field") == "answers.q1.optionNotes" })
	second := awaitInputRequest(t, other)
	other.respond(second.ID, `{"answers":{"q1":{"picks":null}}}`)
	warning := other.await("warning", func(message) bool { return true })
	if fieldOf(t, warning.Params, "field") != "answers.q1.picks" {
		t.Fatal("missing correction for malformed picks")
	}
	c.respond(req.ID, `{"answers":{"q1":{"picks":["o2"],"optionNotes":{"o2":"keep"},"note":"why"}}}`)
	got := asktool.Format(questions, awaitAsk(t, out))
	if string(got.Output) != `{"outcome":"answered","answers":{"q1":{"verdict":false,"optionNotes":[{"label":"N","note":"keep"}],"note":"why"}}}` {
		t.Fatalf("answer: %s", got.Output)
	}
	basic.await("serverRequest/resolved", func(m message) bool { return fieldOf(t, m.Params, "resolution") == "answered" })
	if len(basic.requests) != 0 {
		t.Fatal("unsupported deck sent to basic window")
	}
}

func checkDecisionOffer(t *testing.T, raw jsontext.Value, before time.Time) {
	t.Helper()
	var p rpc.ToolRequestUserInputParams
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.ExpiresAt < before.Add(5*time.Minute).UnixMilli() || p.ExpiresAt > time.Now().Add(5*time.Minute).UnixMilli() {
		t.Fatalf("deadline: %d", p.ExpiresAt)
	}
	checkCountdown(t, p, before)
	q := p.Questions[0]
	if q.Input != "boolean" || q.IsOther || q.Default == nil || q.Default.Picks[0] != "o2" || q.Options[1].ID != "o2" {
		t.Fatalf("offer: %s", raw)
	}
}

func checkCountdown(t *testing.T, offer rpc.ToolRequestUserInputParams, before time.Time) {
	t.Helper()
	received := time.Now()
	for _, skew := range []time.Duration{-24 * time.Hour, 24 * time.Hour} {
		client := received.Add(skew)
		end := client.Add(time.Duration(offer.ExpiresAt-offer.ServerTime) * time.Millisecond)
		remaining := end.Sub(client.Add(time.Second))
		if remaining > 299*time.Second || remaining < 299*time.Second-received.Sub(before)-time.Millisecond {
			t.Errorf("skew %v: countdown %v", skew, remaining)
		}
	}
}

func TestDecisionValidation(t *testing.T) {
	qs := testQuestionList()
	qs[0].MultiSelect = true
	for _, v := range []string{`{"q1":{"text":5}}`, `{"q1":{"picks":null}}`, `{"q1":false}`, `{"q2":{}}`, `{"q1":{"picks":["o1","o1"]}}`, `{"q1":{"picks":["o3"]}}`, `{"q1":{"text":"bad"}}`, `{"q1":{"note":"` + strings.Repeat("界", 2001) + `"}}`} {
		if _, problem := readDecisions(qs, []byte(`{"answers":`+v+`}`)); problem == nil {
			t.Errorf("accepted %.60s", v)
		}
	}
	reply, problem := readDecisions(qs, []byte(`{"answers":{"q1":{"picks":["o2","o1"],"other":"SQLite"}}}`))
	if problem != nil {
		t.Fatal(problem)
	}
	if got := asktool.Format(qs, reply); string(got.Output) != `{"outcome":"answered","answers":{"q1":{"selected":["Postgres","SQLite"],"other":"SQLite"}}}` {
		t.Fatalf("answer: %s", got.Output)
	}
}

func TestStructuredAskForbiddenOtherCorrection(t *testing.T) {
	for _, args := range []string{
		`{"questions":[{"header":"Name","question":"Which name?","input":"text"}]}`,
		`{"questions":[{"header":"Keep","question":"Keep drafts?","input":"boolean","options":[{"label":"Yes","description":"Keep"},{"label":"No","description":"Discard"}]}]}`,
	} {
		questions, err := asktool.Parse([]byte(args))
		if err != nil {
			t.Fatal(err)
		}
		_, problem := readDecisions(questions, []byte(`{"answers":{"q1":{"other":"private-draft"}}}`))
		if problem == nil || problem.field != "answers.q1.other" || problem.reason != "invalid_answer" || strings.Contains(problem.message, "private-draft") {
			t.Errorf("%s: forbidden Other correction = %#v", questions[0].Input, problem)
		}
	}
}

func TestStructuredAskReset(t *testing.T) {
	s := server{host: newDalgonaRig(t).host}
	for _, params := range []jsontext.Value{nil, []byte(`{}`)} {
		if _, err := s.negotiate(t.Context(), []byte(`{"capabilities":{"structuredAsk":true}}`)); err != nil || !s.structuredAsk.Load() {
			t.Fatal("structured offers not enabled", err)
		}
		if _, err := s.negotiate(t.Context(), params); err != nil || s.structuredAsk.Load() {
			t.Errorf("structured offers retained after %s: %v", params, err)
		}
	}
}

func TestStructuredAskSizeCorrection(t *testing.T) {
	questions := make([]asktool.Question, asktool.MaxQuestions)
	batch := make(map[string]asktool.Decision)
	full := strings.Repeat("界", asktool.MaxAnswer)
	for i := range questions {
		questions[i] = testQuestionList()[0]
		batch[asktool.QuestionID(i)] = asktool.Decision{Picks: []string{"o1"}, Note: full, OptionNotes: map[string]string{"o1": full}, Other: full}
		questions[i].MultiSelect = true
	}
	if _, problem := validateBatch(questions, batch); problem == nil || problem.field != "answers" {
		t.Fatalf("expected size correction, got %v", problem)
	}
}
