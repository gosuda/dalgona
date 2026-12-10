//go:build gui

package panel

import (
	"fmt"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type copyPanel struct {
	thread      state.ThreadKey
	export      pending
	pendingCopy string
	status      string
	errText     string
	replyBtn    Button
	diffBtn     Button
	mdBtn       Button
	jsonBtn     Button
}

func (c *copyPanel) open(r shell.Route) {
	*c = copyPanel{thread: r.Thread}
}

func (c *copyPanel) release(out *[]state.Intent) {
	c.export.release(out)
}

func (c *copyPanel) startExport(s *scene, format string) {
	c.errText, c.status = "", ""
	c.export.startCall(s, func(id state.CallID) state.Call {
		return state.ThreadExportCall(id, c.thread.Endpoint, rpc.ThreadExportParams{ThreadID: c.thread.Thread, Format: format})
	})
}

func (c *copyPanel) settle(gtx layout.Context, s *scene) {
	v, done := c.export.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.ThreadExportResult](v)
	if err != nil {
		c.errText = err.Error()
		return
	}
	c.writeClipboard(gtx, s, res.Content, res.Filename)
}

func (c *copyPanel) writeClipboard(gtx layout.Context, s *scene, text, label string) {
	if strings.TrimSpace(text) == "" {
		c.errText = "Nothing available to copy."
		return
	}
	if err := platform.WriteText(gtx.Source, text); err != nil {
		c.errText = err.Error()
		return
	}
	c.errText = ""
	c.status = fmt.Sprintf("Copied %s (%d bytes).", label, len(text))
	s.announce(platform.AnnounceCompletion, c.status)
}

func (c *copyPanel) handleClicks(gtx layout.Context, s *scene) {
	if c.replyBtn.Clicked(gtx) {
		tv, _ := s.env.View.Thread(c.thread)
		if reply := latestAssistantText(tv); reply != "" {
			c.writeClipboard(gtx, s, reply, "latest reply")
		} else {
			c.startExport(s, "markdown")
		}
	}
	if c.diffBtn.Clicked(gtx) {
		tv, _ := s.env.View.Thread(c.thread)
		if diff := latestChangeDiff(tv); diff != "" {
			c.writeClipboard(gtx, s, diff, "latest diff")
		} else {
			c.errText = "No file change diff is loaded in this thread."
		}
	}
	if c.mdBtn.Clicked(gtx) && !c.export.running() {
		c.startExport(s, "markdown")
	}
	if c.jsonBtn.Clicked(gtx) && !c.export.running() {
		c.startExport(s, "json")
	}
}

func (c *copyPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if c.thread.Thread == "" {
		return noThread(gtx, s, "copy")
	}
	c.settle(gtx, s)
	c.handleClicks(gtx, s)
	if c.pendingCopy != "" {
		text := c.pendingCopy
		c.pendingCopy = ""
		c.writeClipboard(gtx, s, text, "export")
	}
	c.mdBtn.Busy, c.jsonBtn.Busy = "", ""
	if c.export.running() {
		c.mdBtn.Busy = "Exporting"
		c.jsonBtn.Busy = "Exporting"
	}
	content := []layout.Widget{
		s.note("Choose what to copy from this thread to the system clipboard."),
		func(gtx layout.Context) layout.Dimensions {
			return flow(gtx, []layout.Widget{
				func(gtx layout.Context) layout.Dimensions {
					return c.replyBtn.Layout(gtx, s.frame, s.env, "Copy latest reply", Point)
				},
				func(gtx layout.Context) layout.Dimensions {
					return c.diffBtn.Layout(gtx, s.frame, s.env, "Copy latest diff", Secondary)
				},
				func(gtx layout.Context) layout.Dimensions {
					return c.mdBtn.Layout(gtx, s.frame, s.env, "Copy Markdown", Secondary)
				},
				func(gtx layout.Context) layout.Dimensions {
					return c.jsonBtn.Layout(gtx, s.frame, s.env, "Copy JSON", Quiet)
				},
			})
		},
	}
	if c.errText != "" {
		content = append(content, s.alert(c.errText))
	}
	if c.status != "" {
		content = append(content, s.note(c.status))
	}
	n, row := rows(content)
	return s.show(gtx, Content{
		Title:   titles["copy"],
		Context: ThreadContext(s.env.View, c.thread),
		Rows:    n,
		Row:     row,
	})
}

func latestAssistantText(tv *state.ThreadView) string {
	if tv == nil {
		return ""
	}
	for ti := len(tv.Turns) - 1; ti >= 0; ti-- {
		items := tv.Turns[ti].Items
		for ii := len(items) - 1; ii >= 0; ii-- {
			item := items[ii]
			if item.Header.Type != rpc.KindAgent {
				continue
			}
			if text := readLoadedItemField(tv, item, "text"); text != "" {
				return text
			}
		}
	}
	return ""
}

func readLoadedItemField(tv *state.ThreadView, item state.ItemView, field string) string {
	var b strings.Builder
	for _, ref := range item.Header.Contents {
		if ref.Field != field {
			continue
		}
		if page, ok := tv.Content(state.ContentKey{Item: item.Key, ContentID: ref.ContentID, Offset: 0}); ok {
			b.Write(page.Data)
		}
	}
	if item.Field == field {
		b.Write(item.Tail)
	}
	return strings.TrimSpace(b.String())
}

func latestChangeDiff(tv *state.ThreadView) string {
	if tv == nil {
		return ""
	}
	for ti := len(tv.Turns) - 1; ti >= 0; ti-- {
		items := tv.Turns[ti].Items
		for ii := len(items) - 1; ii >= 0; ii-- {
			if diff := itemDiffText(items[ii]); diff != "" {
				return diff
			}
		}
	}
	return ""
}

func itemDiffText(item state.ItemView) string {
	if item.Header.Type != rpc.KindFileChange || len(item.Changes) == 0 {
		return ""
	}
	var parts []string
	for _, ch := range item.Changes {
		if strings.TrimSpace(ch.Diff) != "" {
			parts = append(parts, ch.Diff)
		}
	}
	return strings.Join(parts, "\n")
}
