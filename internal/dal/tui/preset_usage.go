package tui

import (
	"cmp"
	"fmt"
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	presetKind       = "preset"
	presetRolePrefix = "role:"
	quotaBarLen      = 10
)

var presetRoleOrder = []string{
	rpc.PresetRoleDefault,
	rpc.PresetRoleSlow,
	rpc.PresetRoleSmol,
	rpc.PresetRoleAdvisor,
}

func (m *model) presetCommand(argument string) tea.Cmd {
	name := strings.TrimSpace(argument)
	if name != "" {
		return m.setPreset(name)
	}
	params := rpc.PresetListParams{ThreadID: m.thread.id}
	return m.listCall("presets", rpc.MethodPresetList, params, new(rpc.PresetListResult))
}

func (m *model) setPreset(name string) tea.Cmd {
	scope := rpc.PresetScopeThread
	if m.thread.id == "" {
		scope = rpc.PresetScopeGlobal
	}
	return m.setPresetWithScope(name, scope, false)
}

func (m *model) setPresetWithScope(name, scope string, reset bool) tea.Cmd {
	params := rpc.PresetSetParams{
		ThreadID: m.threadIDForScope(scope),
		Name:     name,
		Scope:    scope,
		Reset:    reset,
	}
	label := name
	if reset {
		label = "inherited (" + presetScopeLabel(scope) + ")"
	}
	if !reset && m.conn.startup == startupModel {
		return m.call("presetSet", rpc.MethodPresetSet, params, new(rpc.PresetListResult), label)
	}
	return m.call("presetSet", rpc.MethodPresetSet, params, nil, label)
}

func (m *model) setRoleOverride(role, modelName string, reset bool) tea.Cmd {
	scope := m.presetScope()
	params := rpc.RoleSetParams{
		ThreadID: m.threadIDForScope(scope),
		Scope:    scope,
		Role:     role,
		Model:    modelName,
		Reset:    reset,
	}
	return m.call("presetSet", rpc.MethodRoleSet, params, new(rpc.RoleSetResult), role)
}

func (m *model) threadIDForScope(scope string) string {
	if scope == rpc.PresetScopeGlobal {
		return ""
	}
	return m.thread.id
}

func (m *model) presetScope() string {
	if m.list != nil && m.list.pendingEffort == rpc.PresetScopeGlobal {
		return rpc.PresetScopeGlobal
	}
	if m.thread.id == "" {
		return rpc.PresetScopeGlobal
	}
	return rpc.PresetScopeThread
}

func presetScopeLabel(scope string) string {
	if scope == rpc.PresetScopeGlobal {
		return "Global default"
	}
	return "This thread"
}

func (icons *iconSet) presetTitle(scope string) string {
	return "Choose a preset" + icons.separator + presetScopeLabel(scope)
}

func (m *model) togglePresetScope() {
	next := rpc.PresetScopeGlobal
	if m.presetScope() == rpc.PresetScopeGlobal && m.thread.id != "" {
		next = rpc.PresetScopeThread
	}
	m.list.pendingEffort = next
	m.list.title = m.iconSet().presetTitle(next)
}

func (m *model) applyPresets(msg resultMsg) tea.Cmd {
	if m.staleListReply(msg) {
		return nil
	}
	result, ok := msg.value.(*rpc.PresetListResult)
	if !ok {
		return m.unexpectedResult("presets")
	}
	if len(result.Presets) == 0 {
		m.noticef("no presets are available")
		return nil
	}
	scope := initialPresetScope(result.Scope, m.thread.id)
	panel := &listPanel{
		kind:          presetKind,
		title:         m.iconSet().presetTitle(scope),
		items:         m.iconSet().presetListItems(result),
		efforts:       map[string]effortPick{},
		pendingEffort: scope,
	}
	panel.decider = m.pendingDecider
	if panel.decider == nil {
		panel.decider = &deciderState{}
	}
	panel.decider.home = panel
	panel.decider.result = nil
	m.openList(panel)
	return m.loadDecider(panel.decider)
}

func initialPresetScope(serverScope, threadID string) string {
	if serverScope == rpc.PresetScopeGlobal || threadID == "" {
		return rpc.PresetScopeGlobal
	}
	return rpc.PresetScopeThread
}

func (icons *iconSet) presetListItems(result *rpc.PresetListResult) []listItem {
	items := make([]listItem, 0, len(result.Presets)+len(presetRoleOrder)+1)
	for _, p := range result.Presets {
		items = append(items, listItem{
			id:     sanitizeText(p.Name),
			label:  sanitizeText(p.Name),
			detail: icons.presetDetail(p),
			active: p.Active || (result.Active != "" && p.Name == result.Active),
		})
	}
	for _, role := range presetRoleOrder {
		state, ok := result.Roles[role]
		items = append(items, listItem{
			id:     presetRolePrefix + role,
			label:  "role " + role,
			detail: icons.roleOverrideDetail(state, ok),
			active: ok && !state.Inherited && state.Model != "",
		})
	}
	return append(items, presetDeciderItem())
}

func (icons *iconSet) roleOverrideDetail(state rpc.RoleOverrideState, ok bool) string {
	if ok && !state.Inherited && state.Model != "" {
		text := sanitizeText(state.Model)
		if state.Effort != "" {
			text += " (" + sanitizeText(state.Effort) + ")"
		}
		if state.Scope != "" {
			text += icons.separator + presetScopeLabel(state.Scope)
		}
		return text + icons.separator + "Reset"
	}
	if ok && state.Model != "" {
		return "Inherited" + icons.separator + sanitizeText(state.Model)
	}
	return "Inherited"
}

func (icons *iconSet) presetDetail(p rpc.PresetItem) string {
	var parts []string
	if p.Default != "" {
		parts = append(parts, "default "+sanitizeText(p.Default))
	}
	if p.Slow != "" {
		parts = append(parts, "slow "+sanitizeText(p.Slow))
	}
	if p.Smol != "" {
		parts = append(parts, "smol "+sanitizeText(p.Smol))
	}
	if p.Advisor != "" {
		parts = append(parts, "advisor "+sanitizeText(p.Advisor))
	}
	return strings.Join(parts, icons.separator)
}

func (m *model) savePreset(item listItem) tea.Cmd {
	m.list.err = ""
	if item.id == presetDeciderID {
		return m.openDeciderPicker()
	}
	if role, ok := strings.CutPrefix(item.id, presetRolePrefix); ok {
		m.list.pending = presetRolePrefix + role
		m.input.field = textField{}
		return nil
	}
	return m.setPresetWithScope(item.id, m.presetScope(), false)
}

func (m *model) resetPresetChoice() tea.Cmd {
	item, ok := m.highlighted()
	if !ok {
		return nil
	}
	m.list.err = ""
	if item.id == presetDeciderID {
		return m.resetDecider()
	}
	if role, isRole := strings.CutPrefix(item.id, presetRolePrefix); isRole {
		return m.setRoleOverride(role, "", true)
	}
	return m.setPresetWithScope("", m.presetScope(), true)
}

func (m *model) submitRoleOverride() tea.Cmd {
	role := strings.TrimPrefix(m.list.pending, presetRolePrefix)
	modelName := strings.TrimSpace(m.input.field.value())
	m.list.pending = ""
	m.list.err = ""
	m.input.field = textField{}
	if modelName == "" {
		return m.setRoleOverride(role, "", true)
	}
	return m.setRoleOverride(role, modelName, false)
}

func (m *model) applyPresetSet(msg resultMsg) tea.Cmd {
	showingPresets := m.list != nil && m.list.kind == presetKind
	if msg.err != nil {
		text := fmt.Sprintf("Preset failed: %s.", failureCause(msg.err))
		if data, _ := rpc.ErrorDataOf(msg.err); data.Stage != "signin" {
			text += " Run /preset to list presets."
		}
		if showingPresets {
			m.list.err = sanitizeText(text)
			return nil
		}
		m.errorf("%s", text)
		return nil
	}
	if showingPresets {
		m.closeList()
	}
	if roleRes, ok := msg.value.(*rpc.RoleSetResult); ok {
		if roleRes.Inherited {
			m.noticef("role %s reset to Inherited", sanitizeText(roleRes.Role))
		} else {
			m.noticef("role %s set to %s", sanitizeText(roleRes.Role), sanitizeText(roleRes.Model))
		}
		return m.loadLevels()
	}
	m.noticef("preset set to %s", msg.text)
	if result, ok := msg.value.(*rpc.PresetListResult); ok {
		return tea.Batch(m.loadLevels(), m.startConfiguredThread(result.Roles[rpc.PresetRoleDefault].Model))
	}
	return m.loadLevels()
}

func (m *model) usageCommand(argument string) tea.Cmd {
	refresh := strings.EqualFold(strings.TrimSpace(argument), "refresh")
	seq := m.nextInfoSeq()
	m.openInfo(&infoPanel{
		kind:    infoUsage,
		title:   "Usage & Quotas",
		actions: []string{"↑/↓ scroll · r refresh · Esc close"},
		cursor:  -1,
		loading: true,
		seq:     seq,
	})
	params := rpc.UsageReadParams{ThreadID: m.thread.id, Refresh: refresh}
	return m.callSeq(seq, "usageRead", rpc.MethodUsageRead, params, new(rpc.UsageReadResult))
}

func (m *model) usageKey(key string) tea.Cmd {
	if key != "r" {
		return nil
	}
	return m.usageCommand("refresh")
}

func (m *model) applyUsageRead(msg resultMsg) {
	result, ok := decodeInfoReply[rpc.UsageReadResult](m, infoUsage, msg, "Usage unavailable", "Usage")
	if !ok {
		return
	}
	m.info.body = m.renderUsageBody(result)
	m.info.scroll = 0
}

func (m *model) renderUsageBody(r *rpc.UsageReadResult) []string {
	th := m.screen.dockTheme()
	sep := m.iconSet().separator
	body := []string{
		th.paintBold(roleText, fmt.Sprintf("Thread $%s%sTotal $%s%sReserve %d%%",
			formatUSD(r.ThreadCostUSD), sep, formatUSD(r.TotalCostUSD), sep, r.ReservePct)),
		"",
		th.paint(roleDim, "Spend ledger"),
	}
	if len(r.Models) == 0 {
		body = append(body, th.paint(roleDim, "  No spend recorded yet"))
	} else {
		for _, row := range r.Models {
			body = append(body, m.renderSpendRow(row))
		}
	}
	body = append(body, "", th.paint(roleDim, fmt.Sprintf("Provider quotas (%d)", len(r.Quotas))))
	if len(r.Quotas) == 0 {
		body = append(body, th.paint(roleDim, "  No provider quotas reported"))
		return body
	}
	for _, q := range r.Quotas {
		body = append(body, m.renderQuotaRows(q)...)
	}
	return body
}

func formatUSD(raw string) string {
	cleaned := strings.TrimPrefix(strings.TrimSpace(sanitizeText(raw)), "$")
	return cmp.Or(cleaned, "0.00")
}

func (m *model) renderSpendRow(row rpc.ModelSpendRow) string {
	th := m.screen.dockTheme()
	name := sanitizeText(row.Model)
	if row.Provider != "" && !strings.HasPrefix(name, row.Provider+"/") {
		name = sanitizeText(row.Provider) + "/" + name
	}
	meta := "$" + formatUSD(row.CostUSD)
	return "  " + th.paint(roleText, name) + "  " + th.paint(roleDim, meta)
}

func quotaSnapshotKind(q rpc.ProviderQuotaSnapshot) string {
	switch q.Kind {
	case rpc.QuotaKindWindows, rpc.QuotaKindBalance, rpc.QuotaKindLocalOnly, rpc.QuotaKindUnavailable:
		return q.Kind
	}
	if quotaUnavailable(q) {
		return rpc.QuotaKindUnavailable
	}
	if q.Balance != nil {
		return rpc.QuotaKindBalance
	}
	return rpc.QuotaKindWindows
}

func (icons *iconSet) providerQuotaTitle(q rpc.ProviderQuotaSnapshot) string {
	name := sanitizeText(q.Provider)
	if q.Account != "" {
		name += " (" + sanitizeText(q.Account) + ")"
	}
	if q.Plan != "" {
		name += icons.separator + sanitizeText(q.Plan)
	}
	return name
}

func (m *model) renderQuotaRows(q rpc.ProviderQuotaSnapshot) []string {
	switch quotaSnapshotKind(q) {
	case rpc.QuotaKindWindows:
		return m.renderWindowsQuota(q)
	case rpc.QuotaKindBalance:
		return []string{m.renderBalanceQuota(q)}
	case rpc.QuotaKindLocalOnly:
		return []string{m.renderStatusQuota(q, "local only")}
	case rpc.QuotaKindUnavailable:
		return []string{m.renderStatusQuota(q, "unavailable")}
	}
	return nil
}

func (m *model) renderWindowsQuota(q rpc.ProviderQuotaSnapshot) []string {
	th := m.screen.dockTheme()
	if len(q.Windows) == 0 {
		return []string{m.renderScalarWindowRow(q)}
	}
	rows := make([]string, 0, len(q.Windows)+1)
	rows = append(rows, "  "+th.paintBold(roleText, m.iconSet().providerQuotaTitle(q)))
	now := m.now()
	for _, w := range q.Windows {
		rows = append(rows, m.renderQuotaWindowRow(w, now))
	}
	return rows
}

func (m *model) renderQuotaWindowRow(w rpc.QuotaWindow, now time.Time) string {
	th := m.screen.dockTheme()
	labelText := cmp.Or(sanitizeText(w.Label), sanitizeText(w.ID), "window")
	label := m.screen.pad(m.screen.fit(labelText, 12), 12)
	pct := windowUsedPct(w)
	tail := fmt.Sprintf("%3.0f%%", pct)
	if w.ResetsAt != "" {
		tail += m.iconSet().separator + "resets " + relativeReset(w.ResetsAt, now)
	}
	return "    " + th.paint(roleText, label) + " " + th.paintSymbol(quotaRole(pct), m.iconSet().quotaBar(pct)) + " " + th.paint(roleDim, tail)
}

func (m *model) renderScalarWindowRow(q rpc.ProviderQuotaSnapshot) string {
	th := m.screen.dockTheme()
	label := m.screen.pad(m.screen.fit(m.iconSet().providerQuotaTitle(q), 18), 18)
	pct := clampPct(q.UsedPct)
	tail := fmt.Sprintf("%3.0f%%", pct)
	if q.Remaining != "" {
		tail += m.iconSet().separator + sanitizeText(q.Remaining)
	}
	if q.ResetsAt != "" {
		tail += m.iconSet().separator + "resets " + relativeReset(q.ResetsAt, m.now())
	}
	return "  " + th.paint(roleText, label) + " " + th.paintSymbol(quotaRole(pct), m.iconSet().quotaBar(pct)) + " " + th.paint(roleDim, tail)
}

func (m *model) renderBalanceQuota(q rpc.ProviderQuotaSnapshot) string {
	th := m.screen.dockTheme()
	label := m.screen.pad(m.screen.fit(m.iconSet().providerQuotaTitle(q), 18), 18)
	if q.Balance == nil {
		return m.renderStatusQuota(q, cmp.Or(sanitizeText(q.Remaining), "balance"))
	}
	b := *q.Balance
	text := formatBalance(b)
	if b.HasLimit && b.Limit > 0 {
		pct := clampPct(b.Used / b.Limit * 100)
		return "  " + th.paint(roleText, label) + " " + th.paintSymbol(quotaRole(pct), m.iconSet().quotaBar(pct)) + " " + th.paint(roleDim, text)
	}
	return "  " + th.paint(roleText, label) + " " + th.paint(roleAddedText, text)
}

func (m *model) renderStatusQuota(q rpc.ProviderQuotaSnapshot, word string) string {
	th := m.screen.dockTheme()
	label := m.screen.pad(m.screen.fit(m.iconSet().providerQuotaTitle(q), 18), 18)
	detail := word
	if q.Remaining != "" {
		detail += m.iconSet().separator + sanitizeText(q.Remaining)
	}
	return "  " + th.paint(roleText, label) + " " + th.paint(roleDim, detail)
}

func formatBalance(b rpc.QuotaBalance) string {
	if b.Formatted != "" {
		return sanitizeText(b.Formatted)
	}
	if strings.EqualFold(b.Currency, "USD") || b.Currency == "$" {
		return fmt.Sprintf("$%.2f", b.Amount)
	}
	unit := cmp.Or(sanitizeText(b.Currency), sanitizeText(b.Unit))
	if unit != "" {
		return fmt.Sprintf("%.2f %s", b.Amount, unit)
	}
	return fmt.Sprintf("%.2f", b.Amount)
}

func windowUsedPct(w rpc.QuotaWindow) float64 {
	if w.HasUsedPct {
		return clampPct(w.UsedPct)
	}
	if w.Exhausted {
		return 100
	}
	if w.Limit > 0 {
		return clampPct(w.Used / w.Limit * 100)
	}
	return clampPct(w.UsedPct)
}

func clampPct(pct float64) float64 {
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	return min(100, max(0, pct))
}

func relativeReset(raw string, now time.Time) string {
	cleaned := sanitizeText(strings.TrimSpace(raw))
	parsed, err := time.Parse(time.RFC3339Nano, cleaned)
	if err != nil {
		return cleaned
	}
	delta := parsed.Sub(now)
	if delta <= 0 {
		return "now"
	}
	if delta < time.Minute {
		return fmt.Sprintf("in %ds", int(delta.Seconds()))
	}
	if delta < time.Hour {
		return fmt.Sprintf("in %dm %02ds", int(delta.Minutes()), int(delta.Seconds())%60)
	}
	if delta < 24*time.Hour {
		return fmt.Sprintf("in %dh %02dm", int(delta.Hours()), int(delta.Minutes())%60)
	}
	hours := int(delta.Hours())
	return fmt.Sprintf("in %dd %02dh", hours/24, hours%24)
}

func quotaUnavailable(q rpc.ProviderQuotaSnapshot) bool {
	status := strings.ToLower(strings.TrimSpace(q.Status))
	if status == "" || status == "unavailable" || status == "error" || status == "unconfigured" {
		return true
	}
	return math.IsNaN(q.UsedPct) || math.IsInf(q.UsedPct, 0)
}

func (icons *iconSet) quotaBar(pct float64) string {
	filled := int(math.Round(pct / 100 * quotaBarLen))
	filled = min(quotaBarLen, max(0, filled))
	return strings.Repeat(icons.solid, filled) + strings.Repeat(icons.hollow, quotaBarLen-filled)
}

func quotaRole(pct float64) role {
	switch {
	case pct >= 90:
		return roleFailedText
	case pct >= 75:
		return roleWarningText
	default:
		return roleAddedText
	}
}
