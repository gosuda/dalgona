//go:build gui

package shell

import (
	"cmp"
	"image"
	"image/color"
	"maps"
	"slices"
	"time"

	"gioui.org/gesture"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	navigationLabel = "Thread navigation"
	threadListLabel = "Conversation threads"
	startLabel      = "Start thread"
	loadMoreLabel   = "Load more threads"
	loadLabel       = "Load threads"
	retryLabel      = "Retry"
	connectLabel    = "Connect"
	unavailableText = "Threads unavailable"
	newRoute        = "new"
	navInline       = theme.Space4
)

type laneRow struct {
	key       state.ThreadKey
	title     string
	preview   string
	model     string
	cwd       string
	updated   int64
	tag       Tag
	attention bool
	childWait string
}

type lane struct {
	endpoint state.EndpointView
	list     state.LaneView
	rows     []laneRow
}

func endpointOf(v *state.View, id client.EndpointID) (state.EndpointView, bool) {
	eps := v.Endpoints()
	i := slices.IndexFunc(eps, func(e state.EndpointView) bool { return e.ID == id })
	if i < 0 {
		return state.EndpointView{ID: id, Label: string(id)}, false
	}
	ep := eps[i]
	ep.Label = textinput.Escaped(ep.Label)
	return ep, true
}

func projectLanes(v *state.View) []lane {
	eps := v.Endpoints()
	lanes := make([]lane, 0, len(eps))
	for _, ep := range eps {
		ep.Label = textinput.Escaped(ep.Label)
		l := lane{endpoint: ep, list: v.Lane(ep.ID)}
		listed := make(map[string]bool, len(l.list.Rows))
		for _, t := range l.list.Rows {
			listed[t.ID] = true
		}
		for _, key := range v.Threads() {
			if key.Endpoint == ep.ID && !listed[key.Thread] {
				tv, _ := v.Thread(key)
				l.rows = append(l.rows, rowOf(v, key, tv.Thread, tv, ep.Phase))
			}
		}
		for _, t := range l.list.Rows {
			key := state.ThreadKey{Endpoint: ep.ID, Thread: t.ID}
			tv, _ := v.Thread(key)
			l.rows = append(l.rows, rowOf(v, key, t, tv, ep.Phase))
		}
		lanes = append(lanes, l)
	}
	return lanes
}

func rowOf(v *state.View, key state.ThreadKey, t rpc.Thread, tv *state.ThreadView, phase client.Phase) laneRow {
	if tv != nil && tv.Thread.ID != "" {
		t = mergeSummary(t, tv.Thread)
	}
	tag := rowTag(t, tv, phase)
	attention := tag.Word == Waiting
	childWait := ""
	if !attention {
		if reason, ok := childWaitingReason(v, tv, phase, nil); ok {
			attention = true
			childWait = "Subagent waiting · " + reason
		}
	}
	return laneRow{
		key: key, title: threadTitle(t), preview: textinput.Escaped(t.Preview), model: textinput.Escaped(t.Model),
		cwd: t.Cwd, updated: t.UpdatedAt, tag: tag, attention: attention, childWait: childWait,
	}
}

func childWaitingReason(v *state.View, tv *state.ThreadView, phase client.Phase, seen map[state.ThreadKey]bool) (string, bool) {
	if tv == nil || len(tv.Children) == 0 {
		return "", false
	}
	if seen == nil {
		seen = map[state.ThreadKey]bool{tv.Key: true}
	}
	for _, ch := range tv.Children {
		if seen[ch.Thread] {
			continue
		}
		seen[ch.Thread] = true
		ctv, ok := v.Thread(ch.Thread)
		if !ok {
			continue
		}
		if tag := rowTag(ctv.Thread, ctv, phase); tag.Word == Waiting {
			return cmp.Or(tag.Reason, reasonApproval), true
		}
		if reason, ok := childWaitingReason(v, ctv, phase, seen); ok {
			return reason, true
		}
	}
	return "", false
}

func mergeSummary(listed, live rpc.Thread) rpc.Thread {
	listed.Name = cmp.Or(live.Name, listed.Name)
	listed.Preview = cmp.Or(listed.Preview, live.Preview)
	listed.Model = cmp.Or(live.Model, listed.Model)
	listed.Cwd = cmp.Or(live.Cwd, listed.Cwd)
	listed.UpdatedAt = max(listed.UpdatedAt, live.UpdatedAt)
	if live.Status.Type != "" {
		listed.Status = live.Status
	}
	return listed
}

func unavailable(p client.Phase) bool {
	return p == client.PhaseOffline || p == client.PhaseFailed || p == client.PhaseIncompatible
}

func reconnectable(p client.Phase) bool {
	return p == client.PhaseOffline || p == client.PhaseFailed
}

type laneControls struct {
	more    widget.Clickable
	load    widget.Clickable
	connect widget.Clickable
	start   widget.Clickable
}

type navigator struct {
	list     layout.List
	bar      chrome.Scrollbar
	rows     map[state.ThreadKey]*widget.Clickable
	lanes    map[client.EndpointID]*laneControls
	wsHovers map[string]*gesture.Click
	wsTips   map[string]*chrome.Tooltip
	start    widget.Clickable
	loaded   map[client.EndpointID]bool
	entries  []layout.Widget
}

func newNavigator() navigator {
	return navigator{
		list:     layout.List{Axis: layout.Vertical},
		rows:     map[state.ThreadKey]*widget.Clickable{},
		lanes:    map[client.EndpointID]*laneControls{},
		wsHovers: map[string]*gesture.Click{},
		wsTips:   map[string]*chrome.Tooltip{},
		loaded:   map[client.EndpointID]bool{},
	}
}

func (n *navigator) wsHover(cwd string) (*gesture.Click, *chrome.Tooltip) {
	h := n.wsHovers[cwd]
	if h == nil {
		h = new(gesture.Click)
		n.wsHovers[cwd] = h
	}
	t := n.wsTips[cwd]
	if t == nil {
		t = new(chrome.Tooltip)
		n.wsTips[cwd] = t
	}
	return h, t
}

func (n *navigator) row(key state.ThreadKey) *widget.Clickable {
	c, ok := n.rows[key]
	if !ok {
		c = new(widget.Clickable)
		n.rows[key] = c
	}
	return c
}

func (n *navigator) controls(id client.EndpointID) *laneControls {
	c, ok := n.lanes[id]
	if !ok {
		c = new(laneControls)
		n.lanes[id] = c
	}
	return c
}

func (s *Shell) updateLanes(gtx layout.Context, lanes []lane) {
	n := &s.nav
	if pressed(gtx, &n.start, false) {
		s.openPanel(s.startRoute(s.open.Endpoint), &n.start)
	}
	for _, l := range lanes {
		s.updateLane(gtx, l)
		for _, r := range l.rows {
			if n.row(r.key).Clicked(gtx) {
				s.sidebar.drawerOpen = false
				s.navigate(r.key, false)
			}
		}
	}
}

func (s *Shell) updateLane(gtx layout.Context, l lane) {
	id := l.endpoint.ID
	s.pollLaneButtons(gtx, s.nav.controls(id), l)
	if l.endpoint.Kind == client.EndpointLocal && !s.nav.loaded[id] && !l.list.Loaded && !l.list.Loading {
		s.nav.loaded[id] = true
		s.submit(state.LoadThreads{Endpoint: id})
	}
}

func (s *Shell) pollLaneButtons(gtx layout.Context, c *laneControls, l lane) {
	live := l.endpoint.Phase == client.PhaseConnected
	if pressed(gtx, &c.more, l.list.Loading || !live) || pressed(gtx, &c.load, l.list.Loading) {
		s.submit(state.LoadThreads{Endpoint: l.endpoint.ID})
	}
	if pressed(gtx, &c.connect, false) {
		s.submit(state.Connect{Endpoint: l.endpoint.ID})
	}
	if pressed(gtx, &c.start, false) {
		s.openPanel(s.startRoute(l.endpoint.ID), &c.start)
	}
}

func (s *Shell) prune(lanes []lane) {
	keep := map[state.ThreadKey]bool{}
	ids := map[client.EndpointID]bool{}
	cwds := map[string]bool{}
	for _, l := range lanes {
		ids[l.endpoint.ID] = true
		for _, r := range l.rows {
			keep[r.key] = true
			cwds[r.cwd] = true
		}
	}
	maps.DeleteFunc(s.nav.rows, func(k state.ThreadKey, _ *widget.Clickable) bool { return !keep[k] })
	maps.DeleteFunc(s.nav.lanes, func(id client.EndpointID, _ *laneControls) bool { return !ids[id] })
	maps.DeleteFunc(s.nav.wsHovers, func(cwd string, _ *gesture.Click) bool { return !cwds[cwd] })
	maps.DeleteFunc(s.nav.wsTips, func(cwd string, _ *chrome.Tooltip) bool { return !cwds[cwd] })
}

func (s *Shell) navigation(gtx layout.Context, f frame, listCap int) layout.Dimensions {
	n := platform.SemanticNode{ID: "navigation", Role: platform.RoleList, Name: navigationLabel}
	return access.Group(gtx, n, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
		return s.navigationList(gtx, f, listCap)
	})
}

func (s *Shell) navigationList(gtx layout.Context, f frame, listCap int) layout.Dimensions {
	p := f.palette
	return landmark(gtx, navigationLabel, p.Tone, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, listCap)
		dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				inset := layout.Inset{Top: logical(theme.Space4), Bottom: logical(theme.Space3), Left: logical(navInline), Right: logical(navInline)}
				d := inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return s.sidebarHeader(gtx, f)
				})
				chrome.Rule(gtx, p.Line, d.Size.X, d.Size.Y-chrome.Dp(gtx, theme.BorderWidth))
				return d
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				inset := layout.Inset{Top: logical(theme.Space2), Bottom: logical(theme.Space4), Left: logical(navInline), Right: logical(navInline)}
				return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					entries := s.sidebarEntries(f)
					return s.nav.bar.LayoutList(gtx, p, &s.nav.list, len(entries), func(gtx layout.Context, i int) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return access.Scrollable(gtx, &s.nav.list, i, entries[i])
					})
				})
			}),
		)
		dims.Size.Y = max(dims.Size.Y, gtx.Constraints.Min.Y)
		chrome.FillRect(gtx, p.Line, image.Rect(dims.Size.X-chrome.Dp(gtx, theme.BorderWidth), 0, dims.Size.X, dims.Size.Y))
		return dims
	})
}

func (s *Shell) sidebarEntries(f frame) []layout.Widget {
	n := &s.nav
	n.entries = n.entries[:0]
	query := s.sidebar.query()
	multi := len(f.lanes) > 1
	for _, l := range f.lanes {
		if multi || l.endpoint.Phase != client.PhaseConnected {
			n.entries = append(n.entries, s.laneHeader(f, l))
		}
		n.entries = s.laneBody(n.entries, f, l, query)
	}
	n.entries = append(n.entries, s.archivedEntry(f))
	return n.entries
}

func phaseColor(p theme.Palette, phase client.Phase) color.NRGBA {
	switch phase {
	case client.PhaseOffline:
		return p.WarningText
	case client.PhaseIncompatible, client.PhaseFailed:
		return p.FailedText
	case client.PhaseIdle, client.PhaseConnecting, client.PhaseConnected, client.PhaseReconnecting:
		return p.Dim
	}
	return p.Dim
}

func (s *Shell) laneHeader(f frame, l lane) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := f.palette
		label := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Text, MaxLines: 1}
		phase := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: phaseColor(p, l.endpoint.Phase), MaxLines: 1}
		name := cmp.Or(l.endpoint.Label, string(l.endpoint.ID))
		word := phaseWord(l.endpoint.Phase)
		dims := labelled(gtx, name+", "+word, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: logical(theme.Space4), Bottom: logical(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Baseline}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, label, name) }),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, phase, word) }),
				)
			})
		})
		access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{ID: platform.NodeID(access.Path("endpoint", string(l.endpoint.ID))), Role: platform.RoleHeading, Level: 2, Name: name, Description: word}, access.Actions{})
		return dims
	}
}

func (s *Shell) laneBody(entries []layout.Widget, f frame, l lane, query string) []layout.Widget {
	if unavailable(l.endpoint.Phase) {
		entries = append(entries, s.laneUnavailable(f, l))
	}
	kept := s.filteredRows(l, query)
	if len(kept) > 0 {
		entries = append(entries, s.groupedRowsBlock(f, l, kept))
	}
	if w := s.laneFooter(f, l); w != nil {
		entries = append(entries, w)
	}
	return entries
}

func (s *Shell) filteredRows(l lane, query string) []laneRow {
	if query == "" && !s.sidebar.waitingOnly {
		return l.rows
	}
	kept := make([]laneRow, 0, len(l.rows))
	for _, r := range l.rows {
		if s.filterRowMatches(l, r, query) {
			kept = append(kept, r)
		}
	}
	return kept
}

type workspaceGroup struct {
	cwd  string
	rows []laneRow
}

func groupByWorkspace(rows []laneRow) ([]workspaceGroup, bool) {
	groups := make([]workspaceGroup, 0, 4)
	index := map[string]int{}
	hasCwd := false
	for _, r := range rows {
		if r.cwd != "" {
			hasCwd = true
		}
		if i, ok := index[r.cwd]; ok {
			groups[i].rows = append(groups[i].rows, r)
			continue
		}
		index[r.cwd] = len(groups)
		groups = append(groups, workspaceGroup{cwd: r.cwd, rows: []laneRow{r}})
	}
	return groups, hasCwd
}

func updateHeading(gtx layout.Context, hover *gesture.Click) {
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: hover}); !ok {
			break
		}
	}
	for {
		if _, ok := hover.Update(gtx.Source); !ok {
			break
		}
	}
}

func (s *Shell) workspaceHeading(f frame, cwd string) layout.Widget {
	label := cmp.Or(textinput.Escaped(folderLabel(cwd)), "Other")
	return func(gtx layout.Context) layout.Dimensions {
		p := f.palette
		st := chrome.TextStyle{
			Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeCaption,
			Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: p.Dim, MaxLines: 1,
		}
		hover, tip := s.nav.wsHover(cwd)
		updateHeading(gtx, hover)
		return tip.Layout(gtx, chrome.TooltipSpec{
			Shaper: s.shaper, Palette: p, Text: textinput.Escaped(cwd), Hovered: hover.Hovered(), Focused: gtx.Focused(hover),
		}, func(gtx layout.Context) layout.Dimensions {
			dims := layout.Inset{Top: logical(theme.Space3), Bottom: logical(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, s.shaper, st, label)
			})
			if cwd != "" {
				stack := clip.Rect{Max: dims.Size}.Push(gtx.Ops)
				hover.Add(gtx.Ops)
				access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleHeading, Level: 3, Name: label, Description: textinput.Escaped(cwd), Focusable: true}, access.Actions{Tag: hover})
				stack.Pop()
				if gtx.Focused(hover) {
					chrome.FocusRing(gtx, p.Text, dims.Size, 0)
				}
			}
			return dims
		})
	}
}

func (s *Shell) laneUnavailable(f frame, l lane) layout.Widget {
	c := s.nav.controls(l.endpoint.ID)
	return func(gtx layout.Context) layout.Dimensions {
		p := f.palette
		lead := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightControl, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Text}
		items := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, s.shaper, lead, unavailableText)
		}}
		if reconnectable(l.endpoint.Phase) {
			items = append(items, func(gtx layout.Context) layout.Dimensions {
				return s.control(gtx, p, button{click: &c.connect, label: connectLabel, note: "Connect to " + cmp.Or(l.endpoint.Label, string(l.endpoint.ID))})
			})
		}
		return wrapRow(gtx, theme.Space2, items...)
	}
}

func (s *Shell) laneFooter(f frame, l lane) layout.Widget {
	c := s.nav.controls(l.endpoint.ID)
	switch {
	case l.list.Err != nil:
		return s.laneMessage(f, "Could not load threads: "+l.list.Err.Error(), button{click: &c.load, label: retryLabel, busy: l.list.Loading})
	case l.list.More:
		return s.laneMessage(f, "", button{click: &c.more, label: loadMoreLabel, busy: laneBusy(l), note: busyNote(l.list.Loading)})
	case l.list.Loading && len(l.rows) == 0:
		return s.laneMessage(f, "Loading threads…", button{})
	}
	return s.laneEmptyFooter(f, l, c)
}

func laneBusy(l lane) bool {
	return l.list.Loading || l.endpoint.Phase != client.PhaseConnected
}

func (s *Shell) laneEmptyFooter(f frame, l lane, c *laneControls) layout.Widget {
	switch {
	case l.list.Loaded && len(l.rows) == 0 && l.endpoint.Phase == client.PhaseConnected:
		return s.laneMessage(f, "No threads yet", button{click: &c.start, label: startLabel, note: "on " + cmp.Or(l.endpoint.Label, string(l.endpoint.ID))})
	case !l.list.Loaded && len(l.rows) == 0 && l.endpoint.Phase == client.PhaseIdle:
		return s.laneMessage(f, "", button{click: &c.load, label: loadLabel})
	}
	return nil
}

func busyNote(busy bool) string {
	if busy {
		return "Loading"
	}
	return ""
}

func (s *Shell) laneMessage(f frame, message string, action button) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := f.palette
		note := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Dim}
		var items []layout.Widget
		if message != "" {
			items = append(items, func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, note, message) })
		}
		if action.click != nil {
			items = append(items, func(gtx layout.Context) layout.Dimensions { return s.control(gtx, p, action) })
		}
		return layout.Inset{Top: logical(theme.Space1), Bottom: logical(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return wrapRow(gtx, theme.Space2, items...)
		})
	}
}

func (s *Shell) groupedRowsBlock(f frame, l lane, rows []laneRow) layout.Widget {
	groups, hasCwd := groupByWorkspace(rows)
	return func(gtx layout.Context) layout.Dimensions {
		return landmark(gtx, threadListLabel+" on "+cmp.Or(l.endpoint.Label, string(l.endpoint.ID)), color.NRGBA{}, func(gtx layout.Context) layout.Dimensions {
			children := make([]layout.FlexChild, 0, len(rows)+len(groups))
			for _, g := range groups {
				if hasCwd {
					children = append(children, layout.Rigid(s.workspaceHeading(f, g.cwd)))
				}
				for _, r := range g.rows {
					children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.threadRow(gtx, f, r) }))
				}
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
		})
	}
}

func (s *Shell) threadRow(gtx layout.Context, f frame, r laneRow) layout.Dimensions {
	r.title = textinput.Escaped(r.title)
	p := f.palette
	click := s.nav.row(r.key)
	selected := r.key == s.open
	s.focus.drawn(gtx, click)
	return chrome.Clickable(gtx, click, p.Text, chrome.Dp(gtx, theme.RadiusControl), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(r.title).Add(gtx.Ops)
		semantic.SelectedOp(selected).Add(gtx.Ops)
		semantic.DescriptionOp(rowDescription(r)).Add(gtx.Ops)
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(logical(theme.Space3)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return s.rowContent(gtx, f, r, selected)
			})
		})
		chrome.Cursor(gtx, image.Rectangle{Max: dims.Size}, pointer.CursorPointer)
		if click.Hovered() {
			chrome.RowHover(gtx, p, image.Rectangle{Max: dims.Size}, chrome.Dp(gtx, theme.RadiusTag), true)
		}
		call.Add(gtx.Ops)
		if selected {
			chrome.FillRect(gtx, p.Text, image.Rect(0, 0, chrome.Dp(gtx, theme.SelectionBarWidth), dims.Size.Y))
		}
		id := platform.NodeID(access.Path("thread", string(r.key.Endpoint), r.key.Thread))
		access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{ID: id, Role: platform.RoleButton, Name: r.title, Description: rowDescription(r), Action: "open", Selectable: true, Selected: selected}, access.Actions{Click: click})
		return dims
	})
}

func rowDescription(r laneRow) string {
	if r.childWait != "" {
		return r.tag.Label() + " · " + r.childWait + " · " + rowMeta(r)
	}
	return r.tag.Label() + " · " + rowMeta(r)
}

func rowMeta(r laneRow) string {
	model := cmp.Or(r.model, "Default model")
	if r.updated <= 0 {
		return model
	}
	return time.Unix(r.updated, 0).Format("Jan 2") + " · " + model
}

func (s *Shell) rowContent(gtx layout.Context, f frame, r laneRow, selected bool) layout.Dimensions {
	p := f.palette
	title := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Text, MaxLines: 2}
	if selected {
		title.Weight = theme.WeightStrong
	}
	preview := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Dim, MaxLines: 2}
	meta := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: p.Dim, MaxLines: 1}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return hueDot(gtx, f.theme, r.key.Thread) }),
				layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, title, r.title) }),
			)
		}),
	}
	if r.preview != "" && r.preview != r.title {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, preview, r.preview) }))
	}
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return row(gtx, theme.Space2,
			func(gtx layout.Context) layout.Dimensions {
				return drawTag(gtx, tagDraw{shaper: s.shaper, name: f.theme, hue: theme.Hue{}, tag: r.tag, still: f.still, inactive: f.inactive})
			},
			func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, s.shaper, meta, rowMeta(r)) },
		)
	}))
	if r.childWait != "" {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: logical(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return attentionBadge(gtx, s.shaper, p, r.childWait)
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func hueDot(gtx layout.Context, name theme.Name, threadID string) layout.Dimensions {
	size := chrome.Dp(gtx, theme.ThreadDotSize)
	if hue, ok := name.ThreadHue(threadID); ok {
		chrome.FillRRect(gtx, hue.Fill, image.Rect(0, 0, size, size), size/2)
	}
	return layout.Dimensions{Size: image.Pt(size, size)}
}
