package daemon

import (
	"log/slog"
	"net"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
)

func TestNativeRegisterWiresAllManagementSurfaces(t *testing.T) {
	home, userHome := t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	batteries := &battery.Daemon{}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product:   config.ProductDalgona,
		Logger:    slog.New(slog.DiscardHandler),
		Batteries: batteries.Load,
	})
	if err != nil {
		t.Fatalf("app host: %v", err)
	}
	t.Cleanup(func() { _ = closeHost() })
	native := NewNative(NativeOptions{
		Home:           home,
		Batteries:      batteries,
		Logger:         slog.New(slog.DiscardHandler),
		LoopbackAuth:   true,
		HomeOverridden: true,
	})
	connect := func() *rpc.Conn {
		serverConn, clientConn := net.Pipe()
		done := make(chan struct{})
		options := rpcserver.ServeOptions{}
		native.Register(host, &options)
		go func() {
			defer close(done)
			_ = rpcserver.ServeWith(t.Context(), serverConn, host, options)
		}()
		peer := rpc.Dial(t.Context(), clientConn, quietClient{})
		t.Cleanup(func() {
			_ = peer.Close()
			_ = clientConn.Close()
			<-done
		})
		return peer
	}
	first, second := connect(), connect()
	requireNativeFeatures(t, first)
	requireNativeSurfaces(t, second)
}

func requireNativeFeatures(t *testing.T, peer *rpc.Conn) {
	t.Helper()
	var init rpc.InitializeResult
	params := rpc.InitializeParams{
		ClientInfo:   rpc.ClientInfo{Name: "native-register-test"},
		Capabilities: &rpc.InitializeCapabilities{DalgonaNative: &rpc.NativeCapability{Version: rpc.NativeVersion, Delivery: rpc.NativeDelivery}},
	}
	if err := peer.Initialize(t.Context(), params, &init); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if init.DalgonaNative == nil {
		t.Fatal("dalgonaNative capability missing from initialize result")
	}
	var caps rpc.Capabilities
	if err := peer.Call(t.Context(), "dalgona/capabilities/read", map[string]any{}, &caps); err != nil {
		t.Fatalf("capabilities/read: %v", err)
	}
	for _, feature := range []string{
		rpc.FeatureAuth, rpc.FeatureMCPConfig, rpc.FeatureRunnerManagement,
		rpc.FeatureDiagnostics, rpc.FeatureReporting, rpc.FeatureMutationReceipts,
	} {
		if caps.Features[feature] != 1 {
			t.Errorf("feature %q = %d, want 1", feature, caps.Features[feature])
		}
	}
}

func requireNativeSurfaces(t *testing.T, peer *rpc.Conn) {
	t.Helper()
	var authProviders rpc.AuthProvidersResponse
	if err := peer.Call(t.Context(), rpc.MethodAuthProviders, map[string]any{}, &authProviders); err != nil {
		t.Fatalf("auth/providers: %v", err)
	}
	var mcpInv rpc.MCPConfigInventory
	if err := peer.Call(t.Context(), rpc.MethodMCPConfigRead, map[string]any{}, &mcpInv); err != nil {
		t.Fatalf("mcp/config/read: %v", err)
	}
	var diag rpc.DiagnosticsRunResult
	if err := peer.Call(t.Context(), rpc.MethodDiagnosticsRun, rpc.DiagnosticsRunParams{Online: false}, &diag); err != nil {
		t.Fatalf("diagnostics/run: %v", err)
	}
	var rep rpc.ReportingState
	if err := peer.Call(t.Context(), rpc.MethodReportingRead, map[string]any{}, &rep); err != nil {
		t.Fatalf("reporting/read: %v", err)
	}
	var daltokiView rpc.DaltokiReadResult
	if err := peer.Call(t.Context(), rpc.MethodDaltokiRead, map[string]any{}, &daltokiView); err != nil {
		t.Fatalf("daltoki/read: %v", err)
	}
	var remoteStatus rpc.RemoteStatusResult
	if err := peer.Call(t.Context(), rpc.MethodRemoteStatus, rpc.RemoteStatusParams{}, &remoteStatus); err != nil {
		t.Fatalf("remote/status: %v", err)
	}
	err := peer.Call(t.Context(), rpc.MethodMailStatus, rpc.DalgonaMailStatusParams{ThreadID: "t1"}, nil)
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorNotFound {
		t.Fatalf("mail/status for missing thread = %v, want not_found", err)
	}
}

func TestNativeRegisterSharesHostQuotaFetcher(t *testing.T) {
	home, userHome := t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	batteries := &battery.Daemon{}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product:   config.ProductDalgona,
		Logger:    slog.New(slog.DiscardHandler),
		Batteries: batteries.Load,
	})
	if err != nil {
		t.Fatalf("app host: %v", err)
	}
	t.Cleanup(func() { _ = closeHost() })
	native := NewNative(NativeOptions{
		Home:           home,
		Batteries:      batteries,
		Logger:         slog.New(slog.DiscardHandler),
		LoopbackAuth:   true,
		HomeOverridden: true,
	})
	var opts rpcserver.ServeOptions
	native.Register(host, &opts)
	if host.Quotas() == nil {
		t.Fatal("host.Quotas() = nil")
	}
	if opts.Quotas != host.Quotas() {
		t.Fatalf("native registered separate QuotaFetcher %p, want shared host.Quotas() %p", opts.Quotas, host.Quotas())
	}
	custom := auth.NewQuotaFetcher(auth.QuotaOptions{Store: host.Auth()})
	customOpts := rpcserver.ServeOptions{Quotas: custom}
	native.Register(host, &customOpts)
	if customOpts.Quotas != custom {
		t.Fatalf("native overwrote explicit opts.Quotas %p with %p", custom, customOpts.Quotas)
	}
}
