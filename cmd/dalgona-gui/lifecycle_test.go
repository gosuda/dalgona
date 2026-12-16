//go:build gui

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func restartLifecycle(t *testing.T, dialed *int) (lifecycle, client.EndpointID) {
	t.Helper()
	home, err := os.MkdirTemp("", "dg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if removeErr := os.Remove(home); removeErr != nil {
			t.Error(removeErr)
		}
	})
	local := client.EndpointID(home)
	dial := func(context.Context) (io.ReadWriteCloser, error) {
		*dialed++
		return nil, errors.New("a restart must not dial through the endpoint set")
	}
	set, err := client.NewEndpointSet(nil, []client.EndpointSpec{
		{ID: local, Label: "local", Kind: client.EndpointLocal, Dial: dial},
		{ID: "builder", Label: "builder", Kind: client.EndpointDaemon, Dial: dial},
	}, state.New(func() {}, t.TempDir()), client.ProtocolNative)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close() })
	return lifecycle{set: set, backend: client.Backend{Path: filepath.Join(home, "no-backend")}}, local
}

func TestLifecycleRestartActsOnlyOnAConfiguredLocalDaemon(t *testing.T) {
	dialed := 0
	l, local := restartLifecycle(t, &dialed)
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
	info, err := l.Daemon(t.Context(), local)
	if err != nil || info != (client.Info{}) || dialed != 0 {
		t.Fatalf("a home without a daemon identified %+v (%v) after %d endpoint dials, want no identity, no error, no dial", info, err, dialed)
	}
}
