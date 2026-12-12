package auth

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type quotaParsed struct {
	kind       QuotaKind
	plan       string
	windows    []QuotaWindow
	balance    *QuotaBalance
	usedPct    float64
	hasUsedPct bool
	remaining  string
	resetsAt   string
}

type quotaAdapter struct {
	method          string
	endpoint        string
	authScheme      string
	headers         map[string]string
	body            string
	localOnly       bool
	supports        func(Credential) bool
	resolveEndpoint func() string
	bodyBuilder     func(Credential) ([]byte, error)
	customFetch     func(context.Context, *QuotaFetcher, quotaAdapter, string, Credential) (quotaParsed, bool)
	parse           func(status int, header http.Header, body []byte) (quotaParsed, bool)
}

var jsonHeaders = map[string]string{"Accept": "application/json"}

var postJSONHeaders = map[string]string{"Accept": "application/json", "Content-Type": "application/json"}

var openCodeGoQuotaHeaders = map[string]string{
	"Accept":             "application/json",
	"x-opencode-session": "dalgona",
}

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
		authScheme: "anthropic", headers: jsonHeaders,
		supports: supportsAnthropicQuota, parse: parseAnthropicQuota,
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
	"commandcode": {
		method: http.MethodGet, endpoint: "https://api.commandcode.ai",
		authScheme: "bearer", headers: jsonHeaders,
		resolveEndpoint: resolveCommandCodeEndpoint, customFetch: fetchCommandCodeQuota,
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
		authScheme: "bearer", headers: jsonHeaders,
		resolveEndpoint: resolveDeepSeekEndpoint, parse: parseDeepSeekQuota,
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
		method: http.MethodGet, endpoint: "https://api.kimi.ai/coding/v1/usages",
		authScheme: "kimi", headers: jsonHeaders,
		resolveEndpoint: resolveKimiEndpoint, parse: parseKimiQuota,
	},
	"minimax": {
		method: http.MethodGet, endpoint: "https://api.minimax.io/v1/token_plan/remains",
		authScheme: "bearer", headers: jsonHeaders,
		resolveEndpoint: resolveMiniMaxEndpoint, parse: parseMiniMaxQuota,
	},
	"mistral": {
		method: http.MethodGet, endpoint: "https://api.mistral.ai/v1/models",
		authScheme: "bearer", headers: jsonHeaders, parse: makeHeaderQuotaParser("x-ratelimit-remaining-tokens-month", "x-ratelimit-limit-tokens-month", "x-ratelimit-reset-tokens-month"),
	},
	"moonshot": {
		method: http.MethodGet, endpoint: "https://api.moonshot.ai/v1/users/me/balance",
		authScheme: "bearer", headers: jsonHeaders,
		resolveEndpoint: resolveMoonshotEndpoint, parse: parseMoonshotQuota,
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
		localOnly: true,
	},
	"opencode-go": {
		method: http.MethodGet, endpoint: "https://opencode.ai/zen/go/v1/usage",
		authScheme: "bearer", headers: openCodeGoQuotaHeaders, parse: parseOpenCodeGoQuota,
	},
	"openrouter": {
		method: http.MethodGet, endpoint: "https://openrouter.ai/api/v1/auth/key",
		authScheme: "bearer", headers: jsonHeaders, parse: parseOpenRouterQuota,
	},
	"qwen": {
		localOnly: true,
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
		authScheme: "xai_oauth", headers: jsonHeaders,
		supports: supportsXAIQuota, customFetch: fetchXAIQuota,
	},
	"zai": {
		method: http.MethodGet, endpoint: "https://api.z.ai/api/monitor/usage/quota/limit",
		authScheme: "raw", headers: postJSONHeaders,
		resolveEndpoint: resolveZAIEndpoint, parse: parseZAIQuota,
	},
}

func QuotaProviders() []string {
	return slices.Sorted(maps.Keys(quotaAdapters))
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

func parseVeniceQuota(status int, _ http.Header, body []byte) (quotaParsed, bool) {
	obj, ok := decodeSuccessJSON(status, body)
	if !ok {
		return quotaParsed{}, false
	}
	if usd, ok := nestedFloat(obj, "data", "balances", "USD"); ok {
		amt := max(usd, 0)
		return quotaFromBalance(QuotaBalance{Amount: amt, Currency: "USD", Formatted: fmt.Sprintf("$%.2f", amt)}), true
	}
	if diem, ok := nestedFloat(obj, "data", "balances", "DIEM"); ok {
		amt := max(diem, 0)
		return quotaFromBalance(QuotaBalance{Amount: amt, Currency: "DIEM", Formatted: fmt.Sprintf("%.2f DIEM", amt)}), true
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

func quotaFromUsedPct(usedPct float64, resetsAt string) quotaParsed {
	clamped := clampPct(usedPct)
	rem := clampPct(100 - clamped)
	return quotaParsed{
		kind:       QuotaKindWindows,
		windows:    []QuotaWindow{{ID: "primary", Label: "Quota", UsedPct: clamped, HasUsedPct: true, Unit: "percent", ResetsAt: resetsAt, Exhausted: clamped >= 100}},
		usedPct:    clamped,
		hasUsedPct: true,
		remaining:  fmt.Sprintf("%.1f%%", rem),
		resetsAt:   resetsAt,
	}
}

func quotaFromRatio(used, limit float64, resetsAt string) quotaParsed {
	return quotaFromUsedPct((used/limit)*100, resetsAt)
}

func quotaFromBalance(bal QuotaBalance) quotaParsed {
	parsed := quotaParsed{
		kind:      QuotaKindBalance,
		balance:   &bal,
		remaining: bal.Formatted,
	}
	if bal.HasLimit && bal.Limit > 0 {
		parsed.usedPct = clampPct((bal.Used / bal.Limit) * 100)
		parsed.hasUsedPct = true
	}
	return parsed
}

func quotaFromWindows(windows []QuotaWindow, balance *QuotaBalance, plan string) quotaParsed {
	if len(windows) == 0 {
		if balance != nil {
			out := quotaFromBalance(*balance)
			out.plan = plan
			return out
		}
		return quotaParsed{}
	}
	primary, hasPrimary := selectBindingWindow(windows)
	out := quotaParsed{
		kind:    QuotaKindWindows,
		plan:    plan,
		windows: windows,
		balance: balance,
	}
	if hasPrimary {
		out.usedPct = clampPct(primary.UsedPct)
		out.hasUsedPct = true
		out.remaining = fmt.Sprintf("%.1f%%", clampPct(100-out.usedPct))
		out.resetsAt = primary.ResetsAt
		return out
	}
	if balance != nil {
		out.remaining = balance.Formatted
	} else {
		out.remaining = cmp.Or(plan, "active")
	}
	out.resetsAt = windows[0].ResetsAt
	return out
}

func selectBindingWindow(windows []QuotaWindow) (QuotaWindow, bool) {
	found := false
	var chosen QuotaWindow
	for _, w := range windows {
		if !w.HasUsedPct {
			continue
		}
		if !found || w.UsedPct > chosen.UsedPct {
			chosen = w
			found = true
		}
	}
	return chosen, found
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

func nestedBool(root map[string]any, path ...string) (bool, bool) {
	val, ok := nestedValue(root, path...)
	if !ok {
		return false, false
	}
	b, ok := val.(bool)
	return b, ok
}

func nestedSlice(root map[string]any, path ...string) ([]any, bool) {
	val, ok := nestedValue(root, path...)
	if !ok {
		return nil, false
	}
	s, ok := val.([]any)
	return s, ok
}

func nestedMap(root map[string]any, path ...string) (map[string]any, bool) {
	val, ok := nestedValue(root, path...)
	if !ok {
		return nil, false
	}
	m, ok := val.(map[string]any)
	return m, ok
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
	return formatUnixFlex(ms)
}

func formatUnixFlex(raw float64) string {
	if raw <= 0 {
		return ""
	}
	if raw > 1e12 {
		return time.UnixMilli(int64(raw)).UTC().Format(time.RFC3339)
	}
	return time.Unix(int64(raw), 0).UTC().Format(time.RFC3339)
}

func parseFlexTimestamp(root map[string]any, key string) string {
	val, ok := root[key]
	if !ok || val == nil {
		return ""
	}
	switch v := val.(type) {
	case string:
		return parseFlexTimeString(v)
	case float64:
		return formatUnixFlex(v)
	case int64:
		return formatUnixFlex(float64(v))
	case int:
		return formatUnixFlex(float64(v))
	default:
		return ""
	}
}

func parseFlexTimeString(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UTC().Format(time.RFC3339)
	}
	if num, err := strconv.ParseFloat(trimmed, 64); err == nil {
		return formatUnixFlex(num)
	}
	return trimmed
}

func originOfURL(raw, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fallback
	}
	return parsed.Scheme + "://" + parsed.Host
}

func resolveDeepSeekEndpoint() string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL")), "/")
	if base == "" {
		return "https://api.deepseek.com/user/balance"
	}
	base = strings.TrimSuffix(base, "/v1")
	return base + "/user/balance"
}

func resolveMiniMaxEndpoint() string {
	origin := originOfURL(os.Getenv("MINIMAX_BASE_URL"), "https://api.minimax.io")
	return origin + "/v1/token_plan/remains"
}

func resolveKimiEndpoint() string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("KIMI_BASE_URL")), "/")
	if base == "" {
		return "https://api.kimi.ai/coding/v1/usages"
	}
	return base + "/usages"
}

func resolveMoonshotEndpoint() string {
	origin := originOfURL(os.Getenv("MOONSHOT_BASE_URL"), "https://api.moonshot.ai")
	return origin + "/v1/users/me/balance"
}

func resolveZAIEndpoint() string {
	origin := originOfURL(os.Getenv("ZAI_BASE_URL"), "https://api.z.ai")
	return origin + "/api/monitor/usage/quota/limit"
}

func resolveCommandCodeEndpoint() string {
	return cmp.Or(strings.TrimSpace(os.Getenv("COMMAND_CODE_BASE_URL")), "https://api.commandcode.ai")
}

var (
	kimiQuotaDeviceMu    sync.Mutex
	kimiQuotaDeviceCache = map[string]string{}
)

func kimiQuotaHeaders(storeDir string) map[string]string {
	hostname, _ := os.Hostname()
	return map[string]string{
		"User-Agent":         "KimiCLI/1.0",
		"X-Msh-Platform":     "kimi_cli",
		"X-Msh-Version":      "1.0",
		"X-Msh-Device-Name":  sanitizeQuotaASCII(hostname, "unknown"),
		"X-Msh-Device-Model": sanitizeQuotaASCII(kimiQuotaDeviceModel(), "unknown"),
		"X-Msh-Os-Version":   sanitizeQuotaASCII(runtime.GOOS+"/"+runtime.GOARCH, "unknown"),
		"X-Msh-Device-Id":    sanitizeQuotaASCII(kimiQuotaDeviceID(storeDir), "unknown"),
	}
}

func kimiQuotaDeviceModel() string {
	label := runtime.GOOS
	switch runtime.GOOS {
	case "darwin":
		label = "macOS"
	case "windows":
		label = "Windows"
	case "linux":
		label = "Linux"
	}
	return strings.TrimSpace(label + " " + runtime.GOARCH)
}

func kimiQuotaDeviceID(storeDir string) string {
	dir := kimiQuotaHomeDir(storeDir)
	kimiQuotaDeviceMu.Lock()
	defer kimiQuotaDeviceMu.Unlock()
	if existing := kimiQuotaDeviceCache[dir]; existing != "" {
		return existing
	}
	id := loadOrMintKimiDeviceID(dir)
	if len(kimiQuotaDeviceCache) >= 64 {
		clear(kimiQuotaDeviceCache)
	}
	kimiQuotaDeviceCache[dir] = id
	return id
}

func kimiQuotaHomeDir(storeDir string) string {
	if dir := strings.TrimSpace(storeDir); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("DALGONA_HOME")); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("DAL_HOME")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".dalgona")
}

func loadOrMintKimiDeviceID(dir string) string {
	if dir != "" {
		path := filepath.Join(dir, "kimi-device-id")
		if raw, err := os.ReadFile(path); err == nil {
			if existing := strings.TrimSpace(string(raw)); existing != "" {
				return existing
			}
		}
		id := mintQuotaDeviceID()
		if os.MkdirAll(dir, 0o700) == nil {
			_ = os.WriteFile(path, []byte(id+"\n"), 0o600)
		}
		return id
	}
	return mintQuotaDeviceID()
}

func mintQuotaDeviceID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func sanitizeQuotaASCII(value, fallback string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	if trimmed := strings.TrimSpace(b.String()); trimmed != "" {
		return trimmed
	}
	return fallback
}
