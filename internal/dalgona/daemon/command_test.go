package daemon

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gosuda/dalgona/internal/testdir"
)

func TestRunCommandSurfacesStderrSoNotLoadedIsDetected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh is unavailable on windows")
	}
	binDir := t.TempDir()
	script := "#!/bin/sh\necho 'Failed to disable unit: Unit file dalgona.service not found.' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(binDir, "systemctl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	home := testdir.Short(t)
	unitPath := writeServiceStub(t, home, "linux")
	if err := UninstallService(ServiceEnv{Home: home, GOOS: "linux"}); err != nil {
		t.Fatalf("UninstallService with not-loaded stderr = %v, want nil", err)
	}
	if _, statErr := os.Stat(unitPath); !os.IsNotExist(statErr) {
		t.Fatalf("service unit remains after uninstall: %v", statErr)
	}
}

func TestNotLoadedToleranceStillReportsAMissingExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	home := testdir.Short(t)
	err := UninstallService(ServiceEnv{Home: home, GOOS: "linux"})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("UninstallService without systemctl = %v, want exec.ErrNotFound", err)
	}
}
