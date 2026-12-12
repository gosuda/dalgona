package chatgpt

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/jsontext"
	"fmt"
	"net/http"
	"strings"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

const (
	headerAccountID        = "chatgpt-account-id"
	headerBeta             = "OpenAI-Beta"
	headerOriginator       = "originator"
	headerVersion          = "version"
	headerRoutingHint      = "x-codex-routing-hint"
	headerSessionID        = "session-id"
	headerClientRequestID  = "x-client-request-id"
	headerResidency        = "x-openai-internal-codex-residency"
	unconstrainedResidency = "no_constraint"
	jwtAuthClaimPath       = "https://api.openai.com/auth"
)

type requestMetaKey struct{}

type requestMeta struct {
	model   string
	version string
}

func withRequestMeta(ctx context.Context, meta requestMeta) context.Context {
	return context.WithValue(ctx, requestMetaKey{}, meta)
}

func requestMetaFrom(ctx context.Context) requestMeta {
	meta, _ := ctx.Value(requestMetaKey{}).(requestMeta)
	return meta
}

func newSessionID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

func routingHint(modelID string) string {
	if modelID == "" {
		return ""
	}
	return "model=" + modelID
}

func normalizeResidency(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.EqualFold(trimmed, unconstrainedResidency) {
		return ""
	}
	return trimmed
}

func resolveResidency(configured, accessToken string) string {
	if strings.TrimSpace(configured) != "" {
		return normalizeResidency(configured)
	}
	return jwtResidency(accessToken)
}

func jwtResidency(accessToken string) string {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var root map[string]jsontext.Value
	if err := json.Unmarshal(payload, &root); err != nil {
		return ""
	}
	rawAuth := root[jwtAuthClaimPath]
	if len(rawAuth) == 0 {
		return ""
	}
	var claims struct {
		Data    any `json:"chatgpt_data_residency"`
		Compute any `json:"chatgpt_compute_residency"`
	}
	if err := json.Unmarshal(rawAuth, &claims); err != nil {
		return ""
	}
	return firstResidencyClaim(claims.Data, claims.Compute)
}

func firstResidencyClaim(candidates ...any) string {
	for _, candidate := range candidates {
		text, ok := candidate.(string)
		if !ok {
			continue
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		return normalizeResidency(text)
	}
	return ""
}

type accountTransport struct {
	next      http.RoundTripper
	token     func(context.Context) (oauth.Token, error)
	residency string
	sessionID string
	version   func() string
}

func (t accountTransport) resolveVersion(metaVersion string) string {
	if metaVersion != "" {
		return metaVersion
	}
	if t.version != nil {
		return cmp.Or(t.version(), pinnedVersion)
	}
	return pinnedVersion
}

func (t accountTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	token, err := loadToken(req.Context(), t.token)
	if err != nil {
		closeBody(req)
		return nil, err
	}
	outbound := req.Clone(req.Context())
	meta := requestMetaFrom(req.Context())
	outbound.Header.Set("Authorization", "Bearer "+token.Access)
	outbound.Header.Set(headerAccountID, token.Account)
	outbound.Header.Set(headerBeta, "responses=experimental")
	outbound.Header.Set(headerOriginator, "codex_cli_rs")
	outbound.Header.Set(headerVersion, t.resolveVersion(meta.version))
	applyOptionalHeaders(outbound.Header, meta.model, t.sessionID, resolveResidency(t.residency, token.Access))
	response, err := t.next.RoundTrip(outbound)
	if err != nil {
		return nil, fmt.Errorf("chatgpt: round trip: %w", err)
	}
	return response, nil
}

func applyOptionalHeaders(headers http.Header, modelID, sessionID, residency string) {
	if hint := routingHint(modelID); hint != "" {
		headers.Set(headerRoutingHint, hint)
	} else {
		headers.Del(headerRoutingHint)
	}
	if sessionID != "" {
		headers.Set(headerSessionID, sessionID)
		headers.Set(headerClientRequestID, sessionID)
	}
	if residency != "" {
		headers.Set(headerResidency, residency)
	} else {
		headers.Del(headerResidency)
	}
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}
