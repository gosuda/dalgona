package auth

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func parseOpenRouterQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "data", "usage")
	limit, okL := nestedFloat(obj, "data", "limit")
	rem, okR := nestedFloat(obj, "data", "limit_remaining")
	if okU && okL && limit > 0 {
		remaining := max(limit-used, 0)
		if okR {
			remaining = max(rem, 0)
		}
		return quotaFromBalance(QuotaBalance{
			Amount:    remaining,
			Used:      used,
			Limit:     limit,
			HasLimit:  true,
			Currency:  "USD",
			Formatted: fmt.Sprintf("$%.2f", remaining),
		}), true
	}
	if okR {
		remaining := max(rem, 0)
		return quotaFromBalance(QuotaBalance{
			Amount:    remaining,
			Used:      used,
			Currency:  "USD",
			Formatted: fmt.Sprintf("$%.2f", remaining),
		}), true
	}
	return quotaParsed{}, false
}

func parseDeepSeekQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	infos, ok := nestedSlice(obj, "balance_infos")
	if !ok || len(infos) == 0 {
		return quotaParsed{}, false
	}
	first, ok := infos[0].(map[string]any)
	if !ok {
		return quotaParsed{}, false
	}
	totalStr, hasStr := nestedString(first, "total_balance")
	totalNum, hasNum := nestedFloat(first, "total_balance")
	if (!hasStr || totalStr == "") && !hasNum {
		return quotaParsed{}, false
	}
	currency, _ := nestedString(first, "currency")
	currency = cmp.Or(currency, "USD")
	formatted := strings.TrimSpace(cmp.Or(totalStr, fmt.Sprintf("%.2f", totalNum)) + " " + currency)
	return quotaFromBalance(QuotaBalance{
		Amount:    max(totalNum, 0),
		Currency:  currency,
		Formatted: formatted,
	}), true
}

func parseOpenCodeGoQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	usage, ok := nestedMap(obj, "usage")
	if !ok {
		return quotaParsed{}, false
	}
	specs := []struct {
		key, id, label string
	}{
		{"rolling", "5h", "5 Hour"},
		{"weekly", "7d", "Weekly"},
		{"monthly", "monthly", "Monthly"},
	}
	windows := make([]QuotaWindow, 0, len(specs))
	for _, spec := range specs {
		win, ok := parseOpenCodeGoWindow(usage, spec.key, spec.id, spec.label)
		if !ok {
			return quotaParsed{}, false
		}
		windows = append(windows, win)
	}
	out := quotaFromWindows(windows, nil, "OpenCode Go")
	if binding, ok := selectBindingWindow(windows[:2]); ok {
		out.usedPct = clampPct(binding.UsedPct)
		out.hasUsedPct = true
		out.remaining = fmt.Sprintf("%.1f%%", clampPct(100-out.usedPct))
		out.resetsAt = binding.ResetsAt
	}
	return out, true
}

func parseOpenCodeGoWindow(usage map[string]any, key, id, label string) (QuotaWindow, bool) {
	raw, ok := nestedMap(usage, key)
	if !ok {
		return QuotaWindow{}, false
	}
	pct, hasPct := nestedFloat(raw, "percent")
	winStatus, _ := nestedString(raw, "status")
	resetStr, _ := nestedString(raw, "resetsAt")
	if !hasPct || pct < 0 || pct > 100 || (winStatus != "ok" && winStatus != "rate-limited") {
		return QuotaWindow{}, false
	}
	resetTime, err := time.Parse(time.RFC3339, resetStr)
	if err != nil {
		return QuotaWindow{}, false
	}
	clamped := clampPct(pct)
	return QuotaWindow{
		ID:         id,
		Label:      label,
		UsedPct:    clamped,
		HasUsedPct: true,
		Unit:       "percent",
		ResetsAt:   resetTime.UTC().Format(time.RFC3339),
		Exhausted:  winStatus == "rate-limited" || clamped >= 100,
	}, true
}

func fetchCommandCodeQuota(ctx context.Context, fetcher *QuotaFetcher, adapter quotaAdapter, endpoint string, cred Credential) (quotaParsed, bool) {
	base := normalizeCommandCodeBase(endpoint)
	whoamiResp, err := fetcher.doQuotaRequest(ctx, adapter, base+"/alpha/whoami", cred)
	if err != nil {
		return quotaParsed{}, false
	}
	whoami, ok := decodeUnwrappedSuccessJSON(whoamiResp.status, whoamiResp.body)
	if !ok {
		return quotaParsed{}, false
	}
	userID, _ := nestedString(whoami, "user", "id")
	if userID == "" {
		return quotaParsed{}, false
	}
	orgID, _ := nestedString(whoami, "org", "id")
	creditsURL := base + "/alpha/billing/credits"
	if orgID != "" {
		creditsURL += "?orgId=" + url.QueryEscape(orgID)
	}
	creditsResp, err := fetcher.doQuotaRequest(ctx, adapter, creditsURL, cred)
	if err != nil {
		return quotaParsed{}, false
	}
	creditsBody, ok := decodeUnwrappedSuccessJSON(creditsResp.status, creditsResp.body)
	if !ok {
		return quotaParsed{}, false
	}
	return parseCommandCodeCredits(creditsBody)
}

func normalizeCommandCodeBase(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	for _, suffix := range []string{"/alpha/billing/credits", "/alpha/whoami", "/provider/v1", "/provider"} {
		trimmed = strings.TrimSuffix(trimmed, suffix)
	}
	return cmp.Or(trimmed, "https://api.commandcode.ai")
}

func decodeUnwrappedSuccessJSON(status int, body []byte) (map[string]any, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return nil, false
	}
	if data, hasData := nestedMap(obj, "data"); hasData {
		return data, true
	}
	return obj, true
}

func parseCommandCodeCredits(body map[string]any) (quotaParsed, bool) {
	credits, ok := nestedMap(body, "credits")
	if !ok {
		return quotaParsed{}, false
	}
	monthly, hasM := nestedFloat(credits, "monthlyCredits")
	purchased, hasP := nestedFloat(credits, "purchasedCredits")
	free, hasF := nestedFloat(credits, "freeCredits")
	if !hasM && !hasP && !hasF {
		return quotaParsed{}, false
	}
	total := max(monthly+purchased+free, 0)
	bal := &QuotaBalance{
		Amount:    total,
		Unit:      "credits",
		Formatted: formatCreditsAmount(total),
	}
	plan, _ := nestedString(credits, "planId")
	var windows []QuotaWindow
	if wl, hasWL := nestedMap(body, "windowLimits"); hasWL {
		windows = appendCommandCodeWindow(windows, wl, "fiveHour", "5h", "5 Hour")
		windows = appendCommandCodeWindow(windows, wl, "weekly", "7d", "Weekly")
	}
	return quotaFromWindows(windows, bal, plan), true
}

func appendCommandCodeWindow(windows []QuotaWindow, wl map[string]any, key, id, label string) []QuotaWindow {
	raw, ok := nestedMap(wl, key)
	if !ok {
		return windows
	}
	used, hasUsed := nestedFloat(raw, "used")
	if !hasUsed {
		return windows
	}
	capVal, hasCap := nestedFloat(raw, "cap")
	exceeded, _ := nestedBool(raw, "exceeded")
	var usedPct float64
	hasPct := false
	if hasCap && capVal > 0 {
		usedPct = clampPct((used / capVal) * 100)
		hasPct = true
	}
	return append(windows, QuotaWindow{
		ID:         id,
		Label:      label,
		UsedPct:    usedPct,
		HasUsedPct: hasPct,
		Used:       used,
		Limit:      capVal,
		Remaining:  max(capVal-used, 0),
		Unit:       "credits",
		ResetsAt:   parseFlexTimestamp(raw, "resetAt"),
		Exhausted:  exceeded || (hasPct && usedPct >= 100),
	})
}

func formatCreditsAmount(amount float64) string {
	if math.Trunc(amount) == amount {
		return fmt.Sprintf("%.0f credits", amount)
	}
	return fmt.Sprintf("%.2f credits", amount)
}
