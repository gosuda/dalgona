package auth

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	devinQuotaClientName    = "devin-cli"
	devinQuotaClientType    = "chisel"
	devinQuotaClientVersion = "3000.12.57"
	devinSessionTokenPrefix = "devin-session-token$"
	devinLegacyKeyPrefix    = "sk-ws-"
	devinBillingQuota       = 2
	devinMicrosPerUSD       = 1_000_000.0
)

func encodeDevinQuotaRequest(cred Credential) ([]byte, error) {
	token := encodeDevinQuotaToken(quotaSecretOf(cred))
	if token == "" {
		return nil, errors.New("missing devin credential")
	}
	var meta []byte
	meta = appendQuotaProtoString(meta, 1, devinQuotaClientName)
	meta = appendQuotaProtoString(meta, 2, devinQuotaClientVersion)
	meta = appendQuotaProtoString(meta, 3, token)
	meta = appendQuotaProtoString(meta, 4, "en")
	meta = appendQuotaProtoString(meta, 5, devinQuotaOS(runtime.GOOS))
	meta = appendQuotaProtoString(meta, 7, devinQuotaClientVersion)
	meta = appendQuotaProtoString(meta, 12, devinQuotaClientType)
	meta = appendQuotaProtoString(meta, 28, devinQuotaClientType)
	var out []byte
	out = protowire.AppendTag(out, 1, protowire.BytesType)
	return protowire.AppendBytes(out, meta), nil
}

func encodeDevinQuotaToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, devinSessionTokenPrefix) || strings.HasPrefix(trimmed, devinLegacyKeyPrefix) {
		return trimmed
	}
	if isBareDevinJWT(trimmed) {
		return devinSessionTokenPrefix + trimmed
	}
	return trimmed
}

func isBareDevinJWT(token string) bool {
	first := strings.IndexByte(token, '.')
	if first <= 0 {
		return false
	}
	rest := token[first+1:]
	second := strings.IndexByte(rest, '.')
	if second <= 0 || second == len(rest)-1 {
		return false
	}
	return strings.IndexByte(rest[second+1:], '.') < 0
}

func appendQuotaProtoString(dst []byte, num protowire.Number, value string) []byte {
	dst = protowire.AppendTag(dst, num, protowire.BytesType)
	return protowire.AppendString(dst, value)
}

func devinQuotaOS(goos string) string {
	switch goos {
	case "darwin", "windows":
		return goos
	default:
		return "linux"
	}
}

type devinPlanInfoProto struct {
	planName             string
	monthlyPromptCredits int64
	monthlyFlowCredits   int64
	monthlyFlexPurchase  int64
	billingStrategy      int64
	hideDailyQuota       bool
	hideWeeklyQuota      bool
	hasPlanName          bool
}

type devinPlanStatusProto struct {
	nestedPlan           devinPlanInfoProto
	planEnd              string
	availablePrompt      int64
	availableFlow        int64
	availableFlex        int64
	usedPrompt           int64
	usedFlow             int64
	usedFlex             int64
	dailyRemainingPct    int64
	weeklyRemainingPct   int64
	overageBalanceMicros int64
	dailyResetUnix       int64
	weeklyResetUnix      int64
	present              bool
}

func parseDevinQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	if !isHTTPSuccess(status) || len(body) == 0 {
		return quotaParsed{}, false
	}
	if parsed, ok := parseDevinJSONQuota(body); ok {
		return parsed, true
	}
	plan, ps, ok := decodeDevinStatusProto(body)
	if !ok {
		return quotaParsed{}, false
	}
	return buildDevinQuotaParsed(plan, ps)
}

func parseDevinJSONQuota(body []byte) (quotaParsed, bool) {
	obj, ok := decodeJSONObject(body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "used")
	limit, okL := nestedFloat(obj, "limit")
	if !okU || !okL || limit <= 0 {
		return quotaParsed{}, false
	}
	reset, _ := nestedString(obj, "resets_at")
	return quotaFromRatio(used, limit, reset), true
}

func decodeDevinStatusProto(raw []byte) (devinPlanInfoProto, devinPlanStatusProto, bool) {
	var topPlan devinPlanInfoProto
	var hasTopPlan bool
	var status devinPlanStatusProto
	err := walkQuotaProto(raw, func(num protowire.Number, typ protowire.Type, val []byte, _ uint64) {
		if typ != protowire.BytesType {
			return
		}
		switch int(num) {
		case 1:
			if psRaw, ok := protoBytesField(val, 13); ok {
				status = decodeDevinPlanStatus(psRaw)
			}
		case 2:
			topPlan = decodeDevinPlanInfo(val)
			hasTopPlan = true
		}
	})
	if err != nil {
		return devinPlanInfoProto{}, devinPlanStatusProto{}, false
	}
	plan := status.nestedPlan
	if hasTopPlan {
		plan = topPlan
	}
	if !status.present && !plan.hasPlanName {
		return devinPlanInfoProto{}, devinPlanStatusProto{}, false
	}
	return plan, status, true
}

func decodeDevinPlanInfo(raw []byte) devinPlanInfoProto {
	var info devinPlanInfoProto
	_ = walkQuotaProto(raw, func(num protowire.Number, typ protowire.Type, bytesVal []byte, varintVal uint64) {
		assignDevinPlanInfoField(&info, num, typ, bytesVal, varintVal)
	})
	return info
}

func assignDevinPlanInfoField(info *devinPlanInfoProto, num protowire.Number, typ protowire.Type, bytesVal []byte, varintVal uint64) {
	if typ == protowire.BytesType && num == 2 {
		if name := strings.TrimSpace(string(bytesVal)); name != "" {
			info.planName = name
			info.hasPlanName = true
		}
		return
	}
	if typ == protowire.VarintType {
		assignDevinPlanInfoVarint(info, int(num), varintVal)
	}
}

func assignDevinPlanInfoVarint(info *devinPlanInfoProto, field int, varintVal uint64) {
	v := protoVarintInt64(varintVal)
	switch field {
	case 12:
		info.monthlyPromptCredits = v
	case 13:
		info.monthlyFlowCredits = v
	case 14:
		info.monthlyFlexPurchase = v
	case 35:
		info.billingStrategy = v
	case 36:
		info.hideDailyQuota = varintVal != 0
	case 37:
		info.hideWeeklyQuota = varintVal != 0
	}
}

func decodeDevinPlanStatus(raw []byte) devinPlanStatusProto {
	ps := devinPlanStatusProto{present: true}
	_ = walkQuotaProto(raw, func(num protowire.Number, typ protowire.Type, bytesVal []byte, varintVal uint64) {
		if typ == protowire.BytesType {
			assignDevinStatusBytes(&ps, int(num), bytesVal)
			return
		}
		if typ == protowire.VarintType {
			assignDevinStatusVarint(&ps, int(num), protoVarintInt64(varintVal))
		}
	})
	return ps
}

func assignDevinStatusBytes(ps *devinPlanStatusProto, field int, val []byte) {
	switch field {
	case 1:
		ps.nestedPlan = decodeDevinPlanInfo(val)
	case 3:
		ps.planEnd = decodeProtoTimestamp(val)
	}
}

func assignDevinStatusVarint(ps *devinPlanStatusProto, field int, v int64) {
	if assignDevinStatusCreditVarint(ps, field, v) {
		return
	}
	switch field {
	case 14:
		ps.dailyRemainingPct = v
	case 15:
		ps.weeklyRemainingPct = v
	case 16:
		ps.overageBalanceMicros = v
	case 17:
		ps.dailyResetUnix = v
	case 18:
		ps.weeklyResetUnix = v
	}
}

func assignDevinStatusCreditVarint(ps *devinPlanStatusProto, field int, v int64) bool {
	switch field {
	case 4:
		ps.availableFlex = v
	case 5:
		ps.usedFlow = v
	case 6:
		ps.usedPrompt = v
	case 7:
		ps.usedFlex = v
	case 8:
		ps.availablePrompt = v
	case 9:
		ps.availableFlow = v
	default:
		return false
	}
	return true
}

func protoVarintInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

func decodeProtoTimestamp(raw []byte) string {
	var secs int64
	_ = walkQuotaProto(raw, func(num protowire.Number, typ protowire.Type, _ []byte, varintVal uint64) {
		if num == 1 && typ == protowire.VarintType {
			secs = protoVarintInt64(varintVal)
		}
	})
	if secs <= 0 {
		return ""
	}
	return time.Unix(secs, 0).UTC().Format(time.RFC3339)
}

func buildDevinQuotaParsed(plan devinPlanInfoProto, ps devinPlanStatusProto) (quotaParsed, bool) {
	var windows []QuotaWindow
	var quotaWins []QuotaWindow
	if ps.present {
		quotaWins = devinQuotaWindows(plan, ps)
		windows = append(windows, quotaWins...)
		windows = append(windows, devinCreditWindows(plan, ps)...)
	}
	var bal *QuotaBalance
	if ps.overageBalanceMicros != 0 {
		usd := float64(ps.overageBalanceMicros) / devinMicrosPerUSD
		bal = &QuotaBalance{
			Amount:    usd,
			Currency:  "USD",
			Formatted: fmt.Sprintf("$%.2f", usd),
		}
	}
	if len(windows) == 0 && bal == nil {
		if plan.hasPlanName {
			return quotaParsed{kind: QuotaKindLocalOnly, plan: plan.planName, remaining: plan.planName}, true
		}
		return quotaParsed{}, false
	}
	out := quotaFromWindows(windows, bal, plan.planName)
	if len(quotaWins) > 0 {
		if binding, ok := selectBindingWindow(quotaWins); ok {
			out.usedPct = clampPct(binding.UsedPct)
			out.hasUsedPct = true
			out.remaining = fmt.Sprintf("%.1f%%", clampPct(100-out.usedPct))
			out.resetsAt = binding.ResetsAt
		}
	}
	return out, true
}

func devinQuotaWindows(plan devinPlanInfoProto, ps devinPlanStatusProto) []QuotaWindow {
	overageFunded := ps.overageBalanceMicros > 0
	var out []QuotaWindow
	if !plan.hideDailyQuota && (ps.dailyResetUnix > 0 || plan.billingStrategy == devinBillingQuota) {
		out = append(out, buildDevinPercentWindow("1d", "Daily Quota", ps.dailyRemainingPct, ps.dailyResetUnix, overageFunded))
	}
	if !plan.hideWeeklyQuota && (ps.weeklyResetUnix > 0 || plan.billingStrategy == devinBillingQuota) {
		out = append(out, buildDevinPercentWindow("7d", "Weekly Quota", ps.weeklyRemainingPct, ps.weeklyResetUnix, overageFunded))
	}
	return out
}

func buildDevinPercentWindow(id, label string, remPct, resetUnix int64, overageFunded bool) QuotaWindow {
	rem := min(max(float64(remPct), 0), 100)
	usedPct := clampPct(100 - rem)
	resetStr := ""
	if resetUnix > 0 {
		resetStr = time.Unix(resetUnix, 0).UTC().Format(time.RFC3339)
	}
	return QuotaWindow{
		ID:         id,
		Label:      label,
		UsedPct:    usedPct,
		HasUsedPct: true,
		Used:       usedPct,
		Limit:      100,
		Remaining:  rem,
		Unit:       "percent",
		ResetsAt:   resetStr,
		Exhausted:  usedPct >= 100 && !overageFunded,
	}
}

func devinCreditWindows(plan devinPlanInfoProto, ps devinPlanStatusProto) []QuotaWindow {
	buckets := []struct {
		id, label              string
		limit, used, available int64
	}{
		{"credits:prompt", "Prompt Credits", plan.monthlyPromptCredits, ps.usedPrompt, ps.availablePrompt},
		{"credits:flow", "Flow Credits", plan.monthlyFlowCredits, ps.usedFlow, ps.availableFlow},
		{"credits:flex", "Flex Credits", plan.monthlyFlexPurchase, ps.usedFlex, ps.availableFlex},
	}
	var out []QuotaWindow
	for _, b := range buckets {
		if b.limit <= 0 && b.used <= 0 && b.available <= 0 {
			continue
		}
		used := max(float64(b.used), 0)
		rem := max(float64(b.available), 0)
		limit := max(float64(b.limit), 0)
		hasPct := limit > 0
		var pct float64
		if hasPct {
			pct = clampPct((used / limit) * 100)
		}
		out = append(out, QuotaWindow{
			ID:         b.id,
			Label:      b.label,
			UsedPct:    pct,
			HasUsedPct: hasPct,
			Used:       used,
			Limit:      limit,
			Remaining:  rem,
			Unit:       "credits",
			ResetsAt:   ps.planEnd,
			Exhausted:  hasPct && pct >= 100,
		})
	}
	return out
}

func walkQuotaProto(raw []byte, visit func(protowire.Number, protowire.Type, []byte, uint64)) error {
	for len(raw) > 0 {
		num, typ, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return protowire.ParseError(tagLen)
		}
		next, err := consumeQuotaProtoField(raw[tagLen:], num, typ, visit)
		if err != nil {
			return err
		}
		raw = next
	}
	return nil
}

func consumeQuotaProtoField(raw []byte, num protowire.Number, typ protowire.Type, visit func(protowire.Number, protowire.Type, []byte, uint64)) ([]byte, error) {
	if typ == protowire.BytesType {
		val, valLen := protowire.ConsumeBytes(raw)
		if valLen < 0 {
			return nil, protowire.ParseError(valLen)
		}
		visit(num, typ, val, 0)
		return raw[valLen:], nil
	}
	if typ == protowire.VarintType {
		val, valLen := protowire.ConsumeVarint(raw)
		if valLen < 0 {
			return nil, protowire.ParseError(valLen)
		}
		visit(num, typ, nil, val)
		return raw[valLen:], nil
	}
	valLen := protowire.ConsumeFieldValue(num, typ, raw)
	if valLen < 0 {
		return nil, protowire.ParseError(valLen)
	}
	return raw[valLen:], nil
}

func protoBytesField(raw []byte, target protowire.Number) ([]byte, bool) {
	var found []byte
	ok := false
	_ = walkQuotaProto(raw, func(num protowire.Number, typ protowire.Type, val []byte, _ uint64) {
		if num == target && typ == protowire.BytesType && !ok {
			found = val
			ok = true
		}
	})
	return found, ok
}
