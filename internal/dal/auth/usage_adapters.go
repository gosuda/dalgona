package auth

import (
	"cmp"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

type quotaParsed struct {
	usedPct   float64
	remaining string
	resetsAt  string
}

type quotaAdapter struct {
	method      string
	endpoint    string
	authScheme  string
	headers     map[string]string
	body        string
	bodyBuilder func(Credential) ([]byte, error)
	parse       func(status int, header http.Header, body []byte) (quotaParsed, bool)
}

var jsonHeaders = map[string]string{"Accept": "application/json"}

var postJSONHeaders = map[string]string{"Accept": "application/json", "Content-Type": "application/json"}

var museQuotaHeaders = map[string]string{
	"Accept":        "application/json",
	"Content-Type":  "application/json",
	"x-api-version": "1.0.0",
}

var devinQuotaHeaders = map[string]string{
	"Accept":                   "*/*",
	"Content-Type":             "application/proto",
	"Connect-Protocol-Version": "1",
}

var quotaAdapters = map[string]quotaAdapter{
	"anthropic": {
		method: http.MethodGet, endpoint: "https://api.anthropic.com/api/oauth/usage",
		authScheme: "anthropic", headers: jsonHeaders, parse: parseAnthropicQuota,
	},
	"antigravity": {
		method: http.MethodPost, endpoint: "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuota",
		authScheme: "bearer", headers: postJSONHeaders, body: "{}", parse: parseAntigravityQuota,
	},
	"cerebras": {
		method: http.MethodGet, endpoint: "https://api.cerebras.ai/v1/models",
		authScheme: "bearer", headers: jsonHeaders, parse: makeHeaderQuotaParser("x-ratelimit-remaining-requests-day", "x-ratelimit-limit-requests-day", "x-ratelimit-reset-requests-day"),
	},
	"chatgpt": {
		method: http.MethodGet, endpoint: "https://chatgpt.com/backend-api/wham/usage",
		authScheme: "chatgpt", headers: jsonHeaders, parse: parseChatGPTQuota,
	},
	"chutes": {
		method: http.MethodGet, endpoint: "https://api.chutes.ai/users/me/quota_usage/me",
		authScheme: "bearer", headers: jsonHeaders, parse: parseChutesQuota,
	},
	"copilot": {
		method: http.MethodGet, endpoint: "https://api.github.com/copilot_internal/user",
		authScheme: "token", headers: jsonHeaders, parse: parseCopilotQuota,
	},
	"cursor": {
		method: http.MethodGet, endpoint: "https://cursor.com/api/usage",
		authScheme: "bearer", headers: jsonHeaders, parse: parseCursorQuota,
	},
	"deepseek": {
		method: http.MethodGet, endpoint: "https://api.deepseek.com/user/balance",
		authScheme: "bearer", headers: jsonHeaders, parse: parseDeepSeekQuota,
	},
	"devin": {
		method: http.MethodPost, endpoint: "https://server.codeium.com/exa.seat_management_pb.SeatManagementService/GetUserStatus",
		authScheme: "devin", headers: devinQuotaHeaders, bodyBuilder: encodeDevinQuotaRequest, parse: parseDevinQuota,
	},
	"google": {
		method: http.MethodGet, endpoint: "https://generativelanguage.googleapis.com/v1beta/models",
		authScheme: "bearer", headers: jsonHeaders, parse: parseGenericOrHeaderQuota,
	},
	"groq": {
		method: http.MethodGet, endpoint: "https://api.groq.com/openai/v1/models",
		authScheme: "bearer", headers: jsonHeaders, parse: makeHeaderQuotaParser("x-ratelimit-remaining-requests", "x-ratelimit-limit-requests", "x-ratelimit-reset-requests"),
	},
	"kimi": {
		method: http.MethodGet, endpoint: "https://api.kimi.com/coding/v1/usages",
		authScheme: "bearer", headers: jsonHeaders, parse: parseKimiQuota,
	},
	"minimax": {
		method: http.MethodGet, endpoint: "https://api.minimax.io/v1/api/openplatform/coding_plan/remains",
		authScheme: "bearer", headers: jsonHeaders, parse: parseMiniMaxQuota,
	},
	"mistral": {
		method: http.MethodGet, endpoint: "https://api.mistral.ai/v1/models",
		authScheme: "bearer", headers: jsonHeaders, parse: makeHeaderQuotaParser("x-ratelimit-remaining-tokens-month", "x-ratelimit-limit-tokens-month", "x-ratelimit-reset-tokens-month"),
	},
	"moonshot": {
		method: http.MethodGet, endpoint: "https://api.moonshot.ai/v1/users/me/balance",
		authScheme: "bearer", headers: jsonHeaders, parse: parseMoonshotQuota,
	},
	"muse-code": {
		method: http.MethodPost, endpoint: "https://api.meta.ai/muse-code/key",
		authScheme: "muse", headers: museQuotaHeaders, body: "{}", parse: parseMuseQuota,
	},
	"nanogpt": {
		method: http.MethodGet, endpoint: "https://nano-gpt.com/api/subscription/v1/usage",
		authScheme: "bearer", headers: jsonHeaders, parse: parseNanoGPTQuota,
	},
	"openai": {
		method: http.MethodGet, endpoint: "https://api.openai.com/v1/models",
		authScheme: "bearer", headers: jsonHeaders, parse: parseGenericOrHeaderQuota,
	},
	"openrouter": {
		method: http.MethodGet, endpoint: "https://openrouter.ai/api/v1/auth/key",
		authScheme: "bearer", headers: jsonHeaders, parse: parseOpenRouterQuota,
	},
	"synthetic": {
		method: http.MethodGet, endpoint: "https://api.synthetic.new/v2/quotas",
		authScheme: "bearer", headers: jsonHeaders, parse: parseSyntheticQuota,
	},
	"together": {
		method: http.MethodGet, endpoint: "https://api.together.xyz/v1/models",
		authScheme: "bearer", headers: jsonHeaders, parse: makeHeaderQuotaParser("x-ratelimit-remaining", "x-ratelimit-limit", "x-ratelimit-reset"),
	},
	"venice": {
		method: http.MethodGet, endpoint: "https://api.venice.ai/api/v1/api_keys/rate_limits",
		authScheme: "bearer", headers: jsonHeaders, parse: parseVeniceQuota,
	},
	"xai": {
		method: http.MethodGet, endpoint: "https://cli-chat-proxy.grok.com/v1/billing?format=credits",
		authScheme: "bearer", headers: jsonHeaders, parse: parseXAIQuota,
	},
	"zai": {
		method: http.MethodGet, endpoint: "https://api.z.ai/api/monitor/usage/quota/limit",
		authScheme: "bearer", headers: jsonHeaders, parse: parseZAIQuota,
	},
}

func QuotaProviders() []string {
	return slices.Sorted(maps.Keys(quotaAdapters))
}

func hasQuotaAdapter(id string) bool {
	_, ok := quotaAdapters[id]
	return ok
}

func quotaAdapterFor(id string) (quotaAdapter, bool) {
	adapter, ok := quotaAdapters[id]
	return adapter, ok
}

func isHTTPSuccess(status int) bool {
	return status >= http.StatusOK && status < http.StatusMultipleChoices
}

func decodeJSONObject(body []byte) (map[string]any, bool) {
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil || out == nil {
		return nil, false
	}
	return out, true
}

func decodeSuccessJSON(status int, body []byte) (map[string]any, bool) {
	if !isHTTPSuccess(status) {
		return nil, false
	}
	return decodeJSONObject(body)
}

func parseAnthropicQuota(status int, header http.Header, body []byte) (quotaParsed, bool) {
	if !isHTTPSuccess(status) {
		return quotaParsed{}, false
	}
	obj, ok := decodeJSONObject(body)
	if !ok {
		return parseHeaderQuota(header, "anthropic-ratelimit-requests-remaining", "anthropic-ratelimit-requests-limit", "anthropic-ratelimit-requests-reset")
	}
	if util, ok := nestedFloat(obj, "five_hour", "utilization"); ok {
		reset, _ := nestedString(obj, "five_hour", "resets_at")
		return quotaFromUsedPct(util, reset), true
	}
	if util, ok := nestedFloat(obj, "seven_day", "utilization"); ok {
		reset, _ := nestedString(obj, "seven_day", "resets_at")
		return quotaFromUsedPct(util, reset), true
	}
	return parseHeaderQuota(header, "anthropic-ratelimit-requests-remaining", "anthropic-ratelimit-requests-limit", "anthropic-ratelimit-requests-reset")
}

func parseChatGPTQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, ok := nestedFloat(obj, "rate_limit", "primary_window", "used_percent")
	if !ok {
		return quotaParsed{}, false
	}
	reset := formatUnixReset(obj, "rate_limit", "primary_window", "reset_at")
	return quotaFromUsedPct(used, reset), true
}

func parseAntigravityQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	buckets, ok := nestedSlice(obj, "buckets")
	if !ok || len(buckets) == 0 {
		return quotaParsed{}, false
	}
	minRem, resetsAt, found := minRemainingBucket(buckets)
	if !found {
		return quotaParsed{}, false
	}
	return quotaFromUsedPct((1-minRem)*100, resetsAt), true
}

func minRemainingBucket(buckets []any) (float64, string, bool) {
	minRem := 1.0
	found := false
	resetsAt := ""
	for _, entry := range buckets {
		bucket, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		rem, ok := nestedFloat(bucket, "remainingFraction")
		if !ok {
			continue
		}
		if !found || rem < minRem {
			minRem = rem
			found = true
			resetsAt, _ = nestedString(bucket, "resetTime")
		}
	}
	return minRem, resetsAt, found
}

func parseCopilotQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	remPct, ok := nestedFloat(obj, "quota_snapshots", "premium_interactions", "percent_remaining")
	if !ok {
		return quotaParsed{}, false
	}
	reset, _ := nestedString(obj, "quota_reset_date")
	return quotaFromUsedPct(100-remPct, reset), true
}

func parseCursorQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "gpt-4", "numRequests")
	limit, okL := nestedFloat(obj, "gpt-4", "maxRequestUsage")
	if !okU || !okL || limit <= 0 {
		return quotaParsed{}, false
	}
	reset, _ := nestedString(obj, "startOfMonth")
	return quotaFromRatio(used, limit, reset), true
}

func parseOpenRouterQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "data", "usage")
	limit, okL := nestedFloat(obj, "data", "limit")
	if okU && okL && limit > 0 {
		rem := max(limit-used, 0)
		return quotaParsed{usedPct: (used / limit) * 100, remaining: fmt.Sprintf("$%.2f", rem)}, true
	}
	if rem, ok := nestedFloat(obj, "data", "limit_remaining"); ok {
		return quotaParsed{remaining: fmt.Sprintf("$%.2f", max(rem, 0))}, true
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
	total, ok := nestedString(first, "total_balance")
	if !ok || total == "" {
		return quotaParsed{}, false
	}
	currency, _ := nestedString(first, "currency")
	return quotaParsed{remaining: strings.TrimSpace(total + " " + cmp.Or(currency, "USD"))}, true
}

func parseKimiQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "usage", "used")
	limit, okL := nestedFloat(obj, "usage", "limit")
	if !okU || !okL || limit <= 0 {
		return quotaParsed{}, false
	}
	reset, _ := nestedString(obj, "usage", "resetTime")
	return quotaFromRatio(used, limit, reset), true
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
	return quotaParsed{remaining: fmt.Sprintf("$%.2f", max(bal, 0))}, true
}

func parseMiniMaxQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	items, ok := nestedSlice(obj, "model_remains")
	if !ok || len(items) == 0 {
		return quotaParsed{}, false
	}
	first, ok := items[0].(map[string]any)
	if !ok {
		return quotaParsed{}, false
	}
	rem, okR := nestedFloat(first, "current_interval_usage_count")
	total, okT := nestedFloat(first, "current_interval_total_count")
	if !okR || !okT || total <= 0 {
		return quotaParsed{}, false
	}
	return quotaFromRatio(max(total-rem, 0), total, ""), true
}

func parseMuseQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	active, ok := obj["is_subs_active"].(bool)
	if !ok {
		return quotaParsed{}, false
	}
	if !active {
		return quotaParsed{usedPct: 100, remaining: "inactive"}, true
	}
	if used, ok := nestedFloat(obj, "used_pct"); ok {
		reset, _ := nestedString(obj, "resets_at")
		return quotaFromUsedPct(used, reset), true
	}
	return quotaParsed{usedPct: 0, remaining: "active"}, true
}

func parseXAIQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "used")
	limit, okL := nestedFloat(obj, "limit")
	if okU && okL && limit > 0 {
		reset, _ := nestedString(obj, "resets_at")
		return quotaFromRatio(used, limit, reset), true
	}
	if rem, ok := nestedFloat(obj, "remaining"); ok {
		return quotaParsed{remaining: fmt.Sprintf("%.2f credits", max(rem, 0))}, true
	}
	return quotaParsed{}, false
}

func parseZAIQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	limits, ok := nestedSlice(obj, "data", "limits")
	if !ok || len(limits) == 0 {
		return quotaParsed{}, false
	}
	first, ok := limits[0].(map[string]any)
	if !ok {
		return quotaParsed{}, false
	}
	pct, ok := nestedFloat(first, "percentage")
	if !ok {
		return quotaParsed{}, false
	}
	reset := formatUnixMillisReset(first, "nextResetTime")
	return quotaFromUsedPct(pct, reset), true
}

func parseVeniceQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	if usd, ok := nestedFloat(obj, "data", "balances", "USD"); ok {
		return quotaParsed{remaining: fmt.Sprintf("$%.2f", max(usd, 0))}, true
	}
	if diem, ok := nestedFloat(obj, "data", "balances", "DIEM"); ok {
		return quotaParsed{remaining: fmt.Sprintf("%.2f DIEM", max(diem, 0))}, true
	}
	return quotaParsed{}, false
}

func parseChutesQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "used")
	limit, okL := nestedFloat(obj, "quota")
	if !okU || !okL || limit <= 0 {
		return quotaParsed{}, false
	}
	return quotaFromRatio(used, limit, ""), true
}

func parseNanoGPTQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	if pct, ok := nestedFloat(obj, "daily", "percentUsed"); ok {
		reset, _ := nestedString(obj, "daily", "resetAt")
		return quotaFromUsedPct(pct, reset), true
	}
	if pct, ok := nestedFloat(obj, "monthly", "percentUsed"); ok {
		reset, _ := nestedString(obj, "monthly", "resetAt")
		return quotaFromUsedPct(pct, reset), true
	}
	return quotaParsed{}, false
}

func parseSyntheticQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	used, okU := nestedFloat(obj, "subscription", "requests")
	limit, okL := nestedFloat(obj, "subscription", "limit")
	if !okU || !okL || limit <= 0 {
		return quotaParsed{}, false
	}
	reset, _ := nestedString(obj, "subscription", "renewsAt")
	return quotaFromRatio(used, limit, reset), true
}

func parseGenericOrHeaderQuota(status int, header http.Header, body []byte) (quotaParsed, bool) {
	if !isHTTPSuccess(status) {
		return quotaParsed{}, false
	}
	if parsed, ok := parseHeaderQuota(header, "x-ratelimit-remaining-requests", "x-ratelimit-limit-requests", "x-ratelimit-reset-requests"); ok {
		return parsed, true
	}
	obj, ok := decodeJSONObject(body)
	if !ok {
		return quotaParsed{}, false
	}
	if used, okU := nestedFloat(obj, "used_pct"); okU {
		reset, _ := nestedString(obj, "resets_at")
		return quotaFromUsedPct(used, reset), true
	}
	used, okU := nestedFloat(obj, "used")
	limit, okL := nestedFloat(obj, "limit")
	if okU && okL && limit > 0 {
		reset, _ := nestedString(obj, "resets_at")
		return quotaFromRatio(used, limit, reset), true
	}
	return quotaParsed{}, false
}

func makeHeaderQuotaParser(remKey, limKey, resetKey string) func(int, http.Header, []byte) (quotaParsed, bool) {
	return func(status int, header http.Header, body []byte) (quotaParsed, bool) {
		if !isHTTPSuccess(status) {
			return quotaParsed{}, false
		}
		if parsed, ok := parseHeaderQuota(header, remKey, limKey, resetKey); ok {
			return parsed, true
		}
		return parseGenericOrHeaderQuota(status, header, body)
	}
}

func parseHeaderQuota(header http.Header, remKey, limKey, resetKey string) (quotaParsed, bool) {
	rem, errR := strconv.ParseFloat(strings.TrimSpace(header.Get(remKey)), 64)
	lim, errL := strconv.ParseFloat(strings.TrimSpace(header.Get(limKey)), 64)
	if errR != nil || errL != nil || lim <= 0 {
		return quotaParsed{}, false
	}
	used := max(lim-rem, 0)
	return quotaFromRatio(used, lim, strings.TrimSpace(header.Get(resetKey))), true
}

func encodeDevinQuotaRequest(cred Credential) ([]byte, error) {
	token := strings.TrimSpace(quotaSecretOf(cred))
	if token == "" {
		return nil, errors.New("missing devin credential")
	}
	if !strings.HasPrefix(token, "devin-session-token$") {
		token = "devin-session-token$" + token
	}
	var meta []byte
	meta = appendQuotaProtoString(meta, 1, quotaUserAgent)
	meta = appendQuotaProtoString(meta, 3, token)
	meta = appendQuotaProtoString(meta, 4, "en")
	meta = appendQuotaProtoString(meta, 5, devinQuotaOS(runtime.GOOS))
	var out []byte
	out = protowire.AppendTag(out, 1, protowire.BytesType)
	return protowire.AppendBytes(out, meta), nil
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

func parseDevinQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	if !isHTTPSuccess(status) || len(body) == 0 {
		return quotaParsed{}, false
	}
	if parsed, ok := parseDevinJSONQuota(body); ok {
		return parsed, true
	}
	planName, ok := decodeDevinPlanName(body)
	if !ok {
		return quotaParsed{}, false
	}
	return quotaParsed{usedPct: 0, remaining: planName}, true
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

func decodeDevinPlanName(raw []byte) (string, bool) {
	planBytes, ok := protoBytesField(raw, 2)
	if !ok {
		userBytes, hasUser := protoBytesField(raw, 1)
		if !hasUser {
			return "", false
		}
		planStatus, hasStatus := protoBytesField(userBytes, 13)
		if !hasStatus {
			return "", false
		}
		planBytes, ok = protoBytesField(planStatus, 1)
	}
	if !ok {
		return "", false
	}
	nameBytes, ok := protoBytesField(planBytes, 2)
	if !ok || strings.TrimSpace(string(nameBytes)) == "" {
		return "", false
	}
	return strings.TrimSpace(string(nameBytes)), true
}

func protoBytesField(raw []byte, target protowire.Number) ([]byte, bool) {
	for len(raw) > 0 {
		num, typ, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return nil, false
		}
		raw = raw[tagLen:]
		if typ == protowire.BytesType {
			val, valLen := protowire.ConsumeBytes(raw)
			if valLen < 0 {
				return nil, false
			}
			if num == target {
				return val, true
			}
			raw = raw[valLen:]
			continue
		}
		valLen := protowire.ConsumeFieldValue(num, typ, raw)
		if valLen < 0 {
			return nil, false
		}
		raw = raw[valLen:]
	}
	return nil, false
}

func quotaFromUsedPct(usedPct float64, resetsAt string) quotaParsed {
	clamped := clampPct(usedPct)
	rem := clampPct(100 - clamped)
	return quotaParsed{
		usedPct:   clamped,
		remaining: fmt.Sprintf("%.1f%%", rem),
		resetsAt:  resetsAt,
	}
}

func quotaFromRatio(used, limit float64, resetsAt string) quotaParsed {
	return quotaFromUsedPct((used/limit)*100, resetsAt)
}

func nestedValue(root map[string]any, path ...string) (any, bool) {
	var current any = root
	for _, key := range path {
		m, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		next, ok := m[key]
		if !ok || next == nil {
			return nil, false
		}
		current = next
	}
	return current, true
}

func nestedFloat(root map[string]any, path ...string) (float64, bool) {
	val, ok := nestedValue(root, path...)
	if !ok {
		return 0, false
	}
	switch v := val.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func nestedString(root map[string]any, path ...string) (string, bool) {
	val, ok := nestedValue(root, path...)
	if !ok {
		return "", false
	}
	s, ok := val.(string)
	return strings.TrimSpace(s), ok
}

func nestedSlice(root map[string]any, path ...string) ([]any, bool) {
	val, ok := nestedValue(root, path...)
	if !ok {
		return nil, false
	}
	s, ok := val.([]any)
	return s, ok
}

func formatUnixReset(root map[string]any, path ...string) string {
	secs, ok := nestedFloat(root, path...)
	if !ok || secs <= 0 {
		return ""
	}
	return time.Unix(int64(secs), 0).UTC().Format(time.RFC3339)
}

func formatUnixMillisReset(root map[string]any, path ...string) string {
	ms, ok := nestedFloat(root, path...)
	if !ok || ms <= 0 {
		return ""
	}
	return time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339)
}
