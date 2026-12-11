package compat

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
)

type requestMetaKey struct{}

type sessionIDKey struct{}

type RequestMeta struct {
	Provider  string
	Wire      Wire
	Request   model.Request
	SessionID string
}

func WithRequestMeta(ctx context.Context, meta RequestMeta) context.Context {
	return context.WithValue(ctx, requestMetaKey{}, meta)
}

func RequestMetaOf(ctx context.Context) RequestMeta {
	meta, _ := ctx.Value(requestMetaKey{}).(RequestMeta)
	return meta
}

func WithSessionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionIDKey{}, strings.TrimSpace(id))
}

func SessionIDOf(ctx context.Context) string {
	id, _ := ctx.Value(sessionIDKey{}).(string)
	return strings.TrimSpace(id)
}

func NewSessionID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

type Transport struct {
	Next          http.RoundTripper
	Before        func(req *http.Request, meta RequestMeta) error
	TransformBody func(body []byte, req *http.Request, meta RequestMeta) ([]byte, error)
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.Next
	if next == nil {
		next = http.DefaultTransport
	}
	outbound := req.Clone(req.Context())
	meta := RequestMetaOf(req.Context())
	if t.Before != nil {
		if err := t.Before(outbound, meta); err != nil {
			closeRequestBody(req)
			return nil, err
		}
	}
	if t.TransformBody != nil && outbound.Body != nil && outbound.Method == http.MethodPost {
		if err := applyBodyTransform(outbound, meta, t.TransformBody); err != nil {
			closeRequestBody(req)
			return nil, err
		}
	}
	return next.RoundTrip(outbound)
}

func applyBodyTransform(req *http.Request, meta RequestMeta, transform func([]byte, *http.Request, RequestMeta) ([]byte, error)) error {
	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return fmt.Errorf("compat: read request body: %w", err)
	}
	updated, err := transform(raw, req, meta)
	if err != nil {
		return err
	}
	req.Body = io.NopCloser(bytes.NewReader(updated))
	req.ContentLength = int64(len(updated))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(updated)), nil
	}
	return nil
}

func closeRequestBody(req *http.Request) {
	if req != nil && req.Body != nil {
		_ = req.Body.Close()
	}
}

func WrapClient(base *http.Client, transport *Transport) *http.Client {
	if transport == nil {
		return model.NewHTTPClient(base)
	}
	src := model.NewHTTPClient(base)
	copied := *src
	wrapped := *transport
	if wrapped.Next == nil {
		wrapped.Next = src.Transport
	}
	copied.Transport = &wrapped
	return &copied
}

func EnvAPIKey(names ...string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		for _, name := range names {
			if value := strings.TrimSpace(os.Getenv(name)); value != "" {
				return value, nil
			}
		}
		if len(names) == 0 {
			return "", errors.New("compat: API key is not set")
		}
		return "", fmt.Errorf("%s is not set", strings.Join(names, " or "))
	}
}

func StripBearerPrefix(key string) string {
	trimmed := strings.TrimSpace(key)
	for len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "bearer ") {
		trimmed = strings.TrimSpace(trimmed[7:])
	}
	return trimmed
}

func TrimV1Suffix(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if strings.HasSuffix(strings.ToLower(trimmed), "/v1") {
		return trimmed[:len(trimmed)-3]
	}
	return trimmed
}

func EnsureV1Suffix(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(trimmed), "/v1") {
		return trimmed
	}
	return trimmed + "/v1"
}

func resolveBaseURL(explicit, envVar, fallback string) string {
	envVal := ""
	if envVar != "" {
		envVal = strings.TrimSpace(os.Getenv(envVar))
	}
	return strings.TrimRight(cmp.Or(strings.TrimSpace(explicit), envVal, fallback), "/")
}

func resolveKeyFunc(override func(context.Context) (string, error), envs ...string) func(context.Context) (string, error) {
	if override != nil {
		return override
	}
	return EnvAPIKey(envs...)
}

func resolveSessionID(ctx context.Context, configured, fallback string) string {
	return cmp.Or(SessionIDOf(ctx), strings.TrimSpace(configured), fallback)
}

func isReasoningDisabled(reasoning string) bool {
	switch strings.ToLower(strings.TrimSpace(reasoning)) {
	case "", "default", "none", "off":
		return true
	default:
		return false
	}
}

func isExplicitlyDisabled(reasoning string) bool {
	switch strings.ToLower(strings.TrimSpace(reasoning)) {
	case "none", "off":
		return true
	default:
		return false
	}
}

func normalizeRetry(retry model.RetryOptions, minIdle time.Duration) model.RetryOptions {
	defaults := model.DefaultRetryOptions()
	if retry.StartTimeout == 0 {
		retry.StartTimeout = defaults.StartTimeout
	}
	if retry.IdleTimeout == 0 {
		retry.IdleTimeout = defaults.IdleTimeout
	}
	if retry.Sleep == nil {
		retry.Sleep = defaults.Sleep
	}
	if retry.Random == nil {
		retry.Random = defaults.Random
	}
	if minIdle > 0 && retry.IdleTimeout < minIdle {
		retry.IdleTimeout = minIdle
	}
	return retry
}
