package runner

import (
	"bufio"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func remoteWorkspacePair(t *testing.T) (*Local, *Remote) {
	t.Helper()
	box, err := NewLocal(filepath.Join(t.TempDir(), "runs"))
	if err != nil {
		t.Fatal(err)
	}
	serverEnd, clientEnd := net.Pipe()
	go func() { _ = Serve(t.Context(), serverEnd, box) }()
	remote, err := NewRemote(t.Context(), "box-test", clientEnd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	return box, remote
}

func remoteWorkspaceSession(t *testing.T, remote *Remote, root string) WorkspaceHandle {
	t.Helper()
	session, err := remote.OpenWorkspace(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func fillWorkspaceDir(t *testing.T, dir string, count int) {
	t.Helper()
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for index := range count {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%05d", index)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func remoteErrorFixture(t *testing.T, root string) {
	t.Helper()
	writeWorkspaceFile(t, root, "a.txt", "alpha\n")
	writeWorkspaceFile(t, root, "b.txt", "beta\n")
	fillWorkspaceDir(t, filepath.Join(root, "full"), 1)
	writeWorkspaceFile(t, root, ".dalgona-upload-fixture", "staged")
}

type remoteErrorCase struct {
	name string
	req  WorkspaceRequest
	want error
	code int
}

func (tc remoteErrorCase) require(t *testing.T, via Workspace) {
	t.Helper()
	if _, err := via.Workspace(t.Context(), tc.req); !errors.Is(err, tc.want) {
		t.Fatalf("%T: error %v, want errors.Is %v", via, err, tc.want)
	}
}

func TestRemoteWorkspacePreservesRunnerErrors(t *testing.T) {
	box, remote := remoteWorkspacePair(t)
	root := t.TempDir()
	remoteErrorFixture(t, root)
	session := remoteWorkspaceSession(t, remote, root)
	cases := []remoteErrorCase{
		{"wrong kind", WorkspaceRequest{Op: WorkspaceRead, Path: "full"}, ErrWorkspaceKind, -32004},
		{"existing destination", WorkspaceRequest{Op: WorkspaceRename, Path: "a.txt", To: "b.txt", Expected: workspaceRevision(t, box, root, "a.txt")}, ErrWorkspaceExists, -32005},
		{"root refused", WorkspaceRequest{Op: WorkspaceRemove, Path: "", Expected: "any"}, ErrWorkspaceRoot, -32006},
		{"staging offset", WorkspaceRequest{Op: WorkspaceStage, Path: "c.txt", Staging: ".dalgona-upload-fixture", Offset: 99, Data: []byte("x")}, ErrWorkspaceOffset, -32009},
		{"nonempty directory", WorkspaceRequest{Op: WorkspaceRemove, Path: "full", Expected: workspaceRevision(t, box, root, "full")}, ErrWorkspaceNotEmpty, -32010},
		{"malformed request", WorkspaceRequest{Op: "bogus"}, ErrWorkspaceRequest, -32011},
		{"missing file", WorkspaceRequest{Op: WorkspaceStat, Path: "absent.txt"}, fs.ErrNotExist, -32002},
		{"missing pin", WorkspaceRequest{Op: WorkspaceStat, Token: "0000"}, ErrWorkspaceChanged, -32012},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.require(t, rootedWorkspace{remote: remote, root: root})
			if tc.req.Token == "" {
				tc.require(t, session)
			}
			if got := wireWorkspaceErrorCode(t, root, tc.req); got != tc.code {
				t.Fatalf("wire error code %d, want %d", got, tc.code)
			}
		})
	}
	for _, name := range []string{"a.txt", "b.txt", "full/f00000", ".dalgona-upload-fixture"} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err != nil {
			t.Fatalf("a refused request changed %s: %v", name, err)
		}
	}
}

func wireWorkspaceErrorCode(t *testing.T, root string, req WorkspaceRequest) int {
	t.Helper()
	box, err := NewLocal(filepath.Join(t.TempDir(), "runs"))
	if err != nil {
		t.Fatal(err)
	}
	serverEnd, clientEnd := net.Pipe()
	go func() { _ = Serve(t.Context(), serverEnd, box) }()
	defer func() { _ = clientEnd.Close() }()
	req.Root = root
	params, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"jsonrpc":"2.0","id":1,"method":"workspace/call","params":` + string(params) + "}\n"
	go func() { _, _ = clientEnd.Write([]byte(line)) }()
	reply, err := readLimitedLine(bufio.NewReader(clientEnd), maxRPCLine)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := parseRPC(reply)
	if err != nil || !msg.hasErr {
		t.Fatalf("reply %s is not an error response (%v)", reply, err)
	}
	return msg.errCode
}

type rootedWorkspace struct {
	remote *Remote
	root   string
}

func (w rootedWorkspace) Workspace(ctx context.Context, req WorkspaceRequest) (WorkspaceResult, error) {
	req.Root = w.root
	return w.remote.Workspace(ctx, req)
}

func TestRemoteWorkspacePreservesEscape(t *testing.T) {
	box, remote := remoteWorkspacePair(t)
	root := t.TempDir()
	outside := t.TempDir()
	writeWorkspaceFile(t, outside, "secret.txt", "secret")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	session := remoteWorkspaceSession(t, remote, root)
	result, err := session.Workspace(t.Context(), WorkspaceRequest{Op: WorkspaceRead, Path: "escape/secret.txt"})
	if !errors.Is(err, ErrWorkspaceEscape) {
		t.Fatalf("read through an escaping symlink = %q, %v; want ErrWorkspaceEscape", result.Data, err)
	}
	writeWorkspaceFile(t, root, "a.txt", "alpha\n")
	revision := workspaceRevision(t, box, root, "a.txt")
	for _, replace := range []bool{false, true} {
		rename := WorkspaceRequest{Op: WorkspaceRename, Path: "a.txt", To: "escape/moved.txt", Expected: revision, Replace: replace}
		if _, renameErr := session.Workspace(t.Context(), rename); !errors.Is(renameErr, ErrWorkspaceEscape) {
			t.Fatalf("rename through an escaping symlink with replace %v = %v, want ErrWorkspaceEscape", replace, renameErr)
		}
	}
	if _, statErr := os.Lstat(filepath.Join(outside, "moved.txt")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("a refused rename reached the directory outside the root: %v", statErr)
	}
	if got := wireWorkspaceErrorCode(t, root, WorkspaceRequest{Op: WorkspaceRead, Path: "escape/secret.txt"}); got != -32003 {
		t.Fatalf("wire error code %d, want -32003", got)
	}
}

func TestRemoteWorkspacePreservesStaleRevision(t *testing.T) {
	box, remote := remoteWorkspacePair(t)
	root := t.TempDir()
	writeWorkspaceFile(t, root, "a.txt", "alpha\n")
	current := workspaceRevision(t, box, root, "a.txt")
	session := remoteWorkspaceSession(t, remote, root)
	_, err := session.Workspace(t.Context(), WorkspaceRequest{Op: WorkspaceRemove, Path: "a.txt", Expected: "stale"})
	stale, ok := errors.AsType[*StaleRevisionError](err)
	if !ok {
		t.Fatalf("remove at a stale revision = %v, want a StaleRevisionError", err)
	}
	if stale.Current != current {
		t.Fatalf("stale revision current = %q, want %q", stale.Current, current)
	}
	if got := wireWorkspaceErrorCode(t, root, WorkspaceRequest{Op: WorkspaceRemove, Path: "a.txt", Expected: "stale"}); got != -32008 {
		t.Fatalf("wire error code %d, want -32008", got)
	}
	if content, readErr := os.ReadFile(filepath.Join(root, "a.txt")); readErr != nil || string(content) != "alpha\n" {
		t.Fatalf("a refused remove changed the file to %q (%v)", content, readErr)
	}
}

func TestRemoteWorkspaceListLimit(t *testing.T) {
	_, remote := remoteWorkspacePair(t)
	root := t.TempDir()
	fillWorkspaceDir(t, filepath.Join(root, "big"), 10000)
	session := remoteWorkspaceSession(t, remote, root)
	listed, err := session.Workspace(t.Context(), WorkspaceRequest{Op: WorkspaceList, Path: "big"})
	if err != nil {
		t.Fatalf("list of 10000 entries: %v", err)
	}
	if len(listed.Entries) != 10000 || listed.Entries[0].Name != "f00000" || listed.Entries[9999].Name != "f09999" {
		t.Fatalf("list of 10000 entries returned %d entries", len(listed.Entries))
	}
	writeWorkspaceFile(t, root, "big/overflow", "")
	if _, err := session.Workspace(t.Context(), WorkspaceRequest{Op: WorkspaceList, Path: "big"}); !errors.Is(err, ErrWorkspaceLimit) {
		t.Fatalf("list of 10001 entries = %v, want ErrWorkspaceLimit", err)
	}
	if got := wireWorkspaceErrorCode(t, root, WorkspaceRequest{Op: WorkspaceList, Path: "big"}); got != -32007 {
		t.Fatalf("wire error code %d, want -32007", got)
	}
}

func TestRemoteWorkspaceClosedPinReportsChanged(t *testing.T) {
	_, remote := remoteWorkspacePair(t)
	root := t.TempDir()
	session := remoteWorkspaceSession(t, remote, root)
	if err := session.VerifyExec(t.Context()); err != nil {
		t.Fatalf("VerifyExec on an open pin: %v", err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Workspace(t.Context(), WorkspaceRequest{Op: WorkspaceStat, Path: ""}); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("stat on a closed pin = %v, want ErrWorkspaceChanged", err)
	}
	if err := session.VerifyExec(t.Context()); !errors.Is(err, ErrWorkspaceChanged) {
		t.Fatalf("VerifyExec on a closed pin = %v, want ErrWorkspaceChanged", err)
	}
}

func serveRefusingOpen(conn net.Conn, box *Local, code int, text string) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	writer := rpcWriter{w: conn, mu: &sync.Mutex{}}
	for {
		line, readErr := readLimitedLine(reader, maxRPCLine)
		if readErr != nil {
			return
		}
		msg, parseErr := parseRPC(line)
		if parseErr != nil {
			continue
		}
		if msg.method == "workspace/open" {
			_ = writeRPCError(writer, msg.id, code, text)
			continue
		}
		_ = scriptedAnswer(writer, box, msg)
	}
}

func scriptedAnswer(writer rpcWriter, box *Local, msg rpcMessage) error {
	result, callErr := callMethod(context.Background(), box, msg.method, msg.params, trustedExecPolicy())
	if callErr != nil {
		code, text := rpcStatus(callErr)
		return writeRPCError(writer, msg.id, code, text)
	}
	return writeRPCResult(writer, msg.id, result)
}

func refusingOpenRemote(t *testing.T, code int, text string) *Remote {
	t.Helper()
	box, err := NewLocal(filepath.Join(t.TempDir(), "runs"))
	if err != nil {
		t.Fatal(err)
	}
	serverEnd, clientEnd := net.Pipe()
	go serveRefusingOpen(serverEnd, box, code, text)
	remote, err := NewRemote(t.Context(), "box-test", clientEnd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	return remote
}

func TestRemoteOpenWorkspaceReportsUnsupported(t *testing.T) {
	refusals := []struct {
		name string
		code int
		text string
	}{
		{"unsupported code", -32013, "runner: workspace pinning not supported"},
		{"unknown method", -32601, "method not found"},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			remote := refusingOpenRemote(t, refusal.code, refusal.text)
			if _, err := remote.OpenWorkspace(t.Context(), t.TempDir()); !errors.Is(err, ErrWorkspaceUnsupported) {
				t.Fatalf("OpenWorkspace = %v, want ErrWorkspaceUnsupported", err)
			}
		})
	}
}
