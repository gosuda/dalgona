//go:build gui

package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func restartLifecycle(t *testing.T, home string, dialed *int) lifecycle {
	t.Helper()
	dial := func(context.Context) (io.ReadWriteCloser, error) {
		*dialed++
		return nil, errors.New("a restart must not dial through the endpoint set")
	}
	set, err := client.NewEndpointSet(nil, []client.EndpointSpec{
		{ID: client.EndpointID(home), Label: "local", Kind: client.EndpointLocal, Dial: dial},
		{ID: "builder", Label: "builder", Kind: client.EndpointDaemon, Dial: dial},
	}, state.New(func() {}, t.TempDir()), client.ProtocolNative)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close() })
	return lifecycle{set: set, backend: client.Backend{Path: filepath.Join(home, "no-backend")}}
}

func TestLifecycleRestartActsOnlyOnAConfiguredLocalDaemon(t *testing.T) {
	home, dialed := t.TempDir(), 0
	l := restartLifecycle(t, home, &dialed)
	refusals := map[client.EndpointID]string{
		"builder": "builder is a remote endpoint; this application restarts only the local daemon",
		"nowhere": `endpoint "nowhere" is not configured`,
	}
	for id, want := range refusals {
		_, probeErr := l.Daemon(t.Context(), id)
		restartErr := l.Restart(t.Context(), id, client.Info{PID: 1})
		if probeErr == nil || restartErr == nil || probeErr.Error() != want || restartErr.Error() != want {
			t.Fatalf("%s: Daemon = %v and Restart = %v, want both %q", id, probeErr, restartErr, want)
		}
	}
	info, err := l.Daemon(t.Context(), client.EndpointID(home))
	if err != nil || info != (client.Info{}) || dialed != 0 {
		t.Fatalf("a home without a daemon identified %+v (%v) after %d endpoint dials, want no identity, no error, no dial", info, err, dialed)
	}
}
