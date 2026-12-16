//go:build gui

package transcript

import (
	json "encoding/json/v2"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	sgrLine       = "\x1b[31mred\x1b[0m"
	clipboardLine = "\x1b]52;c;c3RvbGVu\x07"
	linkLine      = "\x1b]8;;https://evil.example/osc\x07osc link\x1b]8;;\x07"
	markupLine    = "[markup link](https://evil.example/markup)"
	toolLine      = "\x1b]8;;https://evil.example/tool\x1b\\tool link\x1b]8;;\x1b\\"
	controlOutput = sgrLine + "\n" + clipboardLine + "\n" + linkLine + "\n" + markupLine + "\n"
)

func controlRows(d *daemon) []rpc.HistoryTurn {
	parts, err := json.Marshal([]map[string]string{{"type": "inputText", "text": toolLine}})
	if err != nil {
		d.t.Fatal(err)
	}
	return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
		d.header("c1", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "exitCode": 0}, fieldData{name: "command", data: "printf"}, fieldData{name: "aggregatedOutput", data: controlOutput}),
		d.header("d1", rpc.KindDynamic, map[string]any{"tool": "probe", "status": rpc.StatusCompleted}, fieldData{name: "contentItems", data: string(parts), json: true}),
	)}
}

func TestRecordedOutputShowsControlSequencesAsTextAndExecutesNone(t *testing.T) {
	var opened []string
	deps := Deps{OpenLink: func(target string) error { opened = append(opened, target); return nil }}
	withTranscriptDeps(t, "high", deps, controlRows, func(t *testing.T, h *harness) {
		p := h.tr.panes[h.key]
		for _, id := range []string{"c1", "d1"} {
			p.rows[identity(h.key, "u1", id)].toggle.Click()
		}
		h.settle()
		h.expect(sgrLine, clipboardLine, linkLine, markupLine, toolLine)
		if mime, content, ok := h.router.WriteClipboard(); ok {
			t.Fatalf("drawing recorded output wrote %q to the clipboard as %q", content, mime)
		}
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		for _, line := range []string{linkLine, markupLine, toolLine} {
			at := labelOrigin(t, h, line)
			where := f32.Pt(float32(at.X)+40, float32(at.Y)+6)
			h.router.Queue(
				pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: where},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: where},
			)
			h.frame()
			h.keyPress(key.NameReturn, 0)
			h.settle()
		}
		if len(opened) != 0 {
			t.Fatalf("recorded output opened %q", opened)
		}
		if mime, content, ok := h.router.WriteClipboard(); ok {
			t.Fatalf("activating recorded output wrote %q to the clipboard as %q", content, mime)
		}
		h.click("Copy")
		mime, content, ok := h.router.WriteClipboard()
		if !ok || mime != "application/text" || string(content) != controlOutput {
			t.Fatalf("Copy wrote %q as %q (%v), want the recorded bytes %q; notice %q", content, mime, ok, controlOutput, h.tr.notice)
		}
	})
}
