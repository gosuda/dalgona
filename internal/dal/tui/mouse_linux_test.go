package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

func TestMousePTY(t *testing.T) {
	if mode := os.Getenv("DAL_TEST_MOUSE_PTY"); mode != "" {
		runMouseChild(t, mode)
		return
	}
	t.Parallel()
	for _, mode := range []string{"quit", "panic", "signal"} {
		t.Run(mode, func(t *testing.T) { t.Parallel(); checkMousePTY(t, mode) })
	}
}

func runMouseChild(t *testing.T, mode string) {
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	suspended := make(chan os.Signal, 1)
	signal.Notify(suspended, syscall.SIGTSTP)
	defer signal.Stop(suspended)
	go func() {
		select {
		case <-ctx.Done():
		case <-suspended:
			fmt.Fprint(os.Stdout, "suspended")
		}
	}()
	opts := Options{Input: os.Stdin, Output: os.Stdout, Width: 80, Height: 24}
	options := programOptions(ctx, opts, &terminalPasteReader{})
	options = append(options, tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "p" {
			panic("mouse cleanup")
		}
		return msg
	}))
	m := newTestModel(nil, opts)
	m.mouseEnabled = true
	_, err := tea.NewProgram(m, options...).Run()
	checkMouseExit(t, mode, err)
}

func checkMouseExit(t *testing.T, mode string, err error) {
	t.Helper()
	switch mode {
	case "signal":
		if !errors.Is(err, tea.ErrProgramKilled) {
			t.Fatalf("signal: %v", err)
		}
	case "panic":
		if !errors.Is(err, tea.ErrProgramPanic) {
			t.Fatalf("panic: %v", err)
		}
	default:
		if err != nil {
			t.Fatal(err)
		}
	}
}

func checkMousePTY(t *testing.T, mode string) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestMousePTY$")
	cmd.Env = []string{"TERM=xterm-256color", "HOME=" + home, "DAL_HOME=" + home, "DALGONA_HOME=" + home, "DAL_TEST_MOUSE_PTY=" + mode}
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	reader := bufio.NewReader(terminal)
	expectMouseBytes(t, reader, ansi.SetModeMouseButtonEvent+ansi.SetModeMouseExtSgr)
	switch mode {
	case "quit":
		suspendMousePTY(t, cmd, terminal, reader)
	case "panic":
		sendMouseInput(t, terminal, "p")
	case "signal":
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
	}
	expectMouseBytes(t, reader, ansi.ResetModeMouseButtonEvent+ansi.ResetModeMouseAnyEvent+ansi.ResetModeMouseExtSgr)
	tail, _ := io.ReadAll(reader)
	if err := cmd.Wait(); err != nil || strings.Contains(string(tail), ansi.SetModeMouseButtonEvent) {
		t.Fatalf("exit: %v, tail %q", err, tail)
	}
}

func suspendMousePTY(t *testing.T, cmd *exec.Cmd, terminal *os.File, reader *bufio.Reader) {
	t.Helper()
	sendMouseInput(t, terminal, "\x1a")
	expectMouseBytes(t, reader, ansi.ResetModeMouseExtSgr)
	expectMouseBytes(t, reader, "suspended")
	if err := cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	expectMouseBytes(t, reader, ansi.SetModeMouseButtonEvent+ansi.SetModeMouseExtSgr)
	sendMouseInput(t, terminal, "/exit\r")
}

func sendMouseInput(t *testing.T, terminal *os.File, text string) {
	t.Helper()
	if _, err := io.WriteString(terminal, text); err != nil {
		t.Fatal(err)
	}
}

func expectMouseBytes(t *testing.T, reader *bufio.Reader, want string) {
	t.Helper()
	var seen strings.Builder
	for !strings.HasSuffix(seen.String(), want) {
		b, err := reader.ReadByte()
		if err != nil {
			t.Fatalf("waiting for %q: %v, got %q", want, err, seen.String())
		}
		seen.WriteByte(b)
	}
}
