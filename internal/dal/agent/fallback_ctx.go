package agent

import "context"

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
