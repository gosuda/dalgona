package daemon

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
)

func TestPluginRunMapsErrorsToDocumentedCodes(t *testing.T) {
	pluginSrc := `
def run_greet(ctx, args):
    return {"hello": args}

command("greet", "Return a greeting payload.", run_greet)
`
	rig := newDaemonSurfaceRig(t, "", map[string]string{"errors.star": pluginSrc})
	peer := rig.connect()
	threadID := mustStartDaemonThread(t, peer, rig.cwd)

	assertPluginRPCError(t, peer, map[string]any{"threadId": "missing-thread", "name": "greet"}, -32020, rpc.ErrorNotFound)
	assertPluginRPCError(t, peer, map[string]any{"threadId": threadID, "name": "missing-cmd"}, rpc.CodeInvalidParams, rpc.ErrorInvalidParams)
	assertPluginCanceledError(t, rig, threadID)
	assertPluginDeadlineError(t, rig, threadID)
	assertPluginArchivedError(t, rig, peer, threadID)
	assertPluginClosedError(t, pluginSrc)
}

func assertPluginRPCError(t *testing.T, peer *rpc.Conn, params map[string]any, wantCode int, wantKind rpc.ErrorKind) {
	t.Helper()
	err := peer.Call(t.Context(), methodPluginRun, params, nil)
	coded, ok := errors.AsType[*rpc.RPCError](err)
	if !ok {
		t.Fatalf("plugin/run %v: err = %v, want *rpc.RPCError %d", params, err, wantCode)
	}
	if coded.Code != wantCode {
		t.Fatalf("plugin/run %v: code = %d (%q), want %d", params, coded.Code, coded.Message, wantCode)
	}
	if wantKind != "" {
		if data, ok := rpc.ErrorDataOf(coded); !ok || data.Kind != wantKind {
			t.Fatalf("plugin/run %v: data = %+v (ok=%v), want kind %s", params, data, ok, wantKind)
		}
	}
}

func assertPluginCanceledError(t *testing.T, rig *daemonSurfaceRig, threadID string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	params := jsontext.Value(`{"threadId":"` + threadID + `","name":"greet","args":"hi"}`)
	_, err := runPluginCommandRPC(ctx, rig.host, rig.batteries.Scripts, params)
	coded, ok := errors.AsType[*rpc.RPCError](err)
	if !ok || coded.Code != -32019 {
		t.Fatalf("canceled plugin/run err = %v, want -32019", err)
	}
	if data, ok := rpc.ErrorDataOf(coded); !ok || data.Kind != rpc.ErrorCancelled {
		t.Fatalf("canceled plugin/run data = %+v (ok=%v), want cancelled", data, ok)
	}
}

func assertPluginDeadlineError(t *testing.T, rig *daemonSurfaceRig, threadID string) {
	t.Helper()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	params := jsontext.Value(`{"threadId":"` + threadID + `","name":"greet","args":"hi"}`)
	_, err := runPluginCommandRPC(ctx, rig.host, rig.batteries.Scripts, params)
	coded, ok := errors.AsType[*rpc.RPCError](err)
	if !ok || coded.Code != -32019 {
		t.Fatalf("deadline plugin/run err = %v, want -32019", err)
	}
	if data, ok := rpc.ErrorDataOf(coded); !ok || data.Kind != rpc.ErrorCancelled || data.Stage != "deadline" {
		t.Fatalf("deadline plugin/run data = %+v (ok=%v), want cancelled/deadline", data, ok)
	}
}

func assertPluginArchivedError(t *testing.T, rig *daemonSurfaceRig, peer *rpc.Conn, threadID string) {
	t.Helper()
	if err := rig.host.Archive(t.Context(), threadID); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	assertPluginRPCError(t, peer, map[string]any{"threadId": threadID, "name": "greet"}, rpc.CodeInvalidRequest, "")
}

func assertPluginClosedError(t *testing.T, pluginSrc string) {
	t.Helper()
	rig := newDaemonSurfaceRig(t, "", map[string]string{"errors.star": pluginSrc})
	peer := rig.connect()
	threadID := mustStartDaemonThread(t, peer, rig.cwd)
	if err := rig.host.Close(); err != nil {
		t.Fatalf("host.Close: %v", err)
	}
	params := jsontext.Value(`{"threadId":"` + threadID + `","name":"greet","args":"hi"}`)
	_, err := runPluginCommandRPC(t.Context(), rig.host, rig.batteries.Scripts, params)
	coded, ok := errors.AsType[*rpc.RPCError](err)
	if !ok || coded.Code != rpc.CodeInvalidRequest {
		t.Fatalf("closed host plugin/run err = %v, want -32600", err)
	}
}

func TestPluginRunMapsRunningThreadConflictToInvalidRequest(t *testing.T) {
	pluginSrc := `
def run_slow(ctx, args):
    return {"args": args}

command("slow", "Slow test command.", run_slow)
`
	rig := newDaemonSurfaceRig(t, "", map[string]string{"slow.star": pluginSrc})
	peer := rig.connect()
	threadID := mustStartDaemonThread(t, peer, rig.cwd)
	thread, err := rig.host.Resume(t.Context(), threadID)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	turnDone := make(chan error, 1)
	go func() {
		turnDone <- thread.RunExternalTurn(t.Context(), "hold-running", func(context.Context) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	defer func() {
		close(release)
		if turnErr := <-turnDone; turnErr != nil {
			t.Errorf("external turn: %v", turnErr)
		}
	}()
	assertPluginRPCError(t, peer, map[string]any{"threadId": threadID, "name": "slow"}, rpc.CodeInvalidRequest, "")
}

func TestPluginRunMapsUnexpectedErrorsToInternalError(t *testing.T) {
	err := mapPluginRunError(errors.New("journal read failure"))
	coded, ok := errors.AsType[*rpc.RPCError](err)
	if !ok || coded.Code != rpc.CodeInternal {
		t.Fatalf("mapPluginRunError internal = %v, want -32603", err)
	}
}

func newUnloadedBatteryHost(t *testing.T, home, cwd string) *daemonSurfaceRig {
	t.Helper()
	cfg, err := config.LoadWithHome(config.ProductDalgona, home, cwd, config.Flags{})
	if err != nil {
		t.Fatalf("LoadWithHome: %v", err)
	}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product: config.ProductDalgona,
		Config:  &cfg,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	t.Cleanup(func() { _ = closeHost() })
	return &daemonSurfaceRig{t: t, home: home, cwd: cwd, host: host, batteries: &battery.Daemon{}}
}
