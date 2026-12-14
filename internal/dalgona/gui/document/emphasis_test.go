package document

import (
	"encoding/json/v2"
	"os"
	"strings"
	"testing"

	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/renderer/html"
)

func TestDelimiterCases(t *testing.T) {
	t.Parallel()
	renderer := html.New(html.WithExtensions(extension.NewStrikethroughHTMLRenderer()))
	data, err := os.ReadFile("../../../../docs/dal/spec/emphasis-cases.json")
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
		err = renderer.Render(&out, source, markdownParser.Parse(source))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(out.String()); got != strings.TrimSpace(tc.HTML) {
			t.Errorf("%s: %q got %q want %q", tc.ID, tc.Markdown, got, tc.HTML)
		}
	}
}
