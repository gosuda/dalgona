package app

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDeciderRoleTimeoutNamesResolvedModelForActiveAndBusyChecks(t *testing.T) {
	const model = "local/probe"
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	catalog := &judgeCatalog{cancel: func(error) {
		started <- struct{}{}
		<-release
	}}
	host := catalog.judges(t, "llm:smol", model).roles.current()
	first, peer := decisionRPC(t, host), decisionRPC(t, host)
	params := rpc.DeciderCheckParams{Spec: "llm:smol"}
	var active, busy rpc.DeciderCheckResponse
	done := make(chan error, 1)
	go func() { done <- first.Call(t.Context(), rpc.MethodDeciderCheck, params, &active) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("probe ended before reaching provider: %+v, %v", active, err)
	}
	if err := peer.Call(t.Context(), rpc.MethodDeciderCheck, params, &busy); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	requireRoleTimeout(t, "active", active, model)
	requireRoleTimeout(t, "busy", busy, model)
}

func requireRoleTimeout(t *testing.T, name string, got rpc.DeciderCheckResponse, model string) {
	t.Helper()
	if got.OK || got.Error == nil || got.Error.Kind != "timeout" || got.Model != model {
		t.Errorf("%s: got model %q error %+v, want timeout for %q", name, got.Model, got.Error, model)
	}
}

func TestDeciderRoleFailureNamesResolvedModel(t *testing.T) {
	const model = "local/missing"
	catalog := &judgeCatalog{}
	conn := decisionRPC(t, catalog.judges(t, "llm:smol", model).roles.current())
	var got rpc.DeciderCheckResponse
	if err := conn.Call(t.Context(), rpc.MethodDeciderCheck, rpc.DeciderCheckParams{}, &got); err != nil {
		t.Fatal(err)
	}
	if got.OK || got.Error == nil || got.Model != model {
		t.Errorf("failed check: got model %q error %+v, want failure for %q", got.Model, got.Error, model)
	}
	catalog.requireRequests(t, false, "missing")
}
