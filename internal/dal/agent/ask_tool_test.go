package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	"github.com/gosuda/dalgona/internal/dal/tool/read"
)

const askFeatureArgs = `{"questions":[{"header":"Database","question":"Which database should the service use?","options":[{"label":"SQLite","description":"One file, no server to run."},{"label":"Postgres","description":"A server with replication.","preview":"services:\n  db:\n    image: postgres:17"}]},{"header":"Features","question":"Which features ship first?","multi_select":true,"options":[{"label":"Search","description":"Full-text search."},{"label":"Export","description":"CSV export."},{"label":"Sync","description":"Two-way sync."}]},{"header":"Name","question":"What should the service be called?"}]}`

func requestToolNames(request map[string]any) []string {
	var names []string
	tools, _ := request["tools"].([]any)
	for _, item := range tools {
		if object, ok := item.(map[string]any); ok {
			name, _ := object["name"].(string)
			names = append(names, name)
		}
	}
	return names
}

func TestAskToolAnswerReachesModel(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(calls(call{id: "q1", name: "ask", args: askFeatureArgs}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	h.submit(thread, "ask me")
	prompt := nextQuestionUpdate(t, updates, false)
	answer := asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{"Postgres"}, {"Search", "Export"}, {"ledger-svc"}}}
	if err := thread.AnswerQuestion(prompt.RequestID, answer); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	h.waitIdle(thread)
	want := `{"outcome":"answered","answers":{"q1":{"selected":["Postgres"]},"q2":{"selected":["Search","Export"]},"q3":{"text":"ledger-svc"}}}`
	raw := h.journalBytes(thread.ID())
	if strings.Contains(raw, "ledger-svc") || strings.Contains(raw, "Postgres") || strings.Contains(raw, "Which database") {
		t.Fatal("private ask payload reached the journal")
	}
	if got := callOutputs(h.model.request(1))["q1"]; got != want {
		t.Fatalf("ask output = %q, want %q", got, want)
	}
	thread.privateDecisions.Range(func(_, _ any) bool {
		t.Error("private payload retained after turn completion")
		return false
	})
	closeThread(t, thread)
	resumed := resumeOrFail(t, h.host, thread.ID())
	h.model.push(text("done"))
	h.submit(resumed, "continue")
	h.waitIdle(resumed)
	if got := callOutputs(h.model.request(2))["q1"]; got != "Private question closed." {
		t.Errorf("replayed answer: %q", got)
	}
}

func TestAskToolArgumentsReachTheToolUnrepaired(t *testing.T) {
	t.Parallel()
	const question = `{"header":"Name","question":"What should the service be called?"}`
	cases := []struct {
		name, args, want string
		prefix           bool
	}{
		{name: "unknown top-level member", args: `{"questions":[` + question + `],"extra":1}`, want: `ask: unknown field "extra"`},
		{name: "unknown question member", args: `{"questions":[{"header":"Name","question":"What?","extra":1}]}`, want: `ask: unknown field "extra"`},
		{name: "array arguments", args: `[` + question + `]`, want: "ask: arguments do not match the schema: ", prefix: true},
		{name: "questions of the wrong type", args: `{"questions":"one"}`, want: "ask: arguments do not match the schema: ", prefix: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.model.push(calls(call{id: "q1", name: "ask", args: test.args}), text("done"))
			thread := h.start()
			updates := thread.Subscribe()
			h.submit(thread, "ask me")
			h.waitIdle(thread)
			got := callOutputs(h.model.request(1))["q1"]
			if got != test.want && (!test.prefix || !strings.HasPrefix(got, test.want)) {
				t.Fatalf("ask output = %q, want %q", got, test.want)
			}
			requireNoQuestionUpdate(t, updates)
		})
	}
}

func TestAskToolDeclinesWithoutClient(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(calls(call{id: "q1", name: "ask", args: askFeatureArgs}), text("done"))
	thread := h.start()
	h.submit(thread, "ask me")
	h.waitIdle(thread)
	if got := callOutputs(h.model.request(1))["q1"]; got != asktool.TextNoClient {
		t.Fatalf("ask output = %q, want %q", got, asktool.TextNoClient)
	}
}

func TestAskToolOnlyOnTopLevelThreads(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	script := newChildScript(map[string][]response{
		"child a": {calls(call{id: "qc", name: "ask", args: askFeatureArgs}), yieldData("ya", `"A"`)},
	})
	h.model.route = script.route
	h.model.push(calls(call{id: "ta", name: "task", args: `{"prompt":"child a"}`}), text("parent done"))
	h.idleThread("spawn")
	var parentTools, childTools []string
	var childOutputs map[string]string
	for i := range h.model.count() {
		request := h.model.request(i)
		prompts := userTexts(request)
		switch {
		case slices.Contains(prompts, "spawn") && parentTools == nil:
			parentTools = requestToolNames(request)
		case slices.Contains(prompts, "child a"):
			if childTools == nil {
				childTools = requestToolNames(request)
			}
			childOutputs = callOutputs(request)
		}
	}
	if !slices.Contains(parentTools, asktool.Name) {
		t.Fatalf("parent tools = %v, want ask", parentTools)
	}
	if slices.Contains(childTools, asktool.Name) {
		t.Fatalf("child tools = %v, want no ask", childTools)
	}
	if out := childOutputs["qc"]; !strings.Contains(out, "Tool ask not found") {
		t.Fatalf("child ask output = %q, want Tool ask not found", out)
	}
}

func TestAskToolAbsentFromAdvisorThread(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	parent := h.start()
	advisor, err := h.host.Start(t.Context(), ThreadSpec{
		Parent: parent.ID(), Advisor: "advisor", Tools: []tool.Tool{read.New()}, System: "advisor prompt",
	})
	if err != nil {
		t.Fatal(err)
	}
	h.submit(advisor, "review")
	h.waitIdle(advisor)
	tools := requestToolNames(h.model.request(0))
	if !slices.Contains(tools, "read") || slices.Contains(tools, asktool.Name) {
		t.Fatalf("advisor tools = %v, want read and no ask", tools)
	}
}

func TestAskToolInDal(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) { h.cfg.Config.Product = config.ProductDal })
	h.idleThread("hi")
	if tools := requestToolNames(h.model.request(0)); !slices.Contains(tools, asktool.Name) {
		t.Fatalf("dal tools = %v, want ask", tools)
	}
}

func TestAskQuestionTextIsMasked(t *testing.T) {
	t.Parallel()
	const secret = "token-abcdefgh1234"
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	thread := h.start()
	updates := thread.Subscribe()
	questions := []asktool.Question{{
		Header: secret,
		Text:   "Which key? " + secret,
		Options: []asktool.Option{
			{Label: secret, Description: "the key " + secret, Preview: "key = " + secret},
			{Label: "none", Description: "no key"},
		},
	}}
	results := askAsync(t.Context(), thread, questions)
	prompt := nextQuestionUpdate(t, updates, false)
	offered := prompt.Questions[0]
	fields := map[string]string{
		"header":      offered.Header,
		"question":    offered.Text,
		"label":       offered.Options[0].Label,
		"description": offered.Options[0].Description,
		"preview":     offered.Options[0].Preview,
	}
	for name, value := range fields {
		if strings.Contains(value, secret) || !strings.Contains(value, "{{secret:") {
			t.Errorf("%s = %q, want only a placeholder", name, value)
		}
	}
	if err := thread.AnswerQuestion(prompt.RequestID, asktool.Reply{Outcome: asktool.OutcomeCancelled}); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	waitQuestionResult(t, results)
}

func TestAskBatchVisibility(t *testing.T) {
	h := newHarness(t)
	thread := h.start()
	err := askErr(t.Context(), thread, func(a *actor) error {
		_, err := a.append(t.Context(),
			event.TurnStarted{TurnID: "t"},
			event.UserMessage{ItemID: "u", TurnID: "t", Kind: "prompt", Text: "ask"},
			event.AssistantMessage{ItemID: "a", TurnID: "t", StopReason: "tool_calls", ToolCalls: []event.ToolCall{{ID: "q", Name: "ask", Args: []byte(askFeatureArgs)}}},
			event.ToolStarted{CallID: "q", TurnID: "t", Tool: "ask", Class: "read", Args: []byte(`{}`)},
			event.ToolCompleted{CallID: "q", OK: true, Output: "private answer", Recovered: "none"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	v, err := thread.view(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	last := v.records[len(v.records)-1]
	if last.Event.(event.ToolCompleted).Output != "Private question closed." || strings.Contains(h.journalBytes(thread.ID()), "private answer") {
		t.Error("public batch disclosed the answer")
	}
	if item, ok := thread.privateDecisions.Load(last.Seq); !ok || item.(event.ToolCompleted).Output != "private answer" {
		t.Error("active model lost private answer")
	}
	closeThread(t, thread)
	thread.privateDecisions.Range(func(_, _ any) bool {
		t.Error("closed thread retained private payload")
		return false
	})
}

func TestAskMaximumDeckProjection(t *testing.T) {
	h := newHarness(t)
	w := worker{t: h.start()}
	full := strings.Repeat("界", asktool.MaxAnswer)
	var questions []asktool.Question
	reply := asktool.Reply{Outcome: asktool.OutcomeAnswered}
	for range asktool.MaxQuestions {
		q := asktool.Question{MultiSelect: true, Header: "H", Text: "Which?"}
		d := asktool.Decision{Note: full, Other: full, OptionNotes: map[string]string{}}
		for i := range asktool.MaxOptions {
			id := asktool.OptionID(i)
			q.Options = append(q.Options, asktool.Option{Label: id, Description: "choice"})
			d.Picks = append(d.Picks, id)
			d.OptionNotes[id] = full
		}
		questions = append(questions, q)
		reply.Decisions = append(reply.Decisions, d)
	}
	p := prepared{call: event.ToolCall{Name: "ask"}}
	got, spill, err := w.projectResult(t.Context(), &p, asktool.Format(questions, reply), nil)
	if err != nil || spill != nil || len(got) > event.MaxInlineBytes || !strings.Contains(got, "64 KiB") {
		t.Fatalf("oversize projection: %d bytes, spill %v, error %v", len(got), spill, err)
	}
}
