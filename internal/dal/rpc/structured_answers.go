package rpc

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

type StructuredAnswers map[string]StructuredAnswer

type StructuredAnswer struct {
	Picks             []string
	Text, Other, Note string
	OptionNotes       map[string]string
}

func (answers StructuredAnswers) Encode(o *Writer) {
	if o.err != nil {
		return
	}
	if len(answers) > len(questionIDs) {
		o.err = errors.New("too many question answers")
		return
	}
	o.Open()
	o.Key("answers")
	o.Open()
	for _, id := range questionIDs[:len(answers)] {
		a, ok := answers[id]
		if !ok {
			o.err = errors.New("expected consecutive question ids starting at q1")
			return
		}
		if err := a.check(); err != nil {
			o.err = err
			return
		}
		o.Key(id)
		a.encode(o)
		if o.err != nil {
			return
		}
	}
	o.Close()
	o.Close()
}

func (a StructuredAnswer) check() error {
	if a.Text != "" && (len(a.Picks) > 0 || a.Other != "") {
		return errors.New("editor text cannot accompany a choice")
	}
	if !validPicks(a.Picks, len(optionIDs)) {
		return errors.New("expected distinct option ids")
	}
	if !validAnswerText(a.Text) || !validAnswerText(a.Other) || !validAnswerText(a.Note) {
		return errors.New("invalid answer text")
	}
	return a.checkOptionNotes()
}

func (a StructuredAnswer) checkOptionNotes() error {
	for id, note := range a.OptionNotes {
		if !slices.Contains(a.Picks, id) || !validAnswerText(note) {
			return errors.New("invalid note for selected option")
		}
	}
	return nil
}

func validAnswerText(text string) bool {
	return strings.IndexByte(text, 0) < 0 && utf8.RuneCountInString(text) <= 2000
}

func (a StructuredAnswer) encode(o *Writer) {
	o.Open()
	if len(a.Picks) > 0 {
		writeStringArray(o, "picks", a.Picks)
	}
	o.OptStr("text", a.Text)
	o.OptStr("other", a.Other)
	o.OptStr("note", a.Note)
	if len(a.OptionNotes) > 0 {
		o.Key("optionNotes")
		o.Open()
		for _, id := range a.Picks {
			if note, ok := a.OptionNotes[id]; ok {
				o.Str(id, note)
			}
		}
		o.Close()
	}
	o.Close()
}
