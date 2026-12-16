package rpcserver

import (
	"encoding/json/jsontext"
	"errors"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func needsStructuredAsk(questions []asktool.Question) bool {
	for _, q := range questions {
		if q.Editor != (asktool.Editor{}) || slices.ContainsFunc(q.Options, func(o asktool.Option) bool { return o.Recommended }) {
			return true
		}
	}
	return false
}

func (s *server) supportsDecision(prompt agent.QuestionPrompt) bool {
	return s.structuredAsk.Load() && len(prompt.Questions) > 0 && prompt.Questions[0].ModelAsk
}

func (q *questionAsk) addDecisionFields(prompt agent.QuestionPrompt) {
	q.params.ExpiresAt = prompt.ExpiresAt.UnixMilli()
	for i, question := range q.questions {
		item := &q.params.Questions[i]
		item.Input, item.Context, item.Placeholder = question.Input, question.Context, question.Placeholder
		item.Min, item.Max = question.Min, question.Max
		def := question.Default()
		item.Default = &rpc.QuestionDefault{Picks: def.Picks, Text: def.Text}
		for j := range item.Options {
			item.Options[j].ID = asktool.OptionID(j)
		}
	}
}

type correction struct{ field, reason, message string }

func (c *correction) Error() string { return c.message }

func readDecisions(questions []asktool.Question, result jsontext.Value) (asktool.Reply, *correction) {
	if len(result) > 1<<20 {
		return asktool.Reply{}, &correction{"answers", "invalid_answer", "Reduce the answer to at most 1 MiB and submit again."}
	}
	var batch map[string]asktool.Decision
	field := "answers"
	err := decodeParams(result, func(name string, d *jsontext.Decoder) error {
		if name != "answers" || d.PeekKind() != '{' {
			return errors.New("expected answers object")
		}
		batch = make(map[string]asktool.Decision, len(questions))
		return rpc.ReadMembers(d, func(id string, d *jsontext.Decoder) error {
			answer, path, err := readDecision(id, d)
			if err != nil {
				field = path
				return err
			}
			batch[id] = answer
			return nil
		})
	})
	if err != nil || batch == nil {
		return asktool.Reply{}, &correction{field, "invalid_answer", "Check the answer format and submit again."}
	}
	if len(batch) == 0 {
		return asktool.Reply{Outcome: asktool.OutcomeCancelled}, nil
	}
	return validateBatch(questions, batch)
}

func readDecision(id string, d *jsontext.Decoder) (asktool.Decision, string, error) {
	var answer asktool.Decision
	if len(id) != 2 || id[0] != 'q' || id[1] < '1' || id[1] > '0'+asktool.MaxQuestions {
		return answer, "answers", errors.New("unknown question")
	}
	path := "answers." + id
	if d.PeekKind() != '{' {
		return answer, path, errors.New("expected answer object")
	}
	err := rpc.ReadMembers(d, func(key string, d *jsontext.Decoder) error {
		err := readDecisionField(&answer, key, d)
		if err != nil {
			switch key {
			case "picks", "text", "other", "note", "optionNotes":
				path += "." + key
			}
		}
		return err
	})
	return answer, path, err
}

func readDecisionField(a *asktool.Decision, key string, d *jsontext.Decoder) error {
	switch key {
	case "picks":
		if d.PeekKind() != '[' {
			return errors.New("expected picks array")
		}
		return rpc.ReadArray(d, func() error { v, err := requiredString(d); a.Picks = append(a.Picks, v); return err })
	case "optionNotes":
		if d.PeekKind() != '{' {
			return errors.New("expected optionNotes object")
		}
		a.OptionNotes = map[string]string{}
		return rpc.ReadMembers(d, func(id string, d *jsontext.Decoder) error {
			v, err := requiredString(d)
			a.OptionNotes[id] = v
			return err
		})
	case "text", "other", "note":
		target := map[string]*string{"text": &a.Text, "other": &a.Other, "note": &a.Note}[key]
		v, err := requiredString(d)
		*target = v
		return err
	default:
		return errors.New("unknown answer field")
	}
}

func requiredString(d *jsontext.Decoder) (string, error) {
	if d.PeekKind() != '"' {
		return "", errors.New("expected a string")
	}
	return rpc.ReadString(d)
}

func validateBatch(questions []asktool.Question, batch map[string]asktool.Decision) (asktool.Reply, *correction) {
	out := asktool.Reply{Outcome: asktool.OutcomeAnswered, Decisions: make([]asktool.Decision, len(questions))}
	for i, q := range questions {
		id := asktool.QuestionID(i)
		a, ok := batch[id]
		if !ok || len(batch) != len(questions) {
			return asktool.Reply{}, &correction{"answers", "invalid_answer", "Submit one answer for each question or dismiss the batch."}
		}
		if problem := checkDecision(q, a, "answers."+id); problem != nil {
			return asktool.Reply{}, problem
		}
		out.Decisions[i] = a
	}
	if len(asktool.Format(questions, out).Output) > event.MaxInlineBytes {
		return asktool.Reply{}, &correction{"answers", "invalid_answer", "Shorten the answer and notes to fit 64 KiB and submit again."}
	}
	return out, nil
}

func checkDecision(q asktool.Question, a asktool.Decision, path string) *correction {
	if problem := checkPicks(q, a, path); problem != nil {
		return problem
	}
	if len(q.Options) > 0 && a.Text != "" {
		return &correction{path + ".text", "invalid_answer", "Choose an offered option or skip this question."}
	}
	for key, value := range map[string]string{"text": a.Text, "other": a.Other, "note": a.Note} {
		if problem := checkEntry(path+"."+key, value); problem != nil {
			return problem
		}
	}
	if problem := checkOptionNotes(a, path); problem != nil {
		return problem
	}
	if err := q.CheckValue(a.Text); err != nil {
		return &correction{path + ".text", "invalid_answer", err.Error()}
	}
	return nil
}

func checkOptionNotes(a asktool.Decision, path string) *correction {
	for id, note := range a.OptionNotes {
		if !slices.Contains(a.Picks, id) {
			return &correction{path + ".optionNotes", "invalid_answer", "Attach each note to a selected option."}
		}
		if problem := checkEntry(path+".optionNotes."+id, note); problem != nil {
			return problem
		}
	}
	return nil
}

func checkEntry(path, value string) *correction {
	field := textinput.Field{Name: path, MaxScalars: asktool.MaxAnswer}
	if err, ok := errors.AsType[*textinput.Error](field.Check(value)); ok {
		return &correction{path, string(err.Reason), err.Error()}
	}
	return nil
}

func checkPicks(q asktool.Question, a asktool.Decision, path string) *correction {
	count := len(a.Picks)
	if a.Other != "" {
		if q.NoOther || len(q.Options) == 0 {
			return &correction{path + ".other", "invalid_answer", "remove Other from this question"}
		}
		count++
	}
	if !q.MultiSelect && count > 1 {
		return &correction{path + ".picks", "invalid_answer", "choose only one answer"}
	}
	matched := 0
	for i := range q.Options {
		if slices.Contains(a.Picks, asktool.OptionID(i)) {
			matched++
		}
	}
	if matched != len(a.Picks) {
		return &correction{path + ".picks", "invalid_answer", "choose each offered option at most once"}
	}
	return nil
}
