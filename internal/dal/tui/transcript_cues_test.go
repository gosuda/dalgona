package tui

import (
	"encoding/json/jsontext"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func wcagLuminance(rgb uint32) float64 {
	linear := func(channel uint32) float64 {
		c := float64(channel&255) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(rgb>>16) + 0.7152*linear(rgb>>8) + 0.0722*linear(rgb)
}

func TestTranscriptTextMeetsWCAGContrast(t *testing.T) {
	t.Parallel()
	grounds := map[themeName]uint32{themeNight: 0x111113, themeSoftNight: 0x212225, themeDay: 0xFFFCF0, themeSoftDay: 0xE6E4D9}
	for name, ground := range grounds {
		for index, color := range palettes[name] {
			if role(index) != roleFaint {
				checkTextContrast(t, name, ground, color)
			}
		}
		m := newModel(nil, Options{}, nil)
		m.screen.theme = newTheme(name, true)
		samples := []string{
			m.diffRowText(diffRow{kind: diffContext, old: 1, new: 1}, 1),
			m.diffRowText(diffRow{kind: diffNote, text: `\ No newline at end of file`}, 0),
			m.rowMeta(row{meta: "2 lines"}),
			strings.TrimPrefix(m.renderBlock(block{code: true, fence: fenceClose, text: "```"})[0], rowGutter),
		}
		for _, sample := range samples {
			var r, g, b uint32
			if _, err := fmt.Sscanf(sample, "\x1b[38;2;%d;%d;%dm", &r, &g, &b); err != nil {
				t.Fatalf("no text colour in %q: %v", sample, err)
			}
			checkTextContrast(t, name, ground, r<<16|g<<8|b)
		}
	}
}

func checkTextContrast(t *testing.T, name themeName, ground, color uint32) {
	t.Helper()
	fg, bg := wcagLuminance(color), wcagLuminance(ground)
	if ratio := (max(fg, bg) + 0.05) / (min(fg, bg) + 0.05); ratio < 4.5 {
		t.Errorf("%s text #%06X on #%06X has contrast %.2f:1", name, color, ground, ratio)
	}
}

func TestCommandOutputWaitsForReview(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 60
	lines := m.renderItem(rpc.Item{Type: "commandExecution", Status: "completed", Command: "ls", Output: numberedOutput(12)}, verbosityMedium)
	if len(lines) != 2 || strings.Contains(strings.Join(lines, "\n"), "out-") {
		t.Fatalf("command opened its output: %q", lines)
	}
	assertContains(t, settledEntry(t, rpc.Item{Type: "commandExecution", Status: "completed", Command: "ls", Output: numberedOutput(12)}, verbosityMedium), "out-01", "out-12")
}

func TestDeclinedChangeKeepsProposedPath(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 60
	live := liveItem{Type: "fileChange", Changes: []rpc.FileChange{{Path: "src/a.go", Kind: "update", Diff: "+unapplied"}}}
	item := live.settle(rpc.Item{Type: "fileChange", Status: "declined", Arguments: jsontext.Value(`{"paths":["src/[masked].go"]}`), Output: "outside scope"})
	text := stripANSI(settledText(&m, item))
	if len(item.Changes) != 0 || strings.Contains(text, "+unapplied") {
		t.Errorf("decline restored preview: changes=%d text=%q", len(item.Changes), text)
	}
	assertContains(t, text, "Declined", "src/[masked].go", "outside scope")
}

func TestDecodedArgumentsPreservesNestedValuesAndRejectsPartialObjects(t *testing.T) {
	t.Parallel()
	args := decodedArguments(jsontext.Value(`{"p\u0061th":"a.go","opts":{"a":[true, null]},"n":42}`))
	if len(args) != 3 || string(args["path"]) != `"a.go"` || string(args["opts"]) != `{"a":[true, null]}` || string(args["n"]) != "42" {
		t.Fatalf("decoded arguments = %s", args)
	}
	if decodedArguments(jsontext.Value(`{}`)) == nil {
		t.Fatal("empty object rejected")
	}
	for _, raw := range []string{`null`, `[]`, `{"x":1`, `{"x":1,"x":2}`, `{} {}`, `{"x":}`} {
		if got := decodedArguments(jsontext.Value(raw)); got != nil {
			t.Errorf("accepted %q as %s", raw, got)
		}
	}
}
