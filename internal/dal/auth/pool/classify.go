package pool

import (
	"net/http"
	"strings"
)

type FailureKind uint8

const (
	FailureNone FailureKind = iota
	FailureAuthRefresh
	FailureRateLimit
	FailureQuota
	FailureExpired
)

func (k FailureKind) String() string {
	switch k {
	case FailureNone:
		return "none"
	case FailureAuthRefresh:
		return "auth-refresh"
	case FailureRateLimit:
		return "rate-limited"
	case FailureQuota:
		return "quota-exhausted"
	case FailureExpired:
		return "expired"
	default:
		return "unknown"
	}
}

var quotaMarkers = [...]string{
	"insufficient_quota",
	"credit_balance_exhausted",
	"organization_spend_limit_exceeded",
	"project_spend_limit_exceeded",
	"organization_usage_limit_exceeded",
	"usage_limit_reached",
	"usage_not_included",
	"credits_required",
	"usage_pricing_required",
	"usage credits are required",
}

var expiredMarkers = [...]string{
	"subscription_expired",
	"plan_expired",
	"billing_not_active",
	"invalid_grant",
	"invalidated oauth token",
	"oauth_not_allowed_for_organization",
	"unauthorized_client",
}

var revokedBearerMarkers = [...]string{
	"oauth token has been revoked",
	"token_revoked",
}

func ClassifyFailure(status int, body []byte, err error) FailureKind {
	text := combinedFailureText(body, err)
	if kind := classifyAuthStatus(status, text); kind != FailureNone {
		return kind
	}
	return classifyQuotaOrRateLimit(status, text)
}

func classifyAuthStatus(status int, text string) FailureKind {
	switch status {
	case http.StatusUnauthorized:
		if containsAny(text, expiredMarkers[:]) {
			return FailureExpired
		}
		return FailureAuthRefresh
	case http.StatusForbidden:
		if containsAny(text, revokedBearerMarkers[:]) {
			return FailureAuthRefresh
		}
		return FailureExpired
	default:
		return FailureNone
	}
}

func classifyQuotaOrRateLimit(status int, text string) FailureKind {
	if status == http.StatusPaymentRequired {
		return FailureQuota
	}
	if containsAny(text, expiredMarkers[:]) {
		return FailureExpired
	}
	if status == http.StatusTooManyRequests {
		if containsAny(text, quotaMarkers[:]) {
			return FailureQuota
		}
		return FailureRateLimit
	}
	if status == 529 {
		return FailureRateLimit
	}
	if containsAny(text, quotaMarkers[:]) {
		return FailureQuota
	}
	return FailureNone
}

func IsDefinitiveRefreshError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	if containsAny(text, expiredMarkers[:]) || containsAny(text, revokedBearerMarkers[:]) {
		return true
	}
	return strings.Contains(text, "invalid_token") || strings.Contains(text, "refresh token expired") || strings.Contains(text, "has no refresh token") || strings.Contains(text, "http 401")
}

func combinedFailureText(body []byte, err error) string {
	var b strings.Builder
	if len(body) > 0 {
		b.WriteString(strings.ToLower(string(body)))
	}
	if err != nil {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strings.ToLower(err.Error()))
	}
	return b.String()
}

func containsAny(text string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
