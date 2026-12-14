package pingate

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestJustArchivePins(t *testing.T) {
	const linuxDigest = "409044617b6f06517c1035e55ca38c8c856ff8b650e41bc2aa1ef82d5903a23e"
	const linuxArchive = "x86_64-unknown-linux-musl.tar.gz"
	for _, pin := range []struct{ workflow, system, arch, archive, digest string }{
		{"ci", "Linux", "X64", linuxArchive, linuxDigest},
		{"ci", "macOS", "ARM64", "aarch64-apple-darwin.tar.gz", "6574cea774ed4cae12e24b6aa11857de33e80dab4667cf628fd5840df96a2a9d"},
		{"ci", "macOS", "X64", "x86_64-apple-darwin.tar.gz", "036ead9df9bc31dbae9934ae3b4236ed124d0bafcffd33439460ae084d5c9cb7"},
		{"ci", "Windows", "X64", "x86_64-pc-windows-msvc.zip", "9c5463e2d0974e31bee71346aa5cbf19167de1585a4abc1bae7b3b04604ea9c0"},
		{"box-image", "Linux", "X64", linuxArchive, linuxDigest},
	} {
		t.Run(pin.workflow+"/"+pin.system+"-"+pin.arch, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github/workflows", pin.workflow+".yml"))
			if err != nil {
				t.Fatal(err)
			}
			_, step, _ := strings.Cut(string(data), "- &install_just\n")
			step, _, _ = strings.Cut(step, "\n      - ")
			_, script, ok := strings.Cut(step, "run: |\n")
			if !ok {
				t.Fatal("missing just installer")
			}
			const probe = `
mkdir() { /bin/mkdir "$@"; }
curl() { printf '%s\n' "${@: -1}"; printf '%s\n' "$3" > downloaded; }
sha256sum() {
  read -r digest file
  [[ $1 == --check && $file == "$(<downloaded)" ]]
  printf '%s\n' "$digest"
  exit 42
}
shasum() { shift 2; sha256sum "$@"; }
`
			cmd := exec.CommandContext(t.Context(), "bash", "-eo", "pipefail", "-c", probe+script)
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"PATH=/nonexistent", "RUNNER_TEMP=" + cmd.Dir, "RUNNER_OS=" + pin.system, "RUNNER_ARCH=" + pin.arch}
			out, runErr := cmd.CombinedOutput()
			want := "https://github.com/casey/just/releases/download/1.59.0/just-1.59.0-" + pin.archive + "\n" + pin.digest + "\n"
			if cmd.ProcessState.ExitCode() != 42 || string(out) != want {
				t.Fatalf("unexpected just download or checksum: %s (%v), want %s", out, runErr, want)
			}
		})
	}
}

func TestBoxImageExportsMultiPlatformOCI(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nprintf 'v1.2.3\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "just", "--no-deps", "box-image")
	cmd.Dir = repoRoot(t)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("box-image: %v: %s", err, out)
	}
	args := strings.Split(string(out), "\n")
	if !strings.HasPrefix(string(out), "buildx\nbuild\n") {
		t.Fatalf("expected buildx build, got %q", args)
	}
	platform := slices.Index(args, "--platform")
	export := slices.Index(args, "--output")
	if platform < 0 || args[platform+1] != "linux/amd64,linux/arm64" || export < 0 || args[export+1] != "type=oci,dest=dist/dalgona-box-v1.2.3.oci.tar" {
		t.Fatalf("missing multi-platform OCI destination: %q", args)
	}
}
