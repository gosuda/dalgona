package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/registry"
)

const (
	boxFixtureEnvironment = "DALGONA_BOX_FIXTURE"
	boxHome               = "/home/box"
	boxWorkspace          = "/workspace"
	boxWait               = 60 * time.Second
)

type bwrapBox struct {
	bwrap, exe, dir string
	logs            *lockedBuffer
	mu              sync.Mutex
	boxes           map[string]bool
}

var _ sandboxsvc.Service = (*bwrapBox)(nil)

func boxSupport() (string, string) {
	if runtime.GOOS != "linux" {
		return "", "the daemon-in-box fixture builds its box with Linux bubblewrap; this host runs " + runtime.GOOS
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return "", "bubblewrap (bwrap) is not on PATH; install it to run the daemon-in-box fixture"
	}
	out, err := exec.Command(bwrap, "--die-with-parent", "--unshare-all", "--ro-bind", "/", "/", "true").CombinedOutput()
	if err != nil {
		return "", fmt.Sprintf("bwrap cannot make a box on this host (%v): %s", err, bytes.TrimSpace(out))
	}
	return bwrap, ""
}

func newBwrapBox(t *testing.T) *bwrapBox {
	t.Helper()
	bwrap, reason := boxSupport()
	if reason != "" {
		t.Skip(reason)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	box := &bwrapBox{bwrap: bwrap, exe: exe, dir: t.TempDir(), logs: &lockedBuffer{}, boxes: map[string]bool{}}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("box output:\n%s", box.logs.String())
		}
	})
	return box
}

func (b *bwrapBox) root(id string) string { return filepath.Join(b.dir, id) }

func (b *bwrapBox) known(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.boxes[id] {
		return fmt.Errorf("bwrap box: unknown box %s: %w", id, sandboxsvc.ErrGone)
	}
	return nil
}

func (b *bwrapBox) Create(_ context.Context, spec sandboxsvc.Spec) (string, error) {
	root := b.root(spec.Name)
	state := filepath.Join(root, "home", ".dalgona")
	for _, dir := range []string{filepath.Join(state, "bin"), filepath.Join(root, "workspace")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("bwrap box: %w", err)
		}
	}
	if err := os.WriteFile(filepath.Join(state, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		return "", fmt.Errorf("bwrap box: %w", err)
	}
	b.mu.Lock()
	b.boxes[spec.Name] = true
	b.mu.Unlock()
	return spec.Name, nil
}

func (b *bwrapBox) Attach(_ context.Context, id string) (string, error) {
	if err := b.known(id); err != nil {
		return "", err
	}
	return id, nil
}

func (b *bwrapBox) Destroy(_ context.Context, id string) error {
	if err := b.known(id); err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.boxes, id)
	b.mu.Unlock()
	return os.RemoveAll(b.root(id))
}

func (b *bwrapBox) Connect(_ context.Context, id string, endpoint sandboxsvc.Endpoint) (io.ReadWriteCloser, error) {
	if err := b.known(id); err != nil {
		return nil, err
	}
	root := b.root(id)
	args := []string{
		"--die-with-parent", "--unshare-all", "--new-session",
		"--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/bin", "/bin", "--ro-bind-try", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64", "--ro-bind-try", "/etc", "/etc",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		"--bind", filepath.Join(root, "home"), boxHome,
		"--bind", filepath.Join(root, "workspace"), boxWorkspace,
		"--ro-bind", b.exe, boxHome + "/.dalgona/bin/dalgona",
		"--chdir", boxWorkspace, "--",
	}
	cmd := exec.Command(b.bwrap, append(args, endpoint.Argv()...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + boxHome, boxFixtureEnvironment + "=1"}
	cmd.Stderr = b.logs
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("bwrap box: %w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("bwrap box: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("bwrap box: start %s: %w", id, err)
	}
	return &boxStream{cmd: cmd, in: in, out: out}, nil
}

type boxStream struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  io.ReadCloser
	once sync.Once
}

func (s *boxStream) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *boxStream) Write(p []byte) (int, error) { return s.in.Write(p) }
func (s *boxStream) CloseWrite() error           { return s.in.Close() }

func (s *boxStream) Close() error {
	s.once.Do(func() {
		_ = s.in.Close()
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	})
	return nil
}

type boxClient struct{}

func (boxClient) Notification(string, jsontext.Value) {}

func (boxClient) Request(_ context.Context, method string, params jsontext.Value) (any, error) {
	var header struct {
		Method string `json:"method"`
	}
	if method != rpc.MethodRequest || json.Unmarshal(params, &header) != nil || header.Method != "dalgona/workspace/requestPermission" {
		return nil, fmt.Errorf("the box fixture answers only workspace permission requests, not %s %s", method, params)
	}
	return map[string]string{"decision": "allowOnce"}, nil
}

type boxFiles struct {
	t         *testing.T
	ctx       context.Context
	peer      *rpc.Conn
	workspace string
}

type boxMetadata struct {
	Size     string `json:"size"`
	Revision string `json:"revision"`
}

func (f boxFiles) call(method string, params map[string]any, out any) error {
	return f.peer.Call(f.ctx, method, params, out)
}

func (f boxFiles) must(method string, params map[string]any, out any) {
	f.t.Helper()
	if err := f.call(method, params, out); err != nil {
		f.t.Fatalf("%s: %v", method, err)
	}
}

func (f boxFiles) write(rel, expected string, data []byte) (boxMetadata, error) {
	sum := sha256.Sum256(data)
	var begun struct {
		UploadID string `json:"uploadId"`
	}
	begin := map[string]any{
		"stage": "begin", "workspaceId": f.workspace, "path": rel, "expectedRevision": expected,
		"total": rpc.FormatDecimal(uint64(len(data))), "digest": hex.EncodeToString(sum[:]), "operationId": rpc.NewOperationID(),
	}
	if err := f.call("dalgona/workspace/write", begin, &begun); err != nil {
		return boxMetadata{}, err
	}
	chunk := map[string]any{"stage": "chunk", "uploadId": begun.UploadID, "offset": "0", "dataBase64": base64.StdEncoding.EncodeToString(data)}
	if err := f.call("dalgona/workspace/write", chunk, nil); err != nil {
		return boxMetadata{}, err
	}
	var committed struct {
		Metadata boxMetadata `json:"metadata"`
	}
	err := f.call("dalgona/workspace/write", map[string]any{"stage": "commit", "uploadId": begun.UploadID, "operationId": rpc.NewOperationID()}, &committed)
	return committed.Metadata, err
}

func (f boxFiles) stat(rel string) boxMetadata {
	f.t.Helper()
	var metadata boxMetadata
	f.must("dalgona/workspace/stat", map[string]any{"workspaceId": f.workspace, "path": rel}, &metadata)
	return metadata
}

func (f boxFiles) read(rel string) ([]byte, error) {
	var chunk struct {
		DataBase64 []byte `json:"dataBase64"`
	}
	err := f.call("dalgona/workspace/read", map[string]any{"workspaceId": f.workspace, "path": rel}, &chunk)
	return chunk.DataBase64, err
}

func requireBoxRefusal(t *testing.T, err error, want rpc.ErrorKind) rpc.ErrorData {
	t.Helper()
	data, native := rpc.ErrorDataOf(err)
	if !native || data.Kind != want {
		t.Fatalf("error = %v, want native kind %s", err, want)
	}
	return data
}

func bridgedDaemon(t *testing.T, box *bwrapBox, id string) *rpc.Conn {
	t.Helper()
	cfg := config.Config{Home: t.TempDir(), Remotes: map[string]config.RemoteSpec{"box": {Service: "bwrap", BoxID: id}}}
	services := registry.New(registry.Options{Build: func(context.Context, config.RunnerSpec) (sandboxsvc.Service, error) { return box, nil }})
	conn, err := client.NewRemotes(cfg, services).Bridge(t.Context(), "box")
	if err != nil {
		t.Fatalf("bridge into the box: %v", err)
	}
	peer := rpc.Dial(t.Context(), conn, boxClient{})
	t.Cleanup(func() {
		_ = peer.Close()
		_ = conn.Close()
	})
	return peer
}

func openBoxWorkspace(t *testing.T, ctx context.Context, peer *rpc.Conn) boxFiles {
	t.Helper()
	capability := &rpc.InitializeCapabilities{DalgonaNative: &rpc.NativeCapability{Version: rpc.NativeVersion, Delivery: rpc.NativeDelivery}}
	var initialized rpc.InitializeResult
	if err := peer.Initialize(ctx, rpc.InitializeParams{ClientInfo: rpc.ClientInfo{Name: "box-fixture"}, Capabilities: capability}, &initialized); err != nil {
		t.Fatalf("initialize the daemon in the box: %v", err)
	}
	files := boxFiles{t: t, ctx: ctx, peer: peer}
	var started rpc.ThreadStartResponse
	files.must("thread/start", map[string]any{"cwd": boxWorkspace}, &started)
	var opened struct {
		WorkspaceID string `json:"workspaceId"`
		Root        string `json:"root"`
		PathStyle   string `json:"pathStyle"`
	}
	files.must("dalgona/workspace/open", map[string]any{"threadId": started.Thread.ID, "root": "cwd", "rights": []string{"read", "write"}, "operationId": rpc.NewOperationID()}, &opened)
	if opened.Root != boxWorkspace || opened.PathStyle != "posix" {
		t.Fatalf("workspace/open = %+v, want the box root %s with posix paths", opened, boxWorkspace)
	}
	files.workspace = opened.WorkspaceID
	return files
}

func TestCloudUpProvisionsOnlyTheBoxHomeOnOptIn(t *testing.T) {
	box := newBwrapBox(t)
	ctx, cancel := context.WithTimeout(t.Context(), boxWait)
	defer cancel()
	id, err := box.Create(ctx, sandboxsvc.Spec{Name: "dalgona-remote-box"})
	if err != nil {
		t.Fatal(err)
	}
	root := box.root(id)
	if err := os.WriteFile(filepath.Join(root, "workspace", ".dalgona-baseline"), []byte("seeded"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Home: t.TempDir(), Remotes: map[string]config.RemoteSpec{"box": {Service: "bwrap", BoxID: id}}}
	services := registry.New(registry.Options{Build: func(context.Context, config.RunnerSpec) (sandboxsvc.Service, error) { return box, nil }})
	remotes := client.NewRemotes(cfg, services)
	const data = "{\n  \"fixture\": []\n}\n"
	if err := os.WriteFile(filepath.Join(cfg.Home, "auth.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "home", ".dalgona", "auth.json")
	req := client.CloudUpRequest{CloudRequest: client.CloudRequest{Endpoint: "box"}, Workspace: t.TempDir()}
	if _, err := remotes.CloudUp(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("box auth before opt-in: %v, want no file", err)
	}
	req.CopyAuth = true
	if _, err := remotes.CloudUp(ctx, req); err != nil {
		t.Fatal(err)
	}
	requireBoxAuthContained(t, ctx, box, id)
	requireBoxFile(t, target, data)
	requirePrivateBoxFile(t, target)
}

func requirePrivateBoxFile(t *testing.T, target string) {
	t.Helper()
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("box auth: %v, %v, want a regular file with mode 0600", info, err)
	}
}

func requireBoxAuthContained(t *testing.T, ctx context.Context, box *bwrapBox, id string) {
	t.Helper()
	stream, err := box.Connect(ctx, id, sandboxsvc.ExecServer)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := runner.NewRemote(ctx, id, stream)
	if err != nil {
		_ = stream.Close()
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	if err := remote.WriteFile(ctx, boxHome+"/.dalgona/auth.json", []byte("replacement"), 0o600); err == nil {
		t.Fatal("the workspace exec server overwrote box auth")
	}
}

func TestDaemonInBoxFileOperationsCrossTheBoxBridge(t *testing.T) {
	box := newBwrapBox(t)
	ctx, cancel := context.WithTimeout(t.Context(), boxWait)
	defer cancel()
	id, err := box.Create(ctx, sandboxsvc.Spec{Name: "dalgona-remote-box"})
	if err != nil {
		t.Fatal(err)
	}
	files := openBoxWorkspace(t, ctx, bridgedDaemon(t, box, id))
	storage := filepath.Join(box.root(id), "workspace")
	created := checkBoxCreate(t, files, storage)
	current := checkBoxStaleWrite(t, files, storage, created)
	checkBoxEscape(t, files, box.root(id), current)
}

func checkBoxCreate(t *testing.T, files boxFiles, storage string) boxMetadata {
	t.Helper()
	created, err := files.write("a.txt", runner.WorkspaceAbsent, []byte("box"))
	if err != nil {
		t.Fatalf("create a.txt in the box: %v", err)
	}
	requireBoxFile(t, filepath.Join(storage, "a.txt"), "box")
	if _, statErr := os.Lstat(filepath.Join(boxWorkspace, "a.txt")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the box path %s/a.txt resolved on the client host: %v", boxWorkspace, statErr)
	}
	if got := files.stat("a.txt"); got.Revision != created.Revision || got.Size != "3" {
		t.Fatalf("stat = %+v, want the committed revision %s and size 3", got, created.Revision)
	}
	if data, readErr := files.read("a.txt"); readErr != nil || string(data) != "box" {
		t.Fatalf("read = %q, %v; want box", data, readErr)
	}
	return created
}

func checkBoxStaleWrite(t *testing.T, files boxFiles, storage string, created boxMetadata) boxMetadata {
	t.Helper()
	if err := os.WriteFile(filepath.Join(storage, "a.txt"), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	current := files.stat("a.txt")
	_, err := files.write("a.txt", created.Revision, []byte("stale"))
	if data := requireBoxRefusal(t, err, rpc.ErrorStaleRevision); data.CurrentRevision != current.Revision {
		t.Fatalf("stale write reported revision %q, want %q", data.CurrentRevision, current.Revision)
	}
	requireBoxFile(t, filepath.Join(storage, "a.txt"), "other")
	return current
}

func checkBoxEscape(t *testing.T, files boxFiles, root string, current boxMetadata) {
	t.Helper()
	if err := os.Symlink(boxHome, filepath.Join(root, "workspace", "escape")); err != nil {
		t.Fatal(err)
	}
	_, err := files.read("escape/.dalgona/config.toml")
	requireBoxRefusal(t, err, rpc.ErrorPermissionDenied)
	_, err = files.read("../home/box/.dalgona/config.toml")
	requireBoxRefusal(t, err, rpc.ErrorInvalidParams)
	_, err = files.write("escape/.dalgona/config.toml", current.Revision, []byte("owned"))
	requireBoxRefusal(t, err, rpc.ErrorPermissionDenied)
	requireBoxFile(t, filepath.Join(root, "home", ".dalgona", "config.toml"), "model = \"openai/gpt-test\"\n")
}

func requireBoxFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s holds %q (%v), want %q", path, got, err, want)
	}
}
