package app_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestRunCLIReportsFullProductLogAfterTerminalReturns(t *testing.T) {
	var screen bytes.Buffer
	home := t.TempDir()
	path := filepath.Join(home, "dal.log")
	if err := os.Symlink("/dev/full", path); err != nil {
		t.Fatal(err)
	}
	returned := false
	env := app.CLIEnv{
		Home: home, Product: config.ProductDal, Stdout: &screen, Stderr: &screen,
		TUI: func(context.Context, app.TUIOptions) error {
			slog.Warn("lost diagnostic")
			if screen.Len() != 0 {
				t.Errorf("log failure reached active screen: %q", screen.String())
			}
			returned = true
			return nil
		},
	}
	code := app.RunCLI(t.Context(), env, nil)
	if !returned || code != 1 || !strings.Contains(screen.String(), path) || !strings.Contains(screen.String(), syscall.ENOSPC.Error()) {
		t.Fatalf("terminal returned=%t, exit=%d, want log path and ENOSPC, got %q", returned, code, screen.String())
	}
}
