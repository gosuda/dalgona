package claudetest

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

const (
	ModeLogin        = "login"
	ModeFastLogin    = "fast-login"
	ModeError        = "error"
	ModeBridgeGate   = "bridge-gate"
	ModeInBandRead   = "inband-read"
	ModeStream       = "stream"
	ModeSlots        = "slots"
	ModeAPIKeyStatus = "api-key-status"
	ModeManualCode   = "manual-code"
)

var (
	buildDir string
	build    = sync.OnceValues(buildFake)
)

func Name() string {
	if runtime.GOOS == "windows" {
		return "claude.exe"
	}
	return "claude"
}

func Install(t testing.TB, mode, record string) string {
	t.Helper()
	binary, err := build()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, Name())
	if err := os.WriteFile(path, raw, 0o700); err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]string{"mode": mode, "record": record})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fake-claude.json"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func InstallOnPath(t testing.TB, mode string) {
	t.Helper()
	dir := filepath.Dir(Install(t, mode, ""))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func Cleanup() {
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
}

func buildFake() (string, error) {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("locate claudetest source")
	}
	dir, err := os.MkdirTemp("", "claudetest-*")
	if err != nil {
		return "", err
	}
	buildDir = dir
	binary := filepath.Join(dir, Name())
	cmd := exec.Command("go", "build", "-o", binary, ".")
	cmd.Dir = filepath.Join(filepath.Dir(self), "testdata", "fakeclaude")
	cmd.Env = append(os.Environ(), "GOFLAGS=-buildvcs=false")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build fake claude: %w\n%s", err, out)
	}
	return binary, nil
}
