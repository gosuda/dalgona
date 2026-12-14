package app

import (
	"bytes"
	"context"
	"errors"
	"log" //nolint:depguard // capture the initial slog handler through the standard logger's writer
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestTerminalWarningsStayOffScreen(t *testing.T) {
	for _, product := range []config.Product{config.ProductDal, config.ProductDalgona} {
		t.Run(string(product), func(t *testing.T) {
			checkTerminalWarnings(t, product)
		})
	}
}

func checkTerminalWarnings(t *testing.T, product config.Product) {
	t.Helper()
	var screen bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&screen)
	stopped := errors.New("terminal stopped")
	env := CLIEnv{
		Product: product, Home: t.TempDir(), Stdout: &screen, Stderr: &screen,
		TUI: func(context.Context, TUIOptions) error {
			slog.Warn("runner warning")
			slog.Error("client diagnostic")
			return stopped
		},
	}
	if err := env.interactive(t.Context(), cliFlags{}); !errors.Is(err, stopped) {
		t.Fatalf("backend error = %v", err)
	}
	if screen.Len() != 0 {
		t.Fatalf("diagnostics wrote to terminal: %q", screen.String())
	}
	slog.Warn("after shutdown")
	if !bytes.Contains(screen.Bytes(), []byte("after shutdown")) {
		t.Fatal("terminal did not restore the process logger")
	}
	data, err := os.ReadFile(filepath.Join(env.Home, string(product)+".log"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte("runner warning")) != 1 || bytes.Count(data, []byte("client diagnostic")) != 1 {
		t.Fatalf("want one warning and one error in product log, got %q", data)
	}
}
