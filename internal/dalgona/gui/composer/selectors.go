//go:build gui

package composer

import (
	"cmp"
	"image"
	"slices"
	"strconv"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type selectorKind uint8

const (
	selectorNone selectorKind = iota
	selectorModel
	selectorEffort
	selectorApproval
	selectorSandbox
)

const (
	selectorPopoverWidth  = 240
	selectorPopoverHeight = 220
)

type settingEdit struct {
	KeyPath       string `json:"keyPath"`
	Value         any    `json:"value"`
	MergeStrategy string `json:"mergeStrategy"`
}

type settingBatch struct {
	Edits []settingEdit `json:"edits"`
}

type selectorOption struct {
	label          string
	detail         string
	value          string
	active         bool
	openModelPanel bool
}

type selectorTarget struct {
	thread state.ThreadKey
	kind   selectorKind
}

type quickSelectors struct {
	open     selectorKind
	pills    [4]widget.Clickable
	opts     []widget.Clickable
	list     layout.List
	bar      chrome.Scrollbar
	pending  map[selectorTarget]*state.SelectorWrite
	failures map[state.DraftKey]string
}

type selectorState struct {
	ep       state.EndpointView
	hasEp    bool
	model    string
	effort   string
	turn     *state.TurnEffort
	approval string
	sandbox  string
	efforts  []rpc.ReasoningEffortOption
	models   []rpc.Model
}

func (q *quickSelectors) close() { q.open = selectorNone }

func (q *quickSelectors) isOpen() bool { return q.open != selectorNone }

func readEscapeKey(gtx layout.Context) bool {
	pressed := false
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			return pressed
		}
		if k, isKey := ev.(key.Event); isKey && k.State == key.Press {
			pressed = true
		}
	}
}

func (q *quickSelectors) settle(d *Dock) {
	for target, write := range q.pending {
		select {
		case err := <-write.Done:
			delete(q.pending, target)
			if err == nil {
				continue
			}
			if q.failures == nil {
				q.failures = make(map[state.DraftKey]string)
			}
			q.failures[write.Draft] = err.Error()
		default:
		}
	}
	if text, ok := q.failures[d.key]; ok {
		d.notice.fail(text)
		delete(q.failures, d.key)
	}
}

func (q *quickSelectors) update(gtx layout.Context, d *Dock, env frame) {
	q.settle(d)
	if env.Modal {
		q.close()
		return
	}
	st := readSelectorState(env)
	if !st.hasEp {
		q.close()
		return
	}
	q.pollPills(gtx)
	if q.open == selectorNone {
		return
	}
	if readEscapeKey(gtx) {
		q.close()
		return
	}
	options := selectorOptions(q.open, st)
	for i := range min(len(q.opts), len(options)) {
		if q.opts[i].Clicked(gtx) {
			q.applyOption(d, env, st, options[i])
			return
		}
	}
}

func (q *quickSelectors) pollPills(gtx layout.Context) {
	kinds := [4]selectorKind{selectorModel, selectorEffort, selectorApproval, selectorSandbox}
	for i, kind := range kinds {
		if !q.pills[i].Clicked(gtx) {
			continue
		}
		if q.open == kind {
			q.close()
		} else {
			q.open = kind
		}
	}
}

func (q *quickSelectors) applyOption(d *Dock, env frame, st selectorState, opt selectorOption) {
	kind := q.open
	q.close()
	if opt.openModelPanel {
		env.Open(shell.Route{Panel: "model", Thread: env.Thread})
		return
	}
	if kind == selectorSandbox {
		target := env.Thread
		if target.Endpoint == "" {
			target.Endpoint = st.ep.ID
		}
		env.Submit(state.SetThreadSandbox{Thread: target, Mode: opt.value})
		return
	}
	q.submitSetting(d, env, st, kind, opt.value)
}

func (q *quickSelectors) submitSetting(d *Dock, env frame, st selectorState, kind selectorKind, value string) {
	id := state.CallID("composer-setting-" + string(env.Window) + "-" + strconv.FormatUint(d.nextTicket(), 10))
	target := selectorTarget{thread: state.ThreadKey{Endpoint: st.ep.ID}, kind: kind}
	write := &state.SelectorWrite{Draft: draftKey(env), Done: make(chan error, 1)}
	var call state.Call
	if kind == selectorEffort && env.Thread.Thread != "" {
		target.thread.Thread = env.Thread.Thread
		call = state.RoleSetCall(id, st.ep.ID, rpc.RoleSetParams{Scope: rpc.PresetScopeThread, ThreadID: env.Thread.Thread, Role: rpc.PresetRoleDefault, Effort: value})
	} else {
		edits := settingEdits(kind, st, value)
		write.Setting = edits[0].KeyPath
		call = state.Call{ID: id, Endpoint: st.ep.ID, Method: "config/batchWrite", Params: settingBatch{Edits: edits}}
	}
	if q.pending == nil {
		q.pending = make(map[selectorTarget]*state.SelectorWrite)
	}
	q.pending[target] = write
	call.Selector = write
	env.Submit(call)
}

func (q *quickSelectors) cycleMode(d *Dock, env frame) bool {
	st := readSelectorState(env)
	if !st.hasEp {
		return false
	}
	if len(st.efforts) >= 2 {
		idx := slices.IndexFunc(st.efforts, func(e rpc.ReasoningEffortOption) bool { return e.ReasoningEffort == st.effort })
		next := st.efforts[(idx+1)%len(st.efforts)].ReasoningEffort
		q.submitSetting(d, env, st, selectorEffort, next)
		if env.Announce != nil {
			env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Thinking effort set to " + next})
		}
		return true
	}
	modes := [...]string{"ask", "auto", "yolo"}
	idx := slices.Index(modes[:], st.approval)
	next := modes[(idx+1)%len(modes)]
	q.submitSetting(d, env, st, selectorApproval, next)
	if env.Announce != nil {
		env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Approval mode set to " + next})
	}
	return true
}

func settingEdits(kind selectorKind, st selectorState, value string) []settingEdit {
	replace := func(path string, v any) settingEdit {
		return settingEdit{KeyPath: path, Value: v, MergeStrategy: "replace"}
	}
	switch kind {
	case selectorModel:
		edits := []settingEdit{replace("model", value)}
		if nextEffort := modelEffortFor(st.models, value, st.effort); nextEffort != "" {
			edits = append(edits, replace("model_reasoning_effort", nextEffort))
		}
		return edits
	case selectorEffort:
		return []settingEdit{replace("model_reasoning_effort", value)}
	case selectorApproval:
		return []settingEdit{replace("approval", value)}
	case selectorSandbox, selectorNone:
	}
	return nil
}

func modelEffortFor(models []rpc.Model, modelID, current string) string {
	idx := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == modelID || m.Model == modelID })
	if idx < 0 || len(models[idx].SupportedReasoningEfforts) == 0 {
		return ""
	}
	for _, e := range models[idx].SupportedReasoningEfforts {
		if e.ReasoningEffort == current {
			return current
		}
	}
	if models[idx].DefaultReasoningEffort != "" {
		return models[idx].DefaultReasoningEffort
	}
	return models[idx].SupportedReasoningEfforts[0].ReasoningEffort
}

func readSelectorState(env frame) selectorState {
	ep, ok := activeEndpoint(env)
	if !ok {
		return selectorState{}
	}
	tv, _ := threadOf(env)
	st := selectorState{ep: ep, hasEp: true, models: visibleModels(ep.Models), sandbox: ep.DraftSandbox}
	if tv != nil {
		st.model = cmp.Or(tv.Model, tv.Thread.Model)
		st.effort, st.approval, st.sandbox = tv.Effort, tv.Approval, tv.Sandbox
		st.turn = tv.TurnEffort
	}
	st.model = cmp.Or(st.model, ep.Config.Model)
	st.approval = normalizeApproval(cmp.Or(st.approval, ep.Approval, ep.Config.ApprovalPolicy))
	st.sandbox = normalizeSandbox(cmp.Or(st.sandbox, ep.Config.SandboxMode))
	if m, found := findModel(st.models, st.model); found {
		st.efforts = m.SupportedReasoningEfforts
		st.effort = cmp.Or(st.effort, ep.Config.ModelReasoningEffort, m.DefaultReasoningEffort)
	}
	return st
}

func activeEndpoint(env frame) (state.EndpointView, bool) {
	eps := env.view.Endpoints()
	for _, ep := range eps {
		if ep.ID == env.Thread.Endpoint {
			return ep, true
		}
	}
	if env.Thread.Endpoint == "" && len(eps) == 1 {
		return eps[0], true
	}
	return state.EndpointView{}, false
}

func visibleModels(all []rpc.Model) []rpc.Model {
	out := make([]rpc.Model, 0, len(all))
	for _, m := range all {
		if !m.Hidden {
			out = append(out, m)
		}
	}
	return out
}

func findModel(models []rpc.Model, id string) (rpc.Model, bool) {
	idx := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == id || m.Model == id })
	if idx < 0 {
		return rpc.Model{}, false
	}
	return models[idx], true
}

func normalizeApproval(v string) string {
	switch v {
	case "untrusted", "ask":
		return "ask"
	case "on-request", "on-failure", "auto":
		return "auto"
	case "never", "yolo":
		return "yolo"
	}
	return v
}

func normalizeSandbox(v string) string {
	switch v {
	case "danger-full-access", "dangerFullAccess", "off", "accept", "dangerously_accept", "dangerouslyAccept":
		return "off"
	case "workspace", "workspace-write", "workspaceWrite":
		return "workspace-write"
	case "read-only", "readOnly":
		return "read-only"
	}
	return v
}

func sandboxDisplay(v string) string {
	switch normalizeSandbox(v) {
	case "workspace-write":
		return "workspace"
	case "read-only":
		return "read-only"
	default:
		return "sandbox off"
	}
}

func selectorOptions(kind selectorKind, st selectorState) []selectorOption {
	switch kind {
	case selectorModel:
		return modelSelectorOptions(st)
	case selectorEffort:
		return effortSelectorOptions(st)
	case selectorApproval:
		return approvalSelectorOptions(st.approval)
	case selectorSandbox:
		return sandboxSelectorOptions(st.sandbox)
	case selectorNone:
	}
	return nil
}

func modelSelectorOptions(st selectorState) []selectorOption {
	out := make([]selectorOption, 0, len(st.models)+1)
	for _, m := range st.models {
		out = append(out, selectorOption{
			label:  cmp.Or(m.DisplayName, m.ID),
			detail: m.Provider,
			value:  m.ID,
			active: m.ID == st.model || m.Model == st.model,
		})
	}
	out = append(out, selectorOption{label: "All models…", detail: "Open model picker", openModelPanel: true})
	return out
}

func effortSelectorOptions(st selectorState) []selectorOption {
	out := make([]selectorOption, 0, len(st.efforts))
	for _, e := range st.efforts {
		detail := e.Description
		if detail == e.ReasoningEffort {
			detail = ""
		}
		out = append(out, selectorOption{
			label:  e.ReasoningEffort,
			detail: detail,
			value:  e.ReasoningEffort,
			active: e.ReasoningEffort == st.effort,
		})
	}
	return out
}

func approvalSelectorOptions(current string) []selectorOption {
	return []selectorOption{
		{label: "ask", detail: "Prompt before commands and edits", value: "ask", active: current == "ask"},
		{label: "auto", detail: "Approve safe workspace actions", value: "auto", active: current == "auto"},
		{label: "yolo", detail: "Run without approval prompts", value: "yolo", active: current == "yolo"},
	}
}

func sandboxSelectorOptions(current string) []selectorOption {
	return []selectorOption{
		{label: "read-only", detail: "Allow reads only; block writes", value: "read-only", active: current == "read-only"},
		{label: "workspace-write", detail: "Restrict writes to workspace", value: "workspace-write", active: current == "workspace-write"},
		{label: "off", detail: "Run without harness sandbox", value: "off", active: current == "off"},
	}
}

type pillSpec struct {
	kind         selectorKind
	idx          int
	shown        string
	semanticName string
	reserve      string
}

func (q *quickSelectors) widgets(env frame, look dockLook) []layout.Widget {
	st := readSelectorState(env)
	if !st.hasEp {
		return nil
	}
	out := q.selectorPills(st, env.Modal, look)
	if sb := st.ep.Capabilities.Sandbox; sb != nil && sb.OuterSandbox {
		out = append(out, outerSandboxIndicator(sb, look))
	}
	return out
}

func (q *quickSelectors) selectorPills(st selectorState, modal bool, look dockLook) []layout.Widget {
	var out []layout.Widget
	if st.model != "" || len(st.models) > 0 {
		label := cmp.Or(st.model, "Model")
		out = append(out, q.pillWidget(pillSpec{selectorModel, 0, label, "Model: " + label, ""}, modal, st, look))
	}
	if len(st.efforts) >= 2 {
		shown, level := st.turn.Display(st.effort)
		spec := pillSpec{kind: selectorEffort, idx: 1, shown: shown, semanticName: "Effort: " + shown}
		if shown == "" {
			spec.shown, spec.semanticName = "Effort", "Effort"
		}
		if shown != level {
			spec.reserve = "auto · medium"
		}
		out = append(out, q.pillWidget(spec, modal, st, look))
	}
	if st.approval != "" {
		out = append(out, q.pillWidget(pillSpec{selectorApproval, 2, st.approval, "Approval: " + st.approval, ""}, modal, st, look))
	}
	if st.sandbox != "" {
		shown := sandboxDisplay(st.sandbox)
		out = append(out, q.pillWidget(pillSpec{selectorSandbox, 3, shown, "Sandbox: " + shown, ""}, modal, st, look))
	}
	return out
}

func outerSandboxIndicator(sb *rpc.SandboxCapabilities, look dockLook) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		n := platform.SemanticNode{Role: platform.RoleStatus, Name: "Outer sandbox", Description: sb.OuterSandboxReason}
		n.Add(gtx.Ops)
		padX := chrome.Dp(gtx, theme.Space2)
		padY := chrome.Dp(gtx, theme.Space1)
		st := caption(look.palette.Dim)
		st.MaxLines = 1
		call, txt := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, look.shaper, st, "Outer sandbox")
		})
		size := image.Pt(txt.Size.X+2*padX, max(chrome.Dp(gtx, theme.TagHeight), txt.Size.Y+2*padY))
		chrome.Place(gtx, image.Pt(padX, (size.Y-txt.Size.Y)/2), call)
		return layout.Dimensions{Size: size}
	}
}

func (q *quickSelectors) pillWidget(spec pillSpec, modal bool, st selectorState, look dockLook) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		open := !modal && q.open == spec.kind
		dims := q.drawPill(gtx, &q.pills[spec.idx], spec, open, look)
		if open {
			q.deferPopover(gtx, spec.kind, st, look)
		}
		return dims
	}
}

func (q *quickSelectors) drawPill(gtx layout.Context, click *widget.Clickable, spec pillSpec, open bool, look dockLook) layout.Dimensions {
	p := look.palette
	radius := chrome.Dp(gtx, theme.RadiusControl)
	return chrome.Clickable(gtx, click, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		n := platform.SemanticNode{Role: platform.RoleButton, Name: spec.semanticName, Expandable: true, Expanded: open, Action: "activate"}
		n.Add(gtx.Ops)
		padX := chrome.Dp(gtx, theme.Space2)
		padY := chrome.Dp(gtx, theme.Space1)
		ink := p.Dim
		if open || click.Hovered() {
			ink = p.Text
		}
		st := caption(ink)
		st.Weight = theme.WeightControl
		st.MaxLines = 1
		call, txt := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, look.shaper, st, spec.shown+" ▾")
		})
		if spec.reserve != "" {
			_, budget := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, look.shaper, st, spec.reserve+" ▾")
			})
			txt.Size.X = max(txt.Size.X, budget.Size.X)
		}
		size := image.Pt(txt.Size.X+2*padX, max(chrome.Dp(gtx, theme.TagHeight), txt.Size.Y+2*padY))
		box := image.Rectangle{Max: size}
		switch {
		case open:
			chrome.FillRRect(gtx, p.Tone, box, radius)
			chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
		case click.Hovered():
			chrome.RowHover(gtx, p, box, radius, false)
		}
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		chrome.Place(gtx, image.Pt(padX, (size.Y-txt.Size.Y)/2), call)
		access.Add(gtx, box, n, access.Actions{Click: click})
		return layout.Dimensions{Size: size}
	})
}

func (q *quickSelectors) deferPopover(gtx layout.Context, kind selectorKind, st selectorState, look dockLook) {
	options := selectorOptions(kind, st)
	if len(options) == 0 {
		return
	}
	if len(q.opts) != len(options) {
		q.opts = make([]widget.Clickable, len(options))
	}
	q.list.Axis = layout.Vertical
	popGtx := gtx
	popGtx.Constraints = layout.Constraints{
		Min: image.Pt(chrome.Dp(gtx, selectorPopoverWidth), 0),
		Max: image.Pt(chrome.Dp(gtx, selectorPopoverWidth), chrome.Dp(gtx, selectorPopoverHeight)),
	}
	cardCall, cardDims := chrome.Record(popGtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.Card(gtx, look.theme, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
			return q.bar.LayoutList(gtx, look.palette, &q.list, len(options), func(gtx layout.Context, i int) layout.Dimensions {
				return q.optionRow(gtx, i, options[i], look)
			})
		})
	})
	gap := chrome.Dp(gtx, theme.Space2)
	rec := op.Record(gtx.Ops)
	chrome.Place(gtx, image.Pt(0, -cardDims.Size.Y-gap), cardCall)
	op.Defer(gtx.Ops, rec.Stop())
}

func (q *quickSelectors) optionRow(gtx layout.Context, i int, opt selectorOption, look dockLook) layout.Dimensions {
	p := look.palette
	click := &q.opts[i]
	return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(opt.label).Add(gtx.Ops)
		semantic.DescriptionOp(opt.detail).Add(gtx.Ops)
		semantic.SelectedOp(opt.active).Add(gtx.Ops)
		padX, padY := chrome.Dp(gtx, theme.Space3), chrome.Dp(gtx, theme.Space2)
		inner := gtx
		inner.Constraints.Min = image.Point{}
		inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
		call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
			lbl := small(p.Text)
			if opt.active {
				lbl.Weight = theme.WeightStrong
			}
			lbl.MaxLines = 1
			det := caption(p.Dim)
			det.MaxLines = 1
			return column(gtx, 0,
				func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, look.shaper, lbl, opt.label) },
				func(gtx layout.Context) layout.Dimensions {
					if opt.detail == "" {
						return layout.Dimensions{}
					}
					return chrome.PaintText(gtx, look.shaper, det, opt.detail)
				},
			)
		})
		size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y+2*padY)
		box := image.Rectangle{Max: size}
		switch {
		case opt.active:
			chrome.FillRect(gtx, p.Tone, box)
			chrome.FillRect(gtx, p.Text, image.Rectangle{Max: image.Pt(chrome.Dp(gtx, theme.SelectionBarWidth), size.Y)})
		case click.Hovered():
			chrome.RowHover(gtx, p, box, 0, false)
		}
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		chrome.Place(gtx, image.Pt(padX, padY), call)
		n := platform.SemanticNode{
			ID: platform.NodeID(access.Path("quick-option", opt.label)), Role: platform.RoleMenuItem,
			Name: opt.label, Description: opt.detail, Selectable: true, Selected: opt.active, Action: "select",
		}
		access.Add(gtx, box, n, access.Actions{Click: click})
		return layout.Dimensions{Size: size}
	})
}
