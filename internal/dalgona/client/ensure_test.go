package client

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__shim" {
		os.Exit(runner.ShimMain(os.Args[2:]))
	}
	if os.Getenv("DALGONA_TEST_NEVER_LISTEN") != "" {
		os.Exit(0)
	}
	if handled, code := dispatchDialProbe(); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestEnsureTimeout(t *testing.T) {
	old := ensureTimeout
	ensureTimeout = 20 * time.Millisecond
	defer func() { ensureTimeout = old }()
	home := shortHome(t)
	t.Cleanup(func() { waitForDaemonLogRelease(t, home) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DALGONA_TEST_NEVER_LISTEN", "1")
	_, err = Ensure(t.Context(), home, exe)
	if err == nil || err.Error() != fmt.Sprintf("daemon did not start: see %s", filepath.Join(home, "daemon.log")) {
		t.Fatalf("err=%v", err)
	}
}

func waitForDaemonLogRelease(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, "daemon.log")
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := os.Remove(path)
		if err == nil || os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("daemon log still in use: %v", err)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
