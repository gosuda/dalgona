//go:build gui

package composer

import (
	"fmt"
	"image"
	"slices"
	"strings"

	giofont "gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/unit"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

var historySearchPolicy = textinput.Policy{
	Lines: textinput.SingleLine,
	Limit: textinput.Limit{Unit: textinput.Bytes, Max: 1024},
}

type historySearch struct {
	open    bool
	editor  *editor.Editor
	source  *platform.EditorInput
	saved   textinput.Draft
	matches []string
	index   int
}

func (h *historySearch) ensure() *editor.Editor {
	if h.editor != nil {
		return h.editor
	}
	source := platform.NewEditorInput()
	ed, err := editor.New(historySearchPolicy, textinput.Draft{}, source)
	if err == nil {
		ed.Claim(key.NameTab)
		h.editor, h.source = ed, source
	}
	return h.editor
}

func (h *historySearch) close() {
	h.open = false
	h.matches = nil
	h.index = 0
}

func (h *historySearch) focused(gtx layout.Context) bool {
	return h.open && h.editor != nil && gtx.Focused(h.editor.Tag())
}

func (h *historySearch) trigger(gtx layout.Context, d *Dock, env frame) {
	ed := h.ensure()
	if ed == nil {
		return
	}
	if !h.open {
		h.open = true
		h.saved = d.editor.Draft()
		_ = ed.SetDraft(textinput.Draft{})
		h.index = 0
		h.refresh(d.history(env))
		gtx.Execute(key.FocusCmd{Tag: ed.Tag()})
		return
	}
	h.refresh(d.history(env))
	if len(h.matches) > 0 {
		h.index = (h.index + 1) % len(h.matches)
	}
	gtx.Execute(key.FocusCmd{Tag: ed.Tag()})
}

func (h *historySearch) refresh(history []string) {
	query := ""
	if h.editor != nil {
		query = strings.TrimSpace(h.editor.Draft().Text)
	}
	h.matches = h.matches[:0]
	if query == "" {
		for _, prompt := range slices.Backward(history) {
			h.matches = append(h.matches, prompt)
		}
	} else {
		candidates := make([]ranker.Candidate, 0, len(history))
		for _, prompt := range slices.Backward(history) {
			candidates = append(candidates, ranker.Candidate{Fields: []string{prompt}})
		}
		for _, match := range ranker.Rank(query, candidates, 0) {
			h.matches = append(h.matches, history[len(history)-1-match.Index])
		}
	}
	if h.index >= len(h.matches) {
		h.index = 0
	}
}

func (h *historySearch) update(gtx layout.Context, d *Dock, env frame) {
	if !h.open {
		return
	}
	ed := h.ensure()
	if ed == nil {
		h.close()
		return
	}
	h.source.Clipboard, h.source.Wake = env.Clipboard, env.Wake
	if h.pollStepKey(gtx, d, env) {
		return
	}
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			break
		}
		if h.handleEditorEvent(gtx, d, env, ev) {
			return
		}
	}
	h.refresh(d.history(env))
}

func (h *historySearch) pollStepKey(gtx layout.Context, d *Dock, env frame) bool {
	for {
		ev, ok := gtx.Event(
			key.Filter{Focus: h.editor.Tag(), Name: "R", Required: key.ModCtrl},
			key.Filter{Focus: h.editor.Tag(), Name: "R", Required: key.ModShortcut},
		)
		if !ok {
			return false
		}
		if k, isKey := ev.(key.Event); isKey && k.State == key.Press {
			h.trigger(gtx, d, env)
			return true
		}
	}
}

func (h *historySearch) handleEditorEvent(gtx layout.Context, d *Dock, env frame, ev editor.Event) bool {
	switch ev.Kind {
	case editor.Submit:
		h.accept(gtx, d, env)
		return true
	case editor.Cancel:
		h.cancel(gtx, d)
		return true
	case editor.Key:
		if ev.Name == key.NameTab {
			h.accept(gtx, d, env)
			return true
		}
	case editor.Change:
		h.index = 0
	case editor.Rejected:
	}
	return false
}

func (h *historySearch) accept(gtx layout.Context, d *Dock, env frame) {
	h.refresh(d.history(env))
	chosen := h.saved.Text
	if len(h.matches) > 0 {
		chosen = h.matches[min(h.index, len(h.matches)-1)]
	}
	h.close()
	end := len(chosen)
	if d.setEditor(textinput.Draft{Text: chosen, Selection: textinput.Range{Start: end, End: end}}) == nil {
		d.recall.reset()
		d.palette.reopen()
		d.push(env)
	}
	gtx.Execute(focusEditor(d))
}

func (h *historySearch) cancel(gtx layout.Context, d *Dock) {
	saved := h.saved
	h.close()
	_ = d.setEditor(saved)
	gtx.Execute(focusEditor(d))
}

func (h *historySearch) layout(gtx layout.Context, look dockLook) layout.Dimensions {
	ed := h.ensure()
	if ed == nil {
		return layout.Dimensions{}
	}
	p := look.palette
	status := "No matching prompts"
	preview := ""
	if len(h.matches) > 0 {
		idx := min(h.index, len(h.matches)-1)
		status = fmt.Sprintf("Match %d/%d", idx+1, len(h.matches))
		preview = strings.ReplaceAll(h.matches[idx], "\n", " ")
	}
	return layout.Inset{Top: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return column(gtx, theme.Space1,
			func(gtx layout.Context) layout.Dimensions {
				st := caption(p.AccentText)
				st.Weight = theme.WeightStrong
				return chrome.PaintText(gtx, look.shaper, st, "Reverse history search (Ctrl+R) · "+status)
			},
			func(gtx layout.Context) layout.Dimensions {
				return h.layoutInput(gtx, ed, look)
			},
			func(gtx layout.Context) layout.Dimensions {
				if preview == "" {
					return layout.Dimensions{}
				}
				st := caption(p.Dim)
				st.MaxLines = 1
				return chrome.PaintText(gtx, look.shaper, st, preview)
			},
		)
	})
}

func (h *historySearch) layoutInput(gtx layout.Context, ed *editor.Editor, look dockLook) layout.Dimensions {
	p := look.palette
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), gtx.Constraints.Max.Y),
	}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Search prompt history").Add(gtx.Ops)
		return ed.Layout(gtx, editor.Style{
			Shaper:          look.shaper,
			Font:            giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
			Size:            unit.Sp(theme.InputTextSize),
			Text:            chrome.Material(gtx, p.Text),
			Selection:       chrome.Material(gtx, p.Line),
			Placeholder:     "Type to search previous prompts…",
			PlaceholderText: chrome.Material(gtx, p.Dim),
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y+2*padY)
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusTag)
	chrome.FillRRect(gtx, p.Canvas, box, radius)
	chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, padY), call)
	access.Add(gtx, box, platform.SemanticNode{
		ID: "history-search", Role: platform.RoleTextField, Name: "Search prompt history", Action: "edit",
	}, access.Actions{Editor: ed})
	return layout.Dimensions{Size: size}
}
