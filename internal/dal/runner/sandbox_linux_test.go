//go:build linux

package runner

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	landsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
)

func TestLocal_linuxSandbox(t *testing.T) {
	if UnavailableCause() != "" {
		t.Skip("Landlock ABI is 0")
	}
	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace")
	home := filepath.Join(dir, "home")
	temp := filepath.Join(dir, "tmp")
	cache := filepath.Join(dir, "cache")
	for _, path := range []string{workspace, home, temp, cache} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMPDIR", temp)
	t.Setenv("XDG_CACHE_HOME", cache)
	env := setEnvironment(os.Environ(), "HOME", home)
	env = setEnvironment(env, "TMPDIR", temp)
	env = setEnvironment(env, "XDG_CACHE_HOME", cache)
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	command := `if touch "$HOME/outside-runner"; then echo outside-ok; else echo outside-denied; fi; touch ./inside`
	spec := ProcessSpec{ID: "sandbox", Argv: []string{"sh", "-c", command}, Dir: workspace, Env: env, Sandbox: Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{workspace}}}
	startTestProcess(t, local, spec)
	state := waitForExit(t, local, "sandbox")
	if state.Exit.Code != 0 {
		t.Fatalf("sandbox command exit = %d, output %s", state.Exit.Code, state.Data)
	}
	if strings.Contains(string(state.Data), "outside-ok") || !strings.Contains(string(state.Data), "outside-denied") {
		t.Fatalf("unexpected sandbox output: %s", state.Data)
	}
	if _, err := os.Stat(filepath.Join(workspace, "inside")); err != nil {
		t.Fatalf("inside write failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "outside-runner")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside write exists or stat failed unexpectedly: %v", err)
	}
}

func TestLandlock_configABIMatrix(t *testing.T) {
	if _, err := buildLandlockConfig(3, NetworkDeny); err == nil {
		t.Fatal("ABI v3 accepted NetworkDeny")
	}
	cfg4, err := buildLandlockConfig(4, NetworkDeny)
	if err != nil {
		t.Fatal(err)
	}
	if cfg4.HandledAccessNet == 0 || cfg4.Scoped != 0 {
		t.Fatalf("ABI v4 config = %+v", cfg4)
	}
	cfg6, err := buildLandlockConfig(6, NetworkAllow)
	if err != nil {
		t.Fatal(err)
	}
	if cfg6.Scoped == 0 || cfg6.HandledAccessNet != 0 {
		t.Fatalf("ABI v6 config = %+v", cfg6)
	}
	requireLandlockV10Config(t)
}

func requireLandlockV10Config(t *testing.T) {
	t.Helper()
	cfg10, err := buildLandlockConfig(10, NetworkDeny)
	if err != nil {
		t.Fatal(err)
	}
	if cfg10.HandledAccessNet&landsyscall.AccessNetConnectSendUDP == 0 {
		t.Fatalf("ABI v10 config missing UDP deny: %+v", cfg10)
	}
	if cfg10.HandledAccessFS&landsyscall.AccessFSResolveUnix != 0 {
		t.Fatalf("ABI v10 config must not enable blanket AccessFSResolveUnix: %+v", cfg10)
	}
}

func TestLandlock_canonicalRootGuards(t *testing.T) {
	if err := validateCanonicalRoots([]string{"relative/path"}); err == nil {
		t.Fatal("validateCanonicalRoots accepted relative path")
	}
	if err := validateCanonicalRoots([]string{"/tmp/a/../b"}); err == nil {
		t.Fatal("validateCanonicalRoots accepted unclean path")
	}
}

func TestConfinedShimPIDRegistry(t *testing.T) {
	const fakePID = 987654321
	if IsConfinedShimPID(fakePID) {
		t.Fatal("fake PID registered before RegisterConfinedShimPID")
	}
	RegisterConfinedShimPID(fakePID)
	if !IsConfinedShimPID(fakePID) {
		t.Fatal("fake PID missing after RegisterConfinedShimPID")
	}
	UnregisterConfinedShimPID(fakePID)
	if IsConfinedShimPID(fakePID) {
		t.Fatal("fake PID still present after UnregisterConfinedShimPID")
	}
}

func TestNetworkCapability_socketFloorMatrix(t *testing.T) {
	for abi := 1; abi <= 11; abi++ {
		level, detail := landlockNetworkCapability(abi)
		if abi < 4 || !slices.Contains([]string{"amd64", "arm64"}, runtime.GOARCH) {
			if level != "none" {
				t.Fatalf("ABI %d: %s", abi, level)
			}
			continue
		}
		want := "Landlock ABI v" + strconv.Itoa(abi) + " plus seccomp deny direct creation of non-UNIX sockets"
		if level != "full" || detail != want {
			t.Fatalf("ABI %d: %s (%s)", abi, level, detail)
		}
		cfg, err := buildLandlockConfig(abi, NetworkDeny)
		const tcp = landsyscall.AccessNetConnectTCP | landsyscall.AccessNetBindTCP
		if err != nil || cfg.HandledAccessNet&tcp != tcp {
			t.Fatalf("ABI %d: TCP rules %v, %v", abi, cfg.HandledAccessNet, err)
		}
	}
}
