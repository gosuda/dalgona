package tui

import (
	"encoding/json/v2"
	"os"
	"strings"
	"testing"

	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

func TestTranscriptEmphasis(t *testing.T) {
	t.Parallel()
	for _, color := range []bool{false, true} {
		key := mdKey{width: 80, theme: theme{known: true, color: color, name: themeNight}}
		if got := strings.TrimSpace(stripANSI(key.render("**쌀숭이**는"))); got != "쌀숭이는" {
			t.Errorf("color=%t got %q", color, got)
		}
	}
}

func TestDelimiterCases(t *testing.T) {
	t.Parallel()
	md := markdownEngine()
	md.Renderer().AddOptions(renderer.WithNodeRenderers(util.Prioritized(extension.NewStrikethroughHTMLRenderer(), 500)))
	data, err := os.ReadFile("../../../docs/dal/spec/emphasis-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID       string `json:"id"`
		Markdown string `json:"markdown"`
		HTML     string `json:"html"`
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		switch tc.ID {
		case "475", "476", "477":
			continue
		}
		source := []byte(tc.Markdown)
		var out strings.Builder
		err = md.Renderer().Render(&out, source, md.Parser().Parse(text.NewReader(source)))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(out.String()); got != strings.TrimSpace(tc.HTML) {
			t.Errorf("%s: %q got %q want %q", tc.ID, tc.Markdown, got, tc.HTML)
		}
	}
}
