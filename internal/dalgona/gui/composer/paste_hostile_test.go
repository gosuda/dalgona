//go:build gui

package composer

import (
	"strings"
	"testing"

	"gioui.org/io/key"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestPasteFloodPreservesSourceOutsideEditableRow(t *testing.T) {
	for _, payload := range []string{strings.Repeat("x", 1<<17), strings.Repeat("\u200b\u0301", 4096), strings.Repeat("../a\u202e\r\n", 9990)} {
		text := payload + strings.Repeat("\r\nrow", 10)
		h := idleHarness(t, Host{}).withClipboard(platform.ClipboardContent{Text: text})
		h.typeText("read")
		h.press("V", key.ModShortcut)
		h.awaitWake()
		h.press(key.NameReturn, 0)
		sends := intentsOf[state.Send](h)
		if len(sends) != 1 || sends[0].Draft.Text != "read" || len(sends[0].Draft.Attachments) != 1 {
			t.Fatalf("paste of %d bytes displaced draft or blocked send", len(text))
		}
		if sends[0].Draft.Attachments[0].Text != strings.ReplaceAll(text, "\r\n", "\n") {
			t.Fatalf("paste of %d bytes lost source text", len(text))
		}
	}
}
