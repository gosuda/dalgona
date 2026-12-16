package rpc

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	questionIDs = [...]string{"q1", "q2", "q3", "q4"}
	optionIDs   = [...]string{"o1", "o2", "o3", "o4", "o5", "o6"}
)

func DecodeInputOffer(raw jsontext.Value) (ToolRequestUserInputParams, error) {
	var p ToolRequestUserInputParams
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	if err := ReadMembers(d, p.inputMember); err != nil {
		if _, syntax := errors.AsType[*jsontext.SyntacticError](err); syntax {
			return ToolRequestUserInputParams{}, errors.New("malformed JSON in question request")
		}
		return ToolRequestUserInputParams{}, err
	}
	if _, err := d.ReadToken(); !errors.Is(err, io.EOF) {
		return ToolRequestUserInputParams{}, errors.New("unexpected data after question request")
	}
	if err := p.checkInputOffer(); err != nil {
		return ToolRequestUserInputParams{}, err
	}
	return p, nil
}

func (p ToolRequestUserInputParams) Structured() bool {
	if p.ExpiresAt <= 0 || p.ServerTime <= 0 || len(p.Questions) == 0 {
		return false
	}
	for i := range p.Questions {
		if p.Questions[i].Default == nil {
			return false
		}
	}
	return true
}

func (p *ToolRequestUserInputParams) inputMember(name string, d *jsontext.Decoder) error {
	var err error
	switch name {
	case "threadId":
		p.ThreadID, err = offerString(d)
	case "turnId":
		p.TurnID, err = offerString(d)
	case "itemId":
		p.ItemID, err = offerString(d)
	case "isBlocking":
		p.IsBlocking, err = ReadBool(d)
	case "expiresAt":
		p.ExpiresAt, err = hostMillis(d)
	case "serverTime":
		p.ServerTime, err = hostMillis(d)
	case "questions":
		err = p.readQuestions(d)
	default:
		err = d.SkipValue()
	}
	return err
}

func (p *ToolRequestUserInputParams) readQuestions(d *jsontext.Decoder) error {
	if d.PeekKind() != jsontext.KindBeginArray {
		return errors.New("expected a questions array")
	}
	p.Questions = []ToolRequestUserInputQuestion{}
	return ReadArray(d, func() error { return p.readQuestion(d) })
}

func hostMillis(d *jsontext.Decoder) (int64, error) {
	t, ok, err := ReadToken(d, jsontext.KindNumber)
	if err != nil {
		return 0, err
	}
	if ok {
		if n, parseErr := strconv.ParseInt(t.String(), 10, 64); parseErr == nil && n > 0 {
			return n, nil
		}
	}
	return 0, errors.New("expected positive Unix milliseconds")
}

func (p *ToolRequestUserInputParams) checkInputOffer() error {
	if p.Questions == nil {
		return errors.New("missing questions")
	}
	if p.ExpiresAt == 0 && p.ServerTime == 0 {
		for i := range p.Questions {
			if p.Questions[i].Default != nil {
				return errors.New("missing host clock for structured questions")
			}
		}
		return nil
	}
	return p.checkModelEnvelope()
}

func (p *ToolRequestUserInputParams) checkModelEnvelope() error {
	if !p.Structured() || !p.IsBlocking || p.ThreadID == "" || p.TurnID == "" || p.ItemID == "" {
		return errors.New("incomplete structured question request")
	}
	remaining := p.ExpiresAt - p.ServerTime
	if remaining > (5*time.Minute).Milliseconds() || remaining < math.MinInt64/int64(time.Millisecond) {
		return errors.New("invalid question deadline")
	}
	return nil
}

type inputQuestion struct {
	ToolRequestUserInputQuestion
	hasOther, hasSecret, hasMulti, hasOptions, hasEditor bool
}

func (p *ToolRequestUserInputParams) readQuestion(d *jsontext.Decoder) error {
	var q inputQuestion
	if err := ReadMembers(d, q.member); err != nil {
		return err
	}
	if q.ID == "" {
		return errors.New("missing question id")
	}
	if q.Default != nil {
		if err := q.checkModelQuestion(p.Questions); err != nil {
			return err
		}
	} else if q.hasEditor {
		return errors.New("missing default for structured question")
	}
	p.Questions = append(p.Questions, q.ToolRequestUserInputQuestion)
	return nil
}

func (q *inputQuestion) member(name string, d *jsontext.Decoder) error {
	var err error
	switch name {
	case "id":
		q.ID, err = offerString(d)
	case "kind":
		q.Kind, err = offerString(d)
	case "header":
		q.Header, err = offerString(d)
	case "question":
		q.Question, err = offerString(d)
	case "isOther", "isSecret", "multiSelect":
		err = q.readFlag(name, d)
	case "options":
		q.hasOptions = true
		err = q.readOptions(d)
	default:
		err = q.editorMember(name, d)
	}
	return err
}

func (q *inputQuestion) readFlag(name string, d *jsontext.Decoder) error {
	if d.PeekKind() == jsontext.KindNull {
		return errors.New("expected a boolean")
	}
	value, err := ReadBool(d)
	switch name {
	case "isOther":
		q.IsOther, q.hasOther = value, true
	case "isSecret":
		q.IsSecret, q.hasSecret = value, true
	case "multiSelect":
		q.MultiSelect, q.hasMulti = value, true
	}
	return err
}

func (q *inputQuestion) editorMember(name string, d *jsontext.Decoder) error {
	var err error
	switch name {
	case "input":
		q.Input, err = offerInput(d)
	case "context":
		q.Context, err = offerString(d)
	case "placeholder":
		q.Placeholder, err = offerString(d)
	case "min":
		q.Min, err = offerBound(d)
	case "max":
		q.Max, err = offerBound(d)
	case "default":
		return q.readDefault(d)
	default:
		return d.SkipValue()
	}
	q.hasEditor = true
	return err
}

func (q *inputQuestion) readDefault(d *jsontext.Decoder) error {
	if d.PeekKind() != jsontext.KindBeginObject {
		return errors.New("expected a default object")
	}
	q.Default = new(QuestionDefault)
	return ReadMembers(d, q.Default.readMember)
}

func offerInput(d *jsontext.Decoder) (string, error) {
	v, err := offerString(d)
	if err != nil {
		return "", err
	}
	switch v {
	case "text", "textarea", "number", "range", "date", "email", "url", "boolean":
		return v, nil
	}
	return "", errors.New("unsupported question input")
}

func offerString(d *jsontext.Decoder) (string, error) {
	if d.PeekKind() != jsontext.KindString {
		return "", errors.New("expected a string")
	}
	v, err := ReadString(d)
	if strings.IndexByte(v, 0) >= 0 {
		return "", errors.New("unexpected NUL in input offer")
	}
	return v, err
}

func offerBound(d *jsontext.Decoder) (*float64, error) {
	t, ok, err := ReadToken(d, jsontext.KindNumber)
	if err != nil {
		return nil, err
	}
	if ok {
		if n, parseErr := strconv.ParseFloat(t.String(), 64); parseErr == nil {
			return &n, nil
		}
	}
	return nil, errors.New("expected a finite number")
}

func (q *inputQuestion) readOptions(d *jsontext.Decoder) error {
	if d.PeekKind() == jsontext.KindNull {
		return d.SkipValue()
	}
	q.Options = []ToolRequestUserInputOption{}
	return ReadArray(d, func() error {
		var option ToolRequestUserInputOption
		if d.PeekKind() != jsontext.KindBeginObject {
			return errors.New("expected an option object")
		}
		if err := ReadMembers(d, option.inputMember); err != nil {
			return err
		}
		q.Options = append(q.Options, option)
		return nil
	})
}

func (p *ToolRequestUserInputOption) inputMember(name string, d *jsontext.Decoder) error {
	var err error
	switch name {
	case "id":
		p.ID, err = offerString(d)
	case "label":
		p.Label, err = offerString(d)
	case "description":
		p.Description, err = offerString(d)
	case "preview":
		p.Preview, err = offerString(d)
	default:
		err = d.SkipValue()
	}
	return err
}

func (def *QuestionDefault) readMember(name string, d *jsontext.Decoder) error {
	switch name {
	case "text":
		v, err := offerString(d)
		def.Text = v
		return err
	case "picks":
		err := ReadArray(d, func() error {
			if len(def.Picks) == len(optionIDs) {
				return errors.New("too many default picks")
			}
			id, err := offerString(d)
			if err != nil {
				return err
			}
			def.Picks = append(def.Picks, id)
			return nil
		})
		if err != nil {
			return err
		}
		if len(def.Picks) == 0 {
			return errors.New("expected at least one default pick")
		}
		return nil
	default:
		return d.SkipValue()
	}
}

func (q *inputQuestion) checkModelQuestion(previous []ToolRequestUserInputQuestion) error {
	index := len(previous)
	if index >= len(questionIDs) || q.ID != questionIDs[index] {
		return errors.New("invalid structured question id")
	}
	if !q.hasOther || !q.hasSecret || !q.hasMulti || !q.hasOptions {
		return errors.New("missing structured question fields")
	}
	if index > 0 && (q.Input == "boolean") != (previous[0].Input == "boolean") {
		return errors.New("boolean questions require a separate batch")
	}
	return q.checkFields()
}

func (q *inputQuestion) checkFields() error {
	if q.Kind != "" || q.IsSecret || q.Header == "" || q.Question == "" {
		return errors.New("invalid structured question")
	}
	if q.Options != nil {
		return q.checkOptions()
	}
	if q.IsOther || q.MultiSelect || len(q.Default.Picks) > 0 {
		return errors.New("unexpected choices on an editor")
	}
	return q.checkEditor()
}

func (q *inputQuestion) checkOptions() error {
	if q.Default.Text != "" || q.Placeholder != "" || q.Min != nil || q.Max != nil {
		return errors.New("unexpected editor fields on a choice")
	}
	if !q.MultiSelect && len(q.Default.Picks) > 1 {
		return errors.New("multiple defaults require multiple selection")
	}
	if !q.validChoice() || !validPicks(q.Default.Picks, len(q.Options)) {
		return errors.New("invalid choice or default picks")
	}
	return q.checkOptionIDs()
}

func (q *inputQuestion) checkOptionIDs() error {
	for i, option := range q.Options {
		if option.ID != optionIDs[i] || option.Label == "" || option.Description == "" || strings.EqualFold(option.Label, "Other") {
			return errors.New("invalid structured option")
		}
		for j := range i {
			if strings.EqualFold(q.Options[j].Label, option.Label) {
				return errors.New("duplicate option label")
			}
		}
	}
	return nil
}

func (q *inputQuestion) validChoice() bool {
	if len(q.Options) > len(optionIDs) {
		return false
	}
	if q.Input == "boolean" {
		return len(q.Options) == 2 && !q.IsOther && !q.MultiSelect
	}
	return q.Input == "" && q.IsOther && len(q.Options) >= 2
}

func validPicks(picks []string, offered int) bool {
	for i, id := range picks {
		if !slices.Contains(optionIDs[:offered], id) || slices.Contains(picks[:i], id) {
			return false
		}
	}
	return true
}

func (q *inputQuestion) checkEditor() error {
	if utf8.RuneCountInString(q.Default.Text) > 2000 {
		return errors.New("editor default is too long")
	}
	switch q.Input {
	case "range", "number":
		return q.checkNumber()
	case "date":
		if q.Default.Text != "" {
			if _, err := time.Parse(time.DateOnly, q.Default.Text); err != nil {
				return errors.New("invalid default date")
			}
		}
	case "boolean":
		return errors.New("boolean questions require two options")
	}
	if q.Min != nil || q.Max != nil {
		return errors.New("unexpected bounds on a non-numeric editor")
	}
	return nil
}

func (q *inputQuestion) checkNumber() error {
	if q.Input == "range" && (q.Min == nil || q.Max == nil || *q.Min >= *q.Max) {
		return errors.New("invalid range bounds")
	}
	if q.Min != nil && q.Max != nil && *q.Min > *q.Max {
		return errors.New("invalid number bounds")
	}
	return q.checkNumericDefault()
}

func (q *inputQuestion) checkNumericDefault() error {
	if q.Default.Text == "" {
		return nil
	}
	n, err := strconv.ParseFloat(q.Default.Text, 64)
	if err != nil || !jsontext.Value(q.Default.Text).IsValid() {
		return errors.New("invalid numeric default")
	}
	if q.Min != nil && n < *q.Min || q.Max != nil && n > *q.Max {
		return errors.New("numeric default outside bounds")
	}
	return nil
}
