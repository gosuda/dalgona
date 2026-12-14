package ask

import (
	"context"
	"encoding/json/jsontext"
	"strconv"
	"time"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

const Name = "ask"

const Timeout = 5 * time.Minute

const (
	MaxQuestions    = 4
	MinOptions      = 2
	MaxOptions      = 6
	MaxHeader       = 30
	MaxQuestion     = 500
	MaxLabel        = 80
	MaxDescription  = 300
	MaxPreview      = 2000
	MaxPreviewLines = 40
	MaxAnswer       = 2000
)

const description = `Ask 1 to 4 short questions only for a preference or missing requirement the user owns. Never ask for permission to run tools. Prefer a 12-character header. Describe each choice's consequence. Use context or option preview for plain-text comparisons. Ordinary choices always include Other, so never add it. Use multi_select for several picks. Omit options for free text or an editor. Range needs min < max. A boolean deck contains only two-option boolean questions, true first and false second. Users can skip and add notes.
After 5 minutes, timed_out reports defaults, not user answers or permission. Mark safe defaults with recommended: true (several only for multi_select), or supply an editor value. Unmarked choices, including boolean questions, and empty editors get no answer. Answered JSON uses q1, q2 in order. State assumptions after skips, dismissal or no client.
Choice: {"questions":[{"header":"Storage","question":"Where?","options":[{"label":"Disk","description":"Survives restart."},{"label":"Memory","description":"Clears on exit.","recommended":true}]}]}
Deck: {"questions":[{"header":"Cleanup","question":"Remove drafts?","input":"boolean","options":[{"label":"Yes","description":"Delete drafts."},{"label":"No","description":"Keep drafts."}]}]}`

const schema = `{"type":"object","properties":{"questions":{"type":"array","minItems":1,"maxItems":4,"items":{"type":"object","properties":{"header":{"type":"string","minLength":1,"maxLength":30},"question":{"type":"string","minLength":1,"maxLength":500},"context":{"type":"string","maxLength":2000},"input":{"type":"string","enum":["text","textarea","number","range","date","email","url","boolean"]},"placeholder":{"type":"string","maxLength":80},"value":{"type":"string","maxLength":2000},"min":{"type":"number"},"max":{"type":"number"},"options":{"type":"array","minItems":2,"maxItems":6,"items":{"type":"object","properties":{"label":{"type":"string","minLength":1,"maxLength":80},"description":{"type":"string","minLength":1,"maxLength":300},"preview":{"type":"string","maxLength":2000},"recommended":{"type":"boolean"}},"required":["label","description"],"additionalProperties":false}},"multi_select":{"type":"boolean"}},"required":["header","question"],"additionalProperties":false}}},"required":["questions"],"additionalProperties":false}`

type Option struct {
	Label       string
	Description string
	Preview     string
	Recommended bool
}

type Question struct {
	Editor
	Header      string
	Text        string
	Options     []Option
	MultiSelect bool
	NoOther     bool
	ModelAsk    bool
}

type Outcome int

const (
	OutcomeAnswered Outcome = iota + 1
	OutcomeCancelled
	OutcomeNoClient
	OutcomeInterrupted
	OutcomeFailed
	OutcomeTimedOut
)

type Reply struct {
	Outcome   Outcome
	Answers   [][]string
	Detail    string
	Decisions []Decision
	Offered   []Question
}

type Asker interface {
	Ask(ctx context.Context, callID string, questions []Question) (Reply, error)
}

type Tool struct{ asker Asker }

func New(asker Asker) Tool { return Tool{asker: asker} }

func QuestionID(index int) string { return "q" + strconv.Itoa(index+1) }

func (Tool) Spec() tool.Spec {
	return tool.Spec{Name: Name, Description: description, Schema: jsontext.Value(schema), Serial: true}
}

func (Tool) Class() tool.Class { return tool.ClassRead }

func (t Tool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	questions, err := Parse(call.Args)
	if err != nil {
		return tool.Result{}, err
	}
	for i := range questions {
		questions[i].ModelAsk = true
	}
	reply, err := t.asker.Ask(ctx, call.ID, questions)
	if err != nil {
		return tool.Result{Failure: tool.MachineryFailure(ctx, err)}, err
	}
	if reply.Offered != nil {
		questions = reply.Offered
	}
	return Format(questions, reply), nil
}

func (q Question) hasLabel(text string) bool {
	for _, option := range q.Options {
		if option.Label == text {
			return true
		}
	}
	return false
}
