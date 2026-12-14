package tui

import (
	"strings"
	"testing"
	"time"
)

func checkLiteralMarkdown(t *testing.T, source string) {
	t.Helper()
	began := time.Now()
	got := (mdKey{width: 80}).render(source)
	elapsed := time.Since(began)
	if elapsed > 250*time.Millisecond+time.Duration(len(source))*10*time.Microsecond {
		t.Fatalf("%d bytes took %s", len(source), elapsed)
	}
	if got != source {
		t.Fatalf("nested block lost literal text: got %.60q, want %.60q", got, source)
	}
}

func TestMarkdownDeepQuotesStayLiteral(t *testing.T) {
	checkLiteralMarkdown(t, strings.Repeat("> ", 5000)+"visible")
}

func TestMarkdownIndentedListStaysLiteral(t *testing.T) {
	var b strings.Builder
	for i := range 300 {
		b.WriteString(strings.Repeat("  ", i) + "- visible\n")
	}
	checkLiteralMarkdown(t, strings.TrimSuffix(b.String(), "\n"))
}

func TestMarkdownNestingPreservesText(t *testing.T) {
	for _, depth := range []int{33, 64, 300, 1000, 20000} {
		for _, marker := range []string{">", "- ", "1) ", "> + "} {
			checkLiteralMarkdown(t, strings.Repeat(marker, depth)+"**visible**")
		}
	}
	for _, indent := range []string{strings.Repeat(" ", 64), strings.Repeat("\t", 16)} {
		checkLiteralMarkdown(t, indent+"1. visible")
	}
}

func TestMarkdownNestingOnlyFlattensOffendingBlock(t *testing.T) {
	key := mdKey{width: 100}
	deep := strings.Repeat("> ", 33) + "**literal**"
	got := key.render("# before\n\n" + deep + "\x1b[2J\n\n# after")
	if got != key.render("# before")+"\n\n"+deep+"\n\n"+key.render("# after") {
		t.Fatalf("unexpected block rendering %q", got)
	}
}

func TestNestedMarkdownStreamKeepsCommittedRows(t *testing.T) {
	m := answerThread(t)
	m, _ = drive(t, m, agentDelta("a1", "**finished**\n\n"))
	index := entryIndex(m, "block:", "finished")
	if index < 0 {
		t.Fatal("first block not committed")
	}
	first := m.out.entries[index].text
	m, _ = drive(t, m, agentDelta("a1", strings.Repeat(">", 33)+"**literal**\n\ntail\n"))
	if entryCount(m, "finished") != 1 || m.out.entries[index].text != first || entryIndex(m, "block:", "**literal**") <= index {
		t.Fatal("nested tail rewrote or displaced finished text")
	}
}
