package agent

import (
	"context"
	"strconv"
)

func (t *Thread) providerSession(clearedAt uint64) string {
	if clearedAt == 0 {
		return t.id
	}
	return t.id + "-clear-" + strconv.FormatUint(clearedAt, 10)
}

type fallbackContextKey struct{}

type FallbackContext struct {
	SessionID string
	Role      string
	Preset    string
	OnNotice  func(string)
	OnServed  func(provider, modelID string)
}

func WithFallbackContext(ctx context.Context, fc FallbackContext) context.Context {
	return context.WithValue(ctx, fallbackContextKey{}, fc)
}

func FallbackContextOf(ctx context.Context) FallbackContext {
	v, _ := ctx.Value(fallbackContextKey{}).(FallbackContext)
	return v
}
