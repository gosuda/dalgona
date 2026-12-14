//go:build gui

package transcript

import (
	"fmt"
	"strings"
	"testing"
)

func TestCommandTailDoesNotExposeDiscardedHostilePrefix(t *testing.T) {
	for _, prefix := range []string{strings.Repeat("x", 1<<20), strings.Repeat("[", 8192), "\xff\xe2\x82", "\x00\x1b[2J\u202e", strings.Repeat("\u0301\u200b", 4096)} {
		t.Run(fmt.Sprintf("bytes-%d", len(prefix)), func(t *testing.T) {
			t.Parallel()
			for n := 1; n <= 10; n++ {
				suffix := strings.Repeat("tail\n", n-1) + "last"
				for _, end := range []string{"", "\n"} {
					text := prefix + strings.Repeat("\n", 10000-n) + suffix + end
					var s sheet
					tailSheet(&s, text, Presentation{Mode: ModeTail, Tail: n}, fieldText{ready: true})
					if s.source != suffix || !s.full || !strings.Contains(s.note, "10000 lines") {
						t.Fatalf("tail %d: retained %d bytes, full access %t, note %q", n, len(s.source), s.full, s.note)
					}
				}
			}
		})
	}
}
