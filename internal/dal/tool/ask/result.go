package ask

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	TextNoClient       = "declined: no client could answer this question"
	TextSkipped        = "The user skipped the questions and has no preference. Choose for yourself and say which choice you made."
	TextCancelled      = "The user dismissed the questions without answering. Continue with your best judgment, or stop and say what you need if you cannot continue."
	TextInterrupted    = "interrupted: the user interrupted the turn before answering"
	TextRestarted      = "interrupted: the host restarted before the user answered"
	TextUnknownOutcome = "ask: unknown reply outcome"
)

func Answers(questions []Question, byID map[string][]string) [][]string {
	answers := make([][]string, len(questions))
	for i, question := range questions {
		answers[i] = answerFor(question, byID[QuestionID(i)])
	}
	return answers
}

func answerFor(question Question, raw []string) []string {
	picked := map[string]bool{}
	seen := map[string]bool{}
	var typed []string
	for _, value := range raw {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		if question.hasLabel(value) {
			picked[value] = true
		} else {
			typed = append(typed, value)
		}
	}
	var answer []string
	for _, option := range question.Options {
		if picked[option.Label] {
			answer = append(answer, option.Label)
		}
	}
	answer = append(answer, typed...)
	limit := 1
	if question.MultiSelect {
		limit = len(question.Options) + 1
	}
	return answer[:min(len(answer), limit)]
}

func CheckAnswers(byID map[string][]string) *textinput.Error {
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		for i, text := range byID[id] {
			field := textinput.Field{Name: "answers." + id + ".answers[" + strconv.Itoa(i) + "]", MaxScalars: MaxAnswer}
			if textErr, ok := errors.AsType[*textinput.Error](field.Check(text)); ok {
				return textErr
			}
		}
	}
	return nil
}

func Format(questions []Question, reply Reply) tool.Result {
	switch reply.Outcome {
	case OutcomeAnswered:
		return decisionResult(questions, reply)
	case OutcomeCancelled:
		return tool.Result{Output: []byte(TextCancelled), OK: true}
	case OutcomeNoClient:
		return tool.Result{Output: []byte(TextNoClient)}
	case OutcomeInterrupted:
		return tool.Result{Output: []byte(TextInterrupted)}
	case OutcomeFailed:
		return declined(reply.Detail)
	case OutcomeTimedOut:
		return decisionResult(questions, reply)
	default:
		return tool.Result{Output: []byte(TextUnknownOutcome)}
	}
}

func declined(detail string) tool.Result {
	return tool.Result{Output: []byte("declined: " + detail)}
}

func decisionResult(questions []Question, reply Reply) tool.Result {
	var out strings.Builder
	timeout := reply.Outcome == OutcomeTimedOut
	if timeout {
		out.WriteString(`{"outcome":"timed_out","defaults":{`)
	} else {
		out.WriteString(`{"outcome":"answered","answers":{`)
	}
	answered := false
	for i, q := range questions {
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString(textinput.Quote(QuestionID(i)) + ":")
		d := reply.decision(q, i)
		answered = d.write(&out, q, timeout) || answered
	}
	if !timeout && !answered {
		return tool.Result{Output: []byte(TextSkipped), OK: true}
	}
	out.WriteString("}}")
	return tool.Result{Output: []byte(out.String()), OK: true}
}

func (r Reply) decision(q Question, i int) Decision {
	if r.Outcome == OutcomeTimedOut {
		return q.Default()
	}
	if i < len(r.Decisions) {
		return r.Decisions[i]
	}
	var d Decision
	if i >= len(r.Answers) {
		return d
	}
	for _, v := range answerFor(q, r.Answers[i]) {
		j := slices.IndexFunc(q.Options, func(o Option) bool { return o.Label == v })
		switch {
		case j >= 0:
			d.Picks = append(d.Picks, OptionID(j))
		case len(q.Options) == 0:
			d.Text = v
		default:
			d.Other = v
		}
	}
	return d
}

func (d Decision) write(out *strings.Builder, q Question, timeout bool) bool {
	fields := d.selection(q)
	if d.Text != "" {
		fields = append(fields, `"text":`+textinput.Quote(d.Text))
	}
	if d.Other != "" {
		fields = append(fields, `"other":`+textinput.Quote(d.Other))
	}
	answered := len(fields) > 0
	if !answered {
		status := "skipped"
		if timeout {
			status = "no answer"
		}
		fields = append(fields, `"status":`+textinput.Quote(status))
	}
	if d.Note != "" {
		fields = append(fields, `"note":`+textinput.Quote(d.Note))
	}
	out.WriteByte('{')
	out.WriteString(strings.Join(fields, ","))
	out.WriteByte('}')
	return answered || d.Note != ""
}

func (d Decision) selection(q Question) []string {
	var labels, notes, fields []string
	for i, opt := range q.Options {
		id := OptionID(i)
		if !slices.Contains(d.Picks, id) {
			continue
		}
		label := textinput.Quote(opt.Label)
		if q.Input == "boolean" {
			fields = append(fields, `"verdict":`+strconv.FormatBool(i == 0))
		} else {
			labels = append(labels, label)
		}
		if note := d.OptionNotes[id]; note != "" {
			notes = append(notes, `{"label":`+label+`,"note":`+textinput.Quote(note)+`}`)
		}
	}
	if len(labels) > 0 {
		fields = append(fields, `"selected":[`+strings.Join(labels, ",")+`]`)
	}
	if len(notes) > 0 {
		fields = append(fields, `"optionNotes":[`+strings.Join(notes, ",")+`]`)
	}
	return fields
}
