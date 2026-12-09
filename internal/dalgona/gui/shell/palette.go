//go:build gui

package shell

import (
	"cmp"
	"image"
	"runtime"
	"slices"
	"strings"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	paletteTopOffset   theme.Dp = 72
	paletteMaxWidth    theme.Dp = 620
	paletteMaxListH    theme.Dp = 320
	paletteRowHeight   theme.Dp = 38
	palettePageStep             = 8
	paletteMaxRecent            = 12
	paletteQueryLimit           = 256
	paletteTitleLabel           = "Command palette"
	palettePlaceholder          = "Search commands and threads…"
	paletteEmptyText            = "No matching commands or threads"
	paletteButtonLabel          = "Command palette"
)

type paletteItem struct {
	id       string
	label    string
	detail   string
	keywords []string
	shortcut string
	reason   string
	recent   bool
	hits     []int
	run      func()
}

type commandPalette struct {
	open      bool
	focus     bool
	opener    event.Tag
	editor    *platform.Editor
	list      layout.List
	bar       chrome.Scrollbar
	enter     chrome.EnterMotion
	scrim     gesture.Click
	guard     int
	clicks    []widget.Clickable
	active    int
	lastQuery string
	recent    []string
	trigger   widget.Clickable
	tip       chrome.Tooltip
}

func shortcutText(chord string) string {
	if runtime.GOOS == "darwin" {
		r := strings.NewReplacer("Mod+", "⌘", "Shift+", "⇧")
		return r.Replace(chord)
	}
	return strings.ReplaceAll(chord, "Mod+", "Ctrl+")
}

var commandShortcuts = map[string]string{
	newRoute:      "Mod+N",
	settingsRoute: "Mod+,",
	changesRoute:  "Mod+Shift+D",
}

func (p *commandPalette) ensureEditor() *platform.Editor {
	if p.editor != nil {
		return p.editor
	}
	ed, err := platform.NewEditor(textinput.Policy{
		Lines: textinput.SingleLine,
		Limit: textinput.Limit{Unit: textinput.Bytes, Max: paletteQueryLimit},
	}, textinput.Draft{})
	if err == nil {
		ed.Claim(key.NameUpArrow, key.NameDownArrow, key.NamePageUp, key.NamePageDown, key.NameTab)
		p.editor = ed
	}
	return p.editor
}

func (p *commandPalette) focused(gtx layout.Context) bool {
	return p.open && p.editor != nil && gtx.Focused(p.editor.Tag())
}

func (p *commandPalette) query() string {
	if p.editor == nil {
		return ""
	}
	return p.editor.Draft().Text
}

func (p *commandPalette) recordRecent(id string) {
	if id == "" {
		return
	}
	next := make([]string, 0, min(len(p.recent)+1, paletteMaxRecent))
	next = append(next, id)
	for _, old := range p.recent {
		if old != id && len(next) < paletteMaxRecent {
			next = append(next, old)
		}
	}
	p.recent = next
}

func (s *Shell) OpenPalette(query string) {
	s.openPalette(query, nil)
}

func (s *Shell) openPalette(query string, opener event.Tag) {
	s.menu.open, s.apps.open, s.band.folderOpen = false, false, false
	ed := s.palette.ensureEditor()
	if ed != nil {
		_ = ed.SetDraft(textinput.Draft{Text: query, Selection: textinput.Range{Start: len(query), End: len(query)}})
	}
	s.palette.open = true
	s.palette.focus = true
	s.palette.opener = opener
	s.palette.active = 0
	s.palette.lastQuery = query
	s.palette.list = layout.List{Axis: layout.Vertical}
	s.palette.bar = chrome.Scrollbar{}
	s.palette.enter.Trigger()
	s.palette.scrim = gesture.Click{}
}

func (s *Shell) closePalette() {
	if !s.palette.open {
		return
	}
	opener := s.palette.opener
	s.palette.open = false
	s.palette.focus = false
	s.palette.opener = nil
	s.focus.restore(opener)
}

func (s *Shell) togglePalette(opener event.Tag) {
	if s.palette.open {
		s.closePalette()
		return
	}
	s.openPalette("", opener)
}

func (s *Shell) updatePalette(gtx layout.Context, f frame) {
	if s.palette.trigger.Clicked(gtx) {
		s.togglePalette(&s.palette.trigger)
		gtx.Execute(op.InvalidateCmd{})
	}
	if !s.palette.open {
		return
	}
	rows := s.paletteRows(f, s.palette.query())
	s.syncPaletteSelection(rows)
	s.pollPaletteScrim(gtx)
	if !s.palette.open {
		return
	}
	rows = s.pollPaletteEditor(gtx, f, rows)
	if !s.palette.open {
		return
	}
	s.pollPaletteClicks(gtx, rows)
}

func (s *Shell) syncPaletteSelection(rows []paletteItem) {
	q := s.palette.query()
	if q != s.palette.lastQuery {
		s.palette.lastQuery = q
		s.palette.active = firstEnabledRow(rows)
		s.palette.list.Position = layout.Position{}
		return
	}
	if s.palette.active < 0 || s.palette.active >= len(rows) || rows[s.palette.active].reason != "" {
		s.palette.active = firstEnabledRow(rows)
	}
}

func firstEnabledRow(rows []paletteItem) int {
	for i, r := range rows {
		if r.reason == "" {
			return i
		}
	}
	if len(rows) > 0 {
		return 0
	}
	return -1
}

func stepEnabledRow(rows []paletteItem, cur, delta int) int {
	if len(rows) == 0 {
		return -1
	}
	cur = max(cur, 0)
	if delta == 1 || delta == -1 {
		return wrapEnabledRow(rows, cur, delta)
	}
	return clampEnabledRow(rows, cur, delta)
}

func wrapEnabledRow(rows []paletteItem, cur, delta int) int {
	for range rows {
		cur = (cur + delta + len(rows)) % len(rows)
		if rows[cur].reason == "" {
			return cur
		}
	}
	return -1
}

func clampEnabledRow(rows []paletteItem, cur, delta int) int {
	target := min(max(cur+delta, 0), len(rows)-1)
	dir := 1
	if delta < 0 {
		dir = -1
	}
	for i := target; i >= 0 && i < len(rows); i += dir {
		if rows[i].reason == "" {
			return i
		}
	}
	return firstEnabledRow(rows)
}

func (s *Shell) pollPaletteScrim(gtx layout.Context) {
	for {
		ev, ok := s.palette.scrim.Update(gtx.Source)
		if !ok {
			return
		}
		if ev.Kind == gesture.KindClick {
			s.closePalette()
			gtx.Execute(op.InvalidateCmd{})
			return
		}
	}
}

func (s *Shell) pollPaletteEditor(gtx layout.Context, f frame, rows []paletteItem) []paletteItem {
	ed := s.palette.ensureEditor()
	if ed == nil {
		return rows
	}
	ed.Clipboard, ed.Wake = s.clipboard, s.wake
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			return rows
		}
		rows = s.handlePaletteEvent(gtx, f, rows, ev)
		if !s.palette.open {
			return rows
		}
	}
}

func (s *Shell) handlePaletteEvent(gtx layout.Context, f frame, rows []paletteItem, ev platform.EditorEvent) []paletteItem {
	if s.palette.query() != s.palette.lastQuery {
		rows = s.paletteRows(f, s.palette.query())
		s.syncPaletteSelection(rows)
	}
	switch ev.Kind {
	case platform.EditorCancel:
		s.closePalette()
		gtx.Execute(op.InvalidateCmd{})
	case platform.EditorSubmit:
		s.runPaletteRow(gtx, rows, s.palette.active)
	case platform.EditorKey:
		s.handlePaletteKey(rows, ev.Name)
	case platform.EditorChange:
		rows = s.paletteRows(f, s.palette.query())
		s.syncPaletteSelection(rows)
	case platform.EditorRejected:
	}
	return rows
}

func (s *Shell) handlePaletteKey(rows []paletteItem, name key.Name) {
	delta := 0
	switch name { //nolint:exhaustive // editor only claims navigation keys for the palette.
	case key.NameDownArrow, key.NameTab:
		delta = 1
	case key.NameUpArrow:
		delta = -1
	case key.NamePageDown:
		delta = palettePageStep
	case key.NamePageUp:
		delta = -palettePageStep
	}
	if delta == 0 {
		return
	}
	if next := stepEnabledRow(rows, s.palette.active, delta); next >= 0 {
		s.palette.active = next
		s.palette.list.ScrollTo(next)
	}
}

func (s *Shell) pollPaletteClicks(gtx layout.Context, rows []paletteItem) {
	for i := range s.palette.clicks {
		if i < len(rows) && s.palette.clicks[i].Clicked(gtx) {
			s.runPaletteRow(gtx, rows, i)
			return
		}
	}
}

func (s *Shell) runPaletteRow(gtx layout.Context, rows []paletteItem, idx int) {
	if idx < 0 || idx >= len(rows) || rows[idx].reason != "" {
		return
	}
	row := rows[idx]
	s.palette.recordRecent(row.id)
	s.closePalette()
	if row.run != nil {
		row.run()
	}
	gtx.Execute(op.InvalidateCmd{})
}

func (s *Shell) paletteRows(f frame, q string) []paletteItem {
	all := s.paletteCandidates(f)
	type ranked struct {
		item  paletteItem
		score int
	}
	out := make([]ranked, 0, len(all))
	for _, it := range all {
		score, hits, ok := scorePaletteItem(it, q, s.palette.recent)
		if !ok {
			continue
		}
		it.hits = hits
		it.recent = slices.Contains(s.palette.recent, it.id)
		out = append(out, ranked{item: it, score: score})
	}
	slices.SortStableFunc(out, func(a, b ranked) int {
		aOff, bOff := a.item.reason != "", b.item.reason != ""
		if aOff != bOff {
			if aOff {
				return 1
			}
			return -1
		}
		return cmp.Compare(b.score, a.score)
	})
	rows := make([]paletteItem, len(out))
	for i, r := range out {
		rows[i] = r.item
	}
	return rows
}

func scorePaletteItem(it paletteItem, q string, recent []string) (int, []int, bool) {
	recentIdx := slices.Index(recent, it.id)
	if strings.TrimSpace(q) == "" {
		if recentIdx >= 0 {
			return 1000 - recentIdx, nil, true
		}
		return 0, nil, true
	}
	score, hits, ok := fuzzyMatchQuery(it.label, q)
	if !ok {
		score, ok = matchPaletteSecondary(it, q)
		if !ok {
			return 0, nil, false
		}
	}
	if recentIdx >= 0 {
		score += 3
	}
	return score, hits, true
}

func matchPaletteSecondary(it paletteItem, q string) (int, bool) {
	if it.detail != "" {
		if score, _, ok := fuzzyMatchQuery(it.detail, q); ok {
			return score - 10, true
		}
	}
	for _, kw := range it.keywords {
		if score, _, ok := fuzzyMatchQuery(kw, q); ok {
			return score - 20, true
		}
	}
	return 0, false
}

func (s *Shell) paletteCandidates(f frame) []paletteItem {
	hasOpen := s.open != (state.ThreadKey{})
	running := f.open != nil && f.open.ActiveTurn != ""
	items := make([]paletteItem, 0, len(Commands)+8)
	for _, c := range Commands {
		cmd := c
		reason := cmd.Needs.Unmet(hasOpen, running)
		items = append(items, paletteItem{
			id:       "cmd:" + cmd.Name,
			label:    cmd.Label,
			detail:   cmd.Summary,
			keywords: []string{"/" + cmd.Name, cmd.Name},
			shortcut: shortcutOrEmpty(commandShortcuts[cmd.Name]),
			reason:   reason,
			run:      func() { s.runPaletteCommand(cmd.Name) },
		})
	}
	items = append(items, s.paletteShellActions(f, hasOpen)...)
	items = append(items, s.paletteThreads(f)...)
	return items
}

func shortcutOrEmpty(chord string) string {
	if chord == "" {
		return ""
	}
	return shortcutText(chord)
}

func (s *Shell) runPaletteCommand(name string) {
	r := Route{Panel: name, Thread: s.open}
	if name == newRoute {
		r = s.startRoute(s.open.Endpoint)
	}
	if name == helpRoute {
		r.Context = s.appContext()
	}
	s.openPanel(r, nil)
}

func (s *Shell) paletteShellActions(f frame, hasOpen bool) []paletteItem {
	findReason := ""
	if !hasOpen {
		findReason = ReasonNeedsThread
	}
	waitingCount := countWaitingRows(f.lanes)
	waitReason := ""
	if waitingCount == 0 {
		waitReason = "No threads waiting"
	}
	return []paletteItem{
		{
			id: "act:sidebar", label: "Toggle sidebar", detail: "Show or hide thread navigation",
			keywords: []string{"sidebar", "drawer", "panel", "navigation"},
			shortcut: shortcutText("Mod+B"), run: s.ToggleSidebar,
		},
		{
			id: "act:drawer", label: "Toggle inspection drawer", detail: "Show or hide changes, files, and terminal",
			keywords: []string{"drawer", "inspect", "changes", "files", "terminal"},
			shortcut: shortcutText("Mod+Shift+D"), reason: findReason, run: s.ToggleDrawer,
		},
		{
			id: "act:waiting", label: "Next waiting thread", detail: "Jump to the next thread needing approval or an answer",
			keywords: []string{"approval", "question", "attention", "triage"},
			shortcut: shortcutText("Mod+Shift+A"), reason: waitReason, run: func() { s.jumpNextWaiting(f) },
		},
		{
			id: "act:find", label: "Find in transcript", detail: "Search messages in the open thread",
			keywords: []string{"search", "find", "transcript"},
			shortcut: shortcutText("Mod+F"), reason: findReason, run: s.triggerTranscriptFind,
		},
		{
			id: "act:newwin", label: "New window", detail: "Open another desktop window",
			keywords: []string{"window"}, run: func() { run(s.newWindow) },
		},
		{
			id: "act:closewin", label: "Close window", detail: "Close this desktop window",
			keywords: []string{"window", "quit"}, run: func() { run(s.closeWindow) },
		},
	}
}

func (s *Shell) paletteThreads(f frame) []paletteItem {
	multi := len(f.lanes) > 1
	var out []paletteItem
	for _, l := range f.lanes {
		epName := cmp.Or(l.endpoint.Label, string(l.endpoint.ID))
		for _, r := range l.rows {
			key := r.key
			detail := paletteThreadDetail(r, epName, multi)
			out = append(out, paletteItem{
				id:       "thread:" + string(key.Endpoint) + ":" + key.Thread,
				label:    r.title,
				detail:   detail,
				keywords: []string{r.cwd, r.model, r.preview, epName},
				run:      func() { s.navigate(key, false) },
			})
		}
	}
	return out
}

func paletteThreadDetail(r laneRow, epName string, multi bool) string {
	parts := []string{r.tag.Label()}
	if r.childWait != "" {
		parts = append(parts, r.childWait)
	}
	if dir := folderLabel(r.cwd); dir != "" {
		parts = append(parts, dir)
	}
	if multi {
		parts = append(parts, epName)
	}
	return strings.Join(parts, " · ")
}

func (s *Shell) layoutPalette(gtx layout.Context, f frame) {
	size := gtx.Constraints.Max
	scrim := image.Rectangle{Max: size}
	chrome.Scrim(gtx, f.theme, false, scrim)
	scrimStack := clip.Rect(scrim).Push(gtx.Ops)
	s.palette.scrim.Add(gtx.Ops)
	scrimStack.Pop()
	access.Group(gtx, platform.SemanticNode{ID: "palette", Role: platform.RoleDialog, Name: paletteTitleLabel}, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
		s.layoutPaletteCard(gtx, f)
		return layout.Dimensions{Size: size}
	})
}

func (s *Shell) layoutPaletteCard(gtx layout.Context, f frame) {
	p := f.palette
	size := gtx.Constraints.Max
	margin := chrome.Dp(gtx, theme.Space4)
	width := min(chrome.Dp(gtx, paletteMaxWidth), max(0, size.X-2*margin))
	top := min(chrome.Dp(gtx, paletteTopOffset), max(margin, size.Y/8))
	maxCardH := max(0, size.Y-top-margin)
	rows := s.paletteRows(f, s.palette.query())
	s.syncPaletteSelection(rows)
	if len(s.palette.clicks) != len(rows) {
		s.palette.clicks = make([]widget.Clickable, len(rows))
	}
	inner := gtx
	inner.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, maxCardH)}
	searchCall, searchDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return s.paletteSearchRow(gtx, p)
	})
	footCall, footDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return s.paletteFooter(gtx, p)
	})
	border := chrome.Dp(gtx, theme.BorderWidth)
	listBudget := min(chrome.Dp(gtx, paletteMaxListH), max(chrome.Dp(gtx, paletteRowHeight), maxCardH-searchDims.Size.Y-footDims.Size.Y-2*border))
	listGtx := inner
	listGtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, listBudget)}
	listCall, listDims := chrome.Record(listGtx, func(gtx layout.Context) layout.Dimensions {
		return s.paletteList(gtx, p, rows)
	})
	height := searchDims.Size.Y + border + listDims.Size.Y + border + footDims.Size.Y
	origin := image.Pt((size.X-width)/2, top)
	defer op.Offset(origin).Push(gtx.Ops).Pop()
	box := image.Rectangle{Max: image.Pt(width, height)}
	s.drainPaletteGuard(gtx, box)
	scale := s.palette.enter.Scale(gtx, f.still)
	chrome.ScaleAround(gtx, box.Size(), scale, func() {
		chrome.PaintCard(gtx, f.theme, box, chrome.Dp(gtx, theme.RadiusCard))
		y := 0
		chrome.Place(gtx, image.Pt(0, y), searchCall)
		y += searchDims.Size.Y
		chrome.FillRect(gtx, p.Line, image.Rect(0, y, width, y+border))
		y += border
		chrome.Place(gtx, image.Pt(0, y), listCall)
		y += listDims.Size.Y
		chrome.FillRect(gtx, p.Line, image.Rect(0, y, width, y+border))
		y += border
		chrome.Place(gtx, image.Pt(0, y), footCall)
	})
}

func (s *Shell) drainPaletteGuard(gtx layout.Context, box image.Rectangle) {
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &s.palette.guard, Kinds: pointer.Press | pointer.Release}); !ok {
			break
		}
	}
	stack := clip.Rect(box).Push(gtx.Ops)
	event.Op(gtx.Ops, &s.palette.guard)
	stack.Pop()
}

func (s *Shell) paletteSearchRow(gtx layout.Context, p theme.Palette) layout.Dimensions {
	ed := s.palette.ensureEditor()
	if ed == nil {
		return layout.Dimensions{}
	}
	if s.palette.focus {
		gtx.Execute(key.FocusCmd{Tag: ed.Tag()})
		s.palette.focus = false
	}
	inset := layout.Inset{Top: logical(theme.Space3), Bottom: logical(theme.Space3), Left: logical(theme.Space4), Right: logical(theme.Space4)}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				dims := ed.Layout(gtx, platform.EditorStyle{
					Shaper:          s.shaper,
					Font:            font(platform.ProseFace, theme.WeightText),
					Size:            unit.Sp(theme.SizeBody),
					Text:            chrome.Material(gtx, p.Text),
					Selection:       chrome.Material(gtx, p.Tone),
					Placeholder:     palettePlaceholder,
					PlaceholderText: chrome.Material(gtx, p.Dim),
				})
				access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{
					ID: "palette-query", Role: platform.RoleTextField, Name: paletteTitleLabel, Placeholder: palettePlaceholder, Action: "edit",
				}, access.Actions{Editor: ed})
				return dims
			}),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.Keycap(gtx, s.shaper, p, "Esc")
			}),
		)
	})
}

func (s *Shell) paletteList(gtx layout.Context, p theme.Palette, rows []paletteItem) layout.Dimensions {
	if len(rows) == 0 {
		return layout.UniformInset(logical(theme.Space4)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			st := chrome.TextStyle{
				Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall,
				Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Dim,
			}
			return chrome.DrawText(gtx, s.shaper, st, paletteEmptyText)
		})
	}
	inset := layout.Inset{Top: logical(theme.Space2), Bottom: logical(theme.Space2), Left: logical(theme.Space2), Right: logical(theme.Space2)}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		s.palette.list.Axis = layout.Vertical
		return s.palette.bar.LayoutList(gtx, p, &s.palette.list, len(rows), func(gtx layout.Context, i int) layout.Dimensions {
			return s.paletteRow(gtx, p, rows[i], i)
		})
	})
}

func (s *Shell) paletteRow(gtx layout.Context, p theme.Palette, r paletteItem, i int) layout.Dimensions {
	active := i == s.palette.active
	disabled := r.reason != ""
	click := &s.palette.clicks[i]
	return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(r.label).Add(gtx.Ops)
		semantic.EnabledOp(!disabled).Add(gtx.Ops)
		semantic.SelectedOp(active).Add(gtx.Ops)
		if desc := paletteRowDesc(r); desc != "" {
			semantic.DescriptionOp(desc).Add(gtx.Ops)
		}
		inner := gtx
		inner.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
		call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
			inset := layout.Inset{Top: logical(theme.Space2), Bottom: logical(theme.Space2), Left: logical(theme.Space3), Right: logical(theme.Space3)}
			return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return s.paletteRowContent(gtx, p, r, disabled)
			})
		})
		size := image.Pt(gtx.Constraints.Max.X, max(dims.Size.Y, chrome.Dp(gtx, paletteRowHeight)))
		box := image.Rectangle{Max: size}
		radius := chrome.Dp(gtx, theme.RadiusControl)
		if !disabled {
			chrome.Cursor(gtx, box, pointer.CursorPointer)
		}
		switch {
		case active:
			chrome.FillRRect(gtx, p.Tone, box, radius)
			chrome.FillRect(gtx, p.Text, image.Rect(0, chrome.Dp(gtx, theme.Space1), chrome.Dp(gtx, theme.SelectionBarWidth), size.Y-chrome.Dp(gtx, theme.Space1)))
		case !disabled && click.Hovered():
			chrome.RowHover(gtx, p, box, radius, false)
		}
		chrome.Place(gtx, image.Pt(0, (size.Y-dims.Size.Y)/2), call)
		access.Add(gtx, box, platform.SemanticNode{
			ID: platform.NodeID(access.Path("palette-row", r.id)), Role: platform.RoleMenuItem,
			Name: r.label, Description: paletteRowDesc(r), Reason: r.reason, Disabled: disabled,
			Selectable: true, Selected: active, Action: "activate",
		}, access.Actions{Click: click})
		return layout.Dimensions{Size: size}
	})
}

func paletteRowDesc(r paletteItem) string {
	if r.reason != "" {
		return r.reason
	}
	return r.detail
}

func (s *Shell) paletteRowContent(gtx layout.Context, p theme.Palette, r paletteItem, disabled bool) layout.Dimensions {
	detail := paletteRowDesc(r)
	children := []layout.FlexChild{
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return s.paletteRowLabels(gtx, p, r, detail, disabled)
		}),
	}
	if r.recent {
		children = append(children,
			layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.Dim, MaxLines: 1}
				return chrome.PaintText(gtx, s.shaper, st, "Recent")
			}),
		)
	}
	if r.shortcut != "" {
		children = append(children,
			layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.Keycap(gtx, s.shaper, p, r.shortcut)
			}),
		)
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func (s *Shell) paletteRowLabels(gtx layout.Context, p theme.Palette, r paletteItem, detail string, disabled bool) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.paintHitText(gtx, p, r.label, r.hits, disabled)
		}),
	}
	if detail != "" {
		children = append(children,
			layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min = image.Point{}
				st := chrome.TextStyle{
					Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeCaption,
					Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: p.Dim, MaxLines: 1,
				}
				return chrome.PaintText(gtx, s.shaper, st, detail)
			}),
		)
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Baseline}.Layout(gtx, children...)
}

type textRun struct {
	text string
	hit  bool
}

func splitHitRuns(label string, hits []int) []textRun {
	if len(hits) == 0 {
		return []textRun{{text: label}}
	}
	var runs []textRun
	var buf strings.Builder
	curHit, next := false, 0
	for i, r := range []rune(label) {
		isHit := next < len(hits) && hits[next] == i
		if isHit {
			next++
		}
		if isHit != curHit && buf.Len() > 0 {
			runs = append(runs, textRun{text: buf.String(), hit: curHit})
			buf.Reset()
		}
		curHit = isHit
		buf.WriteRune(r)
	}
	if buf.Len() > 0 {
		runs = append(runs, textRun{text: buf.String(), hit: curHit})
	}
	return runs
}

func (s *Shell) paintHitText(gtx layout.Context, p theme.Palette, label string, hits []int, disabled bool) layout.Dimensions {
	baseColor := p.Text
	if disabled {
		baseColor = p.Dim
	}
	runs := splitHitRuns(label, hits)
	if len(runs) == 1 && !runs[0].hit {
		st := chrome.TextStyle{
			Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeSmall,
			Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: baseColor, MaxLines: 1,
		}
		return chrome.PaintText(gtx, s.shaper, st, label)
	}
	x, h, base := 0, 0, 0
	for _, seg := range runs {
		st := chrome.TextStyle{
			Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeSmall,
			Leading: theme.LeadingTight, Tracking: 0, Color: baseColor, MaxLines: 1,
		}
		if seg.hit {
			st.Color = p.AccentText
			st.Weight = theme.WeightStrong
		}
		child := gtx
		child.Constraints.Min = image.Point{}
		child.Constraints.Max.X = max(0, gtx.Constraints.Max.X-x)
		call, dims := chrome.Record(child, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, s.shaper, st, seg.text)
		})
		chrome.Place(gtx, image.Pt(x, 0), call)
		x += dims.Size.X
		h = max(h, dims.Size.Y)
		base = max(base, dims.Baseline)
	}
	return layout.Dimensions{Size: image.Pt(x, h), Baseline: base}
}

func (s *Shell) paletteFooter(gtx layout.Context, p theme.Palette) layout.Dimensions {
	st := chrome.TextStyle{
		Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.Dim, MaxLines: 1,
	}
	inset := layout.Inset{Top: logical(theme.Space2), Bottom: logical(theme.Space2), Left: logical(theme.Space4), Right: logical(theme.Space4)}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.Keycap(gtx, s.shaper, p, "↑↓") }),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, st, "Navigate") }),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space3)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.Keycap(gtx, s.shaper, p, "↵") }),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, st, "Run") }),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space3)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.Keycap(gtx, s.shaper, p, "Esc") }),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, st, "Close") }),
		)
	})
}

func (s *Shell) paletteTriggerButton(gtx layout.Context, p theme.Palette) layout.Dimensions {
	hint := shortcutText("Mod+K")
	return s.palette.tip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: "Command palette (" + hint + ")", Hovered: s.palette.trigger.Hovered(),
	}, func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{
			click:   &s.palette.trigger,
			label:   paletteButtonLabel,
			display: hint,
			variant: quiet,
		})
	})
}
