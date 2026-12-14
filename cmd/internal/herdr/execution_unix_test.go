//go:build unix

package herdr

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestBareExecutableDoesNotSearchPath(t *testing.T) {
	local, _ := fakeExecutable(t, "printf local\n")
	other, _ := fakeExecutable(t, "printf other\n")
	t.Chdir(filepath.Dir(local))
	t.Setenv("PATH", filepath.Dir(other))
	out, err := execute(t.Context(), filepath.Base(local), nil)
	if err != nil || string(out) != "local" {
		t.Fatalf("ran %q, want local: %v", out, err)
	}
}

func TestOversizedOutputIsRejected(t *testing.T) {
	t.Parallel()
	binary, _ := fakeExecutable(t, "printf '%070000d' 1\n")
	out, err := execute(t.Context(), binary, nil)
	if err == nil || len(out) > 65536 {
		t.Fatalf("accepted %d bytes: %v", len(out), err)
	}
}

func TestTimeoutStopsDescendants(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, "(sleep 1; echo survived > \"$1\") &\nwait\n")
	marker := record + ".child"
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := execute(ctx, binary, []string{marker}); err == nil || ctx.Err() == nil {
		t.Fatalf("expected timeout: %v", err)
	}
	waitRecords(t, record, 1)
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived timeout: %v", err)
	}
}

func TestWaitDelayStopsDescendantAfterLeaderExits(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, "(sleep 1; echo survived > \"$1\") &\n")
	marker := record + ".child"
	if _, err := execute(t.Context(), binary, []string{marker}); !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("expected inherited stdout timeout: %v", err)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived inherited stdout timeout: %v", err)
	}
}
