package runner

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func provisionHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(sandboxModeEnvironment, string(SandboxOff))
	t.Setenv("DALGONA_SYNCFS", "")
	return filepath.Join(home, ".dalgona")
}

func TestProvisionAuthRefusesRestrictedFloorsBeforeTransfer(t *testing.T) {
	dir := provisionHome(t)
	for _, mode := range []string{string(SandboxReadOnly), string(SandboxWorkspaceWrite), "invalid"} {
		t.Setenv(sandboxModeEnvironment, mode)
		var response bytes.Buffer
		request := strings.NewReader("2\ne30=")
		if code := ProvisionAuthMain(nil, request, &response); code == 0 || int64(request.Len()) != request.Size() || response.Len() != 0 {
			t.Fatalf("floor %s: provisioning accepted input or started a transfer", mode)
		}
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("restricted provisioning touched the box home: %v", err)
	}
}

func TestProvisionAuthTruncationPreservesPreviousFile(t *testing.T) {
	dir := provisionHome(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(target, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	var response bytes.Buffer
	if code := ProvisionAuthMain(nil, strings.NewReader("8\ne30="), &response); code == 0 {
		t.Fatal("short input acknowledged as installed")
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "previous" {
		t.Fatalf("short input replaced the previous file: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("staging files left after truncated input: %v, %v", entries, err)
	}
}

func TestProvisionAuthRejectsRedirectedDirectory(t *testing.T) {
	dir := provisionHome(t)
	other := filepath.Join(filepath.Dir(dir), "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", dir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	var response bytes.Buffer
	if code := ProvisionAuthMain(nil, strings.NewReader("2\ne30="), &response); code == 0 || response.Len() != 0 {
		t.Fatal("provisioning accepted a redirected credential directory")
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatalf("redirected directory changed: %v, %v", entries, err)
	}
}
