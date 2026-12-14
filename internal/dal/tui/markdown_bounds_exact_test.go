package tui

import (
	"strings"
	"testing"
)

func TestMarkdownMarkerWhitespaceBounds(t *testing.T) {
	key := mdKey{width: 160}
	checkLiteralMarkdown(t, "   "+strings.Repeat(">", 32)+" tail")
	for _, marker := range []string{">\t", "-\t", "1.\t", "> + "} {
		checkLiteralMarkdown(t, strings.Repeat(marker, 20000)+"tail")
	}
	for _, marker := range []string{">", "-", "+", "*", "1.", "999999999)"} {
		for _, prefix := range []string{strings.Repeat(marker+"\t", 10), strings.Repeat(marker+"  ", 15)} {
			safe := prefix + ">> tail"
			if key.render(safe) == safe {
				t.Errorf("32 levels flattened: %q", safe)
			}
			checkLiteralMarkdown(t, prefix+">>> tail\nlazy")
		}
	}
}

func TestMarkdownTabAttackStream(t *testing.T) {
	bad := strings.Repeat(">\t", 16) + "> tail\nlazy"
	for _, pair := range [][2]string{{"> ordinary", bad}, {bad, "> ordinary"}} {
		checkNestedNeighbors(t, pair, "\n \t\n", bad)
	}
}

func TestMarkdownFenceNeighborIndent(t *testing.T) {
	key := mdKey{width: 120}
	fence := "```js\nconst a = 1;\n\n**literal**\n```"
	bad := strings.Repeat(">", 33) + "tail"
	for _, gap := range []string{"\n\n", "\r\n \t\r\n"} {
		for _, pair := range [][2]string{{fence, bad}, {bad, fence}} {
			body := strings.Join(pair[:], gap)
			want := strings.Replace(strings.Join(pair[:], "\n\n"), fence, key.render(fence), 1)
			if got := key.render(body); got != want {
				t.Fatalf("neighbor changed: got %q, want %q", got, want)
			}
			m := newTestModel(nil, Options{})
			m.screen.width = 160
			item := &liveItem{turnID: "turn-1"}
			item.ID = "a1"
			m.finishAnswer("t1", item, sanitizeText(body))
			wantRows := pendingText(m.out.pending)
			for cut := 0; cut <= len(body); cut++ {
				checkNestedSplit(t, body, cut, wantRows)
			}
		}
	}
}

func TestMarkdownCodeMarkersAreLiteralCode(t *testing.T) {
	bad := strings.Repeat(">", 33) + "tail"
	key := mdKey{width: 120}
	for _, source := range []string{"~~~~\n~~~\n" + bad + "\n~~~~", "```\n\n" + bad, "    " + bad, "\t" + bad, "> ```\n> " + bad + "\n> ```", "- ~~~\n  " + bad + "\n  ~~~", ">     " + bad} {
		renderer, err := key.renderer()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := key.render(source), renderGlamour(renderer, source); got != want {
			t.Errorf("code flattened: got %q, want %q", got, want)
		}
	}
}
