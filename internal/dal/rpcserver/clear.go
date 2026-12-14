package rpcserver

import (
	"context"
	"encoding/json/jsontext"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const clearContextMethod = "clear"

func (s *server) threadClear(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var id string
	if err := decodeParams(params, rpc.ThreadIDMember(&id)); err != nil {
		return nil, err
	}
	thread, err := s.watched(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := thread.ClearContext(ctx); err != nil {
		return nil, hostError(err, id, "")
	}
	return emptyObject(), nil
}
