package auth

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

func supportsAnthropicQuota(cred Credential) bool {
	return anthropicOAuthSecret(cred) != ""
}

func supportsXAIQuota(cred Credential) bool {
	return cred.Type == "oauth" && strings.TrimSpace(cred.Access) != ""
}

func parseChatGPTQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	plan, _ := nestedString(obj, "plan_type")
	var windows []QuotaWindow
	if rl, ok := nestedMap(obj, "rate_limit"); ok {
		windows = appendChatGPTWindow(windows, rl, "primary_window", "5h", "5 Hour")
		windows = appendChatGPTWindow(windows, rl, "secondary_window", "7d", "Weekly")
	}
	if spendWin, ok := parseChatGPTSpendControl(obj); ok {
		windows = append(windows, spendWin)
	}
	bal := parseChatGPTCredits(obj)
	if len(windows) == 0 && bal == nil {
		return quotaParsed{}, false
	}
	return quotaFromWindows(windows, bal, plan), true
}

func appendChatGPTWindow(windows []QuotaWindow, rl map[string]any, field, defaultID, defaultLabel string) []QuotaWindow {
	raw, ok := nestedMap(rl, field)
	if !ok {
		return windows
	}
	usedPct, hasPct := nestedFloat(raw, "used_percent")
	if !hasPct {
		return windows
	}
	id, label := chatGPTWindowIDLabel(raw, defaultID, defaultLabel)
	clamped := clampPct(usedPct)
	return append(windows, QuotaWindow{
		ID:         id,
		Label:      label,
		UsedPct:    clamped,
		HasUsedPct: true,
		Unit:       "percent",
		ResetsAt:   formatUnixReset(raw, "reset_at"),
		Exhausted:  clamped >= 100,
	})
}

func chatGPTWindowIDLabel(raw map[string]any, defaultID, defaultLabel string) (string, string) {
	secs, ok := nestedFloat(raw, "limit_window_seconds")
	if !ok || secs <= 0 {
		return defaultID, defaultLabel
	}
	totalSecs := int64(math.Round(secs))
	if totalSecs%86400 == 0 {
		days := totalSecs / 86400
		if days == 7 {
			return "7d", "Weekly"
		}
		return fmt.Sprintf("%dd", days), fmt.Sprintf("%d Day", days)
	}
	if totalSecs%3600 == 0 {
		hours := totalSecs / 3600
		return fmt.Sprintf("%dh", hours), fmt.Sprintf("%d Hour", hours)
	}
	return defaultID, defaultLabel
}

func parseChatGPTSpendControl(obj map[string]any) (QuotaWindow, bool) {
	sc, ok := nestedMap(obj, "spend_control")
	if !ok {
		return QuotaWindow{}, false
	}
	ind, ok := nestedMap(sc, "individual_limit")
	if !ok {
		return QuotaWindow{}, false
	}
	used, hasUsed := nestedFloat(ind, "used")
	limit, hasLimit := nestedFloat(ind, "limit")
	rem, hasRem := nestedFloat(ind, "remaining")
	pct, hasPct := chatGPTSpendPct(ind)
	if !hasUsed && !hasLimit && !hasRem && !hasPct {
		return QuotaWindow{}, false
	}
	reached, _ := nestedBool(sc, "reached")
	clamped := clampPct(pct)
	return QuotaWindow{
		ID:         "spend",
		Label:      "Spend limit",
		UsedPct:    clamped,
		HasUsedPct: hasPct,
		Used:       used,
		Limit:      limit,
		Remaining:  rem,
		Unit:       "credits",
		ResetsAt:   formatUnixReset(ind, "reset_at"),
		Exhausted:  reached || (hasPct && clamped >= 100),
	}, true
}

func chatGPTSpendPct(ind map[string]any) (float64, bool) {
	used, hasUsed := nestedFloat(ind, "used")
	limit, hasLimit := nestedFloat(ind, "limit")
	if hasUsed && hasLimit && limit > 0 {
		return (used / limit) * 100, true
	}
	if pct, ok := nestedFloat(ind, "used_percent"); ok {
		return pct, true
	}
	if rem, hasRem := nestedFloat(ind, "remaining"); hasRem && rem <= 0 {
		return 100, true
	}
	return 0, false
}

func parseChatGPTCredits(obj map[string]any) *QuotaBalance {
	credits, ok := nestedMap(obj, "credits")
	if !ok {
		return nil
	}
	unlimited, _ := nestedBool(credits, "unlimited")
	hasCredits, _ := nestedBool(credits, "has_credits")
	bal, hasBal := nestedFloat(credits, "balance")
	if !unlimited && !hasCredits && !hasBal {
		return nil
	}
	if unlimited {
		return &QuotaBalance{Unit: "credits", Formatted: "unlimited"}
	}
	amt := max(bal, 0)
	return &QuotaBalance{Amount: amt, Unit: "credits", Formatted: fmt.Sprintf("$%.2f", amt)}
}

func parseAnthropicQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	windows := collectAnthropicWindows(obj)
	bal := parseAnthropicExtraUsage(obj)
	if len(windows) == 0 && bal == nil {
		return quotaParsed{}, false
	}
	return quotaFromWindows(windows, bal, ""), true
}

type anthropicBucketSpec struct {
	field string
	id    string
	label string
}

var anthropicBucketSpecs = []anthropicBucketSpec{
	{field: "five_hour", id: "5h", label: "5 Hour"},
	{field: "seven_day", id: "7d", label: "Weekly"},
	{field: "seven_day_opus", id: "7d:opus", label: "Opus (Weekly)"},
	{field: "seven_day_sonnet", id: "7d:sonnet", label: "Sonnet (Weekly)"},
}

func collectAnthropicWindows(obj map[string]any) []QuotaWindow {
	seen := map[string]bool{}
	var windows []QuotaWindow
	for _, spec := range anthropicBucketSpecs {
		windows = appendAnthropicBucket(windows, seen, obj, spec)
	}
	limits, _ := nestedSlice(obj, "limits")
	for _, entry := range limits {
		win, ok := parseAnthropicLimitEntry(entry)
		if !ok || seen[win.ID] {
			continue
		}
		seen[win.ID] = true
		windows = append(windows, win)
	}
	return windows
}

func appendAnthropicBucket(windows []QuotaWindow, seen map[string]bool, obj map[string]any, spec anthropicBucketSpec) []QuotaWindow {
	bucket, ok := nestedMap(obj, spec.field)
	if !ok {
		return windows
	}
	util, ok := nestedFloat(bucket, "utilization")
	if !ok {
		return windows
	}
	reset, _ := nestedString(bucket, "resets_at")
	clamped := clampPct(util)
	seen[spec.id] = true
	return append(windows, QuotaWindow{
		ID:         spec.id,
		Label:      spec.label,
		UsedPct:    clamped,
		HasUsedPct: true,
		Unit:       "percent",
		ResetsAt:   reset,
		Exhausted:  clamped >= 100,
	})
}

func parseAnthropicLimitEntry(raw any) (QuotaWindow, bool) {
	entry, ok := raw.(map[string]any)
	if !ok {
		return QuotaWindow{}, false
	}
	kind, ok := nestedString(entry, "kind")
	if !ok || kind == "" {
		return QuotaWindow{}, false
	}
	pct, ok := nestedFloat(entry, "percent")
	if !ok {
		return QuotaWindow{}, false
	}
	reset, _ := nestedString(entry, "resets_at")
	display, _ := nestedString(entry, "scope", "model", "display_name")
	id, label := anthropicLimitIDLabel(kind, display)
	clamped := clampPct(pct)
	return QuotaWindow{
		ID:         id,
		Label:      label,
		UsedPct:    clamped,
		HasUsedPct: true,
		Unit:       "percent",
		ResetsAt:   reset,
		Exhausted:  clamped >= 100,
	}, true
}

func anthropicLimitIDLabel(kind, display string) (string, string) {
	switch kind {
	case "session":
		return "5h", "5 Hour"
	case "weekly_all":
		return "7d", "Weekly"
	case "weekly_scoped":
		slug := quotaSlug(display)
		if slug == "" {
			return "7d:scoped", "Scoped (Weekly)"
		}
		return "7d:" + slug, display + " (Weekly)"
	default:
		if display != "" {
			return kind + ":" + quotaSlug(display), display
		}
		return kind, kind
	}
}

func parseAnthropicExtraUsage(obj map[string]any) *QuotaBalance {
	if extra, ok := nestedMap(obj, "extra_usage"); ok {
		enabled, _ := nestedBool(extra, "is_enabled")
		if enabled {
			used, hasUsed := nestedFloat(extra, "used_credits")
			limit, hasLimit := nestedFloat(extra, "monthly_limit")
			dec, hasDec := nestedFloat(extra, "decimal_places")
			if !hasDec {
				dec = 2
			}
			scale := math.Pow10(int(dec))
			currency, _ := nestedString(extra, "currency")
			currency = cmp.Or(currency, "USD")
			if hasUsed || hasLimit {
				usedAmt := used / scale
				limitAmt := limit / scale
				remAmt := max(limitAmt-usedAmt, 0)
				return &QuotaBalance{
					Amount:    remAmt,
					Used:      usedAmt,
					Limit:     limitAmt,
					HasLimit:  hasLimit && limitAmt > 0,
					Currency:  currency,
					Formatted: fmt.Sprintf("$%.2f", remAmt),
				}
			}
		}
	}
	return nil
}

func fetchXAIQuota(ctx context.Context, fetcher *QuotaFetcher, adapter quotaAdapter, endpoint string, cred Credential) (quotaParsed, bool) {
	if !supportsXAIQuota(cred) {
		return quotaParsed{}, false
	}
	resp, err := fetcher.doQuotaRequest(ctx, adapter, endpoint, cred)
	if err != nil {
		return quotaParsed{}, false
	}
	weekly, unified := parseXAICreditsResponse(resp, fetcher.now())
	var monthly xaiMonthlyParsed
	var monthlyRaw map[string]any
	if !weekly.ok || unified {
		monthly, monthlyRaw = fetchXAIMonthlyFallback(ctx, fetcher, adapter, endpoint, cred)
	}
	return assembleXAIQuota(weekly, monthly, unified, monthlyRaw)
}

func parseXAICreditsResponse(resp quotaHTTPResponse, now time.Time) (xaiWeeklyParsed, bool) {
	creditsObj, ok := decodeSuccessJSON(resp.status, resp.body)
	if !ok {
		return xaiWeeklyParsed{}, false
	}
	cfg, hasCfg := nestedMap(creditsObj, "config")
	if !hasCfg {
		return xaiWeeklyParsed{}, false
	}
	unified, _ := nestedBool(cfg, "isUnifiedBillingUser")
	return parseXAIWeeklyConfig(cfg, now), unified
}

func fetchXAIMonthlyFallback(ctx context.Context, fetcher *QuotaFetcher, adapter quotaAdapter, endpoint string, cred Credential) (xaiMonthlyParsed, map[string]any) {
	fallbackURL := deriveXAIUnifiedURL(endpoint)
	if fallbackURL == "" || fallbackURL == endpoint {
		return xaiMonthlyParsed{}, nil
	}
	mResp, err := fetcher.doQuotaRequest(ctx, adapter, fallbackURL, cred)
	if err != nil {
		return xaiMonthlyParsed{}, nil
	}
	mObj, ok := decodeSuccessJSON(mResp.status, mResp.body)
	if !ok {
		return xaiMonthlyParsed{}, nil
	}
	cfg, _ := nestedMap(mObj, "config")
	return parseXAIMonthlyConfig(cfg), cfg
}

type xaiWeeklyParsed struct {
	ok       bool
	inferred bool
	windows  []QuotaWindow
}

type xaiMonthlyParsed struct {
	ok      bool
	windows []QuotaWindow
}

func deriveXAIUnifiedURL(endpoint string) string {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	query := parsed.Query()
	if !query.Has("format") {
		return ""
	}
	query.Del("format")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func parseXAIWeeklyConfig(cfg map[string]any, now time.Time) xaiWeeklyParsed {
	endTime, ok := parseXAIWeeklyPeriod(cfg)
	if !ok {
		return xaiWeeklyParsed{}
	}
	pct, inferred, ok := resolveXAIWeeklyPct(cfg, endTime, now)
	if !ok {
		return xaiWeeklyParsed{}
	}
	clamped := clampPct(pct)
	endRFC := endTime.UTC().Format(time.RFC3339)
	windows := []QuotaWindow{{
		ID:         "7d",
		Label:      "Weekly",
		UsedPct:    clamped,
		HasUsedPct: true,
		Unit:       "percent",
		ResetsAt:   endRFC,
		Exhausted:  clamped >= 100,
	}}
	windows = appendXAIProductWindows(windows, cfg, endRFC)
	windows = appendXAIOnDemandWindow(windows, cfg)
	return xaiWeeklyParsed{ok: true, inferred: inferred, windows: windows}
}

func parseXAIWeeklyPeriod(cfg map[string]any) (time.Time, bool) {
	period, ok := nestedMap(cfg, "currentPeriod")
	if !ok {
		return time.Time{}, false
	}
	startStr, _ := nestedString(period, "start")
	endStr, _ := nestedString(period, "end")
	periodType, _ := nestedString(period, "type")
	startTime, errS := time.Parse(time.RFC3339, startStr)
	endTime, errE := time.Parse(time.RFC3339, endStr)
	if errS != nil || errE != nil || !endTime.After(startTime) {
		return time.Time{}, false
	}
	if !strings.Contains(strings.ToUpper(periodType), "WEEK") {
		return time.Time{}, false
	}
	return endTime, true
}

func resolveXAIWeeklyPct(cfg map[string]any, endTime, now time.Time) (float64, bool, bool) {
	pct, hasPct := nestedFloat(cfg, "creditUsagePercent")
	if !hasPct {
		if !endTime.After(now) {
			return 0, false, false
		}
		return 0, true, true
	}
	if pct < 0 || pct > 100 {
		return 0, false, false
	}
	return pct, false, true
}

func appendXAIProductWindows(windows []QuotaWindow, cfg map[string]any, resetsAt string) []QuotaWindow {
	products, ok := nestedSlice(cfg, "productUsage")
	if !ok {
		return windows
	}
	for _, entry := range products {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		name, _ := nestedString(item, "product")
		slug := quotaSlug(name)
		if slug == "" {
			continue
		}
		pct, hasPct := nestedFloat(item, "usagePercent")
		if !hasPct {
			pct = 0
		}
		if pct < 0 || pct > 100 {
			continue
		}
		clamped := clampPct(pct)
		windows = append(windows, QuotaWindow{
			ID:         "7d:" + slug,
			Label:      name + " (Weekly)",
			UsedPct:    clamped,
			HasUsedPct: true,
			Unit:       "percent",
			ResetsAt:   resetsAt,
			Exhausted:  clamped >= 100,
		})
	}
	return windows
}

func parseXAIMonthlyConfig(cfg map[string]any) xaiMonthlyParsed {
	if cfg == nil {
		return xaiMonthlyParsed{}
	}
	startStr, _ := nestedString(cfg, "billingPeriodStart")
	endStr, _ := nestedString(cfg, "billingPeriodEnd")
	startTime, errS := time.Parse(time.RFC3339, startStr)
	endTime, errE := time.Parse(time.RFC3339, endStr)
	if errS != nil || errE != nil || !endTime.After(startTime) {
		return xaiMonthlyParsed{}
	}
	limit, hasLimit := nestedFloat(cfg, "monthlyLimit", "val")
	used, hasUsed := nestedFloat(cfg, "used", "val")
	if !hasLimit || limit <= 0 || !hasUsed || used < 0 {
		return xaiMonthlyParsed{}
	}
	pct := clampPct((used / limit) * 100)
	windows := []QuotaWindow{{
		ID:         "1mo",
		Label:      "Monthly",
		UsedPct:    pct,
		HasUsedPct: true,
		Used:       used,
		Limit:      limit,
		Remaining:  max(limit-used, 0),
		Unit:       "credits",
		ResetsAt:   endTime.UTC().Format(time.RFC3339),
		Exhausted:  used >= limit,
	}}
	windows = appendXAIOnDemandWindow(windows, cfg)
	return xaiMonthlyParsed{ok: true, windows: windows}
}

func appendXAIOnDemandWindow(windows []QuotaWindow, cfg map[string]any) []QuotaWindow {
	capVal, hasCap := nestedFloat(cfg, "onDemandCap", "val")
	usedVal, hasUsed := nestedFloat(cfg, "onDemandUsed", "val")
	if !hasCap || capVal <= 0 || !hasUsed || usedVal < 0 {
		return windows
	}
	pct := clampPct((usedVal / capVal) * 100)
	return append(windows, QuotaWindow{
		ID:         "on-demand",
		Label:      "On-demand",
		UsedPct:    pct,
		HasUsedPct: true,
		Used:       usedVal,
		Limit:      capVal,
		Remaining:  max(capVal-usedVal, 0),
		Unit:       "credits",
		Exhausted:  usedVal >= capVal,
	})
}

func assembleXAIQuota(weekly xaiWeeklyParsed, monthly xaiMonthlyParsed, unified bool, monthlyRaw map[string]any) (quotaParsed, bool) {
	var windows []QuotaWindow
	seen := map[string]bool{}
	if shouldUseXAIWeekly(weekly, monthly.ok, unified, monthlyRaw) {
		windows = appendUniqueWindows(windows, seen, weekly.windows)
	}
	if monthly.ok {
		windows = appendUniqueWindows(windows, seen, monthly.windows)
	}
	if len(windows) == 0 {
		return quotaParsed{}, false
	}
	return quotaFromWindows(windows, nil, ""), true
}

func shouldUseXAIWeekly(weekly xaiWeeklyParsed, hasMonthly, unified bool, monthlyRaw map[string]any) bool {
	if !weekly.ok {
		return false
	}
	if !weekly.inferred || !unified {
		return true
	}
	if hasMonthly || monthlyRaw == nil {
		return false
	}
	lim, ok := nestedFloat(monthlyRaw, "monthlyLimit", "val")
	return ok && lim == 0
}

func appendUniqueWindows(dst []QuotaWindow, seen map[string]bool, src []QuotaWindow) []QuotaWindow {
	for _, w := range src {
		if seen[w.ID] {
			continue
		}
		seen[w.ID] = true
		dst = append(dst, w)
	}
	return dst
}

func parseMuseQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	active, hasActive := nestedBool(obj, "is_subs_active")
	if hasActive && !active {
		return quotaParsed{}, false
	}
	plan, _ := nestedString(obj, "subs_tier_name")
	if plan == "" {
		plan, _ = nestedString(obj, "subs_tier_id")
	}
	if usage, hasUsage := nestedMap(obj, "subs_usage"); hasUsage {
		windows := parseMuseSubsUsage(usage)
		if len(windows) > 0 {
			return quotaFromWindows(windows, nil, plan), true
		}
	}
	if isMuseIdleActive(obj, active, hasActive) {
		idle := []QuotaWindow{{
			ID:         "5h",
			Label:      "5 Hour",
			UsedPct:    0,
			HasUsedPct: true,
			Unit:       "percent",
		}}
		return quotaFromWindows(idle, nil, plan), true
	}
	return quotaParsed{}, false
}

func isMuseIdleActive(obj map[string]any, active, hasActive bool) bool {
	if !hasActive || !active {
		return false
	}
	if reqPay, _ := nestedBool(obj, "require_payment"); reqPay {
		return false
	}
	if payURL, _ := nestedString(obj, "require_payment_action_url"); payURL != "" {
		return false
	}
	if actURL, _ := nestedString(obj, "action_url"); actURL != "" {
		return false
	}
	return true
}

func parseMuseSubsUsage(usage map[string]any) []QuotaWindow {
	var windows []QuotaWindow
	if win, ok := nestedMap(usage, "window"); ok {
		if pct, hasPct := nestedFloat(win, "used_percent"); hasPct && pct >= 0 {
			id, label := museRollingWindowLabel(win)
			clamped := clampPct(pct)
			windows = append(windows, QuotaWindow{
				ID:         id,
				Label:      label,
				UsedPct:    clamped,
				HasUsedPct: true,
				Unit:       "percent",
				ResetsAt:   parseFlexTimestamp(win, "resets_at"),
				Exhausted:  clamped >= 100,
			})
		}
	}
	if weekly, ok := nestedMap(usage, "weekly"); ok {
		if pct, hasPct := nestedFloat(weekly, "used_percent"); hasPct && pct >= 0 {
			clamped := clampPct(pct)
			windows = append(windows, QuotaWindow{
				ID:         "7d",
				Label:      "Weekly",
				UsedPct:    clamped,
				HasUsedPct: true,
				Unit:       "percent",
				ResetsAt:   parseFlexTimestamp(weekly, "resets_at"),
				Exhausted:  clamped >= 100,
			})
		}
	}
	return windows
}

func museRollingWindowLabel(win map[string]any) (string, string) {
	mins, ok := nestedFloat(win, "window_duration_mins")
	if !ok || mins <= 0 {
		return "rolling", "Rolling Window"
	}
	rounded := int(math.Round(mins))
	if rounded%60 == 0 {
		hours := rounded / 60
		return fmt.Sprintf("%dh", hours), fmt.Sprintf("%d Hour", hours)
	}
	return fmt.Sprintf("%dm", rounded), fmt.Sprintf("%d Minute", rounded)
}

func parseZAIQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	if success, hasSuccess := nestedBool(obj, "success"); hasSuccess && !success {
		return quotaParsed{}, false
	}
	limits, ok := nestedSlice(obj, "data", "limits")
	if !ok || len(limits) == 0 {
		return quotaParsed{}, false
	}
	plan, _ := nestedString(obj, "data", "level")
	windows := collectZAIWindows(limits)
	if len(windows) == 0 {
		return quotaParsed{}, false
	}
	return quotaFromWindows(windows, nil, plan), true
}

type zaiScoredWindow struct {
	window     QuotaWindow
	durationMs int64
}

func collectZAIWindows(limits []any) []QuotaWindow {
	byID := map[string]zaiScoredWindow{}
	for _, raw := range limits {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		scored, ok := parseZAILimitItem(item)
		if !ok {
			continue
		}
		prev, exists := byID[scored.window.ID]
		if !exists || scored.window.UsedPct > prev.window.UsedPct {
			byID[scored.window.ID] = scored
		}
	}
	ordered := make([]zaiScoredWindow, 0, len(byID))
	for _, entry := range byID {
		ordered = append(ordered, entry)
	}
	slices.SortFunc(ordered, func(a, b zaiScoredWindow) int {
		if c := cmp.Compare(a.durationMs, b.durationMs); c != 0 {
			return c
		}
		return cmp.Compare(a.window.ID, b.window.ID)
	})
	out := make([]QuotaWindow, len(ordered))
	for i, entry := range ordered {
		out[i] = entry.window
	}
	return out
}

func parseZAILimitItem(item map[string]any) (zaiScoredWindow, bool) {
	limitType, _ := nestedString(item, "type")
	if limitType != "" && limitType != "TOKENS_LIMIT" && limitType != "TIME_LIMIT" && limitType != "CREDIT_LIMIT" {
		return zaiScoredWindow{}, false
	}
	if isZAIFeatureZreadLimit(item) {
		return zaiScoredWindow{}, false
	}
	pct, ok := zaiUsedPct(item)
	if !ok {
		return zaiScoredWindow{}, false
	}
	id, label, durMs := zaiWindowDescriptor(item)
	clamped := clampPct(pct)
	used, _ := nestedFloat(item, "currentValue")
	limit, _ := nestedFloat(item, "usage")
	rem, _ := nestedFloat(item, "remaining")
	return zaiScoredWindow{
		window: QuotaWindow{
			ID:         id,
			Label:      label,
			UsedPct:    clamped,
			HasUsedPct: true,
			Used:       used,
			Limit:      limit,
			Remaining:  rem,
			Unit:       zaiLimitUnit(limitType),
			ResetsAt:   formatUnixMillisReset(item, "nextResetTime"),
			Exhausted:  clamped >= 100,
		},
		durationMs: durMs,
	}, true
}

func isZAIFeatureZreadLimit(item map[string]any) bool {
	details, ok := nestedSlice(item, "usageDetails")
	if !ok {
		return false
	}
	for _, raw := range details {
		detail, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if code, _ := nestedString(detail, "modelCode"); strings.EqualFold(code, "zread") {
			return true
		}
	}
	return false
}

func zaiUsedPct(item map[string]any) (float64, bool) {
	cur, hasCur := nestedFloat(item, "currentValue")
	lim, hasLim := nestedFloat(item, "usage")
	if hasCur && hasLim && lim > 0 {
		return (cur / lim) * 100, true
	}
	return nestedFloat(item, "percentage")
}

func zaiWindowDescriptor(item map[string]any) (string, string, int64) {
	unit, hasUnit := nestedFloat(item, "unit")
	num, hasNum := nestedFloat(item, "number")
	count := int64(1)
	if hasNum && num > 0 {
		count = int64(math.Round(num))
	}
	if !hasUnit {
		return "quota", "Quota", math.MaxInt64
	}
	switch int(unit) {
	case 3:
		return fmt.Sprintf("%dh", count), fmt.Sprintf("%d Hour", count), count * int64(time.Hour/time.Millisecond)
	case 4:
		return fmt.Sprintf("%dd", count), fmt.Sprintf("%d Day", count), count * int64(24*time.Hour/time.Millisecond)
	case 5:
		return fmt.Sprintf("%dmo", count), "Monthly", count * int64(30*24*time.Hour/time.Millisecond)
	case 6:
		return "7d", "Weekly", int64(7 * 24 * time.Hour / time.Millisecond)
	default:
		return "quota", "Quota", math.MaxInt64
	}
}

func zaiLimitUnit(limitType string) string {
	switch limitType {
	case "TOKENS_LIMIT":
		return "tokens"
	case "TIME_LIMIT":
		return "requests"
	case "CREDIT_LIMIT":
		return "credits"
	default:
		return "percent"
	}
}

func parseMoonshotQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	bal, ok := nestedFloat(obj, "data", "available_balance")
	if !ok {
		return quotaParsed{}, false
	}
	amt := max(bal, 0)
	return quotaFromBalance(QuotaBalance{
		Amount:    amt,
		Currency:  "USD",
		Formatted: fmt.Sprintf("$%.2f", amt),
	}), true
}

func quotaSlug(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}
