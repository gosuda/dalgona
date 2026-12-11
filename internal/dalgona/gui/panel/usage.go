//go:build gui

package panel

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type usagePanel struct {
	thread     state.ThreadKey
	endpoint   client.EndpointID
	call       pending
	loaded     bool
	data       rpc.UsageReadResult
	readErr    string
	refreshBtn Button
}

func (u *usagePanel) open(r shell.Route) {
	*u = usagePanel{thread: r.Thread}
}

func (u *usagePanel) release(out *[]state.Intent) {
	u.call.release(out)
}

func (u *usagePanel) load(s *scene, refresh bool) {
	u.readErr = ""
	u.endpoint = defaultEndpoint(s.env, u.thread.Endpoint)
	u.call.startCall(s, func(id state.CallID) state.Call {
		return state.UsageReadCall(id, u.endpoint, rpc.UsageReadParams{ThreadID: u.thread.Thread, Refresh: refresh})
	})
}

func (u *usagePanel) settle(s *scene) {
	v, done := u.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.UsageReadResult](v)
	if err != nil {
		u.readErr = err.Error()
		return
	}
	u.loaded = true
	u.data = res
}

func (u *usagePanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if !u.loaded && u.readErr == "" && !u.call.running() {
		u.load(s, false)
	}
	u.settle(s)
	if u.refreshBtn.Clicked(gtx) && !u.call.running() {
		u.load(s, true)
	}
	u.refreshBtn.Busy = ""
	if u.call.running() {
		u.refreshBtn.Busy = "Refreshing"
	}
	content := u.body(s)
	n, row := rows(content)
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return u.refreshBtn.Layout(gtx, s.frame, s.env, "Refresh", Secondary)
	}}
	return s.show(gtx, Content{
		Title:   titles["usage"],
		Context: presetContext(s, u.thread, u.endpoint),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (u *usagePanel) body(s *scene) []layout.Widget {
	if u.readErr != "" {
		return []layout.Widget{s.alert("Could not read usage: " + u.readErr)}
	}
	if !u.loaded {
		return []layout.Widget{s.note("Loading spend and provider quotas…")}
	}
	out := []layout.Widget{
		s.legend("Spend summary"),
		s.para(fmt.Sprintf("Thread %s · Total %s · Context reserve %d%%",
			formatUSD(u.data.ThreadCostUSD), formatUSD(u.data.TotalCostUSD), u.data.ReservePct)),
	}
	out = append(out, u.modelRows(s)...)
	out = append(out, u.quotaRows(s)...)
	return out
}

func (u *usagePanel) modelRows(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend("Spend by model")}
	if len(u.data.Models) == 0 {
		return append(out, s.note("No model spend recorded yet."))
	}
	for _, m := range u.data.Models {
		line := fmt.Sprintf("%s/%s · %s",
			cmp.Or(m.Provider, "provider"), m.Model, formatUSD(m.CostUSD))
		out = append(out, s.code(line))
	}
	return out
}

func (u *usagePanel) quotaRows(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend(fmt.Sprintf("Provider quotas (%d)", len(u.data.Quotas)))}
	if len(u.data.Quotas) == 0 {
		return append(out, s.note("No provider quota snapshots available."))
	}
	for _, q := range u.data.Quotas {
		out = append(out, u.quotaRow(s, q))
	}
	return out
}

func (u *usagePanel) quotaRow(s *scene, q rpc.ProviderQuotaSnapshot) layout.Widget {
	switch resolveQuotaKind(q) {
	case rpc.QuotaKindLocalOnly:
		return s.code(formatLocalOnlyLine(q))
	case rpc.QuotaKindUnavailable:
		return func(gtx layout.Context) layout.Dimensions {
			return s.code(formatUnavailableLine(q, gtx.Now))(gtx)
		}
	case rpc.QuotaKindBalance:
		return u.balanceQuotaRow(s, q)
	default:
		return u.windowsQuotaRow(s, q)
	}
}

func (u *usagePanel) balanceQuotaRow(s *scene, q rpc.ProviderQuotaSnapshot) layout.Widget {
	pct, hasBar := balancePct(q)
	return func(gtx layout.Context) layout.Dimensions {
		line := s.code(formatBalanceLine(q, gtx.Now))
		if !hasBar {
			return line(gtx)
		}
		bar := quotaBar(s.env.Theme.Palette(), q.Status, pct)
		return verticalQuotaBlock(gtx, line, bar)
	}
}

func (u *usagePanel) windowsQuotaRow(s *scene, q rpc.ProviderQuotaSnapshot) layout.Widget {
	if len(q.Windows) == 0 {
		return u.legacyWindowRow(s, q)
	}
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{layout.Rigid(s.code(formatQuotaHeader(q)))}
		paired := gtx.Constraints.Max.X >= chrome.Dp(gtx, theme.StatusCompactWidth)
		for _, child := range windowRows(s, q, gtx.Now, paired) {
			children = append(children, layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout), layout.Rigid(child))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	}
}

func (u *usagePanel) legacyWindowRow(s *scene, q rpc.ProviderQuotaSnapshot) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		line := s.code(formatLegacyQuotaLine(q, gtx.Now))
		bar := quotaBar(s.env.Theme.Palette(), q.Status, clampQuotaPct(q.UsedPct))
		return verticalQuotaBlock(gtx, line, bar)
	}
}

func verticalQuotaBlock(gtx layout.Context, line, bar layout.Widget) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(line),
		layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout),
		layout.Rigid(bar),
	)
}

func windowRows(s *scene, q rpc.ProviderQuotaSnapshot, now time.Time, paired bool) []layout.Widget {
	if !paired || len(q.Windows) < 2 {
		out := make([]layout.Widget, 0, len(q.Windows))
		for _, w := range q.Windows {
			out = append(out, windowWidget(s, q.Status, w, now))
		}
		return out
	}
	var out []layout.Widget
	for i := 0; i < len(q.Windows); i += 2 {
		left := windowWidget(s, q.Status, q.Windows[i], now)
		if i+1 >= len(q.Windows) {
			out = append(out, left)
			continue
		}
		right := windowWidget(s, q.Status, q.Windows[i+1], now)
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Start}.Layout(gtx,
				layout.Flexed(1, left),
				layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space3)}.Layout),
				layout.Flexed(1, right),
			)
		})
	}
	return out
}

func windowWidget(s *scene, status string, w rpc.QuotaWindow, now time.Time) layout.Widget {
	pct, hasPct := windowPct(w)
	line := s.code(formatWindowLine(w, pct, hasPct, now))
	if !hasPct {
		return line
	}
	winStatus := windowStatus(status, w)
	bar := quotaBar(s.env.Theme.Palette(), winStatus, pct)
	return func(gtx layout.Context) layout.Dimensions {
		return verticalQuotaBlock(gtx, line, bar)
	}
}

func quotaBarColors(p theme.Palette, q rpc.ProviderQuotaSnapshot) (track, fill, border color.NRGBA) {
	return quotaBarColorsFor(p, q.Status, clampQuotaPct(q.UsedPct))
}

func quotaBarColorsFor(p theme.Palette, status string, pct float64) (track, fill, border color.NRGBA) {
	border = p.Line
	switch quotaSeverity(status, pct) {
	case "exhausted":
		border = p.FailedText
	case "warning":
		border = p.WarningText
	}
	return p.Canvas, p.Tone, border
}

func quotaSeverity(status string, pct float64) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "exhausted", "limited", "exceeded":
		return "exhausted"
	case "warn", "warning", "low":
		return "warning"
	}
	if pct >= 90 {
		return "exhausted"
	}
	if pct >= 75 {
		return "warning"
	}
	return "ok"
}

func quotaBar(p theme.Palette, status string, pct float64) layout.Widget {
	clamped := clampQuotaPct(pct)
	track, fill, border := quotaBarColorsFor(p, status, clamped)
	return func(gtx layout.Context) layout.Dimensions {
		width := gtx.Constraints.Max.X
		height := chrome.Dp(gtx, theme.Space2)
		if width <= 0 || height <= 0 {
			return layout.Dimensions{}
		}
		radius := chrome.Dp(gtx, theme.RadiusEdit)
		box := image.Rectangle{Max: image.Pt(width, height)}
		chrome.FillRRect(gtx, track, box, radius)
		fillWidth := int(math.Round(float64(width) * clamped / 100))
		if fillWidth > 0 {
			fillBox := image.Rectangle{Max: image.Pt(min(fillWidth, width), height)}
			chrome.FillRRect(gtx, fill, fillBox, radius)
		}
		chrome.StrokeRRect(gtx, border, box, radius, chrome.Dp(gtx, theme.BorderWidth))
		return layout.Dimensions{Size: image.Pt(width, height)}
	}
}

func resolveQuotaKind(q rpc.ProviderQuotaSnapshot) string {
	switch q.Kind {
	case rpc.QuotaKindLocalOnly, rpc.QuotaKindUnavailable, rpc.QuotaKindBalance, rpc.QuotaKindWindows:
		return q.Kind
	}
	if strings.EqualFold(strings.TrimSpace(q.Status), "localOnly") {
		return rpc.QuotaKindLocalOnly
	}
	if len(q.Windows) > 0 {
		return rpc.QuotaKindWindows
	}
	if q.Balance != nil {
		return rpc.QuotaKindBalance
	}
	if quotaUnavailableStatus(q) {
		return rpc.QuotaKindUnavailable
	}
	return rpc.QuotaKindWindows
}

func quotaUnavailableStatus(q rpc.ProviderQuotaSnapshot) bool {
	if math.IsNaN(q.UsedPct) || math.IsInf(q.UsedPct, 0) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(q.Status)) {
	case "ok", "healthy", "active", "warn", "warning", "low", "exhausted", "limited", "exceeded":
		return false
	default:
		return true
	}
}

func formatUSD(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return "$0.00"
	}
	if strings.HasPrefix(trimmed, "$") {
		return trimmed
	}
	return "$" + trimmed
}

func clampQuotaPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return min(100, max(0, v))
}

func quotaHead(q rpc.ProviderQuotaSnapshot) string {
	if q.Account == "" {
		return q.Provider
	}
	return q.Provider + " (" + q.Account + ")"
}

func formatQuotaHeader(q rpc.ProviderQuotaSnapshot) string {
	parts := []string{quotaHead(q)}
	if q.Plan != "" {
		parts = append(parts, q.Plan)
	}
	if word := quotaStatusWord(q.Status); word != "" {
		parts = append(parts, word)
	}
	return strings.Join(parts, " · ")
}

func formatLocalOnlyLine(q rpc.ProviderQuotaSnapshot) string {
	parts := []string{quotaHead(q)}
	if q.Plan != "" {
		parts = append(parts, q.Plan)
	}
	parts = append(parts, "local-only")
	if q.Remaining != "" && !strings.EqualFold(q.Remaining, q.Plan) {
		parts = append(parts, q.Remaining)
	}
	return strings.Join(parts, " · ")
}

func formatUnavailableLine(q rpc.ProviderQuotaSnapshot, now time.Time) string {
	parts := []string{quotaHead(q), "unavailable"}
	if q.Remaining != "" {
		parts = append(parts, q.Remaining+" remaining")
	}
	if reset := formatRelativeReset(q.ResetsAt, now); reset != "" {
		parts = append(parts, reset)
	}
	return strings.Join(parts, " · ")
}

func formatBalanceLine(q rpc.ProviderQuotaSnapshot, now time.Time) string {
	parts := []string{quotaHead(q)}
	if word := quotaStatusWord(q.Status); word != "" {
		parts = append(parts, word)
	}
	if text := balanceText(q); text != "" {
		parts = append(parts, text)
	}
	if reset := formatRelativeReset(q.ResetsAt, now); reset != "" {
		parts = append(parts, reset)
	}
	return strings.Join(parts, " · ")
}

func balanceText(q rpc.ProviderQuotaSnapshot) string {
	if q.Balance == nil {
		return q.Remaining
	}
	b := q.Balance
	if b.Formatted != "" {
		return b.Formatted
	}
	unit := cmp.Or(b.Currency, b.Unit)
	if strings.EqualFold(unit, "USD") {
		return fmt.Sprintf("$%.2f", b.Amount)
	}
	if unit != "" {
		return fmt.Sprintf("%.2f %s", b.Amount, unit)
	}
	return fmt.Sprintf("%.2f", b.Amount)
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func balancePct(q rpc.ProviderQuotaSnapshot) (float64, bool) {
	if b := q.Balance; b != nil && b.HasLimit && b.Limit > 0 {
		used := b.Used
		if used <= 0 && b.Amount >= 0 && b.Amount <= b.Limit {
			used = b.Limit - b.Amount
		}
		return clampQuotaPct(used / b.Limit * 100), true
	}
	if q.UsedPct > 0 && isFinite(q.UsedPct) {
		return clampQuotaPct(q.UsedPct), true
	}
	return 0, false
}

func formatLegacyQuotaLine(q rpc.ProviderQuotaSnapshot, now time.Time) string {
	pct := clampQuotaPct(q.UsedPct)
	parts := []string{quotaHead(q), quotaStatusWord(q.Status), fmt.Sprintf("%.0f%%", pct)}
	if q.Remaining != "" {
		parts = append(parts, q.Remaining+" remaining")
	}
	if reset := formatRelativeReset(q.ResetsAt, now); reset != "" {
		parts = append(parts, reset)
	}
	return strings.Join(parts, " · ")
}

func windowPct(w rpc.QuotaWindow) (float64, bool) {
	switch {
	case w.HasUsedPct && isFinite(w.UsedPct):
		return clampQuotaPct(w.UsedPct), true
	case w.Exhausted:
		return 100, true
	case w.Limit > 0 && isFinite(w.Used):
		return clampQuotaPct(w.Used / w.Limit * 100), true
	case w.UsedPct > 0 && isFinite(w.UsedPct):
		return clampQuotaPct(w.UsedPct), true
	}
	return 0, false
}

func windowStatus(parentStatus string, w rpc.QuotaWindow) string {
	if w.Exhausted {
		return "exhausted"
	}
	return parentStatus
}

func formatWindowLine(w rpc.QuotaWindow, pct float64, hasPct bool, now time.Time) string {
	parts := []string{w.Label}
	if hasPct {
		parts = append(parts, fmt.Sprintf("%.0f%%", pct))
	} else if w.Exhausted {
		parts = append(parts, "Exhausted")
	}
	if w.Limit > 0 && w.Unit != "" {
		parts = append(parts, fmt.Sprintf("%.0f/%.0f %s", w.Used, w.Limit, w.Unit))
	}
	if reset := formatRelativeReset(w.ResetsAt, now); reset != "" {
		parts = append(parts, reset)
	}
	return strings.Join(parts, " · ")
}

func formatRelativeReset(raw string, now time.Time) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	target, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return "resets " + trimmed
	}
	d := target.Sub(now)
	if d <= 0 {
		return "resets now"
	}
	return "resets in " + formatResetSpan(d)
}

func formatResetSpan(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(1, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		hours := int(d / time.Hour)
		mins := int((d % time.Hour) / time.Minute)
		if mins == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh %02dm", hours, mins)
	default:
		days := int(d / (24 * time.Hour))
		hours := int((d % (24 * time.Hour)) / time.Hour)
		if hours == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd %dh", days, hours)
	}
}

func quotaStatusWord(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "healthy", "active":
		return "OK"
	case "warn", "warning", "low":
		return "Warning"
	case "exhausted", "limited", "exceeded":
		return "Exhausted"
	default:
		return status
	}
}
