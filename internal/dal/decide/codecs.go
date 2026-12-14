package decide

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var googleQuestionID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func googleIDs(questions map[string]Question) (map[string]Question, map[string]string) {
	for name := range questions {
		if googleQuestionID.MatchString(name) {
			continue
		}
		wire := make(map[string]Question, len(questions))
		names := make(map[string]string, len(questions))
		for i, id := range slices.Sorted(maps.Keys(questions)) {
			key := "q" + strconv.Itoa(i)
			wire[key] = questions[id]
			names[key] = id
		}
		return wire, names
	}
	return questions, nil
}

func (v Vendor) batches(questions map[string]Question) ([]map[string]Question, error) {
	if len(questions) == 0 {
		return nil, errors.New("decisions: a question is required")
	}
	single := len(questions) <= v.limit && v.ID != "baseten"
	if !single || v.codec != systemOne {
		for name, q := range questions {
			if err := validateQuestion(q); err != nil {
				return nil, fmt.Errorf("question %q: %w", name, err)
			}
		}
	}
	if single {
		return []map[string]Question{questions}, nil
	}
	return v.splitBatches(questions)
}

func (v Vendor) splitBatches(questions map[string]Question) ([]map[string]Question, error) {
	var batches []map[string]Question
	var batch map[string]Question
	options := 0
	for _, name := range slices.Sorted(maps.Keys(questions)) {
		q, err := v.prepareQuestion(questions[name])
		if err != nil {
			return nil, fmt.Errorf("question %q: %w", name, err)
		}
		cost, err := v.optionCost(q)
		if err != nil {
			return nil, err
		}
		if cost > 512 {
			return nil, fmt.Errorf("question %q exceeds 512 options", name)
		}
		if batch == nil || len(batch) == v.limit || options+cost > 512 {
			batch = make(map[string]Question)
			batches = append(batches, batch)
			options = 0
		}
		batch[name] = q
		options += cost
	}
	return batches, nil
}

func (v Vendor) prepareQuestion(q Question) (Question, error) {
	var err error
	switch {
	case v.codec == openAI && q.Type == TypeChoice:
		q.Criteria, err = openAIChoices(q.Criteria)
	case v.codec == openAI && q.Type == TypeScore:
		q.Criteria, err = openAIScoreLevels(q.Criteria)
	case v.codec != systemOne && q.Type == TypeNoul && q.Criteria != nil:
		q.Criteria, err = objectCriteria(q.Criteria)
	}
	return q, err
}

func openAIChoices(raw any) (map[string]string, error) {
	choices, err := objectCriteria(raw)
	if err != nil {
		return nil, err
	}
	if len(choices) < 2 || len(choices) > 255 {
		return nil, errors.New("OpenAI requires 2 to 255 choices")
	}
	return choices, nil
}

func openAIScoreLevels(raw any) ([]string, error) {
	levels, err := scoreLevels(raw)
	if err != nil {
		return nil, err
	}
	if len(levels) < 2 || len(levels) > 10 {
		return nil, errors.New("OpenAI requires 2 to 10 score levels")
	}
	return levels, nil
}

func (v Vendor) optionCost(q Question) (int, error) {
	if v.ID != "baseten" {
		return 0, nil
	}
	switch q.Type {
	case TypeNoul:
		return 2, nil
	case TypeScore:
		return scoreCriteriaLength(q.Criteria)
	case TypeChoice:
		choices, err := objectCriteria(q.Criteria)
		return len(choices), err
	default:
		return 0, fmt.Errorf("unsupported question type %q", q.Type)
	}
}

func objectCriteria(raw any) (map[string]string, error) {
	if values, ok := raw.(map[string]string); ok {
		return values, nil
	}
	values := make(map[string]string)
	err := members(jsontext.NewDecoder(bytes.NewReader(raw.(jsontext.Value))), func(name string, d *jsontext.Decoder) error {
		value, err := readStringToken(d)
		values[name] = value
		return err
	})
	return values, err
}

func scoreLevels(raw any) ([]string, error) {
	if values, ok := raw.([]string); ok {
		return values, nil
	}
	d := jsontext.NewDecoder(bytes.NewReader(raw.(jsontext.Value)))
	if err := readKind(d, jsontext.KindBeginArray); err != nil {
		return nil, err
	}
	var values []string
	for d.PeekKind() != jsontext.KindEndArray {
		value, err := readStringToken(d)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func (v Vendor) encode(model string, state jsontext.Value, questions map[string]Question) ([]byte, error) {
	if v.codec == systemOne {
		return encodeAsk(model, state, questions)
	}
	if err := validateState(state); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	w := questionWriter{enc: jsontext.NewEncoder(&out)}
	w.token(jsontext.BeginObject)
	w.field("model", model)
	if state.Kind() == jsontext.KindString {
		if err := writeNameValue(w.enc, "input", state); err != nil {
			return nil, err
		}
	} else {
		w.field("input", string(state))
	}
	w.token(jsontext.String("questions"))
	if v.codec == gemini {
		w.googleQuestions(questions)
	} else {
		w.openAIQuestions(questions)
	}
	w.token(jsontext.EndObject)
	return out.Bytes(), w.err
}

type questionWriter struct {
	enc *jsontext.Encoder
	err error
}

func (w *questionWriter) token(t jsontext.Token) {
	if w.err == nil {
		w.err = w.enc.WriteToken(t)
	}
}

func (w *questionWriter) field(name, value string) {
	if w.err == nil {
		w.err = writeNameToken(w.enc, name, jsontext.String(value))
	}
}

func (w *questionWriter) googleQuestions(questions map[string]Question) {
	w.token(jsontext.BeginObject)
	for _, name := range slices.Sorted(maps.Keys(questions)) {
		q := questions[name]
		if q.Type == TypeNoul && q.Criteria != nil {
			criteria, err := objectCriteria(q.Criteria)
			if err != nil {
				w.err = err
				return
			}
			q.Criteria = map[string]string{"true_description": criteria["true"], "false_description": criteria["false"]}
		}
		w.token(jsontext.String(name))
		if w.err == nil {
			w.err = writeQuestion(w.enc, q)
		}
	}
	w.token(jsontext.EndObject)
}

func (w *questionWriter) openAIQuestions(questions map[string]Question) {
	w.token(jsontext.BeginArray)
	for _, name := range slices.Sorted(maps.Keys(questions)) {
		q := questions[name]
		w.token(jsontext.BeginObject)
		w.field("name", name)
		if q.Type == TypeNoul {
			w.field("type", "predicate")
			q.Instructions = w.predicateInstructions(q)
		} else {
			w.field("type", string(q.Type))
			w.openAIOptions(q)
		}
		w.field("instructions", q.Instructions)
		w.token(jsontext.EndObject)
	}
	w.token(jsontext.EndArray)
}

func (w *questionWriter) predicateInstructions(q Question) string {
	if q.Criteria == nil {
		return q.Instructions
	}
	criteria, err := objectCriteria(q.Criteria)
	if err != nil {
		w.err = err
		return ""
	}
	return q.Instructions + "\nTrue: " + criteria["true"] + "\nFalse: " + criteria["false"]
}

func (w *questionWriter) openAIOptions(q Question) {
	if q.Type == TypeScore {
		w.openAILevels(q)
		return
	}
	choices, err := openAIChoices(q.Criteria)
	if err != nil {
		w.err = err
		return
	}
	w.token(jsontext.String("choices"))
	w.token(jsontext.BeginArray)
	for _, value := range slices.Sorted(maps.Keys(choices)) {
		w.token(jsontext.BeginObject)
		w.field("value", value)
		w.field("description", choices[value])
		w.token(jsontext.EndObject)
	}
	w.token(jsontext.EndArray)
}

func (w *questionWriter) openAILevels(q Question) {
	levels, err := openAIScoreLevels(q.Criteria)
	if err != nil {
		w.err = err
		return
	}
	w.token(jsontext.String("levels"))
	w.token(jsontext.BeginArray)
	for i, description := range levels {
		w.token(jsontext.BeginObject)
		w.field("label", strconv.Itoa(i))
		w.field("description", description)
		w.token(jsontext.EndObject)
	}
	w.token(jsontext.EndArray)
}

func members(d *jsontext.Decoder, field func(string, *jsontext.Decoder) error) error {
	if err := readKind(d, jsontext.KindBeginObject); err != nil {
		return err
	}
	for d.PeekKind() != jsontext.KindEndObject {
		name, err := readStringToken(d)
		if err != nil {
			return err
		}
		if err := field(name, d); err != nil {
			return err
		}
	}
	return readKind(d, jsontext.KindEndObject)
}

func decodeWorkersAI(d *jsontext.Decoder, questions map[string]Question) (map[string]Answer, error) {
	var wire map[string]wireAnswer
	err := members(d, func(name string, d *jsontext.Decoder) error {
		if name == "success" {
			return readKind(d, jsontext.KindTrue)
		}
		if name != "result" {
			return d.SkipValue()
		}
		if err := readKind(d, jsontext.KindBeginObject); err != nil {
			return err
		}
		var err error
		wire, err = readDecisionFields(d)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := requireEOF(d); err != nil {
		return nil, err
	}
	return convertAnswers(wire, questions)
}

func decodeOpenAI(d *jsontext.Decoder, questions map[string]Question) (map[string]Answer, error) {
	wire := make(map[string]wireAnswer, len(questions))
	err := members(d, func(name string, d *jsontext.Decoder) error {
		if name != "answers" {
			return d.SkipValue()
		}
		if err := readKind(d, jsontext.KindBeginArray); err != nil {
			return err
		}
		for d.PeekKind() != jsontext.KindEndArray {
			id, answer, err := openAIAnswer(d)
			if err != nil {
				return err
			}
			if _, seen := wire[id]; seen {
				return fmt.Errorf("duplicate answer %q", id)
			}
			wire[id] = answer
		}
		return readKind(d, jsontext.KindEndArray)
	})
	if err != nil {
		return nil, err
	}
	if err := requireEOF(d); err != nil {
		return nil, err
	}
	return convertAnswers(wire, questions)
}

func openAIAnswer(d *jsontext.Decoder) (string, wireAnswer, error) {
	var id string
	var answer wireAnswer
	err := members(d, func(key string, d *jsontext.Decoder) error {
		var err error
		switch key {
		case "name":
			id, err = readStringToken(d)
		case "probability":
			value, readErr := readNumberToken(d)
			answer.noul = &value
			return readErr
		case "probabilities":
			answer.probabilities, err = openAIProbabilities(d)
		case "type", "choice", "score", "confidence":
			err = readAnswerField(d, key, &answer)
		default:
			err = d.SkipValue()
		}
		return err
	})
	if typeErr := answer.normalizeOpenAIType(); typeErr != nil {
		return id, answer, typeErr
	}
	return id, answer, err
}

func (w *wireAnswer) normalizeOpenAIType() error {
	switch w.typeName {
	case "refusal":
		return ErrRefusal
	case "predicate":
		w.typeName = string(TypeNoul)
	case "choice", "score":
	default:
		return errors.New("invalid decision answer type")
	}
	return nil
}

func openAIProbabilities(d *jsontext.Decoder) (map[string]float64, error) {
	if err := readKind(d, jsontext.KindBeginArray); err != nil {
		return nil, err
	}
	out := make(map[string]float64)
	for d.PeekKind() != jsontext.KindEndArray {
		value, probability, err := openAIProbability(d)
		if err != nil {
			return nil, err
		}
		if _, duplicate := out[value]; duplicate {
			return nil, errors.New("duplicate probability")
		}
		out[value] = probability
	}
	return out, readKind(d, jsontext.KindEndArray)
}

func probabilityKey(d *jsontext.Decoder) (string, error) {
	token, err := d.ReadToken()
	if err != nil {
		return "", err
	}
	if token.Kind() != jsontext.KindNumber && token.Kind() != jsontext.KindString {
		return "", errors.New("invalid probability value")
	}
	return token.String(), nil
}

func openAIProbability(d *jsontext.Decoder) (string, float64, error) {
	var value string
	probability := -1.0
	err := members(d, func(key string, d *jsontext.Decoder) error {
		var err error
		switch key {
		case "value":
			value, err = probabilityKey(d)
		case "probability":
			probability, err = readNumberToken(d)
		default:
			err = d.SkipValue()
		}
		return err
	})
	if strings.TrimSpace(value) == "" || probability < 0 || probability > 1 {
		return "", 0, errors.New("invalid decision probability")
	}
	return value, probability, err
}
