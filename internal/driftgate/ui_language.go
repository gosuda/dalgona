package driftgate

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/uilanguage"
)

//go:generate go run languagegen.go

const (
	languageCheck = "ui-language"
	WebLanguage   = "web/src/lib/language.generated.ts"
)

func RenderWebLanguage() string {
	var labels []uilanguage.Label
	for _, label := range uilanguage.States {
		labels = append(labels, label)
	}
	slices.SortFunc(labels, func(a, b uilanguage.Label) int { return cmp.Compare(a.Key, b.Key) })
	var out strings.Builder
	out.WriteString("export const stateWords = {\n")
	for _, label := range labels {
		fmt.Fprintf(&out, "\t%s: %q,\n", label.Key, label.Word)
	}
	out.WriteString("} as const;\n\nexport const waitingReasons = {\n")
	fmt.Fprintf(&out, "\tanswer: %q,\n\tapproval: %q,\n", uilanguage.NeedsAnswer, uilanguage.NeedsApproval)
	out.WriteString("} as const;\n")
	return out.String()
}

func checkUILanguage(root string) []Finding {
	var out []Finding
	web, err := readRepoFile(root, WebLanguage)
	if err != nil {
		out = append(out, missingFileFinding(languageCheck, WebLanguage, err))
	} else if web != RenderWebLanguage() {
		out = append(out, Finding{Check: languageCheck, File: WebLanguage, Symbol: "state words", Want: "go generate ./internal/driftgate", Got: "stale dictionary"})
	}
	design, err := readRepoFile(root, designDocRel)
	if err != nil {
		return append(out, missingFileFinding(languageCheck, designDocRel, err))
	}
	return append(out, checkStateWords(design)...)
}

func designWordCounts(design string) map[string]int {
	words := map[string]int{}
	_, table, _ := strings.Cut(design, "|Word|Colour and form|\n|---|---|\n")
	for line := range strings.Lines(table) {
		cells := tableCells(line)
		if len(cells) != 2 {
			break
		}
		words[cells[0]]++
	}
	return words
}

func checkStateWords(design string) []Finding {
	var out []Finding
	words := designWordCounts(design)
	keys := map[string]bool{}
	for _, label := range uilanguage.States {
		if label.Key == "" || keys[label.Key] || !slices.Contains(allRoles, label.Ink) || label.Subjects == 0 {
			out = append(out, Finding{Check: languageCheck, File: "internal/uilanguage/language.go", Symbol: label.Key, Want: "unique key, ink role and subject", Got: label.Word})
		}
		keys[label.Key] = true
		if words[label.Word] != 1 {
			out = append(out, Finding{Check: languageCheck, File: designDocRel, Symbol: label.Word, Want: "one state row", Got: fmt.Sprint(words[label.Word])})
		}
		delete(words, label.Word)
	}
	for word := range words {
		out = append(out, Finding{Check: languageCheck, File: designDocRel, Symbol: word, Want: "known state", Got: "extra row"})
	}
	return out
}
