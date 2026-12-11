//go:build gui

package panel

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"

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
	line := s.code(formatQuotaLine(q))
	if quotaUnavailable(q) {
		return line
	}
	bar := quotaBar(s.env.Theme.Palette(), q)
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(line),
			layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout),
			layout.Rigid(bar),
		)
	}
}

func quotaBarColors(p theme.Palette, _ rpc.ProviderQuotaSnapshot) (track, fill, border color.NRGBA) {
	return p.Surface, p.Tone, p.Line
}

func quotaBar(p theme.Palette, q rpc.ProviderQuotaSnapshot) layout.Widget {
	pct := clampQuotaPct(q.UsedPct)
	track, fill, border := quotaBarColors(p, q)
	return func(gtx layout.Context) layout.Dimensions {
		width := gtx.Constraints.Max.X
		height := chrome.Dp(gtx, theme.Space2)
		if width <= 0 || height <= 0 {
			return layout.Dimensions{}
		}
		radius := chrome.Dp(gtx, theme.RadiusEdit)
		box := image.Rectangle{Max: image.Pt(width, height)}
		chrome.FillRRect(gtx, track, box, radius)
		fillWidth := int(math.Round(float64(width) * pct / 100))
		if fillWidth > 0 {
			fillBox := image.Rectangle{Max: image.Pt(min(fillWidth, width), height)}
			chrome.FillRRect(gtx, fill, fillBox, radius)
		}
		chrome.StrokeRRect(gtx, border, box, radius, chrome.Dp(gtx, theme.BorderWidth))
		return layout.Dimensions{Size: image.Pt(width, height)}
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

func quotaUnavailable(q rpc.ProviderQuotaSnapshot) bool {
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

func clampQuotaPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return min(100, max(0, v))
}

func formatQuotaLine(q rpc.ProviderQuotaSnapshot) string {
	head := q.Provider
	if q.Account != "" {
		head += " (" + q.Account + ")"
	}
	if quotaUnavailable(q) {
		parts := []string{head, "unavailable"}
		if q.Remaining != "" {
			parts = append(parts, q.Remaining+" remaining")
		}
		if q.ResetsAt != "" {
			parts = append(parts, "resets "+q.ResetsAt)
		}
		return strings.Join(parts, " · ")
	}
	pct := clampQuotaPct(q.UsedPct)
	parts := []string{head, quotaStatusWord(q.Status), fmt.Sprintf("%.0f%% used", pct)}
	if q.Remaining != "" {
		parts = append(parts, q.Remaining+" remaining")
	}
	if q.ResetsAt != "" {
		parts = append(parts, "resets "+q.ResetsAt)
	}
	return strings.Join(parts, " · ")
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
