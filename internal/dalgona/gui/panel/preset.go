//go:build gui

package panel

import (
	"cmp"
	"maps"
	"strconv"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

var canonicalRoles = [...]string{rpc.PresetRoleDefault, rpc.PresetRoleSlow, rpc.PresetRoleSmol, rpc.PresetRoleAdvisor}

type presetPanel struct {
	thread          state.ThreadKey
	endpoint        client.EndpointID
	list            pending
	save            pending
	roleCall        pending
	decider         deciderPicker
	loaded          bool
	scope           string
	active          string
	globalActive    string
	threadPreset    string
	presetInherited bool
	advisor         string
	selected        string
	presets         []rpc.PresetItem
	roles           map[string]rpc.RoleOverrideState
	choices         []Choice
	threadScopeBtn  Button
	globalScopeBtn  Button
	resetPresetBtn  Button
	applyBtn        Button
	retryBtn        Button
	resettingPreset bool
	editRole        string
	roleEditBtns    [4]Button
	roleResetBtns   [4]Button
	roleModel       field
	roleEffort      string
	roleOptions     []rpc.ReasoningEffortOption
	roleEffortBtns  []Button
	roleSaveBtn     Button
	roleAction      string
	readErr         string
	saveErr         string
	roleErr         string
	roleDone        string
}

func (p *presetPanel) open(r shell.Route) {
	scope := rpc.PresetScopeGlobal
	if r.Thread.Thread != "" {
		scope = rpc.PresetScopeThread
	}
	*p = presetPanel{
		thread:    r.Thread,
		scope:     scope,
		roleModel: newField("Role model", linePolicy),
	}
}

func (p *presetPanel) textInputFocused(gtx layout.Context) bool {
	return p.roleModel.focused(gtx)
}

func (p *presetPanel) release(out *[]state.Intent) {
	p.list.release(out)
	p.save.release(out)
	p.roleCall.release(out)
	p.decider.update.release(out)
	p.decider.check.release(out)
	p.roleModel.clear()
}

func (p *presetPanel) load(s *scene) {
	p.readErr = ""
	p.list.startCall(s, func(id state.CallID) state.Call {
		return state.PresetListCall(id, p.endpoint, rpc.PresetListParams{ThreadID: p.thread.Thread})
	})
}

func (p *presetPanel) settle(s *scene) {
	p.settleList(s)
	p.settleSave(s)
	p.settleRole(s)
}

func (p *presetPanel) settleList(s *scene) {
	v, done := p.list.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.PresetListResult](v)
	if err != nil {
		p.readErr = err.Error()
		return
	}
	p.applyListResult(res)
}

func (p *presetPanel) applyListResult(res rpc.PresetListResult) {
	p.loaded = true
	p.active = res.Active
	p.globalActive = res.GlobalActive
	p.threadPreset = res.ThreadPreset
	p.presetInherited = res.PresetInherited
	p.advisor = res.Advisor
	p.presets = res.Presets
	p.roles = maps.Clone(res.Roles)
	p.choices = make([]Choice, len(res.Presets))
	if p.thread.Thread == "" {
		p.scope = rpc.PresetScopeGlobal
	} else if res.Scope != "" && p.scope == "" {
		p.scope = res.Scope
	}
	p.selected = cmp.Or(p.selected, p.effectiveActive())
}

func (p *presetPanel) settleSave(s *scene) {
	v, done := p.save.settle(s)
	if !done {
		return
	}
	wasReset := p.resettingPreset
	p.resettingPreset = false
	if v.State != state.CallSucceeded {
		p.saveErr = failure(v)
		s.announce(platform.AnnounceFailure, p.saveErr)
		return
	}
	p.saveErr = ""
	s.refreshAfterSave(v, p.endpoint)
	if wasReset {
		p.selected = ""
		s.announce(platform.AnnounceCompletion, "Thread preset reset to global default")
		p.load(s)
		return
	}
	p.active = p.selected
	s.announce(platform.AnnounceCompletion, "Preset set to "+p.selected)
	s.close()
}

func (p *presetPanel) settleRole(s *scene) {
	v, done := p.roleCall.settle(s)
	if !done {
		return
	}
	if v.State != state.CallSucceeded {
		p.roleErr = failure(v)
		s.announce(platform.AnnounceFailure, p.roleErr)
		return
	}
	p.roleErr = ""
	res, err := decode[rpc.RoleSetResult](v)
	if err == nil && len(res.Roles) > 0 {
		p.roles = maps.Clone(res.Roles)
		if res.Active != "" {
			p.active = res.Active
		}
	} else {
		p.load(s)
	}
	p.roleDone = p.roleAction
	p.editRole = ""
	p.roleModel.clear()
	s.refreshAfterSave(v, p.endpoint)
	s.announce(platform.AnnounceCompletion, p.roleDone)
}

func (p *presetPanel) effectiveActive() string {
	if p.scope == rpc.PresetScopeGlobal && p.globalActive != "" {
		return p.globalActive
	}
	if p.scope == rpc.PresetScopeThread && p.threadPreset != "" {
		return p.threadPreset
	}
	return p.active
}

func (p *presetPanel) activeScopeParam() string {
	if p.thread.Thread == "" {
		return rpc.PresetScopeGlobal
	}
	if p.scope == rpc.PresetScopeGlobal {
		return rpc.PresetScopeGlobal
	}
	return rpc.PresetScopeThread
}

func (p *presetPanel) handleClicks(gtx layout.Context, s *scene) {
	if p.retryBtn.Clicked(gtx) {
		p.load(s)
	}
	p.handleScopeClicks(gtx)
	for i := range min(len(p.choices), len(p.presets)) {
		if p.choices[i].Clicked(gtx) {
			p.selected = p.presets[i].Name
			p.saveErr = ""
		}
	}
	p.handlePresetActions(gtx, s)
	p.handleRoleClicks(gtx, s)
}

func (p *presetPanel) handleScopeClicks(gtx layout.Context) {
	if p.threadScopeBtn.Clicked(gtx) && p.thread.Thread != "" {
		p.scope = rpc.PresetScopeThread
		p.selected = p.effectiveActive()
		p.saveErr, p.roleErr, p.roleDone = "", "", ""
	}
	if p.globalScopeBtn.Clicked(gtx) {
		p.scope = rpc.PresetScopeGlobal
		p.selected = p.effectiveActive()
		p.saveErr, p.roleErr, p.roleDone = "", "", ""
	}
}

func (p *presetPanel) handlePresetActions(gtx layout.Context, s *scene) {
	if p.resetPresetBtn.Clicked(gtx) && !p.save.running() && p.thread.Thread != "" {
		p.saveErr, p.resettingPreset = "", true
		p.save.startCall(s, func(id state.CallID) state.Call {
			return state.PresetSetCall(id, p.endpoint, rpc.PresetSetParams{
				ThreadID: p.thread.Thread,
				Scope:    rpc.PresetScopeThread,
				Reset:    true,
			})
		})
	}
	if p.applyBtn.Clicked(gtx) && p.selected != "" && !p.save.running() {
		p.saveErr, p.resettingPreset = "", false
		scope := p.activeScopeParam()
		p.save.startCall(s, func(id state.CallID) state.Call {
			return state.PresetSetCall(id, p.endpoint, rpc.PresetSetParams{
				ThreadID: p.thread.Thread,
				Name:     p.selected,
				Scope:    scope,
			})
		})
	}
}

func (p *presetPanel) handleRoleClicks(gtx layout.Context, s *scene) {
	for i, role := range canonicalRoles {
		if p.roleEditBtns[i].Clicked(gtx) {
			p.openRoleEditor(role)
		}
		if p.roleResetBtns[i].Clicked(gtx) && !p.roleCall.running() {
			p.startRoleReset(s, role)
		}
	}
	if p.editRole != "" {
		p.handleRoleEditorClicks(gtx, s)
	}
}

func (p *presetPanel) handleRoleEditorClicks(gtx layout.Context, s *scene) {
	ev := p.roleModel.update(gtx, s.frame)
	for i, effort := range p.roleOptions {
		if p.roleEffortBtns[i].Clicked(gtx) {
			p.toggleRoleEffort(effort.ReasoningEffort)
		}
	}
	p.updateRoleOptions(s)
	if len(p.roleEffortBtns) < len(p.roleOptions) {
		p.roleEffortBtns = make([]Button, len(p.roleOptions))
	}
	if (p.roleSaveBtn.Clicked(gtx) || ev.submit) && !p.roleCall.running() {
		p.startRoleSave(s)
	}
}

func (p *presetPanel) updateRoleOptions(s *scene) {
	ep, _ := endpointView(s.env.View, p.endpoint)
	id := cmp.Or(strings.TrimSpace(p.roleModel.text()), p.roleState(p.editRole).Model, ep.Config.Model)
	p.roleOptions = nil
	if id == "" {
		return
	}
	for _, model := range ep.Models {
		if model.ID != id && model.Model != id {
			continue
		}
		p.roleOptions = model.SupportedReasoningEfforts
		p.roleEffort = declaredRoleEffort(model, p.roleEffort)
		return
	}
}

func declaredRoleEffort(model rpc.Model, selected string) string {
	if selected == "" {
		return ""
	}
	var fallback string
	for _, option := range model.SupportedReasoningEfforts {
		switch option.ReasoningEffort {
		case selected:
			return selected
		case model.DefaultReasoningEffort:
			fallback = option.ReasoningEffort
		}
	}
	return fallback
}

func (p *presetPanel) openRoleEditor(role string) {
	if p.editRole == role {
		p.editRole = ""
		p.roleModel.clear()
		return
	}
	st := p.roleState(role)
	p.editRole = role
	p.roleEffort = st.Effort
	p.roleErr, p.roleDone = "", ""
	if ed := p.roleModel.ensure(); ed != nil {
		_ = ed.SetDraft(textinput.Draft{Text: st.Model})
	}
}

func (p *presetPanel) toggleRoleEffort(effort string) {
	if p.roleEffort == effort {
		p.roleEffort = ""
	} else {
		p.roleEffort = effort
	}
	p.roleErr = ""
}

func (p *presetPanel) startRoleReset(s *scene, role string) {
	p.roleErr, p.roleDone = "", ""
	p.roleAction = "Reset " + role + " role override."
	p.roleCall.start(s, request{
		endpoint: p.endpoint,
		method:   rpc.MethodRoleSet,
		params: rpc.RoleSetParams{
			ThreadID: p.thread.Thread,
			Scope:    p.activeScopeParam(),
			Role:     role,
			Reset:    true,
		},
	})
}

func (p *presetPanel) startRoleSave(s *scene) {
	model := strings.TrimSpace(p.roleModel.text())
	if model != p.roleState(p.editRole).Model && p.roleOptions == nil {
		p.roleEffort = ""
	}
	if model == "" && p.roleEffort == "" {
		p.roleErr = "Enter a model or choose an effort."
		return
	}
	if err := linePolicy.Check(model); err != nil {
		p.roleModel.fault = faultNotice(err, linePolicy)
		return
	}
	p.roleErr, p.roleDone = "", ""
	p.roleAction = "Updated " + p.editRole + " role."
	p.roleCall.start(s, request{
		endpoint: p.endpoint,
		method:   rpc.MethodRoleSet,
		params: rpc.RoleSetParams{
			ThreadID: p.thread.Thread,
			Scope:    p.activeScopeParam(),
			Role:     p.editRole,
			Model:    model,
			Effort:   p.roleEffort,
		},
	})
}

func (p *presetPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if !p.loaded && p.readErr == "" && !p.list.running() {
		p.endpoint = defaultEndpoint(s.env, p.thread.Endpoint)
		p.load(s)
		p.loadDecider(s)
	}
	p.settle(s)
	p.handleClicks(gtx, s)
	p.updateDecider(gtx, s)
	content := append(p.decider.rows(s), p.body(s)...)
	if p.saveErr != "" {
		content = append(content, s.alert("Could not switch preset: "+p.saveErr))
	}
	p.applyBtn.Disabled = !p.loaded || p.selected == "" || p.selected == p.effectiveActive()
	p.applyBtn.Busy = ""
	if p.save.running() && !p.resettingPreset {
		p.applyBtn.Busy = "Applying"
	}
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return p.applyBtn.Layout(gtx, s.frame, s.env, "Apply preset", Point)
	}}
	n, row := rows(content)
	return s.show(gtx, Content{
		Title:   titles["preset"],
		Context: presetContext(s, p.thread, p.endpoint),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (p *presetPanel) body(s *scene) []layout.Widget {
	if p.readErr != "" {
		return []layout.Widget{
			s.alert("Could not load presets: " + p.readErr),
			func(gtx layout.Context) layout.Dimensions {
				return p.retryBtn.Layout(gtx, s.frame, s.env, "Try again", Secondary)
			},
		}
	}
	if !p.loaded {
		return []layout.Widget{s.note("Loading presets…")}
	}
	out := p.scopeRows(s)
	out = append(out, p.presetListRows(s)...)
	out = append(out, p.roleRows(s)...)
	return out
}

func (p *presetPanel) scopeRows(s *scene) []layout.Widget {
	threadKind, globalKind := Secondary, Quiet
	if p.scope == rpc.PresetScopeGlobal {
		threadKind, globalKind = Quiet, Secondary
	}
	busy := p.save.running() || p.roleCall.running()
	p.threadScopeBtn.Disabled = p.thread.Thread == "" || busy
	p.globalScopeBtn.Disabled = busy
	out := []layout.Widget{
		s.legend("Scope"),
		func(gtx layout.Context) layout.Dimensions {
			return flow(gtx, []layout.Widget{
				func(gtx layout.Context) layout.Dimensions {
					return p.threadScopeBtn.Layout(gtx, s.frame, s.env, "This thread", threadKind)
				},
				func(gtx layout.Context) layout.Dimensions {
					return p.globalScopeBtn.Layout(gtx, s.frame, s.env, "Global default", globalKind)
				},
			})
		},
	}
	if note := p.activePresetNote(); note != "" {
		out = append(out, s.note(note))
	}
	if p.canResetPreset() {
		p.resetPresetBtn.Busy = ""
		if p.save.running() && p.resettingPreset {
			p.resetPresetBtn.Busy = "Resetting"
		}
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return p.resetPresetBtn.Layout(gtx, s.frame, s.env, "Reset preset", Quiet)
		})
	}
	return out
}

func (p *presetPanel) activePresetNote() string {
	active := p.effectiveActive()
	if active == "" {
		return ""
	}
	if p.scope == rpc.PresetScopeThread && p.presetInherited && p.globalActive != "" {
		return "Active preset: " + active + " · Inherited from global default"
	}
	return "Active preset: " + active
}

func (p *presetPanel) canResetPreset() bool {
	return p.scope == rpc.PresetScopeThread && p.thread.Thread != "" && !p.presetInherited && p.threadPreset != ""
}

func (p *presetPanel) presetListRows(s *scene) []layout.Widget {
	if len(p.presets) == 0 {
		return []layout.Widget{s.para("No presets are configured on this endpoint.")}
	}
	active := p.effectiveActive()
	out := []layout.Widget{s.legend("Presets")}
	for i := range p.presets {
		idx := i
		item := p.presets[idx]
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return p.choices[idx].Layout(gtx, s.frame, s.env, Option{
				Label:       item.Name,
				Description: presetDescription(item),
				Marker:      presetMarker(item, active),
				Selected:    item.Name == p.selected,
			})
		})
	}
	return out
}

func (p *presetPanel) roleRows(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend("Roles")}
	for i, role := range canonicalRoles {
		idx := i
		st := p.roleState(role)
		out = append(out, p.roleSummaryRow(s, idx, role, st))
		if p.editRole == role {
			out = append(out, p.roleEditorRows(s)...)
		}
	}
	if p.roleDone != "" {
		out = append(out, s.para(p.roleDone))
	}
	if p.roleErr != "" {
		out = append(out, s.alert("Could not update role: "+p.roleErr))
	}
	return out
}

func (p *presetPanel) roleSummaryRow(s *scene, idx int, role string, st rpc.RoleOverrideState) layout.Widget {
	editKind := Quiet
	if p.editRole == role {
		editKind = Secondary
	}
	p.roleResetBtns[idx].Disabled = st.Inherited || p.roleCall.running()
	if role == rpc.PresetRoleDefault && p.scope == rpc.PresetScopeThread && st.Effort == "auto" {
		if tv, ok := s.env.View.Thread(p.thread); ok && tv.Model == st.Model {
			st.Effort, _ = tv.TurnEffort.Display(st.Effort)
		}
	}
	summary := formatRoleSummary(role, st)
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, s.code(summary)),
			layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return p.roleEditBtns[idx].Layout(gtx, s.frame, s.env, "Edit "+role, editKind)
			}),
			layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return p.roleResetBtns[idx].Layout(gtx, s.frame, s.env, "Reset "+role, Quiet)
			}),
		)
	}
}

func (p *presetPanel) roleEditorRows(s *scene) []layout.Widget {
	out := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return p.roleModel.layout(gtx, s) },
		func(gtx layout.Context) layout.Dimensions {
			btns := make([]layout.Widget, 0, len(p.roleOptions)+1)
			for i, effort := range p.roleOptions {
				label := effort.ReasoningEffort
				kind := Quiet
				if p.roleEffort == label {
					kind = Secondary
				}
				btns = append(btns, func(gtx layout.Context) layout.Dimensions {
					return p.roleEffortBtns[i].Layout(gtx, s.frame, s.env, label, kind)
				})
			}
			p.roleSaveBtn.Busy = ""
			if p.roleCall.running() {
				p.roleSaveBtn.Busy = "Saving"
			}
			btns = append(btns, func(gtx layout.Context) layout.Dimensions {
				return p.roleSaveBtn.Layout(gtx, s.frame, s.env, "Save role", Secondary)
			})
			return flow(gtx, btns)
		},
	}
	return out
}

func (p *presetPanel) roleState(role string) rpc.RoleOverrideState {
	if st, ok := p.roles[role]; ok {
		return st
	}
	model, effort := p.fallbackRoleSpec(role)
	return rpc.RoleOverrideState{
		Role:      role,
		Model:     model,
		Effort:    effort,
		Inherited: true,
		Scope:     rpc.PresetScopeGlobal,
	}
}

func (p *presetPanel) fallbackRoleSpec(role string) (model, effort string) {
	active := p.effectiveActive()
	for _, item := range p.presets {
		if !strings.EqualFold(item.Name, active) && !item.Active {
			continue
		}
		if spec, ok := item.Roles[role]; ok {
			return spec.Model, spec.Effort
		}
		return roleFieldModel(item, role, p.advisor), ""
	}
	if role == rpc.PresetRoleAdvisor {
		return p.advisor, ""
	}
	return "", ""
}

func roleFieldModel(item rpc.PresetItem, role, advisor string) string {
	switch role {
	case rpc.PresetRoleDefault:
		return item.Default
	case rpc.PresetRoleSlow:
		return item.Slow
	case rpc.PresetRoleSmol:
		return item.Smol
	case rpc.PresetRoleAdvisor:
		return cmp.Or(item.Advisor, advisor)
	}
	return ""
}

func formatRoleSummary(role string, st rpc.RoleOverrideState) string {
	parts := []string{role}
	if st.Model != "" {
		parts = append(parts, st.Model)
	}
	if st.Effort != "" {
		parts = append(parts, st.Effort)
	}
	if st.Inherited {
		parts = append(parts, "Inherited")
	} else {
		parts = append(parts, "Overridden")
	}
	return strings.Join(parts, " · ")
}

func presetContext(s *scene, thread state.ThreadKey, ep client.EndpointID) string {
	if thread.Thread != "" {
		return ThreadContext(s.env.View, thread)
	}
	return EndpointContext(s.env.View, ep)
}

func presetDescription(item rpc.PresetItem) string {
	var parts []string
	if item.Default != "" {
		parts = append(parts, "default "+item.Default)
	}
	if item.Slow != "" {
		parts = append(parts, "slow "+item.Slow)
	}
	if item.Smol != "" {
		parts = append(parts, "smol "+item.Smol)
	}
	if advisor := cmp.Or(item.Advisor, item.Roles[rpc.PresetRoleAdvisor].Model); advisor != "" {
		parts = append(parts, "advisor "+advisor)
	}
	if len(item.Roles) > 0 {
		parts = append(parts, strconv.Itoa(len(item.Roles))+" roles")
	}
	return strings.Join(parts, " · ")
}

func presetMarker(item rpc.PresetItem, active string) string {
	if active != "" {
		if strings.EqualFold(item.Name, active) {
			return "Active"
		}
	} else if item.Active {
		return "Active"
	}
	if item.Builtin {
		return "Built-in"
	}
	return ""
}
