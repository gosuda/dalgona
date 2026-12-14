package ask

import (
	"encoding/json/jsontext"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Editor struct {
	Input, Context, Placeholder, Value string
	Min, Max                           *float64
}

func readInput(d *jsontext.Decoder, target *string) error {
	if err := readText(d, "input", target); err != nil {
		return err
	}
	switch *target {
	case "text", "textarea", "number", "range", "date", "url", "email", "boolean":
		return nil
	default:
		return errors.New("choose a supported input type")
	}
}

func readBound(d *jsontext.Decoder, target **float64) error {
	if d.PeekKind() != jsontext.KindNumber {
		return errors.New("use a finite number for each bound")
	}
	raw, err := d.ReadValue()
	if err != nil {
		return err
	}
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return errors.New("use a finite number for each bound")
	}
	*target = &n
	return nil
}

func (q Question) checkFields(raw rawQuestion) error {
	if q.MultiSelect && len(q.Options) == 0 {
		return errors.New("multi_select needs options")
	}
	if err := q.checkHints(); err != nil {
		return err
	}
	if err := q.checkBounds(); err != nil {
		return err
	}
	if len(q.Options) > 0 && (raw.hasHint || raw.hasValue) {
		return errors.New("remove placeholder and value from choices")
	}
	return q.checkChoices()
}

func (q Question) checkHints() error {
	if strings.ContainsRune(q.Context, 0) || utf8.RuneCountInString(q.Context) > MaxPreview || lineCount(q.Context) > MaxPreviewLines {
		return errors.New("limit context to 2000 characters and 40 lines without NUL")
	}
	if strings.ContainsRune(q.Placeholder, 0) || utf8.RuneCountInString(q.Placeholder) > MaxLabel {
		return errors.New("limit placeholder to 80 characters without NUL")
	}
	return nil
}

func (q Question) checkChoices() error {
	if q.Input == "boolean" {
		if len(q.Options) != 2 || q.MultiSelect {
			return errors.New("give a boolean exactly two options without multi_select")
		}
	} else if q.Input != "" && len(q.Options) > 0 {
		return errors.New("remove options from editors")
	}
	if !q.MultiSelect && len(q.Default().Picks) > 1 {
		return errors.New("recommend only one option or enable multi_select")
	}
	return q.CheckValue(q.Value)
}

func (q Question) checkBounds() error {
	switch q.Input {
	case "range":
		return q.checkRange()
	case "number":
		if q.Min != nil && q.Max != nil && *q.Min > *q.Max {
			return errors.New("keep min at or below max")
		}
	default:
		if q.Min != nil || q.Max != nil {
			return errors.New("use bounds only with number or range")
		}
	}
	return nil
}

func (q Question) checkRange() error {
	if q.Min == nil || q.Max == nil || *q.Min >= *q.Max {
		return errors.New("give range both bounds with min below max")
	}
	return nil
}

func (q Question) CheckValue(value string) error {
	if value == "" {
		return nil
	}
	if strings.ContainsRune(value, 0) || utf8.RuneCountInString(value) > MaxAnswer {
		return errors.New("limit value to 2000 characters without NUL")
	}
	switch q.Input {
	case "date":
		if _, err := time.Parse(time.DateOnly, value); err != nil {
			return errors.New("enter a date as YYYY-MM-DD")
		}
	case "range", "number":
		return q.checkNumber(value)
	}
	return nil
}

func (q Question) checkNumber(value string) error {
	raw := jsontext.Value(value)
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || raw.Kind() != jsontext.KindNumber || !raw.IsValid() {
		return errors.New("enter a finite JSON number")
	}
	if q.Min != nil && n < *q.Min || q.Max != nil && n > *q.Max {
		return errors.New("enter a number within the displayed bounds")
	}
	return nil
}

type Decision struct {
	Picks             []string
	Text, Other, Note string
	OptionNotes       map[string]string
}

func OptionID(index int) string { return "o" + strconv.Itoa(index+1) }

func (q Question) Default() Decision {
	result := Decision{Text: q.Value}
	for i, opt := range q.Options {
		if opt.Recommended {
			result.Picks = append(result.Picks, OptionID(i))
		}
	}
	return result
}

func (q Question) CheckOffer() error {
	for i := range q.Options {
		if firstRepeat(q.Options, i) >= 0 {
			return errors.New("ask: use labels that remain distinct after masking")
		}
	}
	return q.checkFields(rawQuestion{})
}
