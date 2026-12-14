package tui

import (
	"strings"
	"testing"
)

func TestAnswerUTF8StringTerminator(t *testing.T) {
	t.Parallel()
	checkStringPartitions(t, "", []byte("\x1b]Üx\u009cOK"))
	checkStringPartitions(t, "\x1b]"+strings.Repeat("x", pendingLimit), []byte("\u009cOK"))
	checkStringPartitions(t, "\x1b]"+strings.Repeat("x", pendingLimit-2), []byte("\u009cOK"))
}

func checkStringPartitions(t *testing.T, prefix string, raw []byte) {
	t.Helper()
	var m model
	for mask := range 1 << (len(raw) - 1) {
		item := &liveItem{}
		m.streamAnswer("t1", item, []byte(prefix))
		start := 0
		for i := range len(raw) {
			if i == len(raw)-1 || mask&(1<<i) != 0 {
				m.streamAnswer("t1", item, raw[start:i+1])
				start = i + 1
			}
		}
		if string(item.text) != "OK" || item.streamTail != "OK" {
			t.Fatalf("prefix length %d, split mask %b: text %q, tail %q, want only OK", len(prefix), mask, item.text, item.streamTail)
		}
	}
}
