//go:build unix

package rpcserver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func checkLiveShell(t *testing.T, open settingsHost) {
	shell := filepath.Join(t.TempDir(), "zsh")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nprintf 'RC_VAR=login\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("RC_VAR", "daemon")
	r := appWorker(t, open)
	c := r.connect()
	thread := workerThread(t, r, c)
	check := func(want string) {
		t.Helper()
		result, err := thread.Exec(t.Context(), want, agent.ExecSpec{Argv: []string{"/bin/sh", "-c", `printf %s "$RC_VAR"`}, Dir: r.cwd, Sandbox: config.SandboxOff})
		if err != nil || result.ExitCode != 0 || string(result.Output) != want {
			t.Fatalf("command = %+v, %v, want %s", result, err, want)
		}
	}
	check("login")
	c.ok("config/value/write", batchEdit("shell_env", "inherit"), nil)
	check("daemon")
}
