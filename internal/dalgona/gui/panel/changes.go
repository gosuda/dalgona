//go:build gui

package panel

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"

	giofont "gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	changesEmptyText       = "No changed files in this thread yet."
	changesFilterEmptyText = "Clear the filter to see all changed files: none match."
	changesFilterLabel     = "Filter changed files"
	changesFilterHint      = "Filter files…"
)

var changesFilterPolicy = textinput.Policy{
	Lines: textinput.SingleLine,
	Limit: textinput.Limit{Unit: textinput.Bytes, Max: lineLimit},
}

type Changes struct {
	frame Frame
	panel changesPanel
	open  bool
	out   []state.Intent
}

func NewChanges() *Changes {
	return &Changes{}
}

func (c *Changes) Opened(r shell.Route) {
	c.panel.release(&c.out)
	c.frame.Reset()
	c.open = true
	c.panel.open(r)
}

func (c *Changes) Layout(gtx layout.Context, env shell.Env) layout.Dimensions {
	s := &scene{env: env, frame: &c.frame, out: &c.out}
	s.close = func() { c.close(s) }
	c.flush(env)
	if !c.open {
		return layout.Dimensions{}
	}
	dims := c.panel.layout(gtx, s)
	c.flush(env)
	return dims
}

func (c *Changes) TextInputFocused(gtx layout.Context) bool {
	return c.open && c.panel.textInputFocused(gtx)
}

func (c *Changes) flush(env shell.Env) {
	for _, i := range c.out {
		env.Submit(i)
	}
	c.out = c.out[:0]
}

func (c *Changes) close(s *scene) {
	c.panel.release(&c.out)
	c.open = false
	c.flush(s.env)
	s.env.Close()
}

type changesPanel struct {
	thread     state.ThreadKey
	filter     *editor.Editor
	source     *platform.EditorInput
	selected   int
	split      bool
	prevBtn    Button
	nextBtn    Button
	unifiedBtn Button
	splitBtn   Button
	callersBtn Button
	quoteBtn   Button
	fileClicks []widget.Clickable
	asked      map[state.ContentKey]bool
}

type fileDiffEntry struct {
	path       string
	kind       string
	diff       string
	omitted    bool
	additions  int
	deletions  int
	counted    bool
	astSummary *rpc.ASTDiffSummary
}

type wireFileChange struct {
	Path        string              `json:"path"`
	Kind        jsontext.Value      `json:"kind"`
	Diff        string              `json:"diff"`
	DiffOmitted bool                `json:"diffOmitted"`
	Additions   *int                `json:"additions"`
	Deletions   *int                `json:"deletions"`
	ASTSummary  *rpc.ASTDiffSummary `json:"astSummary"`
}

type diffLineKind uint8

const (
	diffContext diffLineKind = iota
	diffAdd
	diffDelete
	diffHunk
	diffMeta
)

type parsedDiffLine struct {
	kind diffLineKind
	old  int
	new  int
	text string
}

type splitDiffPair struct {
	hunk  bool
	meta  bool
	text  string
	left  *parsedDiffLine
	right *parsedDiffLine
}

func (c *changesPanel) open(r shell.Route) {
	c.thread = r.Thread
	c.selected = 0
	c.asked = map[state.ContentKey]bool{}
	if c.filter != nil {
		_ = c.filter.SetDraft(textinput.Draft{})
	}
}

func (c *changesPanel) release(*[]state.Intent) {
	c.asked = nil
}

func (c *changesPanel) ensureFilter() *editor.Editor {
	if c.filter != nil {
		return c.filter
	}
	source := platform.NewEditorInput()
	ed, err := editor.New(changesFilterPolicy, textinput.Draft{}, source)
	if err == nil {
		c.filter, c.source = ed, source
	}
	return c.filter
}

func (c *changesPanel) textInputFocused(gtx layout.Context) bool {
	return c.filter != nil && gtx.Focused(c.filter.Tag())
}

func (c *changesPanel) filterQuery() string {
	if c.filter == nil {
		return ""
	}
	return strings.TrimSpace(c.filter.Draft().Text)
}

func (c *changesPanel) updateFilter(gtx layout.Context, s *scene) {
	ed := c.ensureFilter()
	if ed == nil {
		return
	}
	c.source.Clipboard, c.source.Wake = s.env.Clipboard, s.env.Wake
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			return
		}
		if ev.Kind == editor.Cancel {
			s.frame.RequestDismiss()
		}
	}
}

func (c *changesPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if s.env.Docked && s.env.Thread != (state.ThreadKey{}) && s.env.Thread != c.thread {
		c.open(shell.Route{Panel: "changes", Thread: s.env.Thread})
	}
	if c.thread.Thread == "" {
		return noThread(gtx, s, "changes")
	}
	c.updateFilter(gtx, s)
	tv, _ := s.env.View.Thread(c.thread)
	all, loading, readErr := c.collectChanges(tv, s.out)
	filtered := filterFileDiffs(all, c.filterQuery())
	c.clampSelection(len(filtered))
	c.handleControls(gtx, s, filtered)
	rowsWidgets := c.buildBody(s, all, filtered, loading, readErr)
	n, row := rows(rowsWidgets)
	var actions []layout.Widget
	if len(filtered) > 0 {
		actions = append(actions,
			func(gtx layout.Context) layout.Dimensions {
				c.callersBtn.Disabled = s.env.Open == nil
				return c.callersBtn.Layout(gtx, s.frame, s.env, "Callers", Quiet)
			},
			func(gtx layout.Context) layout.Dimensions {
				c.quoteBtn.Disabled = s.env.Quote == nil
				return c.quoteBtn.Layout(gtx, s.frame, s.env, "Quote", Secondary)
			},
		)
	}
	return s.show(gtx, Content{
		Title:   titles["changes"],
		Context: ThreadContext(s.env.View, c.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (c *changesPanel) clampSelection(count int) {
	if count <= 0 {
		c.selected = 0
		return
	}
	if c.selected < 0 {
		c.selected = 0
	}
	if c.selected >= count {
		c.selected = count - 1
	}
}

func (c *changesPanel) handleControls(gtx layout.Context, s *scene, filtered []fileDiffEntry) {
	if c.unifiedBtn.Clicked(gtx) {
		c.split = false
	}
	if c.splitBtn.Clicked(gtx) {
		c.split = true
	}
	c.handleFileNav(gtx, s, len(filtered))
	if len(filtered) > 0 && c.callersBtn.Clicked(gtx) && s.env.Open != nil {
		s.env.Open(shell.Route{Panel: "flow", Thread: c.thread, Context: filtered[c.selected].path})
	}
	if len(filtered) > 0 && c.quoteBtn.Clicked(gtx) && s.env.Quote != nil {
		s.env.Quote(formatDiffQuote(filtered[c.selected]))
	}
}

func (c *changesPanel) handleFileNav(gtx layout.Context, s *scene, count int) {
	if count > 1 {
		if c.prevBtn.Clicked(gtx) {
			c.stepSelection(-1, count)
			gtx.Execute(key.FocusCmd{Tag: &c.prevBtn.Clickable})
		}
		if c.nextBtn.Clicked(gtx) {
			c.stepSelection(1, count)
			gtx.Execute(key.FocusCmd{Tag: &c.nextBtn.Clickable})
		}
		c.pollArrows(gtx, s, count)
	}
	for i := range min(len(c.fileClicks), count) {
		if c.fileClicks[i].Clicked(gtx) {
			c.selected = i
			gtx.Execute(key.FocusCmd{Tag: &c.fileClicks[i]})
		}
	}
}

func (c *changesPanel) stepSelection(delta, count int) {
	if count <= 1 {
		return
	}
	c.selected = (c.selected + delta + count) % count
}

func (c *changesPanel) canPollArrows(gtx layout.Context, s *scene) bool {
	if c.textInputFocused(gtx) || s.env.TextInputFocused {
		return false
	}
	if !s.env.Docked {
		return true
	}
	return !s.env.Modal && s.frame.hasFocus(gtx)
}

func arrowKeyDelta(ev any) (int, bool) {
	k, ok := ev.(key.Event)
	if !ok || k.State != key.Press {
		return 0, false
	}
	if k.Name == key.NameLeftArrow {
		return -1, true
	}
	return 1, true
}

func (c *changesPanel) pollArrows(gtx layout.Context, s *scene, count int) {
	if !c.canPollArrows(gtx, s) {
		return
	}
	for {
		ev, ok := gtx.Event(
			key.Filter{Name: key.NameLeftArrow},
			key.Filter{Name: key.NameRightArrow},
		)
		if !ok {
			return
		}
		if delta, ok := arrowKeyDelta(ev); ok {
			c.stepSelection(delta, count)
		}
	}
}

func (c *changesPanel) buildBody(s *scene, all, filtered []fileDiffEntry, loading bool, readErr error) []layout.Widget {
	if readErr != nil {
		return []layout.Widget{s.alert("Could not load file changes: " + readErr.Error())}
	}
	if len(all) == 0 {
		if loading {
			return []layout.Widget{s.note("Loading file changes…")}
		}
		return []layout.Widget{s.note(changesEmptyText)}
	}
	out := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return c.layoutFilterBox(gtx, s) },
		func(gtx layout.Context) layout.Dimensions { return c.layoutToolbar(gtx, s, len(filtered)) },
	}
	if len(filtered) == 0 {
		return append(out, s.note(changesFilterEmptyText))
	}
	if len(c.fileClicks) != len(filtered) {
		c.fileClicks = make([]widget.Clickable, len(filtered))
	}
	if len(filtered) > 1 {
		out = append(out, func(gtx layout.Context) layout.Dimensions { return c.layoutFileList(gtx, s, filtered) })
	}
	active := filtered[c.selected]
	out = append(out, func(gtx layout.Context) layout.Dimensions { return c.layoutDiffCard(gtx, s, active) })
	return out
}

func (c *changesPanel) layoutFilterBox(gtx layout.Context, s *scene) layout.Dimensions {
	ed := c.ensureFilter()
	if ed == nil {
		return layout.Dimensions{}
	}
	p := s.env.Theme.Palette()
	s.frame.Focusable(ed.Tag())
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), gtx.Constraints.Max.Y),
	}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(changesFilterLabel).Add(gtx.Ops)
		return ed.Layout(gtx, editor.Style{
			Shaper:          s.env.Shaper,
			Font:            giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
			Size:            unit.Sp(theme.InputTextSize),
			Text:            chrome.Material(gtx, p.Text),
			Selection:       chrome.Material(gtx, selectionTint(p)),
			Placeholder:     changesFilterHint,
			PlaceholderText: chrome.Material(gtx, p.Dim),
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, max(chrome.Dp(gtx, theme.ControlHeight), dims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	edge := p.Line
	if gtx.Focused(ed.Tag()) {
		edge = p.Strong
	}
	chrome.FillRRect(gtx, p.Canvas, box, radius)
	chrome.StrokeRRect(gtx, edge, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, (size.Y-dims.Size.Y)/2), call)
	if gtx.Focused(ed.Tag()) {
		chrome.FocusRing(gtx, p.Text, size, radius)
	}
	access.Add(gtx, box, platform.SemanticNode{
		ID: "changes-filter", Role: platform.RoleTextField, Name: changesFilterLabel,
		Placeholder: changesFilterHint, Action: "edit",
	}, access.Actions{Editor: ed})
	return layout.Dimensions{Size: size}
}

func (c *changesPanel) layoutToolbar(gtx layout.Context, s *scene, count int) layout.Dimensions {
	p := s.env.Theme.Palette()
	indexText := "0/0"
	if count > 0 {
		indexText = fmt.Sprintf("%d/%d", c.selected+1, count)
	}
	unifiedKind, splitKind := Secondary, Quiet
	if c.split {
		unifiedKind, splitKind = Quiet, Secondary
	}
	c.prevBtn.Disabled = count <= 1
	c.nextBtn.Disabled = count <= 1
	widgets := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return c.prevBtn.Layout(gtx, s.frame, s.env, "Prev", Quiet)
		},
		func(gtx layout.Context) layout.Dimensions {
			st := codeText(p)
			st.Color = p.Dim
			st.MaxLines = 1
			inner := gtx
			inner.Constraints.Min = image.Point{}
			call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.env.Shaper, st, indexText)
			})
			h := max(dims.Size.Y, chrome.Dp(gtx, theme.ControlHeight))
			chrome.Place(gtx, image.Pt(0, (h-dims.Size.Y)/2), call)
			return layout.Dimensions{Size: image.Pt(dims.Size.X, h)}
		},
		func(gtx layout.Context) layout.Dimensions {
			return c.nextBtn.Layout(gtx, s.frame, s.env, "Next", Quiet)
		},
		func(gtx layout.Context) layout.Dimensions {
			return c.unifiedBtn.Layout(gtx, s.frame, s.env, "Unified", unifiedKind)
		},
		func(gtx layout.Context) layout.Dimensions {
			return c.splitBtn.Layout(gtx, s.frame, s.env, "Split", splitKind)
		},
	}
	return flow(gtx, widgets)
}

func (c *changesPanel) layoutFileList(gtx layout.Context, s *scene, files []fileDiffEntry) layout.Dimensions {
	children := make([]layout.FlexChild, 0, len(files))
	for i, entry := range files {
		idx, item := i, entry
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return c.layoutFileRow(gtx, s, idx, item)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (c *changesPanel) layoutFileRow(gtx layout.Context, s *scene, idx int, item fileDiffEntry) layout.Dimensions {
	click := &c.fileClicks[idx]
	selected := idx == c.selected
	label := textinput.ApprovalText(item.path)
	s.frame.Focusable(click)
	dims := chrome.Clickable(gtx, click, s.env.Theme.Palette().Text, chrome.Dp(gtx, theme.RadiusTag), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		semantic.SelectedOp(selected).Add(gtx.Ops)
		return paintFileRow(gtx, s, click, item, selected)
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{
		ID: platform.NodeID(access.Path("changes-file", strconv.Itoa(idx))), Role: platform.RoleButton,
		Name: label, Description: fileSummaryText(item), Selectable: true, Selected: selected, Action: "select",
	}, access.Actions{Click: click})
	return dims
}

func paintFileRow(gtx layout.Context, s *scene, click *widget.Clickable, item fileDiffEntry, selected bool) layout.Dimensions {
	p := s.env.Theme.Palette()
	padX, padY := chrome.Dp(gtx, theme.Space3), chrome.Dp(gtx, theme.Space2)
	inner := gtx
	inner.Constraints.Min = image.Pt(max(0, gtx.Constraints.Max.X-2*padX), 0)
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
	call, contentDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return layoutFileSummaryRow(gtx, s, p, item, false)
	})
	size := image.Pt(gtx.Constraints.Max.X, max(chrome.Dp(gtx, theme.TargetMin), contentDims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusTag)
	chrome.Cursor(gtx, box, pointer.CursorPointer)
	if selected {
		chrome.FillRRect(gtx, p.Tone, box, radius)
		chrome.FillRect(gtx, p.AccentText, image.Rect(0, chrome.Dp(gtx, theme.Space1), chrome.Dp(gtx, theme.SelectionBarWidth), size.Y-chrome.Dp(gtx, theme.Space1)))
	} else if click.Hovered() {
		chrome.RowHover(gtx, p, box, radius, false)
	}
	chrome.Place(gtx, image.Pt(padX, (size.Y-contentDims.Size.Y)/2), call)
	return layout.Dimensions{Size: size}
}

func layoutFileSummaryRow(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry, strong bool) layout.Dimensions {
	pathStyle := codeText(p)
	pathStyle.MaxLines = 1
	if strong {
		pathStyle.Weight = theme.WeightControl
	}
	children := []layout.FlexChild{
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, s.env.Shaper, pathStyle, textinput.ApprovalText(item.path))
		}),
		layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return drawChangeCounts(gtx, s, p, item)
		}),
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func drawChangeCounts(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry) layout.Dimensions {
	kindStyle := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightText, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.Dim, MaxLines: 1,
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, s.env.Shaper, kindStyle, changeKindLabel(item.kind))
		}),
	}
	if item.counted {
		addSt := chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightStrong, Size: theme.SizeCaption, Leading: theme.LeadingTight, Color: p.AddedText, MaxLines: 1}
		delSt := chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeCaption, Leading: theme.LeadingTight, Color: p.FailedText, MaxLines: 1}
		children = append(children,
			layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.env.Shaper, addSt, "+"+strconv.Itoa(item.additions))
			}),
			layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.env.Shaper, delSt, "−"+strconv.Itoa(item.deletions))
			}),
		)
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func (c *changesPanel) layoutDiffCard(gtx layout.Context, s *scene, item fileDiffEntry) layout.Dimensions {
	p := s.env.Theme.Palette()
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layoutFileSummaryRow(gtx, s, p, item, true)
		}),
	}
	if item.astSummary != nil {
		children = append(children,
			layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, s.env.Shaper, noteText(p), formatChangesASTHeader(item.astSummary))
			}),
		)
	}
	children = append(children,
		layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return c.layoutDiffBox(gtx, s, p, item)
		}),
	)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func changesSymbolChangeLabel(change string) string {
	if change == "signature" {
		return "signature changed"
	}
	return change
}

func pluralCount(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func formatChangesASTHeader(sum *rpc.ASTDiffSummary) string {
	parts := []string{"AST"}
	if sum.Language != "" {
		parts = append(parts, sum.Language)
	}
	if len(sum.Symbols) > 0 {
		names := make([]string, 0, min(len(sum.Symbols), 3))
		for i := range min(len(sum.Symbols), 3) {
			names = append(names, changesSymbolChangeLabel(sum.Symbols[i].Change)+" "+sum.Symbols[i].Name)
		}
		symText := strings.Join(names, ", ")
		if len(sum.Symbols) > 3 {
			symText += fmt.Sprintf(" +%d more", len(sum.Symbols)-3)
		}
		parts = append(parts, symText)
	}
	if n := len(sum.ImportsAdded) + len(sum.ImportsRemoved); n > 0 {
		parts = append(parts, pluralCount(n, "import edit", "import edits"))
	}
	if len(sum.CallsChanged) > 0 {
		parts = append(parts, pluralCount(len(sum.CallsChanged), "call", "calls"))
	}
	return strings.Join(parts, " · ")
}

func (c *changesPanel) layoutDiffBox(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry) layout.Dimensions {
	pad := chrome.Dp(gtx, theme.DiffPadding)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*pad), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*pad), gtx.Constraints.Max.Y),
	}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return c.layoutDiffBody(gtx, s, p, item)
	})
	size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y+2*pad)
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	chrome.FillRRect(gtx, p.Canvas, box, radius)
	chrome.StrokeRRect(gtx, p.Line, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(pad, pad), call)
	return layout.Dimensions{Size: size}
}

func (c *changesPanel) layoutDiffBody(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry) layout.Dimensions {
	if item.omitted {
		return chrome.DrawText(gtx, s.env.Shaper, noteText(p), "Diff not shown.")
	}
	lines := parseUnifiedLines(item.diff)
	if len(lines) == 0 {
		return chrome.DrawText(gtx, s.env.Shaper, noteText(p), "No line changes reported.")
	}
	if c.split {
		return layoutSplitDiff(gtx, s, p, buildSplitPairs(lines))
	}
	return layoutUnifiedDiff(gtx, s, p, lines)
}

func layoutUnifiedDiff(gtx layout.Context, s *scene, p theme.Palette, lines []parsedDiffLine) layout.Dimensions {
	children := make([]layout.FlexChild, 0, len(lines))
	for _, line := range lines {
		ln := line
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return drawUnifiedLine(gtx, s, p, ln)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func drawUnifiedLine(gtx layout.Context, s *scene, p theme.Palette, ln parsedDiffLine) layout.Dimensions {
	if ln.kind == diffHunk || ln.kind == diffMeta {
		st := codeText(p)
		st.Size = theme.SizeCaption
		st.Color = p.Dim
		if ln.kind == diffHunk {
			st.Weight, st.Color = theme.WeightControl, p.AccentText
		}
		return layout.Inset{Top: dpUnit(theme.Space1), Bottom: dpUnit(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, s.env.Shaper, st, ln.text)
		})
	}
	numW := chrome.Dp(gtx, theme.DiffNumberWidth)
	signW := chrome.Dp(gtx, theme.DiffSignWidth)
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Start}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawLineNumber(gtx, s, p, ln.old, numW) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawLineNumber(gtx, s, p, ln.new, numW) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawDiffSign(gtx, s, p, ln.kind, signW) }),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return drawDiffCode(gtx, s, p, ln.kind, ln.text) }),
	)
}

func layoutSplitDiff(gtx layout.Context, s *scene, p theme.Palette, pairs []splitDiffPair) layout.Dimensions {
	children := make([]layout.FlexChild, 0, len(pairs))
	for _, pair := range pairs {
		pr := pair
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return drawSplitPair(gtx, s, p, pr)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func drawSplitPair(gtx layout.Context, s *scene, p theme.Palette, pr splitDiffPair) layout.Dimensions {
	if pr.hunk || pr.meta {
		kind := diffMeta
		if pr.hunk {
			kind = diffHunk
		}
		return drawUnifiedLine(gtx, s, p, parsedDiffLine{kind: kind, text: pr.text})
	}
	border := chrome.Dp(gtx, theme.BorderWidth)
	gap := chrome.Dp(gtx, theme.Space1)
	paneW := max(0, (gtx.Constraints.Max.X-border-2*gap)/2)
	leftGtx := gtx
	leftGtx.Constraints = layout.Constraints{Min: image.Pt(paneW, 0), Max: image.Pt(paneW, gtx.Constraints.Max.Y)}
	rightGtx := leftGtx
	leftCall, leftDims := chrome.Record(leftGtx, func(gtx layout.Context) layout.Dimensions {
		return drawSplitHalf(gtx, s, p, pr.left, true)
	})
	rightCall, rightDims := chrome.Record(rightGtx, func(gtx layout.Context) layout.Dimensions {
		return drawSplitHalf(gtx, s, p, pr.right, false)
	})
	h := max(leftDims.Size.Y, rightDims.Size.Y)
	chrome.Place(gtx, image.Point{}, leftCall)
	chrome.FillRect(gtx, p.Line, image.Rect(paneW+gap, 0, paneW+gap+border, h))
	chrome.Place(gtx, image.Pt(paneW+2*gap+border, 0), rightCall)
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h)}
}

func drawSplitHalf(gtx layout.Context, s *scene, p theme.Palette, ln *parsedDiffLine, useOld bool) layout.Dimensions {
	if ln == nil {
		return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, chrome.Dp(gtx, theme.DiffLineHeight))}
	}
	num := ln.new
	if useOld {
		num = ln.old
	}
	numW := chrome.Dp(gtx, theme.DiffNumberWidth)
	signW := chrome.Dp(gtx, theme.DiffSignWidth)
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Start}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawLineNumber(gtx, s, p, num, numW) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawDiffSign(gtx, s, p, ln.kind, signW) }),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return drawDiffCode(gtx, s, p, ln.kind, ln.text) }),
	)
}

func drawLineNumber(gtx layout.Context, s *scene, p theme.Palette, num, width int) layout.Dimensions {
	st := codeText(p)
	st.Size, st.Color, st.MaxLines = theme.SizeCaption, p.Dim, 1
	h := chrome.Dp(gtx, theme.DiffLineHeight)
	if num <= 0 {
		return layout.Dimensions{Size: image.Pt(width, h)}
	}
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(width, gtx.Constraints.Max.Y)}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, s.env.Shaper, st, strconv.Itoa(num))
	})
	rowH := max(dims.Size.Y, h)
	padRight := chrome.Dp(gtx, theme.Space1)
	x := max(0, width-dims.Size.X-padRight)
	chrome.Place(gtx, image.Pt(x, (rowH-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: image.Pt(width, rowH)}
}

func drawDiffSign(gtx layout.Context, s *scene, p theme.Palette, kind diffLineKind, width int) layout.Dimensions {
	sign, col, weight := " ", p.Dim, theme.WeightText
	switch kind {
	case diffAdd:
		sign, col, weight = "+", p.AddedText, theme.WeightStrong
	case diffDelete:
		sign, col = "−", p.FailedText
	case diffContext, diffHunk, diffMeta:
	}
	st := codeText(p)
	st.Size, st.Color, st.Weight, st.MaxLines = theme.SizeCaption, col, weight, 1
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(width, gtx.Constraints.Max.Y)}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, s.env.Shaper, st, sign)
	})
	rowH := max(dims.Size.Y, chrome.Dp(gtx, theme.DiffLineHeight))
	chrome.Place(gtx, image.Pt(max(0, (width-dims.Size.X)/2), (rowH-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: image.Pt(width, rowH)}
}

func drawDiffCode(gtx layout.Context, s *scene, p theme.Palette, kind diffLineKind, text string) layout.Dimensions {
	col := p.Text
	switch kind {
	case diffAdd:
		col = p.AddedText
	case diffDelete:
		col = p.FailedText
	case diffContext, diffHunk, diffMeta:
	}
	st := codeText(p)
	st.Size, st.Color = theme.SizeCaption, col
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.DrawText(gtx, s.env.Shaper, st, strings.ReplaceAll(text, "\t", "    "))
	})
	rowH := max(dims.Size.Y, chrome.Dp(gtx, theme.DiffLineHeight))
	chrome.Place(gtx, image.Pt(0, (rowH-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: image.Pt(dims.Size.X, rowH)}
}

func (c *changesPanel) collectChanges(tv *state.ThreadView, out *[]state.Intent) (entries []fileDiffEntry, loading bool, readErr error) {
	if tv == nil {
		return nil, false, nil
	}
	for _, turn := range tv.Turns {
		for _, item := range turn.Items {
			more, itemLoading, err := c.itemChanges(tv, item, out)
			entries = append(entries, more...)
			loading = loading || itemLoading
			if readErr == nil && err != nil {
				readErr = err
			}
		}
	}
	return entries, loading, readErr
}

func (c *changesPanel) itemChanges(tv *state.ThreadView, item state.ItemView, out *[]state.Intent) ([]fileDiffEntry, bool, error) {
	if item.Header.Type != rpc.KindFileChange {
		return nil, false, nil
	}
	if len(item.Changes) > 0 {
		return liveFileDiffs(item.Changes), false, nil
	}
	for _, ref := range item.Header.Contents {
		if ref.Field != "changes" {
			continue
		}
		raw, loading, err := c.readAllPages(tv, item, ref, out)
		if loading || err != nil || len(raw) == 0 {
			return nil, loading, err
		}
		parsed, parseErr := decodeWireChanges(raw)
		return parsed, false, parseErr
	}
	return nil, false, nil
}

func (c *changesPanel) readAllPages(tv *state.ThreadView, item state.ItemView, ref rpc.ContentReference, out *[]state.Intent) ([]byte, bool, error) {
	var buf []byte
	var offset uint64
	for {
		key := state.ContentKey{Item: item.Key, ContentID: ref.ContentID, Offset: offset}
		page, ok := tv.Content(key)
		if !ok {
			c.requestPage(key, out)
			return nil, true, nil
		}
		if page.Err != nil {
			return nil, false, page.Err
		}
		if page.Loading {
			return nil, true, nil
		}
		buf = append(buf, page.Data...)
		if page.Next >= page.Total || page.Next <= offset {
			return buf, false, nil
		}
		offset = page.Next
	}
}

func (c *changesPanel) requestPage(key state.ContentKey, out *[]state.Intent) {
	if c.asked == nil {
		c.asked = map[state.ContentKey]bool{}
	}
	if c.asked[key] {
		return
	}
	c.asked[key] = true
	*out = append(*out, state.ReadContent{
		Thread: c.thread, Item: key.Item, ContentID: key.ContentID, Offset: key.Offset,
	})
}

func liveFileDiffs(changes []rpc.FileChange) []fileDiffEntry {
	out := make([]fileDiffEntry, 0, len(changes))
	for _, ch := range changes {
		adds, dels := ch.Additions, ch.Deletions
		counted := !ch.DiffOmitted
		if counted && adds == 0 && dels == 0 && ch.Diff != "" {
			adds, dels = countDiffEdits(ch.Diff)
		}
		out = append(out, fileDiffEntry{
			path: ch.Path, kind: ch.Kind, diff: ch.Diff, omitted: ch.DiffOmitted,
			additions: adds, deletions: dels, counted: counted, astSummary: ch.ASTSummary,
		})
	}
	return out
}

func decodeWireChanges(raw []byte) ([]fileDiffEntry, error) {
	var wire []wireFileChange
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	out := make([]fileDiffEntry, 0, len(wire))
	for _, w := range wire {
		entry := fileDiffEntry{
			path: w.Path, kind: parseChangeKind(w.Kind), diff: w.Diff, omitted: w.DiffOmitted, astSummary: w.ASTSummary,
		}
		applyWireCounts(&entry, w)
		out = append(out, entry)
	}
	return out, nil
}

func applyWireCounts(entry *fileDiffEntry, w wireFileChange) {
	if w.Additions != nil || w.Deletions != nil {
		entry.counted = true
		if w.Additions != nil {
			entry.additions = *w.Additions
		}
		if w.Deletions != nil {
			entry.deletions = *w.Deletions
		}
		return
	}
	if !w.DiffOmitted && w.Diff != "" {
		entry.additions, entry.deletions = countDiffEdits(w.Diff)
		entry.counted = true
	}
}

func parseChangeKind(raw jsontext.Value) string {
	if len(raw) == 0 {
		return rpc.KindUpdate
	}
	var str string
	if json.Unmarshal(raw, &str) == nil && str != "" {
		return str
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Type != "" {
		return obj.Type
	}
	return rpc.KindUpdate
}

func changeKindLabel(kind string) string {
	switch kind {
	case rpc.KindAdd:
		return "Added"
	case rpc.KindDelete:
		return "Deleted"
	case rpc.KindUpdate, "":
		return "Changed"
	default:
		return kind
	}
}

func fileSummaryText(item fileDiffEntry) string {
	label := changeKindLabel(item.kind)
	if !item.counted {
		return label
	}
	return fmt.Sprintf("%s +%d −%d", label, item.additions, item.deletions)
}

func filterFileDiffs(all []fileDiffEntry, query string) []fileDiffEntry {
	if query == "" {
		return all
	}
	q := strings.ToLower(query)
	out := make([]fileDiffEntry, 0, len(all))
	for _, entry := range all {
		if strings.Contains(strings.ToLower(entry.path), q) || strings.Contains(strings.ToLower(changeKindLabel(entry.kind)), q) {
			out = append(out, entry)
		}
	}
	return out
}

func formatDiffQuote(entry fileDiffEntry) string {
	body := strings.TrimSpace(entry.diff)
	if body == "" {
		return fmt.Sprintf("`%s` (%s)", entry.path, fileSummaryText(entry))
	}
	return fmt.Sprintf("`%s`\n```diff\n%s\n```", entry.path, body)
}

func countDiffEdits(diff string) (adds, dels int) {
	for _, ln := range parseUnifiedLines(diff) {
		switch ln.kind {
		case diffAdd:
			adds++
		case diffDelete:
			dels++
		case diffContext, diffHunk, diffMeta:
		}
	}
	return adds, dels
}

type diffRangeCursor struct {
	old, fresh, oldLeft, freshLeft int
}

func parseUnifiedLines(diff string) []parsedDiffLine {
	if strings.TrimSpace(diff) == "" {
		return nil
	}
	var out []parsedDiffLine
	var cursor diffRangeCursor
	for raw := range strings.SplitSeq(strings.TrimSuffix(diff, "\n"), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		inHunk := cursor.oldLeft > 0 || cursor.freshLeft > 0
		item := classifyDiffLine(line, inHunk)
		if item.kind == diffHunk {
			cursor = parseHunkHeader(line)
		} else {
			cursor.step(&item, line)
		}
		out = append(out, item)
	}
	return out
}

func classifyDiffLine(line string, inHunk bool) parsedDiffLine {
	if strings.HasPrefix(line, "@@ ") {
		return parsedDiffLine{kind: diffHunk, text: line}
	}
	if inHunk {
		switch {
		case strings.HasPrefix(line, "+"):
			return parsedDiffLine{kind: diffAdd, text: line[1:]}
		case strings.HasPrefix(line, "-"):
			return parsedDiffLine{kind: diffDelete, text: line[1:]}
		case strings.HasPrefix(line, " "):
			return parsedDiffLine{kind: diffContext, text: line[1:]}
		}
		return parsedDiffLine{kind: diffContext, text: line}
	}
	for _, prefix := range [...]string{"--- ", "+++ ", "Binary files ", "rename ", "diff --git "} {
		if strings.HasPrefix(line, prefix) {
			return parsedDiffLine{kind: diffMeta, text: line}
		}
	}
	return parsedDiffLine{kind: diffContext, text: line}
}

func (c *diffRangeCursor) step(item *parsedDiffLine, raw string) {
	switch {
	case item.kind == diffAdd && c.freshLeft > 0:
		item.new = c.fresh
		c.fresh++
		c.freshLeft--
	case item.kind == diffDelete && c.oldLeft > 0:
		item.old = c.old
		c.old++
		c.oldLeft--
	case item.kind == diffContext && strings.HasPrefix(raw, " ") && c.oldLeft > 0 && c.freshLeft > 0:
		item.old, item.new = c.old, c.fresh
		c.old++
		c.fresh++
		c.oldLeft--
		c.freshLeft--
	}
}

func parseHunkHeader(line string) diffRangeCursor {
	fields, _, ok := strings.Cut(strings.TrimPrefix(line, "@@ -"), " @@")
	if !ok {
		return diffRangeCursor{}
	}
	oldPart, newPart, ok := strings.Cut(fields, " +")
	if !ok {
		return diffRangeCursor{}
	}
	oldStart, oldCount := parseSpan(oldPart)
	newStart, newCount := parseSpan(newPart)
	return diffRangeCursor{old: oldStart, oldLeft: oldCount, fresh: newStart, freshLeft: newCount}
}

func parseSpan(text string) (start, count int) {
	first, length, explicit := strings.Cut(text, ",")
	start, err := strconv.Atoi(first)
	if err != nil || start < 0 {
		return 0, 0
	}
	if !explicit && start != math.MaxInt {
		return start, 1
	}
	count, err = strconv.Atoi(length)
	if err != nil || count < 0 || count > math.MaxInt-start {
		return 0, 0
	}
	return start, count
}

func buildSplitPairs(lines []parsedDiffLine) []splitDiffPair {
	var out []splitDiffPair
	for i := 0; i < len(lines); {
		ln := lines[i]
		if ln.kind == diffHunk || ln.kind == diffMeta {
			out = append(out, splitDiffPair{hunk: ln.kind == diffHunk, meta: ln.kind == diffMeta, text: ln.text})
			i++
			continue
		}
		if ln.kind == diffContext {
			copyLine := ln
			out = append(out, splitDiffPair{left: &copyLine, right: &copyLine})
			i++
			continue
		}
		dels, adds, next := collectEditRun(lines, i)
		for k := range max(len(dels), len(adds)) {
			var pair splitDiffPair
			if k < len(dels) {
				d := dels[k]
				pair.left = &d
			}
			if k < len(adds) {
				a := adds[k]
				pair.right = &a
			}
			out = append(out, pair)
		}
		i = next
	}
	return out
}

func collectEditRun(lines []parsedDiffLine, start int) (dels, adds []parsedDiffLine, next int) {
	i := start
	for i < len(lines) && (lines[i].kind == diffDelete || lines[i].kind == diffAdd) {
		if lines[i].kind == diffDelete {
			dels = append(dels, lines[i])
		} else {
			adds = append(adds, lines[i])
		}
		i++
	}
	return dels, adds, i
}
