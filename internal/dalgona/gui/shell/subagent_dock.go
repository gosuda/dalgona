//go:build gui

package shell

import (
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	subagentCoalesce = 150 * time.Millisecond
	agentsRoute      = "agents"
	subagentMaxChips = 3
)

type subagentBadge struct {
	key     state.ThreadKey
	title   string
	word    Word
	waiting bool
}

type subagentSnapshot struct {
	thread  state.ThreadKey
	working int
	waiting int
	done    int
	failed  int
	badges  []subagentBadge
}

type subagentDock struct {
	shown       subagentSnapshot
	pending     *subagentSnapshot
	lastPublish time.Time
	due         time.Time
	openBtn     widget.Clickable
	chipClicks  []widget.Clickable
}

func (d *subagentDock) nextDue(now time.Time) time.Time {
	if d.pending == nil || !d.due.After(now) {
		return time.Time{}
	}
	return d.due
}

func (d *subagentDock) observe(now time.Time, f frame) {
	live := buildSubagentSnapshot(f)
	if len(live.badges) == 0 {
		d.shown, d.pending, d.lastPublish, d.due = subagentSnapshot{}, nil, time.Time{}, time.Time{}
		return
	}
	if d.shown.thread != live.thread || len(d.shown.badges) == 0 {
		d.publish(now, live)
		return
	}
	if subagentSnapshotsEqual(d.shown, live) {
		d.pending, d.due = nil, time.Time{}
		return
	}
	if hasNewWaiting(d.shown, live) || now.Sub(d.lastPublish) >= subagentCoalesce {
		d.publish(now, live)
		return
	}
	cp := live
	d.pending = &cp
	d.due = d.lastPublish.Add(subagentCoalesce)
}

func (d *subagentDock) publish(now time.Time, snap subagentSnapshot) {
	d.shown = snap
	d.pending = nil
	d.lastPublish = now
	d.due = time.Time{}
}

func (d *subagentDock) update(gtx layout.Context, s *Shell, f frame) {
	d.observe(gtx.Now, f)
	if len(d.shown.badges) == 0 {
		return
	}
	if d.openBtn.Clicked(gtx) {
		s.openPanel(Route{Panel: agentsRoute, Thread: s.open}, &d.openBtn)
	}
	limit := min(len(d.shown.badges), subagentMaxChips)
	if len(d.chipClicks) != limit {
		d.chipClicks = make([]widget.Clickable, limit)
	}
	for i := range limit {
		if d.chipClicks[i].Clicked(gtx) {
			s.navigate(d.shown.badges[i].key, true)
		}
	}
}

func (d *subagentDock) layout(gtx layout.Context, s *Shell, f frame) layout.Dimensions {
	if len(d.shown.badges) == 0 {
		return layout.Dimensions{}
	}
	p := f.palette
	h := chrome.Dp(gtx, theme.TagHeight)
	padX := chrome.Dp(gtx, theme.Space2)
	radius := chrome.Dp(gtx, theme.RadiusTag)
	limit := min(len(d.shown.badges), subagentMaxChips)
	if len(d.chipClicks) != limit {
		d.chipClicks = make([]widget.Clickable, limit)
	}
	summary := subagentSummaryText(d.shown)
	box := image.Rectangle{Max: image.Pt(gtx.Constraints.Max.X, h)}
	chrome.FillRRect(gtx, p.Tone, box, radius)
	chrome.StrokeRRect(gtx, p.Line, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	inner := gtx
	inner.Constraints = layout.Exact(image.Pt(max(0, box.Dx()-2*padX), h))
	call, _ := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return d.layoutRow(gtx, s, p, summary, limit)
	})
	chrome.Place(gtx, image.Pt(padX, 0), call)
	access.Add(gtx, box, platform.SemanticNode{
		ID:   platform.NodeID("subagent-dock"),
		Role: platform.RoleStatus,
		Name: summary,
	}, access.Actions{})
	return layout.Dimensions{Size: box.Size()}
}

func (d *subagentDock) layoutRow(gtx layout.Context, s *Shell, p theme.Palette, summary string, limit int) layout.Dimensions {
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			st := subagentTextStyle(p, d.shown.waiting > 0)
			return chrome.PaintText(gtx, s.shaper, st, summary)
		}),
	}
	for i := range limit {
		idx := i
		badge := d.shown.badges[idx]
		children = append(children,
			layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return d.layoutBadge(gtx, s, p, &d.chipClicks[idx], badge)
			}),
		)
	}
	children = append(children,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{} }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return d.layoutOpenAgents(gtx, s, p)
		}),
	)
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func (d *subagentDock) layoutBadge(gtx layout.Context, s *Shell, p theme.Palette, click *widget.Clickable, b subagentBadge) layout.Dimensions {
	label := b.title + " · " + wordText[b.word]
	radius := chrome.Dp(gtx, theme.RadiusTag)
	s.focus.drawn(gtx, click)
	return chrome.Clickable(gtx, click, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		st := chrome.TextStyle{
			Face: platform.ProseFace, Weight: theme.WeightControl, Size: theme.SizeCaption,
			Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: subagentWordColor(p, b.word), MaxLines: 1,
		}
		padX := chrome.Dp(gtx, theme.Space2)
		padY := chrome.Dp(gtx, theme.Space1)
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, s.shaper, st, label)
		})
		size := image.Pt(dims.Size.X+2*padX, dims.Size.Y+2*padY)
		box := image.Rectangle{Max: size}
		if click.Hovered() {
			chrome.RowHover(gtx, p, box, radius, false)
		}
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		chrome.Place(gtx, image.Pt(padX, padY), call)
		access.Add(gtx, box, platform.SemanticNode{
			ID: platform.NodeID(access.Path("subagent", b.key.Thread)), Role: platform.RoleButton, Name: label, Action: "open",
		}, access.Actions{Click: click})
		return layout.Dimensions{Size: size}
	})
}

func (d *subagentDock) layoutOpenAgents(gtx layout.Context, s *Shell, p theme.Palette) layout.Dimensions {
	const label = "Agents"
	radius := chrome.Dp(gtx, theme.RadiusTag)
	s.focus.drawn(gtx, &d.openBtn)
	return chrome.Clickable(gtx, &d.openBtn, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		st := chrome.TextStyle{
			Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption,
			Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.AccentText, MaxLines: 1,
		}
		padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, s.shaper, st, label)
		})
		size := image.Pt(dims.Size.X+2*padX, dims.Size.Y+2*padY)
		box := image.Rectangle{Max: size}
		if d.openBtn.Hovered() {
			chrome.RowHover(gtx, p, box, radius, false)
		}
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		chrome.Place(gtx, image.Pt(padX, padY), call)
		access.Add(gtx, box, platform.SemanticNode{
			ID: platform.NodeID("subagent-open-topology"), Role: platform.RoleButton, Name: label, Action: "open",
		}, access.Actions{Click: &d.openBtn})
		return layout.Dimensions{Size: size}
	})
}

func subagentTextStyle(p theme.Palette, hasWaiting bool) chrome.TextStyle {
	col := p.Text
	if hasWaiting {
		col = p.WarningText
	}
	return chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: col, MaxLines: 1,
	}
}

func subagentWordColor(p theme.Palette, w Word) color.NRGBA {
	switch w {
	case Waiting:
		return p.WarningText
	case Failed:
		return p.FailedText
	case Working:
		return p.AccentText
	case Unknown, Done, Declined, TimedOut, Ready, Stopped, Offline:
	}
	return p.Text
}

func subagentSummaryText(snap subagentSnapshot) string {
	parts := []string{"Subagents"}
	if snap.waiting > 0 {
		parts = append(parts, strconv.Itoa(snap.waiting)+" waiting")
	}
	if snap.working > 0 {
		parts = append(parts, strconv.Itoa(snap.working)+" working")
	}
	if snap.done > 0 {
		parts = append(parts, strconv.Itoa(snap.done)+" done")
	}
	if snap.failed > 0 {
		parts = append(parts, strconv.Itoa(snap.failed)+" failed")
	}
	return strings.Join(parts, " · ")
}

func buildSubagentSnapshot(f frame) subagentSnapshot {
	if f.open == nil || len(f.open.Children) == 0 {
		return subagentSnapshot{}
	}
	snap := subagentSnapshot{thread: f.open.Key, badges: make([]subagentBadge, 0, len(f.open.Children))}
	for _, child := range f.open.Children {
		b := resolveSubagentBadge(f.view, child.Thread)
		snap.badges = append(snap.badges, b)
		switch b.word {
		case Waiting:
			snap.waiting++
		case Working:
			snap.working++
		case Failed:
			snap.failed++
		case Unknown, Done, Declined, TimedOut, Ready, Stopped, Offline:
			snap.done++
		}
	}
	slices.SortStableFunc(snap.badges, compareSubagentBadges)
	return snap
}

func resolveSubagentBadge(v *state.View, key state.ThreadKey) subagentBadge {
	title, word := key.Thread, Ready
	if tv, ok := v.Thread(key); ok && tv.Thread.ID != "" {
		title, word = threadTitle(tv.Thread), subagentStatusWord(tv.Thread.Status)
	} else if sum, ok := v.Summary(key); ok {
		title, word = threadTitle(sum), subagentStatusWord(sum.Status)
	}
	return subagentBadge{key: key, title: title, word: word, waiting: word == Waiting}
}

func subagentStatusWord(status rpc.ThreadStatus) Word {
	for _, flag := range status.ActiveFlags {
		if status.Type == "active" && (flag == "waitingOnApproval" || flag == "waitingOnUserInput") {
			return Waiting
		}
	}
	switch status.Type {
	case "active":
		return Working
	case "systemError":
		return Failed
	case "idle", "notLoaded":
		return Done
	}
	return Ready
}

func compareSubagentBadges(a, b subagentBadge) int {
	pa, pb := subagentPriority(a.word), subagentPriority(b.word)
	if pa < pb {
		return -1
	}
	if pa > pb {
		return 1
	}
	return 0
}

func subagentPriority(w Word) int {
	switch w {
	case Waiting:
		return 0
	case Failed:
		return 1
	case Working:
		return 2
	case Unknown, Done, Declined, TimedOut, Ready, Stopped, Offline:
	}
	return 3
}

func subagentSnapshotsEqual(a, b subagentSnapshot) bool {
	return a.thread == b.thread &&
		a.working == b.working &&
		a.waiting == b.waiting &&
		a.done == b.done &&
		a.failed == b.failed &&
		slices.Equal(a.badges, b.badges)
}

func hasNewWaiting(prev, next subagentSnapshot) bool {
	if next.waiting == 0 {
		return false
	}
	for _, b := range next.badges {
		if !b.waiting {
			continue
		}
		wasWaiting := slices.ContainsFunc(prev.badges, func(p subagentBadge) bool {
			return p.key == b.key && p.waiting
		})
		if !wasWaiting {
			return true
		}
	}
	return false
}
