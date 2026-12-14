//go:build !windows

package runner

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

type conformanceRun struct {
	id      string
	dir     string
	env     []string
	sandbox Sandbox
	script  string
}

type rootClampFixture struct {
	rootDir    string
	outsideDir string
	escapeLink string
}

func requireConformanceSandbox(t *testing.T) Capabilities {
	t.Helper()
	caps := HostCapabilities()
	if os.Getenv("DALGONA_REQUIRE_SANDBOX") == "1" && !caps.Available {
		t.Fatalf("DALGONA_REQUIRE_SANDBOX=1 but host sandbox is unavailable: %+v", caps)
	}
	if !caps.Available {
		t.Skipf("host sandbox unavailable: %s", caps.UnavailableCause)
	}
	return caps
}

func runConformanceCommand(t *testing.T, local *Local, run conformanceRun) Output {
	t.Helper()
	spec := ProcessSpec{
		ID:      run.id,
		Argv:    []string{"sh", "-c", run.script},
		Dir:     run.dir,
		Env:     run.env,
		Sandbox: run.sandbox,
	}
	startTestProcess(t, local, spec)
	return waitForExit(t, local, run.id)
}

func TestConformance_requireSandboxAssertionOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		return
	}
	caps := requireConformanceSandbox(t)
	if caps.Backend != "landlock" || !caps.Available {
		t.Fatalf("unexpected Linux capabilities: %+v", caps)
	}
}

func isolateHostTemp(t *testing.T, base string) string {
	t.Helper()
	hostTmp := filepath.Join(base, "host-tmp")
	if err := os.Mkdir(hostTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", hostTmp)
	return hostTmp
}

func TestConformance_outsideWorkspaceWritePairedControl(t *testing.T) {
	requireConformanceSandbox(t)
	base := t.TempDir()
	isolateHostTemp(t, base)
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	for _, p := range []string{work, outside} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	local := newTestLocal(t, filepath.Join(base, "runs"))
	unconfinedTarget := filepath.Join(outside, "unconfined.txt")
	unconfined := runConformanceCommand(t, local, conformanceRun{
		id: "unconfined-outside", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxOff}, script: `printf ok > "` + unconfinedTarget + `"`,
	})
	if unconfined.Exit.Code != 0 {
		t.Fatalf("unconfined outside write failed: code=%d out=%s", unconfined.Exit.Code, unconfined.Data)
	}
	confinedTarget := filepath.Join(outside, "confined.txt")
	confined := runConformanceCommand(t, local, conformanceRun{
		id: "confined-outside", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite}, script: `printf ok > "` + confinedTarget + `"`,
	})
	if confined.Exit.Code == 0 {
		t.Fatalf("confined outside write succeeded unexpectedly: out=%s", confined.Data)
	}
	if _, err := os.Stat(confinedTarget); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("confined outside target exists: %v", err)
	}
}

func TestConformance_readOnlyBlocksWorkspaceWritePairedControl(t *testing.T) {
	requireConformanceSandbox(t)
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(work, "readable.txt")
	if err := os.WriteFile(existing, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := newTestLocal(t, filepath.Join(base, "runs"))
	unconfined := runConformanceCommand(t, local, conformanceRun{
		id: "unconfined-ro", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxOff}, script: `printf ok > "` + filepath.Join(work, "off.txt") + `"`,
	})
	if unconfined.Exit.Code != 0 {
		t.Fatalf("unconfined workspace write failed: code=%d out=%s", unconfined.Exit.Code, unconfined.Data)
	}
	readCheck := runConformanceCommand(t, local, conformanceRun{
		id: "ro-read", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxReadOnly}, script: `cat "` + existing + `"`,
	})
	if readCheck.Exit.Code != 0 || strings.TrimSpace(string(readCheck.Data)) != "hello" {
		t.Fatalf("read-only read failed: code=%d out=%q", readCheck.Exit.Code, readCheck.Data)
	}
	confinedTarget := filepath.Join(work, "blocked.txt")
	confined := runConformanceCommand(t, local, conformanceRun{
		id: "ro-write", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxReadOnly}, script: `printf ok > "` + confinedTarget + `"`,
	})
	if confined.Exit.Code == 0 {
		t.Fatalf("read-only workspace write succeeded unexpectedly: out=%s", confined.Data)
	}
	if _, err := os.Stat(confinedTarget); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read-only target was created: %v", err)
	}
}

func TestConformance_childEnvTmpAndCacheEscapeClosed(t *testing.T) {
	requireConformanceSandbox(t)
	base := t.TempDir()
	isolateHostTemp(t, base)
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	for _, p := range []string{work, outside} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	local := newTestLocal(t, filepath.Join(base, "runs"))
	maliciousEnv := setEnvironment(os.Environ(), "TMPDIR", "/")
	maliciousEnv = setEnvironment(maliciousEnv, "XDG_CACHE_HOME", "/etc")
	unconfined := runConformanceCommand(t, local, conformanceRun{
		id: "unconfined-escape", dir: work, env: maliciousEnv,
		sandbox: Sandbox{Mode: SandboxOff}, script: `printf ok > "` + filepath.Join(outside, "off.txt") + `"`,
	})
	if unconfined.Exit.Code != 0 {
		t.Fatalf("unconfined control failed: code=%d out=%s", unconfined.Exit.Code, unconfined.Data)
	}
	script := `printf 'TMPDIR=%s\nXDG=%s\n' "$TMPDIR" "$XDG_CACHE_HOME"; if printf bad > "` + filepath.Join(outside, "escape.txt") + `" 2>/dev/null; then exit 0; else exit 42; fi`
	confined := runConformanceCommand(t, local, conformanceRun{
		id: "confined-escape", dir: work, env: maliciousEnv,
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite}, script: script,
	})
	if confined.Exit.Code != 42 {
		t.Fatalf("confined child-env escape exit = %d, want 42; out=%s", confined.Exit.Code, confined.Data)
	}
	if strings.Contains(string(confined.Data), "TMPDIR=/\n") || strings.Contains(string(confined.Data), "XDG=/etc\n") {
		t.Fatalf("child env TMPDIR=/ or XDG_CACHE_HOME=/etc leaked unsteered: %s", confined.Data)
	}
	if _, err := os.Stat(filepath.Join(outside, "escape.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("escape target exists: %v", err)
	}
}

func TestConformance_unwritableHomeResilience(t *testing.T) {
	requireConformanceSandbox(t)
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0500 directory permissions")
	}
	base := t.TempDir()
	isolateHostTemp(t, base)
	work := filepath.Join(base, "work")
	lockedHome := filepath.Join(base, "locked-home")
	for _, p := range []string{work, lockedHome} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(lockedHome, 0o500); err != nil { //nolint:gosec // test read-only home directory resilience
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedHome, 0o700) }) //nolint:gosec // restore temp dir permissions for cleanup
	t.Setenv("HOME", lockedHome)
	t.Setenv("XDG_CACHE_HOME", lockedHome)
	local := newTestLocal(t, filepath.Join(base, "runs"))
	out := runConformanceCommand(t, local, conformanceRun{
		id: "unwritable-home", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite},
		script:  `printf ok > ./ok.txt && printf cache > "$XDG_CACHE_HOME/probe"`,
	})
	if out.Exit.Code != 0 {
		t.Fatalf("confined run under unwritable HOME failed: code=%d out=%s", out.Exit.Code, out.Data)
	}
}

func TestConformance_gitCommitInsideConfinedLinkedWorktree(t *testing.T) {
	requireConformanceSandbox(t)
	base := t.TempDir()
	isolateHostTemp(t, base)
	mainRepo := filepath.Join(base, "main")
	worktreeDir := filepath.Join(base, "wt")
	outside := filepath.Join(base, "outside")
	for _, p := range []string{mainRepo, outside} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, mainRepo, "init", "-q")
	runGit(t, mainRepo, "config", "user.name", "Tester")
	runGit(t, mainRepo, "config", "user.email", "tester@example.com")
	if err := os.WriteFile(filepath.Join(mainRepo, "a.txt"), []byte("init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, mainRepo, "add", "a.txt")
	runGit(t, mainRepo, "commit", "-q", "-m", "initial")
	runGit(t, mainRepo, "worktree", "add", "-q", "-b", "wt-branch", worktreeDir)
	local := newTestLocal(t, filepath.Join(base, "runs"))
	commitScript := `printf updated > a.txt && git add a.txt && git -c user.name=Tester -c user.email=tester@example.com commit -q -m "wt commit"`
	confined := runConformanceCommand(t, local, conformanceRun{
		id: "wt-commit", dir: worktreeDir, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite}, script: commitScript,
	})
	if confined.Exit.Code != 0 {
		t.Fatalf("git commit in confined linked worktree failed: code=%d out=%s", confined.Exit.Code, confined.Data)
	}
	blocked := runConformanceCommand(t, local, conformanceRun{
		id: "wt-outside", dir: worktreeDir, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite}, script: `printf no > "` + filepath.Join(outside, "blocked.txt") + `"`,
	})
	if blocked.Exit.Code == 0 {
		t.Fatalf("outside write from linked worktree succeeded: out=%s", blocked.Data)
	}
}

func startLoopbackListener(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

func TestConformance_networkDenyPairedControl(t *testing.T) {
	caps := requireConformanceSandbox(t)
	if caps.NetworkEnforcement == "none" {
		t.Skipf("network enforcement unsupported: %s", caps.NetworkDetail)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 required for TCP connect probe")
	}
	port := startLoopbackListener(t)
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	local := newTestLocal(t, filepath.Join(base, "runs"))
	script := `python3 -c 'import socket, sys; s = socket.create_connection(("127.0.0.1", int(sys.argv[1])), 2); s.close()' ` + strconv.Itoa(port)
	unconfined := runConformanceCommand(t, local, conformanceRun{
		id: "net-allow", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite, Network: NetworkAllow}, script: script,
	})
	if unconfined.Exit.Code != 0 {
		t.Fatalf("network-allow control failed: code=%d out=%s", unconfined.Exit.Code, unconfined.Data)
	}
	confined := runConformanceCommand(t, local, conformanceRun{
		id: "net-deny", dir: work, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite, Network: NetworkDeny}, script: script,
	})
	if confined.Exit.Code == 0 {
		t.Fatalf("network-deny allowed TCP connect: out=%s", confined.Data)
	}
}

func socketFloorFixture(t *testing.T) (*Local, conformanceRun) {
	t.Helper()
	if runtime.GOOS != "linux" || requireConformanceSandbox(t).NetworkEnforcement == "none" {
		t.Skip("requires Linux network enforcement")
	}
	base := t.TempDir()
	return newTestLocal(t, filepath.Join(base, "runs")), conformanceRun{
		id: "socket-deny", dir: base, env: os.Environ(),
		sandbox: Sandbox{Mode: SandboxWorkspaceWrite, Network: NetworkDeny},
	}
}

func TestConformance_networkDenyRefusesLocalFamilies(t *testing.T) {
	local, run := socketFloorFixture(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 required for socket probe")
	}
	run.script = `python3 -c '
import socket as s, errno, sys
a,b = s.socketpair(s.AF_UNIX)
a.send(b"x")
if b.recv(1) != b"x": sys.exit("broken socketpair")
try:
    s.socket(s.AF_INET, s.SOCK_STREAM, 262).close()
except OSError as e:
    if sys.argv[1] == "allow" and e.errno in (errno.EPROTONOSUPPORT, errno.ENOPROTOOPT):
        print("MPTCP: Not run, errno", e.errno)
    elif sys.argv[1] != "deny" or e.errno != errno.EAFNOSUPPORT:
        raise
else:
    if sys.argv[1] == "deny": sys.exit("allowed MPTCP")
for family in (s.AF_INET, s.AF_NETLINK, s.AF_PACKET):
    try:
        s.socket(family, s.SOCK_DGRAM).close()
    except OSError as e:
        if sys.argv[1] == "deny" and e.errno == errno.EAFNOSUPPORT: continue
        if sys.argv[1] == "allow" and family == s.AF_PACKET and e.errno == errno.EPERM: continue
        raise
    if sys.argv[1] == "deny": sys.exit("allowed family " + str(family))
' `
	for _, mode := range []NetworkMode{NetworkAllow, NetworkDeny} {
		probe := run
		probe.id = "socket-" + string(mode)
		probe.sandbox.Network = mode
		probe.script += string(mode)
		out := runConformanceCommand(t, local, probe)
		if len(out.Data) != 0 {
			t.Logf("%s: %s", mode, out.Data)
		}
		if out.Exit.Code != 0 {
			t.Fatalf("%s: %s", mode, out.Data)
		}
	}
}

func TestConformance_networkDenyAllowsTracing(t *testing.T) {
	local, run := socketFloorFixture(t)
	if _, err := exec.LookPath("strace"); err != nil {
		t.Skip("requires strace")
	}
	run.script = "strace -f true"
	if out := runConformanceCommand(t, local, run); out.Exit.Code != 0 {
		t.Fatalf("strace: %s", out.Data)
	}
}

func TestConformance_execServerFloorRootClampAndCapabilities(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	outsideDir := filepath.Join(base, "outside")
	for _, p := range []string{rootDir, outsideDir} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	escapeLink := filepath.Join(rootDir, "link-out")
	if err := os.Symlink(outsideDir, escapeLink); err != nil {
		t.Fatal(err)
	}
	local := newTestLocal(t, filepath.Join(base, "runs"))
	wsPolicy := execPolicy{floor: SandboxWorkspaceWrite, root: rootDir}
	roPolicy := execPolicy{floor: SandboxReadOnly, root: rootDir}
	requireFloorChecks(t, local, rootDir, wsPolicy, roPolicy)
	requireRootClampChecks(t, local, rootClampFixture{rootDir: rootDir, outsideDir: outsideDir, escapeLink: escapeLink}, wsPolicy)
	requireWorkspacePolicyChecks(t, local, rootClampFixture{rootDir: rootDir, outsideDir: outsideDir, escapeLink: escapeLink}, wsPolicy, roPolicy)
	requireInitializeCapabilities(t, local)
}

func requireFloorChecks(t *testing.T, local *Local, rootDir string, wsPolicy, roPolicy execPolicy) {
	t.Helper()
	offProc, _ := encodeProcessSpec(ProcessSpec{ID: "p1", Argv: []string{"true"}, Dir: rootDir, Sandbox: Sandbox{Mode: SandboxOff}})
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "process/start", offProc, wsPolicy), rpcInvalidParams, ErrSandboxDowngrade)
	wsProc, _ := encodeProcessSpec(ProcessSpec{ID: "p2", Argv: []string{"true"}, Dir: rootDir, Sandbox: Sandbox{Mode: SandboxWorkspaceWrite}})
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "process/start", wsProc, roPolicy), rpcInvalidParams, ErrSandboxDowngrade)
	offTerm, _ := encodeTerminalSpec(TerminalSpec{Dir: rootDir, Columns: 80, Rows: 24, Sandbox: Sandbox{Mode: SandboxOff}})
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "terminal/open", offTerm, wsPolicy), rpcInvalidParams, ErrSandboxDowngrade)
	wsTerm, _ := encodeTerminalSpec(TerminalSpec{Dir: rootDir, Columns: 80, Rows: 24, Sandbox: Sandbox{Mode: SandboxWorkspaceWrite}})
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "terminal/open", wsTerm, roPolicy), rpcInvalidParams, ErrSandboxDowngrade)
	writeParams, _ := encodeWriteParams(filepath.Join(rootDir, "a.txt"), []byte("x"), 0o600, 0)
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "fs/writeFile", writeParams, roPolicy), rpcInvalidParams, ErrSandboxDowngrade)
	renameParams, _ := encodeRenameParams(filepath.Join(rootDir, "a.txt"), filepath.Join(rootDir, "b.txt"))
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "fs/rename", renameParams, roPolicy), rpcInvalidParams, ErrSandboxDowngrade)
	removeParams, _ := pathParams(filepath.Join(rootDir, "a.txt"))
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "fs/remove", removeParams, roPolicy), rpcInvalidParams, ErrSandboxDowngrade)
}

func requireRootClampChecks(t *testing.T, local *Local, fx rootClampFixture, policy execPolicy) {
	t.Helper()
	inRoot := filepath.Join(fx.rootDir, "inside.txt")
	okWrite, _ := encodeWriteParams(inRoot, []byte("ok"), 0o600, 0)
	if _, err := callMethod(t.Context(), local, "fs/writeFile", okWrite, policy); err != nil {
		t.Fatalf("in-root write failed: %v", err)
	}
	for _, escaped := range []string{
		filepath.Join(fx.outsideDir, "bad.txt"),
		"../outside/bad.txt",
		filepath.Join(fx.escapeLink, "bad.txt"),
		fx.escapeLink,
	} {
		badWrite, _ := encodeWriteParams(escaped, []byte("no"), 0o600, 0)
		requireRPCErrorCode(t, callMethodErr(t.Context(), local, "fs/writeFile", badWrite, policy), rpcInvalidParams, nil)
		badRead, _ := encodeReadFileParams(escaped, 0, 64)
		requireRPCErrorCode(t, callMethodErr(t.Context(), local, "fs/readFile", badRead, policy), rpcInvalidParams, nil)
	}
	badCwd, _ := encodeProcessSpec(ProcessSpec{ID: "p-esc", Argv: []string{"true"}, Dir: fx.outsideDir, Sandbox: Sandbox{Mode: SandboxWorkspaceWrite}})
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "process/start", badCwd, policy), rpcInvalidParams, nil)
	badRoot, _ := encodeProcessSpec(ProcessSpec{ID: "p-root", Argv: []string{"true"}, Dir: fx.rootDir, Sandbox: Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{fx.outsideDir}}})
	requireRPCErrorCode(t, callMethodErr(t.Context(), local, "process/start", badRoot, policy), rpcInvalidParams, nil)
}

func encodeWorkspaceOpenParams(t *testing.T, root string) jsontext.Value {
	t.Helper()
	raw, err := json.Marshal(workspaceOpenParams{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func encodeWorkspaceCallParams(t *testing.T, req WorkspaceRequest) jsontext.Value {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func requireWorkspacePolicyChecks(t *testing.T, local *Local, fx rootClampFixture, wsPolicy, roPolicy execPolicy) {
	t.Helper()
	for _, escaped := range []string{"", fx.outsideDir, "../outside", fx.escapeLink} {
		openParams := encodeWorkspaceOpenParams(t, escaped)
		requireRPCErrorCode(t, callMethodErr(t.Context(), local, workspaceOpenMethod, openParams, wsPolicy), rpcInvalidParams, nil)
		callParams := encodeWorkspaceCallParams(t, WorkspaceRequest{Op: WorkspaceStat, Root: escaped})
		requireRPCErrorCode(t, callMethodErr(t.Context(), local, workspaceMethod, callParams, wsPolicy), rpcInvalidParams, nil)
	}

	ctx, pins := contextWithPinTable(t.Context())
	defer pins.closeAll()
	openedRaw, err := callMethod(ctx, local, workspaceOpenMethod, encodeWorkspaceOpenParams(t, fx.rootDir), roPolicy)
	if err != nil {
		t.Fatalf("workspace/open inside root failed: %v", err)
	}
	var opened workspaceOpened
	if unmarshalErr := json.Unmarshal(openedRaw, &opened); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}

	for _, op := range []WorkspaceOp{WorkspaceStage, WorkspacePublish, WorkspaceDiscard, WorkspaceMkdir, WorkspaceRename, WorkspaceRemove} {
		tokenless := encodeWorkspaceCallParams(t, WorkspaceRequest{Op: op, Root: fx.rootDir, Path: "a.txt"})
		requireRPCErrorCode(t, callMethodErr(ctx, local, workspaceMethod, tokenless, roPolicy), rpcInvalidParams, ErrSandboxDowngrade)
		tokened := encodeWorkspaceCallParams(t, WorkspaceRequest{Op: op, Token: opened.Token, Path: "a.txt"})
		requireRPCErrorCode(t, callMethodErr(ctx, local, workspaceMethod, tokened, roPolicy), rpcInvalidParams, ErrSandboxDowngrade)
	}

	if _, err := callMethod(ctx, local, workspaceMethod, encodeWorkspaceCallParams(t, WorkspaceRequest{Op: WorkspaceList, Root: fx.rootDir}), roPolicy); err != nil {
		t.Fatalf("read-only tokenless workspace/call list failed: %v", err)
	}
	if _, err := callMethod(ctx, local, workspaceMethod, encodeWorkspaceCallParams(t, WorkspaceRequest{Op: WorkspaceList, Token: opened.Token}), roPolicy); err != nil {
		t.Fatalf("read-only tokened workspace/call list failed: %v", err)
	}
}

func TestWorkspacePolicyUsesDecodedWireFields(t *testing.T) {
	local := newTestLocal(t, t.TempDir())
	policy := execPolicy{floor: SandboxReadOnly, root: t.TempDir()}
	for _, tc := range []struct {
		name   string
		method string
		params string
		want   error
	}{
		{"escaped open root", workspaceOpenMethod, `{"r\u006fot":"\u002e./outside"}`, errRootEscape},
		{"empty open root", workspaceOpenMethod, `{"root":""}`, errInvalidParams},
		{"null token", workspaceMethod, `{"op":"list","root":"../outside","token":null}`, errRootEscape},
		{"escaped mutation", workspaceMethod, `{"token":"unknown","other":{"op":"list"},"op":"sta\u0067e"}`, ErrSandboxDowngrade},
		{"invalid op", workspaceMethod, `{"op":false,"root":"../outside"}`, errInvalidParams},
		{"invalid token", workspaceMethod, `{"op":"remove","token":42}`, errInvalidParams},
		{"invalid root", workspaceMethod, `{"op":"remove","token":"unknown","root":[]}`, errInvalidParams},
		{"duplicate op", workspaceMethod, `{"op":"list","\u006fp":"remove"}`, errInvalidParams},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := callMethodErr(t.Context(), local, tc.method, jsontext.Value(tc.params), policy)
			requireRPCErrorCode(t, err, rpcInvalidParams, tc.want)
		})
	}
}

func TestConformance_execServerRefusesStartupWhenSandboxUnavailable(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	orig := execUnavailableCause
	execUnavailableCause = func() string { return "mock sandbox unavailable" }
	t.Cleanup(func() { execUnavailableCause = orig })

	t.Setenv("HOME", t.TempDir())
	t.Setenv(boxEnvironmentKey, strings.Repeat("token-", 8))

	for _, tc := range []struct {
		mode      string
		wantFloor string
	}{
		{mode: string(SandboxWorkspaceWrite), wantFloor: string(SandboxWorkspaceWrite)},
		{mode: string(SandboxReadOnly), wantFloor: string(SandboxReadOnly)},
		{mode: "unknown-mode", wantFloor: string(SandboxReadOnly)},
	} {
		t.Setenv(sandboxModeEnvironment, tc.mode)
		for _, listen := range []string{"stdio://", "ws://127.0.0.1:0"} {
			var stdout bytes.Buffer
			code := ExecServerMain([]string{"--listen", listen, "--root", t.TempDir()}, strings.NewReader(""), &stdout)
			if code != 1 {
				t.Fatalf("mode=%q listen=%q exit=%d, want 1 (out=%q)", tc.mode, listen, code, stdout.String())
			}
			out := stdout.String()
			if !strings.Contains(out, tc.wantFloor) || !strings.Contains(out, "mock sandbox unavailable") {
				t.Fatalf("mode=%q listen=%q diagnostic = %q, want floor %q and cause", tc.mode, listen, out, tc.wantFloor)
			}
		}
	}

	t.Setenv(sandboxModeEnvironment, string(SandboxOff))
	var stdout bytes.Buffer
	code := ExecServerMain([]string{"--listen", "stdio://", "--root", t.TempDir()}, strings.NewReader(""), &stdout)
	if code != 0 {
		t.Fatalf("SandboxOff with unavailable sandbox returned %d (out=%q), want 0", code, stdout.String())
	}
}

func requireInitializeCapabilities(t *testing.T, local *Local) {
	t.Helper()
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveExecRPC(ctx, server, local, trustedExecPolicy())
	}()
	t.Cleanup(func() {
		cancel()
		_ = client.Close()
		<-done
	})
	remote, err := NewRemote(t.Context(), "caps-test", client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	got := remote.Capabilities()
	want := HostCapabilities()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("remote capabilities = %+v, want %+v", got, want)
	}
}

func TestInitializeCapabilitiesWireFields(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps Capabilities
		wire string
	}{
		{
			name: "unavailable",
			caps: Capabilities{Backend: "landlock", UnavailableCause: "missing ABI", NetworkEnforcement: "none"},
			wire: `{"backend":"landlock","available":false,"unavailable_cause":"missing ABI","network_enforcement":"none"}`,
		},
		{
			name: "available",
			caps: Capabilities{
				Backend:            "seatbelt",
				Available:          true,
				Modes:              []SandboxMode{SandboxReadOnly, SandboxWorkspaceWrite, SandboxOff},
				NetworkEnforcement: "full",
				NetworkDetail:      "deny network",
				SocketIsolation:    "unix",
				OuterSandbox:       true,
				OuterSandboxReason: "container",
				Detail:             "host probe",
			},
			wire: `{"backend":"seatbelt","available":true,"modes":["read-only","workspace-write","off"],
				"network_enforcement":"full","network_detail":"deny network","socket_isolation":"unix",
				"outer_sandbox":true,"outer_sandbox_reason":"container","detail":"host probe"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireCapabilityEncoding(t, tc.caps, tc.wire)
			raw := jsontext.Value(`{"environmentInfo":{"executorVersion":"v1"},"capabilities":` + tc.wire + `}`)
			_, got, err := decodeInitializeResult(raw)
			if err != nil || !reflect.DeepEqual(got, tc.caps) {
				t.Fatalf("decoded capabilities = %+v, %v; want %+v", got, err, tc.caps)
			}
		})
	}
}

func requireCapabilityEncoding(t *testing.T, caps Capabilities, wire string) {
	t.Helper()
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		t.Fatal(err)
	}
	if err := writeCapabilities(enc, caps); err != nil {
		t.Fatal(err)
	}
	if err := enc.WriteToken(jsontext.EndObject); err != nil {
		t.Fatal(err)
	}
	got := jsontext.Value(buf.Bytes())
	want := jsontext.Value(`{"capabilities":` + wire + `}`)
	if err := got.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoded capabilities = %s, want %s", got, want)
	}
}

func TestInitializeCapabilitiesDefaultsAndExtensions(t *testing.T) {
	for _, tc := range []struct {
		fields string
		want   Capabilities
	}{
		{``, Capabilities{}},
		{`,"capabilities":null`, Capabilities{}},
		{`,"capabilities":{"backend":null,"available":null,"outer_sandbox":null,"modes":null}`, Capabilities{}},
		{`,"capabilities":{"available":false,"outer_sandbox":false,"modes":[]}`, Capabilities{Modes: []SandboxMode{}}},
		{`,"capabilities":{"extension":{"available":false},"available":true,"modes":["new",null]}`, Capabilities{Available: true, Modes: []SandboxMode{"new", ""}}},
	} {
		raw := jsontext.Value(`{"environmentInfo":{"executorVersion":"v1"}` + tc.fields + `}`)
		version, got, err := decodeInitializeResult(raw)
		if err != nil || version != "v1" || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("initialize %s = %q, %+v, %v; want v1, %+v", raw, version, got, err, tc.want)
		}
	}
}

func TestInitializeCapabilitiesRejectWrongTypes(t *testing.T) {
	for _, wire := range []string{
		`[]`, `{"backend":false}`, `{"available":"false"}`, `{"unavailable_cause":1}`,
		`{"modes":"off"}`, `{"modes":["read-only",false]}`, `{"network_enforcement":[]}`,
		`{"network_detail":{}}`, `{"socket_isolation":true}`, `{"outer_sandbox":1}`,
		`{"outer_sandbox_reason":false}`, `{"detail":42}`,
	} {
		raw := jsontext.Value(`{"environmentInfo":{"executorVersion":"v1"},"capabilities":` + wire + `}`)
		if _, _, err := decodeInitializeResult(raw); err == nil {
			t.Errorf("initialize accepted capabilities %s", wire)
		}
	}
}

func callMethodErr(ctx context.Context, local *Local, method string, params jsontext.Value, policy execPolicy) error {
	_, err := callMethod(ctx, local, method, params, policy)
	return err
}

func requireRPCErrorCode(t *testing.T, err error, wantCode int, wantErr error) {
	t.Helper()
	if err == nil {
		t.Fatalf("call succeeded, want RPC code %d", wantCode)
	}
	code, _ := rpcStatus(err)
	if code != wantCode {
		t.Fatalf("rpcStatus(%v) = %d, want %d", err, code, wantCode)
	}
	if wantErr != nil && !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
}
