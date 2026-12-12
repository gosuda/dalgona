//go:build !windows

package runner

import (
	"testing"
	"time"
)

func TestProcessSpecLeaseWireRoundTrip(t *testing.T) {
	raw, err := encodeProcessSpec(ProcessSpec{
		ID:      "lease-wire",
		Argv:    []string{"sh", "-c", "sleep 30"},
		Dir:     t.TempDir(),
		Sandbox: Sandbox{Mode: SandboxOff},
		Lease:   450 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("encodeProcessSpec: %v", err)
	}
	decoded, err := decodeProcessSpec(raw)
	if err != nil {
		t.Fatalf("decodeProcessSpec: %v", err)
	}
	if decoded.Lease != 450*time.Millisecond {
		t.Fatalf("decoded.Lease = %v, want 450ms", decoded.Lease)
	}
}

func TestRemoteProcessLeaseRenewAndExpire(t *testing.T) {
	local := newLocalContractRunner(t).(*Local)
	remote := newPipedRemoteContract(t, t.Context(), local)
	spec := ProcessSpec{
		ID:      "remote-lease",
		Argv:    []string{"sh", "-c", "sleep 30"},
		Dir:     t.TempDir(),
		Sandbox: Sandbox{Mode: SandboxOff},
		Lease:   300 * time.Millisecond,
	}
	if err := remote.Start(t.Context(), spec); err != nil {
		t.Fatalf("remote Start: %v", err)
	}
	renewRemoteLease(t, remote, spec.ID)
	state := waitForExit(t, local, spec.ID)
	if state.Exit == nil || state.Alive {
		t.Fatalf("remote leased process did not expire after renewals stopped: %+v", state)
	}
}

func renewRemoteLease(t *testing.T, remote Runner, id string) {
	t.Helper()
	for range 3 {
		time.Sleep(120 * time.Millisecond)
		if err := RenewProcessLease(t.Context(), remote, id, 300*time.Millisecond); err != nil {
			t.Fatalf("RenewProcessLease: %v", err)
		}
		out, err := remote.Read(t.Context(), id, 0)
		if err != nil {
			t.Fatalf("remote Read: %v", err)
		}
		if out.Exit != nil {
			t.Fatalf("remote leased process exited while renewed: %+v", out.Exit)
		}
	}
}
