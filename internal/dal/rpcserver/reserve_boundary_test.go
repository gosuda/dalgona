package rpcserver

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestConfigValueWriteReserveNeitherClampsNorRestrictsToMenuOptions(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	for _, tc := range []struct {
		input int
		want  int
	}{
		{1, 1},
		{0, 0},
		{-1, 0},
		{99, 99},
		{100, 100},
		{101, 100},
	} {
		result := c.call("config/value/write", batchEdit("usage_reserve_pct", tc.input))
		if tc.input == tc.want && result.Error != nil {
			t.Fatalf("valid reserve %d rejected: %v", tc.input, result.Error)
		}
		if tc.input != tc.want && (result.Error == nil || result.Error.Code != rpc.CodeInvalidParams) {
			t.Fatalf("reserve %d: want invalid params, got %+v", tc.input, result)
		}
		if got := readSettings(t, c)["usage_reserve_pct"]; got != float64(tc.want) {
			t.Fatalf("after reserve %d: read %v, want %d", tc.input, got, tc.want)
		}
	}
}
