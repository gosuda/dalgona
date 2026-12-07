package rpcserver

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

var terminalMethodNames = []string{
	"dalgona/terminal/open", "dalgona/terminal/list", "dalgona/terminal/attach", "dalgona/terminal/checkpoint/open",
	"dalgona/terminal/checkpoint/read", "dalgona/terminal/read", "dalgona/terminal/write", "dalgona/terminal/resize",
	"dalgona/terminal/close", "dalgona/terminal/detach",
}

func terminalCapabilities(t *testing.T, c *nativeClient) rpc.Capabilities {
	t.Helper()
	var caps rpc.Capabilities
	c.ok("dalgona/capabilities/read", map[string]any{}, &caps)
	return caps
}

func TestTerminalMethodsFollowTheEngineAndNativeNegotiation(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	dal := r.connectNative(ServeOptions{})
	host := NewTerminalHost(transcriptEngine)
	native := r.connectNative(ServeOptions{Terminals: host})
	legacy := r.connectWith(ServeOptions{Terminals: host})
	incompatible := rpc.NativeKind(rpc.ErrorIncompatible)
	for _, method := range terminalMethodNames {
		_ = dal.failsWith(method, map[string]any{}, rpc.ErrorUnavailable)
		_ = dal.failsWith(method, map[string]any{"operationId": rpc.NewOperationID()}, rpc.ErrorUnavailable)
		legacy.fails(method, map[string]any{}, incompatible.Code, incompatible.Message)
	}
	without := terminalCapabilities(t, dal)
	if _, ok := without.Features["terminal"]; ok || without.TerminalCheckpointVersion != 0 {
		t.Fatalf("dal without an engine advertises terminal %v and checkpoint version %d", without.Features, without.TerminalCheckpointVersion)
	}
	with := terminalCapabilities(t, native)
	if with.Features["terminal"] != 1 || with.TerminalCheckpointVersion != 1 {
		t.Fatalf("a native connection with an engine advertises terminal %d and checkpoint version %d, want 1 and 1", with.Features["terminal"], with.TerminalCheckpointVersion)
	}
}
