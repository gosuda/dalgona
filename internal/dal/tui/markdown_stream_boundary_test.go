package tui

import (
	"slices"
	"strings"
	"testing"
)

func TestHostileOracleRejectsInjectedHyperlinks(t *testing.T) {
	t.Parallel()
	for _, params := range []string{"", "id=123"} {
		link := "a\x1b]8;" + params + ";http://evil.test\x07click\x1b]8;;\x07b"
		m := newTestModel(nil, Options{})
		c := hostileCapture{t: t, m: &m}
		c.emitted.WriteString(link)
		if len(hostileIntroducers(link)) == 0 || len(c.untrustedControls(link)) == 0 {
			t.Fatalf("unchanged hostile hyperlink accepted: %q", link)
		}
		if got := sanitizeText(link); got != "aclickb" {
			t.Fatalf("sanitizing hyperlink gave %q, want aclickb", got)
		}
	}
}

func TestMarkdownStreamIsolatesOverLimitNeighbors(t *testing.T) {
	t.Parallel()
	for _, marker := range []string{">", "- ", "1) "} {
		ordinary := marker + " **ordinary**"
		deep := strings.Repeat(marker, 33) + " **literal**"
		for _, pair := range [][2]string{{ordinary, deep}, {deep, ordinary}} {
			for _, gap := range []string{"\n\n", "\n \t\n"} {
				checkNestedNeighbors(t, pair, gap, deep)
			}
		}
	}
}

func checkNestedNeighbors(t *testing.T, pair [2]string, gap, deep string) {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = 160
	parts := pair
	for i, part := range parts {
		if part != deep {
			parts[i] = m.renderMarkdown(part)
		}
	}
	body := strings.Join(pair[:], gap)
	want := strings.Join(parts[:], "\n\n")
	if got := m.renderMarkdown(body); got != want {
		t.Fatalf("final %q rendered %q, want %q", body, got, want)
	}
	source := "**finished**\n\n" + body
	rows := strings.Split(m.renderMarkdown("**finished**")+"\n\n"+want+"\n", "\n")
	for cut := 0; cut <= len(source); cut++ {
		checkNestedSplit(t, source, cut, rows)
	}
}

func checkNestedSplit(t *testing.T, source string, cut int, want []string) {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = 160
	item := &liveItem{turnID: "turn-1"}
	item.ID = "a1"
	m.streamAnswer("t1", item, []byte(source[:cut]))
	committed := slices.Clone(m.out.pending)
	m.streamAnswer("t1", item, []byte(source[cut:]))
	m.finishAnswer("t1", item, source)
	got := m.out.pending
	if len(committed) > len(got) {
		t.Fatalf("split %d dropped committed rows %v", cut, committed)
	}
	if !slices.Equal(pendingText(got), want) || !slices.Equal(got[:len(committed)], committed) {
		t.Fatalf("split %d of %q committed %v, got %v, want %q", cut, source, committed, got, want)
	}
}
