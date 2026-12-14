//go:build linux

package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/landlock-lsm/go-landlock/landlock"
	landsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
	"golang.org/x/sys/unix"
)

func detectHostCapabilities() Capabilities {
	outer, outerReason := DetectOuterSandbox()
	abi, err := landsyscall.LandlockGetABIVersion()
	if err != nil || abi <= 0 {
		return Capabilities{
			Backend:            "landlock",
			Available:          false,
			UnavailableCause:   "Landlock is not available on this kernel",
			NetworkEnforcement: "none",
			SocketIsolation:    "peer-pid-registry",
			OuterSandbox:       outer,
			OuterSandboxReason: outerReason,
			Detail:             "Landlock ABI unavailable",
		}
	}
	netEnforcement, netDetail := landlockNetworkCapability(abi)
	socketIsolation := "peer-pid-registry"
	if abi >= 6 {
		socketIsolation = "landlock-scoped+peer-pid-registry"
	}
	return Capabilities{
		Backend:            "landlock",
		Available:          true,
		Modes:              []SandboxMode{SandboxWorkspaceWrite, SandboxReadOnly, SandboxOff},
		NetworkEnforcement: netEnforcement,
		NetworkDetail:      netDetail,
		SocketIsolation:    socketIsolation,
		OuterSandbox:       outer,
		OuterSandboxReason: outerReason,
		Detail:             "Landlock ABI v" + strconv.Itoa(abi),
	}
}

const socketFloorSupported = runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"

var errSocketFloorArch = errors.New("network deny requires seccomp on amd64 or arm64")

func landlockNetworkCapability(abi int) (string, string) {
	v := strconv.Itoa(abi)
	if !socketFloorSupported {
		return "none", errSocketFloorArch.Error()
	}
	if abi < 4 {
		return "none", "Landlock ABI v" + v + " does not enforce network rules (requires ABI v4+)"
	}
	return "full", "Landlock ABI v" + v + " plus seccomp deny direct creation of non-UNIX sockets"
}

func configureSandbox(cmd *exec.Cmd, dir string, sandbox Sandbox) error {
	switch sandbox.Mode {
	case SandboxOff:
		return nil
	case SandboxReadOnly, SandboxWorkspaceWrite:
		return wrapLinuxShim(cmd, dir, sandbox)
	}
	return fmt.Errorf("unsupported Linux sandbox mode %q", sandbox.Mode)
}

func wrapLinuxShim(cmd *exec.Cmd, dir string, sandbox Sandbox) error {
	network, err := normalizeNetworkMode(sandbox.Network)
	if err != nil {
		return err
	}
	if network == NetworkDeny && !socketFloorSupported {
		return errSocketFloorArch
	}
	if !HostCapabilities().Available {
		if network == NetworkDeny {
			return errors.New("network deny requires Landlock")
		}
		return nil
	}
	rootsJSON, err := encodeRoots(sandbox.WritableRoots)
	if err != nil {
		return err
	}
	deniedJSON, err := encodeRoots(sandbox.DeniedSockets)
	if err != nil {
		return err
	}
	self, err := selfExe()
	if err != nil {
		return fmt.Errorf("resolve shim executable: %w", err)
	}
	args := []string{self, "__shim", "--dir", dir, "--"}
	args = append(args, cmd.Args...)
	cmd.Path = self
	cmd.Args = args
	cmd.Env = append(cmd.Env,
		sandboxModeEnvironment+"="+string(sandbox.Mode),
		sandboxNetworkEnvironment+"="+string(network),
		sandboxProfileEnvironment+"="+string(sandbox.Profile),
		sandboxRootsEnvironment+"="+rootsJSON,
		sandboxDeniedEnvironment+"="+deniedJSON,
		sandboxCacheEnvironment+"="+sandbox.CacheDir,
		shimExecEnvironment+"=1",
	)
	return nil
}

func execSandboxed(_ string, argv []string) error {
	sandbox, err := currentSandbox()
	if err != nil {
		return fmt.Errorf("read sandbox policy: %w", err)
	}
	if err := applySandbox(sandbox); err != nil {
		return fmt.Errorf("apply sandbox: %w", err)
	}
	env := commandEnvironment(os.Environ())
	if err := unix.Exec(argv[0], argv, env); err != nil {
		return fmt.Errorf("exec command: %w", err)
	}
	return nil
}

func applySandbox(sandbox Sandbox) error {
	network, active, err := validateLinuxSandbox(sandbox)
	if err != nil || !active {
		return err
	}
	abi, err := landsyscall.LandlockGetABIVersion()
	if err != nil || abi <= 0 {
		if network == NetworkDeny {
			return errors.New("network deny requires Landlock ABI v4+")
		}
		return nil
	}
	cfg, err := buildLandlockConfig(abi, network)
	if err != nil {
		return err
	}
	rules := buildLandlockRules(abi, sandbox)
	if restrictErr := cfg.Restrict(rules...); restrictErr != nil {
		return fmt.Errorf("restrict landlock: %w", restrictErr)
	}
	if network == NetworkDeny {
		return installSocketFloor()
	}
	return nil
}

func validateLinuxSandbox(sandbox Sandbox) (NetworkMode, bool, error) {
	switch sandbox.Mode {
	case SandboxOff:
		return NetworkAllow, false, nil
	case SandboxReadOnly:
		network, err := normalizeNetworkMode(sandbox.Network)
		return network, err == nil, err
	case SandboxWorkspaceWrite:
		network, err := normalizeNetworkMode(sandbox.Network)
		if err != nil {
			return "", false, err
		}
		if rootErr := validateCanonicalRoots(sandbox.WritableRoots); rootErr != nil {
			return "", false, rootErr
		}
		return network, true, nil
	}
	return "", false, fmt.Errorf("unsupported Linux sandbox mode %q", sandbox.Mode)
}

func buildLandlockConfig(abi int, network NetworkMode) (landlock.Config, error) {
	cfg := landlock.Config{HandledAccessFS: landlockAccessFS(abi)}
	if abi >= 6 {
		cfg.Scoped = landlock.V6.Scoped
	}
	netMask, err := landlockAccessNet(abi, network)
	if err != nil {
		return landlock.Config{}, err
	}
	cfg.HandledAccessNet = netMask
	return cfg, nil
}

func landlockAccessFS(abi int) landlock.AccessFSSet {
	switch {
	case abi >= 5:
		return landlock.V5.HandledAccessFS
	case abi >= 3:
		return landlock.V3.HandledAccessFS
	case abi == 2:
		return landlock.V2.HandledAccessFS
	default:
		return landlock.V1.HandledAccessFS
	}
}

func landlockAccessNet(abi int, network NetworkMode) (landlock.AccessNetSet, error) {
	switch network {
	case NetworkAllow:
		return 0, nil
	case NetworkDeny:
		if abi < 4 {
			return 0, fmt.Errorf("network deny requires Landlock ABI v4+ (kernel supports v%d)", abi)
		}
		if abi >= 10 {
			return landlock.V10.HandledAccessNet, nil
		}
		return landlock.V4.HandledAccessNet, nil
	}
	return 0, fmt.Errorf("unsupported network mode %q", network)
}

func buildLandlockRules(abi int, sandbox Sandbox) []landlock.Rule {
	rules := make([]landlock.Rule, 0, 6)
	rules = append(rules,
		landlock.RODirs("/"),
		landlock.RWFiles("/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom").IgnoreIfMissing(),
	)
	ttyFiles := landlock.RWFiles("/dev/tty", "/dev/ptmx").IgnoreIfMissing()
	ptsDir := landlock.RWDirs("/dev/pts").IgnoreIfMissing()
	if abi >= 5 {
		ttyFiles = ttyFiles.WithIoctlDev()
		ptsDir = ptsDir.WithIoctlDev()
	}
	rules = append(rules, ttyFiles, ptsDir)
	if sandbox.Mode != SandboxWorkspaceWrite {
		return rules
	}
	shmDir := landlock.RWDirs("/dev/shm").IgnoreIfMissing()
	if abi >= 2 {
		shmDir = shmDir.WithRefer()
	}
	rules = append(rules, shmDir)
	if len(sandbox.WritableRoots) > 0 {
		rw := landlock.RWDirs(sandbox.WritableRoots...)
		if abi >= 2 {
			rw = rw.WithRefer()
		}
		rules = append(rules, rw)
	}
	return rules
}

func syncFilesystem(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return fmt.Errorf("open syncfs directory: %w", err)
	}
	syncErr := unix.Syncfs(fd)
	closeErr := unix.Close(fd)
	return errors.Join(syncErr, closeErr)
}

func validateCanonicalRoots(roots []string) error {
	for _, root := range roots {
		if root == "" || !filepath.IsAbs(root) || filepath.Clean(root) != root {
			return fmt.Errorf("runner: non-canonical writable root %q", root)
		}
	}
	return nil
}
