package rpcserver_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
)

func TestWireSettingsReachWorker(t *testing.T) {
	rpcserver.CheckWorkerSettings(t, func(t *testing.T, cfg config.Config) *agent.Host {
		t.Helper()
		host, closeHost, err := app.NewHost(t.Context(), app.Options{Config: &cfg})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := closeHost(); err != nil {
				t.Error(err)
			}
		})
		return host
	})
}
