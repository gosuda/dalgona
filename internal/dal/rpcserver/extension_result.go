package rpcserver

import (
	"context"
	"encoding/json/jsontext"
)

func liveOperationResult(effect method, live Extension) method {
	return liveOperationMethod(effect, extensionMethod(live))
}

func liveOperationMethod(effect, live method) method {
	return func(s *server, ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
		result, err := effect(s, ctx, params)
		if err != nil {
			return nil, err
		}
		return live(s, ctx, result)
	}
}

func NativeFeature(ctx context.Context, name string) int {
	s, ok := ctx.Value(serverKey{}).(*server)
	if !ok || s.native.Load() == nil {
		return 0
	}
	for _, feature := range nativeFeatures {
		if feature.name == name && feature.offered(s) {
			return feature.version
		}
	}
	return 0
}
