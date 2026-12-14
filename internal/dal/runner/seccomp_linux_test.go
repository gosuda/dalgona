//go:build linux && (amd64 || arm64)

package runner

import (
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func interpretFloor(t *testing.T, program []unix.SockFilter, data [64]byte) uint32 {
	t.Helper()
	var a uint32
	for pc := 0; pc < len(program); pc++ {
		ins := program[pc]
		switch ins.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			a = binary.LittleEndian.Uint32(data[ins.K:])
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			match := a == ins.K
			if ins.Code&unix.BPF_JSET == unix.BPF_JSET {
				match = a&ins.K != 0
			}
			if match {
				pc += int(ins.Jt)
			} else {
				pc += int(ins.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return ins.K
		default:
			t.Fatalf("unknown instruction %v", ins)
		}
	}
	t.Fatal("fell through")
	return 0
}

func TestSocketFloorProgramOracle(t *testing.T) {
	for _, arch := range []uint32{unix.AUDIT_ARCH_X86_64, unix.AUDIT_ARCH_AARCH64} {
		checkSocketFloor(t, arch)
	}
}

func checkSocketFloor(t *testing.T, arch uint32) {
	x32 := arch == unix.AUDIT_ARCH_X86_64
	program := socketFloorProgram(arch, x32)
	rng := rand.New(rand.NewPCG(13, 37))
	for i := range 1024 {
		nr := []uint32{unix.SYS_SOCKET, unix.SYS_IO_URING_SETUP, unix.SYS_PTRACE, rng.Uint32(), 0x40000000 | unix.SYS_SOCKET}[i%5]
		family := []uint32{unix.AF_UNIX, unix.AF_INET, unix.AF_VSOCK, rng.Uint32()}[i%4]
		actual := []uint32{rng.Uint32(), arch, arch, arch, arch, arch, arch}[i%7]
		var data [64]byte
		binary.LittleEndian.PutUint32(data[:], nr)
		binary.LittleEndian.PutUint32(data[4:], actual)
		binary.LittleEndian.PutUint32(data[16:], family)
		want := uint32(unix.SECCOMP_RET_ALLOW)
		switch {
		case actual != arch:
			want = unix.SECCOMP_RET_KILL_PROCESS
		case x32 && nr&0x40000000 != 0:
			want = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)
		case nr == unix.SYS_SOCKET && family != unix.AF_UNIX:
			want = unix.SECCOMP_RET_ERRNO | uint32(unix.EAFNOSUPPORT)
		case nr == unix.SYS_IO_URING_SETUP:
			want = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
		}
		if got := interpretFloor(t, program, data); got != want {
			t.Fatalf("arch=%x nr=%x family=%d: got %x want %x", actual, nr, family, got, want)
		}
	}
}

func TestConformance_networkDenyFloorFailsClosed(t *testing.T) {
	if marker := os.Getenv("RUNNER_SOCKET_MARKER"); marker != "" {
		failure := errors.New("filter refused")
		installSocketFloor = func() error { return failure }
		err := execSandboxed("", []string{"/bin/touch", marker})
		if !errors.Is(err, failure) {
			t.Fatalf("expected filter refusal, got %v", err)
		}
		return
	}
	_, run := socketFloorFixture(t)
	marker := filepath.Join(run.dir, "marker")
	t.Setenv(sandboxModeEnvironment, string(SandboxWorkspaceWrite))
	t.Setenv(sandboxNetworkEnvironment, string(NetworkDeny))
	t.Setenv(sandboxRootsEnvironment, `["`+run.dir+`"]`)
	t.Setenv("RUNNER_SOCKET_MARKER", marker)
	cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestConformance_networkDenyFloorFailsClosed$")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command ran despite filter failure: %v", err)
	}
}
