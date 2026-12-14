package client

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestParseSSHPlatformAcceptsOnlyTheProbeLineOfASupportedTarget(t *testing.T) {
	const unrecognized = "unrecognized SSH platform probe; remove startup output and use a POSIX shell or Windows PowerShell"
	for out, want := range map[string]struct {
		platform sshPlatform
		err      string
	}{
		"dalgona-ssh-v1 Linux x86_64 no\n":        {platform: sshPlatform{os: "linux", arch: "amd64"}},
		"dalgona-ssh-v1 Linux aarch64 yes\n":      {platform: sshPlatform{os: "linux", arch: "arm64", installed: true}},
		"dalgona-ssh-v1 Darwin arm64 yes\n":       {platform: sshPlatform{os: "darwin", arch: "arm64", installed: true}},
		"dalgona-ssh-v1 Windows AMD64 no\r\n":     {platform: sshPlatform{os: "windows", arch: "amd64"}},
		"dalgona-ssh-v1 Windows ARM64 yes\r\n":    {platform: sshPlatform{os: "windows", arch: "arm64", installed: true}},
		"":                                        {err: unrecognized},
		"dalgona-ssh-v2 Linux x86_64 no\n":        {err: unrecognized},
		"welcome\ndalgona-ssh-v1 Linux x86_64 no": {err: unrecognized},
		"dalgona-ssh-v1 Linux x86_64 no extra":    {err: unrecognized},
		"dalgona-ssh-v1 Linux x86_64":             {err: unrecognized},
		"dalgona-ssh-v1 Linux x86_64 maybe":       {err: unrecognized},
		"dalgona-ssh-v1 FreeBSD amd64 no":         {err: `SSH target operating system "FreeBSD" is not supported`},
		"dalgona-ssh-v1 linux x86_64 no":          {err: `SSH target operating system "linux" is not supported`},
		"dalgona-ssh-v1 Linux riscv64 no":         {err: `SSH target architecture "riscv64" is not supported`},
		"dalgona-ssh-v1 Darwin i386 no":           {err: `SSH target architecture "i386" is not supported`},
	} {
		got, err := parseSSHPlatform(out)
		if want.err != "" {
			if err == nil || err.Error() != want.err {
				t.Errorf("probe %q = %+v, %v; want error %q", out, got, err, want.err)
			}
			continue
		}
		if err != nil || got != want.platform {
			t.Errorf("probe %q = %+v, %v; want %+v", out, got, err, want.platform)
		}
	}
}

func TestCheckSSHArtifactAcceptsOnlyADalgonaCLIForTheProbedPlatform(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "dalgona")
	buildFakeDalgonaCLI(t, cli, "linux", "amd64")
	other, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	text := filepath.Join(dir, "script")
	if err := os.WriteFile(text, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	linux := sshPlatform{os: "linux", arch: "amd64"}
	for _, test := range []struct {
		name, path string
		platform   sshPlatform
		err        string
	}{
		{"matching CLI", cli, linux, ""},
		{"CLI of another OS", cli, sshPlatform{os: "windows", arch: "amd64"}, `local SSH artifact ` + strconv.Quote(cli) + ` is not a Dalgona CLI for windows/amd64`},
		{"CLI of another architecture", cli, sshPlatform{os: "linux", arch: "arm64"}, `local SSH artifact ` + strconv.Quote(cli) + ` is not a Dalgona CLI for linux/arm64`},
		{"other Go program", other, sshPlatform{os: "linux", arch: "amd64"}, `local SSH artifact ` + strconv.Quote(other) + ` is not a Dalgona CLI for linux/amd64`},
		{"not a Go program", text, linux, `local SSH artifact ` + strconv.Quote(text) + ` is not a Dalgona CLI for linux/amd64`},
		{"directory", dir, linux, `local SSH artifact ` + strconv.Quote(dir) + ` is not a regular file`},
	} {
		file, err := checkSSHArtifact(test.path, test.platform)
		if file != nil {
			_ = file.Close()
		}
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != test.err {
			t.Errorf("%s: error %q, want %q", test.name, got, test.err)
		}
	}
}

func TestCheckSSHArtifactReportsAMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := checkSSHArtifact(missing, sshPlatform{os: "linux", arch: "amd64"}); !errors.Is(err, fs.ErrNotExist) || !strings.HasPrefix(err.Error(), "open local SSH artifact: ") {
		t.Fatalf("missing artifact = %v, want a not-exist open error", err)
	}
}

func buildFakeDalgonaCLI(t *testing.T, out, goos, goarch string) {
	t.Helper()
	module := t.TempDir()
	for name, data := range map[string]string{
		"go.mod":              "module github.com/gosuda/dalgona\n",
		"cmd/dalgona/main.go": "package main\n\nfunc main() {}\n",
	} {
		path := filepath.Join(module, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", out, "./cmd/dalgona")
	cmd.Dir = module
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build a fake Dalgona CLI: %v\n%s", err, output)
	}
}
