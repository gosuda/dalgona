//go:build gui

package platform

import (
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	editorCorpusPath     = "../../../../docs/dal/spec/input-text-cases.json"
	editorCorpusVectors  = 36
	editorCorpusInvalids = 9
)

type editorCorpus struct {
	SchemaVersion    int                   `json:"schemaVersion"`
	UnicodeVersion   string                `json:"unicodeVersion"`
	Segmentation     string                `json:"segmentation"`
	BoundaryUnit     string                `json:"boundaryUnit"`
	Vectors          []editorCorpusVector  `json:"vectors"`
	InvalidEncodings []editorCorpusInvalid `json:"invalidEncodings"`
}

type editorCorpusVector struct {
	ID                 string   `json:"id"`
	CodePoints         []string `json:"codePoints"`
	Text               string   `json:"text"`
	ScalarCount        int      `json:"scalarCount"`
	UTF8Bytes          int      `json:"utf8Bytes"`
	UTF16Units         int      `json:"utf16Units"`
	GraphemeBoundaries []int    `json:"graphemeBoundaries"`
	Policy             string   `json:"policy"`
}

type editorCorpusInvalid struct {
	ID           string `json:"id"`
	Encoding     string `json:"encoding"`
	Input        string `json:"input"`
	Reason       string `json:"reason"`
	RPCErrorCode int    `json:"rpcErrorCode"`
}

func loadEditorCorpus(t *testing.T) editorCorpus {
	t.Helper()
	data, err := os.ReadFile(editorCorpusPath)
	if err != nil {
		t.Fatalf("read %s: %v", editorCorpusPath, err)
	}
	var c editorCorpus
	if err := json.Unmarshal(data, &c, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("decode %s: %v", editorCorpusPath, err)
	}
	if c.BoundaryUnit != "unicode_scalar_index" || len(c.Vectors) != editorCorpusVectors || len(c.InvalidEncodings) != editorCorpusInvalids {
		t.Fatalf("corpus holds %d vectors and %d invalid encodings in unit %q, want %d and %d in unicode_scalar_index", len(c.Vectors), len(c.InvalidEncodings), c.BoundaryUnit, editorCorpusVectors, editorCorpusInvalids)
	}
	return c
}

func (v editorCorpusVector) byteBoundaries(t *testing.T) []int {
	t.Helper()
	offsets := []int{0}
	for _, field := range v.CodePoints {
		scalar, err := strconv.ParseUint(field, 16, 32)
		if err != nil {
			t.Fatalf("code point %q: %v", field, err)
		}
		size := -1
		if scalar <= unicode.MaxRune {
			size = utf8.RuneLen(rune(scalar))
		}
		if size < 0 {
			t.Fatalf("code point %q is not a Unicode scalar value", field)
		}
		offsets = append(offsets, offsets[len(offsets)-1]+size)
	}
	boundaries := make([]int, 0, len(v.GraphemeBoundaries))
	for _, index := range v.GraphemeBoundaries {
		boundaries = append(boundaries, offsets[index])
	}
	return boundaries
}

type editorCorpusOutcome struct {
	inserted string
	err      error
}

func (v editorCorpusVector) outcome(t *testing.T) editorCorpusOutcome {
	t.Helper()
	switch v.Policy {
	case "accept":
		return editorCorpusOutcome{inserted: v.Text}
	case "multiline_adapter_lf":
		return editorCorpusOutcome{inserted: "\n"}
	case "reject_disallowed_control":
		return editorCorpusOutcome{err: textinput.DisallowedControl}
	}
	t.Fatalf("unknown corpus policy %q", v.Policy)
	return editorCorpusOutcome{}
}

var editorCorpusPaths = map[string]func(rig *editorRig, text string) error{
	"typed": func(rig *editorRig, text string) error {
		rig.ime.insert(text)
		return editorRejection(rig.frame())
	},
	"composed": func(rig *editorRig, text string) error {
		rig.ime.windowsComposition(text)
		rig.frame()
		rig.ime.windowsResult(text)
		rig.ime.windowsEndComposition()
		return editorRejection(rig.frame())
	},
	"pasted": func(rig *editorRig, text string) error {
		_, events := pasteThroughGio(rig, text)
		return editorRejection(events)
	},
	"replaced": func(rig *editorRig, text string) error {
		err := rig.editor.Replace(rig.editor.Draft().Selection, text)
		rig.frame()
		return err
	},
}

func editorRejection(events []EditorEvent) error {
	for _, ev := range events {
		if ev.Kind == EditorRejected {
			return ev.Err
		}
	}
	return nil
}

func TestEditorCorpusVectorsRoundTripThroughEveryInputPath(t *testing.T) {
	before := textinput.Draft{Text: "x", Selection: caretAt(1)}
	for _, v := range loadEditorCorpus(t).Vectors {
		want := v.outcome(t)
		for name, feed := range editorCorpusPaths {
			t.Run(v.ID+"/"+name, func(t *testing.T) {
				feedCorpusVector(t, feed, v.Text, before, want)
			})
		}
	}
}

func feedCorpusVector(t *testing.T, feed func(rig *editorRig, text string) error, text string, before textinput.Draft, want editorCorpusOutcome) {
	t.Helper()
	rig := newEditorRig(t, prompt(100), before)
	revision := rig.editor.Revision()
	err := feed(rig, text)
	if want.err != nil {
		if !errors.Is(err, want.err) || rig.editor.Revision() != revision {
			t.Fatalf("error %v at revision %d (was %d), want %v and no edit", err, rig.editor.Revision(), revision, want.err)
		}
		rig.wantDraft(before)
		rig.wantShown(before.Text)
		return
	}
	if err != nil {
		t.Fatalf("the editor refused an accepted vector: %v", err)
	}
	after := textinput.Draft{Text: before.Text + want.inserted, Selection: caretAt(len(before.Text) + len(want.inserted))}
	rig.wantComposing(false)
	rig.wantDraft(after)
	rig.wantShown(after.Text)
	if rig.editor.Revision() == revision {
		t.Fatal("the edit did not advance the revision")
	}
}

func TestEditorCorpusCaretStopsOnlyAtGraphemeBoundaries(t *testing.T) {
	for _, v := range loadEditorCorpus(t).Vectors {
		if v.Policy != "accept" {
			continue
		}
		boundaries := v.byteBoundaries(t)
		wantBoundariesSpanText(t, v, boundaries)
		t.Run(v.ID+"/left", func(t *testing.T) {
			rig := newEditorRig(t, prompt(100), textinput.Draft{Text: v.Text, Selection: caretAt(v.UTF8Bytes)})
			for _, stop := range slices.Backward(boundaries[:len(boundaries)-1]) {
				rig.press(key.NameLeftArrow, 0)
				rig.frame()
				rig.wantDraft(textinput.Draft{Text: v.Text, Selection: caretAt(stop)})
			}
		})
		t.Run(v.ID+"/right", func(t *testing.T) {
			rig := newEditorRig(t, prompt(100), textinput.Draft{Text: v.Text, Selection: caretAt(0)})
			for _, stop := range boundaries[1:] {
				rig.press(key.NameRightArrow, 0)
				rig.frame()
				rig.wantDraft(textinput.Draft{Text: v.Text, Selection: caretAt(stop)})
			}
		})
		t.Run(v.ID+"/delete-forward", func(t *testing.T) {
			rig := newEditorRig(t, prompt(100), textinput.Draft{Text: v.Text, Selection: caretAt(0)})
			for _, stop := range boundaries[1:] {
				rig.press(key.NameDeleteForward, 0)
				rig.frame()
				rig.wantDraft(textinput.Draft{Text: v.Text[stop:], Selection: caretAt(0)})
			}
		})
	}
}

func wantBoundariesSpanText(t *testing.T, v editorCorpusVector, boundaries []int) {
	t.Helper()
	if last := boundaries[len(boundaries)-1]; last != v.UTF8Bytes || len(v.Text) != v.UTF8Bytes {
		t.Fatalf("%s: last boundary %d and text length %d, want both %d", v.ID, last, len(v.Text), v.UTF8Bytes)
	}
}

func TestEditorCorpusInvalidEncodingsNeverEdit(t *testing.T) {
	before := textinput.Draft{Text: "x", Selection: caretAt(1)}
	for _, v := range loadEditorCorpus(t).InvalidEncodings {
		t.Run(v.ID, func(t *testing.T) {
			if v.Reason != string(textinput.InvalidEncoding) {
				t.Fatalf("reason %q, want %q", v.Reason, textinput.InvalidEncoding)
			}
			switch v.Encoding {
			case "utf8_hex":
				pasteInvalidUTF8(t, v.Input, before)
			case "utf16_hex":
				decodeInvalidUTF16(t, v.Input)
			case "json_text":
				if v.RPCErrorCode != -32700 {
					t.Fatalf("rpcErrorCode %d, want the JSON-RPC parse error; the desktop client has no JSON text input", v.RPCErrorCode)
				}
			default:
				t.Fatalf("unknown corpus encoding %q", v.Encoding)
			}
		})
	}
}

func pasteInvalidUTF8(t *testing.T, input string, before textinput.Draft) {
	t.Helper()
	data, err := hex.DecodeString(strings.ReplaceAll(input, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	rig := newEditorRig(t, prompt(100), before)
	revision := rig.editor.Revision()
	_, events := pasteThroughGio(rig, string(data))
	wantEditorRejection(t, events, textinput.InvalidEncoding)
	rig.wantDraft(before)
	rig.wantShown(before.Text)
	if rig.editor.Revision() != revision {
		t.Fatalf("revision moved from %d to %d on a refused paste", revision, rig.editor.Revision())
	}
}

func decodeInvalidUTF16(t *testing.T, input string) {
	t.Helper()
	var units []uint16
	for field := range strings.FieldsSeq(input) {
		unit, err := strconv.ParseUint(field, 16, 16)
		if err != nil {
			t.Fatal(err)
		}
		units = append(units, uint16(unit))
	}
	if text, err := decodeUnicodeText(append(units, 0)); !errors.Is(err, textinput.InvalidEncoding) || text != "" {
		t.Fatalf("native UTF-16 clipboard text decoded to %q, %v; want %v", text, err, textinput.InvalidEncoding)
	}
}
