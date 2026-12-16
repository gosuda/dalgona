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
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const (
	subagentCoalesce = 150 * time.Millisecond
	agentsRoute      = "agents"
)

type subagentSnapshot struct {
	thread     state.ThreadKey
	waiting    int
	working    int
	done       int
	failed     int
	other      int
	waitingIDs []string
}

func (s subagentSnapshot) total() int {
	return s.waiting + s.working + s.done + s.failed + s.other
}

type subagentDock struct {
	shown       subagentSnapshot
	pending     *subagentSnapshot
	lastPublish time.Time
	due         time.Time
	openBtn     widget.Clickable
}

type capsuleSegment struct {
	text   string
	color  color.NRGBA
	weight theme.Weight
}

func (d *subagentDock) nextDue(now time.Time) time.Time {
	if d.pending == nil || !d.due.After(now) {
		return time.Time{}
	}
	return d.due
}

func (d *subagentDock) observe(now time.Time, f frame) {
	live := buildSubagentSnapshot(f)
	if live.total() == 0 {
		d.shown, d.pending, d.lastPublish, d.due = subagentSnapshot{}, nil, time.Time{}, time.Time{}
		return
	}
	if d.shown.thread != live.thread || d.shown.total() == 0 {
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
	if d.shown.total() == 0 {
		return
	}
	if d.openBtn.Clicked(gtx) {
		s.openPanel(Route{Panel: agentsRoute, Thread: s.open}, &d.openBtn)
	}
}

func (d *subagentDock) layout(gtx layout.Context, s *Shell, f frame) layout.Dimensions {
	if d.shown.total() == 0 {
		return layout.Dimensions{}
	}
	p := f.palette
	h := chrome.Dp(gtx, theme.ControlHeight)
	padX := chrome.Dp(gtx, theme.Space3)
	radius := chrome.Dp(gtx, theme.RadiusControl)
	summary := subagentSummaryText(d.shown)
	s.focus.drawn(gtx, &d.openBtn)
	return chrome.Clickable(gtx, &d.openBtn, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		box := image.Rectangle{Max: image.Pt(gtx.Constraints.Max.X, h)}
		chrome.FillRRect(gtx, p.Surface, box, radius)
		if d.openBtn.Hovered() {
			chrome.RowHover(gtx, p, box, radius, false)
		}
		chrome.StrokeRRect(gtx, p.Line, box, radius, chrome.Dp(gtx, theme.BorderWidth))
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(summary).Add(gtx.Ops)
		inner := gtx
		inner.Constraints = layout.Exact(image.Pt(max(0, box.Dx()-2*padX), h))
		call, _ := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
			return d.layoutSegments(gtx, s, p)
		})
		chrome.Place(gtx, image.Pt(padX, 0), call)
		access.Add(gtx, box, platform.SemanticNode{
			ID:     platform.NodeID("subagent-dock"),
			Role:   platform.RoleButton,
			Name:   summary,
			Action: "open",
		}, access.Actions{Click: &d.openBtn})
		return layout.Dimensions{Size: box.Size()}
	})
}

func (d *subagentDock) layoutSegments(gtx layout.Context, s *Shell, p theme.Palette) layout.Dimensions {
	segs := capsuleSegments(p, d.shown)
	children := make([]layout.FlexChild, 0, len(segs)*2)
	for i, seg := range segs {
		if i > 0 {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.shaper, capsuleTextStyle(p.Dim, theme.WeightText), " · ")
			}))
		}
		current := seg
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, s.shaper, capsuleTextStyle(current.color, current.weight), current.text)
		}))
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func capsuleSegments(p theme.Palette, snap subagentSnapshot) []capsuleSegment {
	segs := []capsuleSegment{
		{text: "Agents", color: p.Text, weight: theme.WeightControl},
		{text: strconv.Itoa(snap.waiting) + " waiting", color: p.Dim, weight: theme.WeightText},
		{text: strconv.Itoa(snap.working) + " working", color: p.Dim, weight: theme.WeightText},
	}
	if snap.failed > 0 {
		segs = append(segs, capsuleSegment{
			text:   strconv.Itoa(snap.failed) + " failed",
			color:  p.FailedText,
			weight: theme.WeightStrong,
		})
	}
	return segs
}

func capsuleTextStyle(col color.NRGBA, weight theme.Weight) chrome.TextStyle {
	return chrome.TextStyle{
		Face:     platform.TitleFace,
		Weight:   weight,
		Size:     theme.SizeSmall,
		Leading:  theme.LeadingTight,
		Tracking: theme.TrackingCaption,
		Color:    col,
		MaxLines: 1,
	}
}

func subagentSummaryText(snap subagentSnapshot) string {
	parts := []string{
		"Agents",
		strconv.Itoa(snap.waiting) + " waiting",
		strconv.Itoa(snap.working) + " working",
	}
	if snap.failed > 0 {
		parts = append(parts, strconv.Itoa(snap.failed)+" failed")
	}
	return strings.Join(parts, " · ")
}

func buildSubagentSnapshot(f frame) subagentSnapshot {
	if f.open == nil {
		return subagentSnapshot{}
	}
	words := collectAgentWords(f)
	if len(words) == 0 {
		return subagentSnapshot{}
	}
	snap := subagentSnapshot{thread: f.open.Key}
	for id, word := range words {
		tallyAgentWord(&snap, id, word)
	}
	slices.Sort(snap.waitingIDs)
	return snap
}

func collectAgentWords(f frame) map[string]uilanguage.State {
	words := map[string]uilanguage.State{}
	for _, child := range f.open.Children {
		_, tag := ChildStatus(f.view, child.Thread)
		words[child.Thread.Thread] = tag.Word
	}
	if f.open.Topology == nil {
		return words
	}
	ep := f.open.Key.Endpoint
	for _, node := range f.open.Topology.Nodes {
		if node.Role == "root" || node.ID == "" {
			continue
		}
		words[node.ID] = resolveTopologyNodeWord(f.view, ep, node, words[node.ID])
	}
	return words
}

func tallyAgentWord(snap *subagentSnapshot, id string, word uilanguage.State) {
	switch word {
	case uilanguage.Waiting:
		snap.waiting++
		snap.waitingIDs = append(snap.waitingIDs, id)
	case uilanguage.Working:
		snap.working++
	case uilanguage.Failed:
		snap.failed++
	case uilanguage.Done:
		snap.done++
	case uilanguage.Unknown, uilanguage.Declined, uilanguage.TimedOut, uilanguage.Ready, uilanguage.Stopped, uilanguage.Offline:
		snap.other++
	}
}

func resolveTopologyNodeWord(v *state.View, ep client.EndpointID, node rpc.TopologyNode, existing uilanguage.State) uilanguage.State {
	if existing == uilanguage.Unknown {
		_, tag := ChildStatus(v, state.ThreadKey{Endpoint: ep, Thread: node.ID})
		existing = tag.Word
	}
	if existing != uilanguage.Unknown {
		return existing
	}
	return uilanguage.Topology(strings.ToLower(strings.TrimSpace(node.State)))
}

func ChildStatus(v *state.View, key state.ThreadKey) (string, Tag) {
	ep, _ := v.Endpoint(key.Endpoint)
	phase := ep.Phase
	if ep.Offline {
		phase = client.PhaseOffline
	}
	if tv := displayThread(v, key, phase); tv != nil && tv.Thread.ID != "" {
		return tv.Thread.Title(), threadTag(tv, phase)
	}
	if sum, ok := v.Summary(key); ok {
		return sum.Title(), rowTag(sum, nil, phase)
	}
	return key.Thread, Tag{}
}

func subagentSnapshotsEqual(a, b subagentSnapshot) bool {
	return a.thread == b.thread &&
		a.working == b.working &&
		a.waiting == b.waiting &&
		a.done == b.done &&
		a.failed == b.failed &&
		a.other == b.other &&
		slices.Equal(a.waitingIDs, b.waitingIDs)
}

func hasNewWaiting(prev, next subagentSnapshot) bool {
	if next.waiting == 0 {
		return false
	}
	for _, id := range next.waitingIDs {
		if !slices.Contains(prev.waitingIDs, id) {
			return true
		}
	}
	return false
}
