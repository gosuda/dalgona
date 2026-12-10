package tui

import (
	"cmp"
	"fmt"
	"math"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	presetKind  = "preset"
	quotaBarLen = 10
)

func (m *model) presetCommand(argument string) tea.Cmd {
	name := strings.TrimSpace(argument)
	if name != "" {
		return m.setPreset(name)
	}
	params := rpc.PresetListParams{ThreadID: m.thread.id}
	return m.listCall("presets", rpc.MethodPresetList, params, new(rpc.PresetListResult))
}

func (m *model) setPreset(name string) tea.Cmd {
	params := rpc.PresetSetParams{ThreadID: m.thread.id, Name: name}
	return m.call("presetSet", rpc.MethodPresetSet, params, nil, name)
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
	items := make([]listItem, 0, len(result.Presets))
	for _, p := range result.Presets {
		items = append(items, listItem{
			id:     sanitizeText(p.Name),
			label:  sanitizeText(p.Name),
			detail: presetDetail(p),
			active: p.Active || (result.Active != "" && p.Name == result.Active),
		})
	}
	m.openList(&listPanel{kind: presetKind, title: "Choose a preset", items: items, efforts: map[string]effortPick{}})
	return nil
}

func presetDetail(p rpc.PresetItem) string {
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
	return strings.Join(parts, " · ")
}

func (m *model) savePreset(item listItem) tea.Cmd {
	m.list.err = ""
	return m.setPreset(item.id)
}

func (m *model) applyPresetSet(msg resultMsg) tea.Cmd {
	if msg.err != nil {
		if m.list != nil && m.list.kind == presetKind {
			m.list.err = sanitizeText(fmt.Sprintf("Could not set preset: %v", msg.err))
			return nil
		}
		m.errorf("preset failed: %v", msg.err)
		return nil
	}
	if m.list != nil && m.list.kind == presetKind {
		m.closeList()
	}
	m.noticef("preset set to %s", msg.text)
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
	return m.infoCall("usageRead", rpc.MethodUsageRead, params, new(rpc.UsageReadResult), seq)
}

func (m *model) usageKey(key string) tea.Cmd {
	if key != "r" {
		return nil
	}
	return m.usageCommand("refresh")
}

func (m *model) applyUsageRead(msg resultMsg) {
	if m.info == nil || m.info.kind != infoUsage || (msg.seq != 0 && msg.seq != m.info.seq) {
		return
	}
	m.info.loading = false
	if msg.err != nil {
		m.info.err = sanitizeText(fmt.Sprintf("Usage unavailable: %v", msg.err))
		return
	}
	result, ok := msg.value.(*rpc.UsageReadResult)
	if !ok {
		m.info.err = "Usage response has an unexpected shape"
		return
	}
	m.info.err = ""
	m.info.body = m.renderUsageBody(result)
	m.info.scroll = 0
}

func (m *model) renderUsageBody(r *rpc.UsageReadResult) []string {
	th := m.screen.dockTheme()
	body := []string{
		th.paintBold(roleText, fmt.Sprintf("Thread $%s · Total $%s · Reserve %d%%",
			formatUSD(r.ThreadCostUSD), formatUSD(r.TotalCostUSD), r.ReservePct)),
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
		body = append(body, m.renderQuotaRow(q))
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
	meta := fmt.Sprintf("$%s · %d in / %d out", formatUSD(row.CostUSD), row.InputTokens, row.OutputTokens)
	if row.CachedTokens > 0 {
		meta += fmt.Sprintf(" (%d cached)", row.CachedTokens)
	}
	return "  " + th.paint(roleText, name) + "  " + th.paint(roleDim, meta)
}

func (m *model) renderQuotaRow(q rpc.ProviderQuotaSnapshot) string {
	th := m.screen.dockTheme()
	name := sanitizeText(q.Provider)
	if q.Account != "" {
		name += " (" + sanitizeText(q.Account) + ")"
	}
	label := m.screen.pad(m.screen.fit(name, 18), 18)
	if quotaUnavailable(q) {
		detail := "unavailable"
		if q.Remaining != "" {
			detail += " · " + sanitizeText(q.Remaining)
		}
		return "  " + th.paint(roleText, label) + " " + th.paint(roleDim, detail)
	}
	pct := clampQuotaPct(q.UsedPct)
	bar := quotaBar(pct)
	tone := quotaRole(pct)
	tail := fmt.Sprintf("%3.0f%%", pct)
	if q.Remaining != "" {
		tail += " · " + sanitizeText(q.Remaining)
	}
	if q.ResetsAt != "" {
		tail += " · resets " + sanitizeText(q.ResetsAt)
	}
	return "  " + th.paint(roleText, label) + " " + th.paint(tone, bar) + " " + th.paint(roleDim, tail)
}

func quotaUnavailable(q rpc.ProviderQuotaSnapshot) bool {
	status := strings.ToLower(strings.TrimSpace(q.Status))
	if status == "" || status == "unavailable" || status == "error" || status == "unconfigured" {
		return true
	}
	return math.IsNaN(q.UsedPct) || math.IsInf(q.UsedPct, 0)
}

func clampQuotaPct(v float64) float64 {
	return min(100, max(0, v))
}

func quotaBar(pct float64) string {
	filled := int(math.Round(pct / 100 * quotaBarLen))
	filled = min(quotaBarLen, max(0, filled))
	return strings.Repeat("█", filled) + strings.Repeat("░", quotaBarLen-filled)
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
