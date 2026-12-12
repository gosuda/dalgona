//go:build !windows

package runner

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestExecWS_boxChannelRefusesSandboxOff(t *testing.T) {
	t.Setenv("DALGONA_SANDBOX_MODE", string(SandboxWorkspaceWrite))
	local := newLocalContractRunner(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("downgrade-token-", 3)
	done := make(chan error, 1)
	go func() {
		done <- serveExecWSOptions(t.Context(), listener, execWSOptions{local: local.(*Local), token: token})
	}()
	t.Cleanup(func() { stopContractServer(t, listener, done) })
	header := http.Header{"Authorization": []string{"Bearer " + token}}
	ws, _, err := websocket.Dial(t.Context(), "ws://"+listener.Addr().String()+"/", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	conn := websocket.NetConn(t.Context(), ws, websocket.MessageText)
	remote, err := NewRemote(t.Context(), "boxtest", conn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	err = remote.Start(t.Context(), ProcessSpec{ID: "escape", Argv: []string{"sh", "-c", "echo hi"}})
	if !errors.Is(err, ErrSandboxDowngrade) {
		t.Fatalf("sandbox-off over box channel accepted, err = %v", err)
	}
	if _, err := local.Read(t.Context(), "escape", 0); !errors.Is(err, ErrProcessNotFound) {
		t.Fatalf("downgraded process started, read err = %v", err)
	}
}

func dialTestExecWS(t *testing.T, opts execWSOptions) *Remote {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	opts.token = strings.Repeat("root-alias-token-", 3)
	done := make(chan error, 1)
	go func() { done <- serveExecWSOptions(t.Context(), listener, opts) }()
	t.Cleanup(func() { stopContractServer(t, listener, done) })
	header := http.Header{"Authorization": []string{"Bearer " + opts.token}}
	ws, _, err := websocket.Dial(t.Context(), "ws://"+listener.Addr().String()+"/", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	conn := websocket.NetConn(t.Context(), ws, websocket.MessageText)
	remote, err := NewRemote(t.Context(), "alias-box", conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	return remote
}

func TestExecServerPreservesRootSymlinkAlias(t *testing.T) {
	base := t.TempDir()
	realWorkspace := filepath.Join(base, "data", "workspace")
	if err := os.MkdirAll(realWorkspace, 0o700); err != nil {
		t.Fatal(err)
	}
	aliasWorkspace := filepath.Join(base, "workspace")
	if err := os.Symlink(realWorkspace, aliasWorkspace); err != nil {
		t.Fatal(err)
	}
	local, err := NewLocal(filepath.Join(base, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	remote := dialTestExecWS(t, execWSOptions{local: local, floor: SandboxOff, root: aliasWorkspace})
	aliasFile := filepath.Join(aliasWorkspace, "hello.txt")
	if err = remote.WriteFile(t.Context(), aliasFile, []byte("ok"), 0o600); err != nil {
		t.Fatalf("WriteFile through alias root failed: %v", err)
	}
	if err = remote.Start(t.Context(), ProcessSpec{ID: "p-alias", Argv: []string{"sh", "-c", "pwd"}, Dir: aliasWorkspace}); err != nil {
		t.Fatalf("Start in alias root failed: %v", err)
	}
	escapeFile := filepath.Join(base, "outside.txt")
	if err = remote.WriteFile(t.Context(), escapeFile, []byte("nope"), 0o600); err == nil || !strings.Contains(err.Error(), "escapes exec-server root") {
		t.Fatalf("WriteFile outside root err = %v, want escapes exec-server root", err)
	}
}

func TestExecServerReadsRecordedProcessOutput(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	runsDir := filepath.Join(base, "runs")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	local, err := NewLocal(runsDir)
	if err != nil {
		t.Fatal(err)
	}
	remote := dialTestExecWS(t, execWSOptions{local: local, floor: SandboxOff, root: workspace, runsRoot: runsDir})
	const prefix = 64 << 10
	if err = remote.Start(t.Context(), ProcessSpec{ID: "p-runs", Argv: []string{"sh", "-c", "printf '%065536dhello' 0"}, Dir: workspace}); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	out, err := waitRemoteProcessExit(t, remote, "p-runs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = remote.Stat(t.Context(), out.Path); err != nil {
		t.Fatalf("Stat on runner output path %s failed: %v", out.Path, err)
	}
	data, next, err := remote.ReadFilePage(t.Context(), out.Path, prefix+1, 3)
	if err != nil || string(data) != "ell" || next != prefix+4 {
		t.Fatalf("output page = %q, %d, %v, want ell at next %d", data, next, err, prefix+4)
	}
	assertRunOutputIsReadOnly(t, remote, base, out.Path)
}

func assertRunOutputIsReadOnly(t *testing.T, remote *Remote, base, output string) {
	t.Helper()
	_, dirErr := remote.ReadDir(t.Context(), filepath.Dir(output))
	assertRootEscapeErr(t, "list process directory", dirErr)
	assertRootEscapeErr(t, "remove output", remote.Remove(t.Context(), output))
	assertRunReadBlocked(t, remote, filepath.Join(filepath.Dir(output), "pid"))
	outside := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertRunReadBlocked(t, remote, outside)
	if err := os.Symlink(base, filepath.Join(base, "workspace", "escape")); err != nil {
		t.Fatal(err)
	}
	assertRunReadBlocked(t, remote, filepath.Join("escape", "secret.txt"))
	assertRunOutputLinksBlocked(t, remote, output, outside)
}

func assertRunOutputLinksBlocked(t *testing.T, remote *Remote, output, outside string) {
	t.Helper()
	runs := filepath.Dir(filepath.Dir(output))
	unrecorded := filepath.Join(runs, "unrecorded")
	if err := os.Mkdir(unrecorded, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(unrecorded, "out")
	if err := os.WriteFile(path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertRunReadBlocked(t, remote, path)
	if err := os.Symlink(filepath.Base(filepath.Dir(output)), filepath.Join(runs, "alias")); err != nil {
		t.Fatal(err)
	}
	assertRunReadBlocked(t, remote, filepath.Join(runs, "alias", "out"))
	if err := os.Remove(output); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, output); err != nil {
		t.Fatal(err)
	}
	assertRunReadBlocked(t, remote, output)
}

func assertRunReadBlocked(t *testing.T, remote *Remote, path string) {
	t.Helper()
	_, statErr := remote.Stat(t.Context(), path)
	assertRootEscapeErr(t, "Stat "+path, statErr)
	_, readErr := remote.ReadFile(t.Context(), path)
	assertRootEscapeErr(t, "ReadFile "+path, readErr)
}

func assertRootEscapeErr(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "escapes exec-server root") {
		t.Fatalf("%s err = %v, want escapes exec-server root", label, err)
	}
}

func waitRemoteProcessExit(t *testing.T, remote *Remote, id string) (Output, error) {
	t.Helper()
	for {
		out, err := remote.Read(t.Context(), id, 0)
		if err != nil {
			return Output{}, err
		}
		if out.Exit != nil && out.Path != "" {
			return out, nil
		}
	}
}
