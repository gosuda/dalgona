package auth

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

func parseMiniMaxQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	statusCode, hasCode := nestedFloat(obj, "base_resp", "status_code")
	if !hasCode || statusCode != 0 {
		return quotaParsed{}, false
	}
	items, ok := nestedSlice(obj, "model_remains")
	if !ok || len(items) == 0 {
		return quotaParsed{}, false
	}
	windows := collectMiniMaxWindows(items)
	if len(windows) == 0 {
		return quotaParsed{}, false
	}
	return quotaFromWindows(windows, nil, ""), true
}

func collectMiniMaxWindows(items []any) []QuotaWindow {
	var general, others []QuotaWindow
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok || isMiniMaxUnavailableBucket(item) {
			continue
		}
		name, _ := nestedString(item, "model_name")
		built := buildMiniMaxBucketWindows(item, name)
		if strings.EqualFold(name, "general") {
			general = append(general, built...)
		} else {
			others = append(others, built...)
		}
	}
	return append(general, others...)
}

func isMiniMaxUnavailableBucket(item map[string]any) bool {
	intTotal, okIT := nestedFloat(item, "current_interval_total_count")
	wkTotal, okWT := nestedFloat(item, "current_weekly_total_count")
	intStatus, okIS := nestedFloat(item, "current_interval_status")
	wkStatus, okWS := nestedFloat(item, "current_weekly_status")
	return okIT && okWT && okIS && okWS && intTotal == 0 && wkTotal == 0 && intStatus == 3 && wkStatus == 3
}

func buildMiniMaxBucketWindows(item map[string]any, name string) []QuotaWindow {
	var out []QuotaWindow
	if pct, ok := miniMaxWindowUsedPct(item, "current_interval_status", "current_interval_remaining_percent", "current_interval_usage_count", "current_interval_total_count"); ok {
		id, label := miniMaxIntervalIDLabel(item)
		out = append(out, QuotaWindow{
			ID:         miniMaxWindowID(name, id),
			Label:      label,
			UsedPct:    clampPct(pct),
			HasUsedPct: true,
			Unit:       "percent",
			ResetsAt:   parseFlexTimestamp(item, "end_time"),
			Exhausted:  clampPct(pct) >= 100,
		})
	}
	if pct, ok := miniMaxWindowUsedPct(item, "current_weekly_status", "current_weekly_remaining_percent", "current_weekly_usage_count", "current_weekly_total_count"); ok {
		out = append(out, QuotaWindow{
			ID:         miniMaxWindowID(name, "7d"),
			Label:      "Weekly",
			UsedPct:    clampPct(pct),
			HasUsedPct: true,
			Unit:       "percent",
			ResetsAt:   parseFlexTimestamp(item, "weekly_end_time"),
			Exhausted:  clampPct(pct) >= 100,
		})
	}
	return out
}

func miniMaxWindowUsedPct(item map[string]any, statusKey, remPctKey, usageKey, totalKey string) (float64, bool) {
	if st, ok := nestedFloat(item, statusKey); ok && st == 2 {
		return 100, true
	}
	if remPct, ok := nestedFloat(item, remPctKey); ok {
		return 100 - remPct, true
	}
	rem, okR := nestedFloat(item, usageKey)
	total, okT := nestedFloat(item, totalKey)
	if okR && okT && total > 0 {
		return (max(total-rem, 0) / total) * 100, true
	}
	return 0, false
}

func miniMaxIntervalIDLabel(item map[string]any) (string, string) {
	start, okS := nestedFloat(item, "start_time")
	end, okE := nestedFloat(item, "end_time")
	if !okS || !okE || end <= start {
		return "5h", "Interval"
	}
	diffMs := end - start
	if diffMs < 1e6 {
		diffMs *= 1000
	}
	hourMs := float64(time.Hour / time.Millisecond)
	if math.Mod(diffMs, hourMs) == 0 {
		hours := int64(diffMs / hourMs)
		return fmt.Sprintf("%dh", hours), fmt.Sprintf("%d Hour", hours)
	}
	mins := int64(math.Round(diffMs / 60000))
	if mins > 0 {
		return fmt.Sprintf("%dm", mins), fmt.Sprintf("%d Minute", mins)
	}
	return "interval", "Interval"
}

func miniMaxWindowID(modelName, windowID string) string {
	if modelName == "" || strings.EqualFold(modelName, "general") {
		return windowID
	}
	return quotaSlug(modelName) + ":" + windowID
}

func parseKimiQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	windows := appendKimiLimits(nil, obj)
	if usage, hasUsage := nestedMap(obj, "usage"); hasUsage {
		if win, ok := parseKimiRow(usage, "7d", "Weekly"); ok {
			windows = append(windows, win)
		}
	}
	if total, hasTotal := nestedMap(obj, "totalQuota"); hasTotal {
		id, label := kimiWindowIDLabel(total)
		if win, ok := parseKimiRow(total, id, label); ok {
			windows = append(windows, win)
		}
	}
	windows = appendKimiUsages(windows, obj)
	if len(windows) == 0 {
		return quotaParsed{}, false
	}
	return quotaFromWindows(windows, nil, ""), true
}

func appendKimiLimits(windows []QuotaWindow, obj map[string]any) []QuotaWindow {
	limits, ok := nestedSlice(obj, "limits")
	if !ok {
		return windows
	}
	for _, entry := range limits {
		if win, ok := parseKimiLimitEntry(entry); ok {
			windows = append(windows, win)
		}
	}
	return windows
}

func parseKimiLimitEntry(raw any) (QuotaWindow, bool) {
	item, ok := raw.(map[string]any)
	if !ok {
		return QuotaWindow{}, false
	}
	detail, ok := nestedMap(item, "detail")
	if !ok {
		detail = item
	}
	id, label := kimiWindowIDLabel(item)
	win, ok := parseKimiRow(detail, id, label)
	if !ok {
		return QuotaWindow{}, false
	}
	if win.ResetsAt == "" {
		if winObj, hasWin := nestedMap(item, "window"); hasWin {
			win.ResetsAt = kimiResetTime(winObj)
		}
	}
	return win, true
}

func parseKimiRow(row map[string]any, id, label string) (QuotaWindow, bool) {
	limit, hasLimit := nestedFloat(row, "limit")
	used, hasUsed := nestedFloat(row, "used")
	rem, hasRem := nestedFloat(row, "remaining")
	if !hasUsed && hasRem && hasLimit {
		used = limit - rem
		hasUsed = true
	}
	if !hasLimit || limit <= 0 || !hasUsed {
		return QuotaWindow{}, false
	}
	clamped := clampPct((used / limit) * 100)
	return QuotaWindow{
		ID:         id,
		Label:      label,
		UsedPct:    clamped,
		HasUsedPct: true,
		Used:       used,
		Limit:      limit,
		Remaining:  max(limit-used, 0),
		Unit:       "credits",
		ResetsAt:   kimiResetTime(row),
		Exhausted:  clamped >= 100,
	}, true
}

func kimiWindowIDLabel(container map[string]any) (string, string) {
	win, ok := nestedMap(container, "window")
	if !ok {
		return "default", "Quota"
	}
	dur, hasDur := nestedFloat(win, "duration")
	unit, _ := nestedString(win, "timeUnit")
	if !hasDur || dur <= 0 {
		return "default", "Quota"
	}
	return kimiDurationLabel(int64(math.Round(dur)), strings.ToUpper(unit))
}

func kimiDurationLabel(n int64, upper string) (string, string) {
	switch {
	case strings.Contains(upper, "MINUTE"):
		if n%60 == 0 {
			return fmt.Sprintf("%dh", n/60), fmt.Sprintf("%d Hour", n/60)
		}
		return fmt.Sprintf("%dm", n), fmt.Sprintf("%d Minute", n)
	case strings.Contains(upper, "HOUR"):
		return fmt.Sprintf("%dh", n), fmt.Sprintf("%d Hour", n)
	case strings.Contains(upper, "DAY"):
		if n == 7 {
			return "7d", "Weekly"
		}
		return fmt.Sprintf("%dd", n), fmt.Sprintf("%d Day", n)
	case strings.Contains(upper, "WEEK"):
		return fmt.Sprintf("%dd", n*7), "Weekly"
	default:
		return "default", "Quota"
	}
}

func kimiResetTime(data map[string]any) string {
	for _, key := range []string{"reset_at", "resetAt", "reset_time", "resetTime"} {
		if ts := parseFlexTimestamp(data, key); ts != "" {
			return ts
		}
	}
	return ""
}

func appendKimiUsages(windows []QuotaWindow, obj map[string]any) []QuotaWindow {
	usages, ok := nestedMap(obj, "usages")
	if !ok {
		return windows
	}
	for _, key := range slices.Sorted(func(yield func(string) bool) {
		for k := range usages {
			if !yield(k) {
				return
			}
		}
	}) {
		if key == "limit_5h" {
			continue
		}
		item, ok := usages[key].(map[string]any)
		if !ok {
			continue
		}
		ratio, hasRatio := nestedFloat(item, "used_ratio")
		if !hasRatio {
			continue
		}
		clamped := clampPct(ratio * 100)
		windows = append(windows, QuotaWindow{
			ID:         key,
			Label:      kimiAggregateLabel(key),
			UsedPct:    clamped,
			HasUsedPct: true,
			Unit:       "percent",
			ResetsAt:   kimiResetTime(item),
			Exhausted:  clamped >= 100,
		})
	}
	return windows
}

func kimiAggregateLabel(key string) string {
	switch key {
	case "limit_month_total":
		return "Monthly total"
	case "limit_month_code":
		return "Monthly code"
	default:
		return key
	}
}
