package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

type execPolicy struct {
	floor    SandboxMode
	root     string
	runsRoot string
}

var errRootEscape = rpcStatusError{code: rpcInvalidParams, msg: "runner: path escapes exec-server root"}

func trustedExecPolicy() execPolicy { return execPolicy{} }

func serveExecRPC(ctx context.Context, conn io.ReadWriteCloser, local *Local, policy execPolicy) error {
	closeConn := sync.OnceFunc(func() { _ = conn.Close() })
	stop := context.AfterFunc(ctx, closeConn)
	defer stop()
	defer closeConn()
	pinnedCtx, pins := contextWithPinTable(ctx)
	defer pins.closeAll()
	reader := bufio.NewReaderSize(conn, 32<<10)
	writer := rpcWriter{w: conn, mu: &sync.Mutex{}}
	for {
		line, err := readLimitedLine(reader, maxRPCLine)
		if err != nil {
			return serveReadError(ctx, err)
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := dispatchRPC(pinnedCtx, writer, local, line, policy); err != nil {
			return err
		}
	}
}

func serveReadError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func dispatchRPC(ctx context.Context, writer rpcWriter, local *Local, line []byte, policy execPolicy) error {
	msg, err := parseRPC(line)
	if err != nil {
		return writeRPCError(writer, nil, rpcParseError, "parse error")
	}
	if msg.method == "" {
		return nil
	}
	result, err := callMethod(ctx, local, msg.method, msg.params, policy)
	if !msg.hasID {
		return nil
	}
	if err != nil {
		code, text := rpcStatus(err)
		return writeRPCError(writer, msg.id, code, text)
	}
	return writeRPCResult(writer, msg.id, result)
}

func callMethod(ctx context.Context, local *Local, method string, params jsontext.Value, policy execPolicy) (jsontext.Value, error) {
	if err := checkExecPolicy(method, params, policy); err != nil {
		if errors.Is(err, errRootEscape) && policy.runsRoot != "" && (method == "fs/readFile" || method == "fs/getMetadata") {
			return rpcRunOutput(ctx, policy.runsRoot, method, params)
		}
		return nil, err
	}
	handler, ok := rpcMethods[method]
	if !ok {
		return nil, errMethodNotFound
	}
	return handler(ctx, local, params)
}

func sandboxModeRank(mode SandboxMode) (int, bool) {
	switch mode {
	case SandboxOff:
		return 0, true
	case SandboxWorkspaceWrite:
		return 1, true
	case SandboxReadOnly:
		return 2, true
	}
	return 0, false
}

func meetsSandboxFloor(requested, floor SandboxMode) bool {
	if floor == "" || floor == SandboxOff {
		return true
	}
	reqRank, reqOK := sandboxModeRank(requested)
	floorRank, floorOK := sandboxModeRank(floor)
	return reqOK && floorOK && reqRank >= floorRank
}

var policyCheckers = map[string]func(jsontext.Value, execPolicy) error{
	"process/start":    checkProcessStartPolicy,
	"terminal/open":    checkTerminalOpenPolicy,
	"fs/writeFile":     mutatingFSChecker(decodeWritePath),
	"fs/rename":        checkRenamePolicy,
	"fs/remove":        mutatingFSChecker(requirePath),
	"fs/readFile":      readOnlyFSChecker(decodeReadFilePath),
	"fs/getMetadata":   readOnlyFSChecker(requirePath),
	"fs/readDirectory": readOnlyFSChecker(requirePath),
	"workspace/open":   checkWorkspaceOpenPolicy,
	"workspace/call":   checkWorkspaceCallPolicy,
}

func checkExecPolicy(method string, params jsontext.Value, policy execPolicy) error {
	if check, ok := policyCheckers[method]; ok {
		return check(params, policy)
	}
	return nil
}

func mutatingFSChecker(extract func(jsontext.Value) (string, error)) func(jsontext.Value, execPolicy) error {
	return func(params jsontext.Value, policy execPolicy) error {
		return checkMutatingFSPath(params, policy, extract)
	}
}

func readOnlyFSChecker(extract func(jsontext.Value) (string, error)) func(jsontext.Value, execPolicy) error {
	return func(params jsontext.Value, policy execPolicy) error {
		return checkReadOnlyFSPath(params, policy, extract)
	}
}

func checkWorkspaceOpenPolicy(params jsontext.Value, policy execPolicy) error {
	if policy.root == "" {
		return nil
	}
	fields, err := paramsFields(params)
	if err != nil {
		return err
	}
	root, err := fieldString(fields, "root")
	if err != nil || root == "" {
		return errInvalidParams
	}
	return clampPathInsideRoot(policy.root, root)
}

func checkWorkspaceCallPolicy(params jsontext.Value, policy execPolicy) error {
	if policy.floor == "" && policy.root == "" {
		return nil
	}
	req, err := decodeWorkspacePolicyFields(params)
	if err != nil {
		return err
	}
	if policy.floor == SandboxReadOnly && req.Op.mutates() {
		return ErrSandboxDowngrade
	}
	if policy.root != "" && req.Token == "" {
		return clampPathInsideRoot(policy.root, req.Root)
	}
	return nil
}

func decodeWorkspacePolicyFields(params jsontext.Value) (WorkspaceRequest, error) {
	fields, err := paramsFields(params)
	if err != nil {
		return WorkspaceRequest{}, err
	}
	op, err := optionalString(fields, "op")
	if err != nil {
		return WorkspaceRequest{}, err
	}
	root, err := optionalString(fields, "root")
	if err != nil {
		return WorkspaceRequest{}, err
	}
	token, err := optionalString(fields, "token")
	if err != nil {
		return WorkspaceRequest{}, err
	}
	return WorkspaceRequest{Op: WorkspaceOp(op), Root: root, Token: token}, nil
}

func checkProcessStartPolicy(params jsontext.Value, policy execPolicy) error {
	if policy.floor == "" && policy.root == "" {
		return nil
	}
	spec, err := decodeProcessSpec(params)
	if err != nil {
		return err
	}
	if !meetsSandboxFloor(spec.Sandbox.Mode, policy.floor) {
		return ErrSandboxDowngrade
	}
	return clampSpecPaths(policy.root, spec.Dir, spec.Sandbox.WritableRoots)
}

func checkTerminalOpenPolicy(params jsontext.Value, policy execPolicy) error {
	if policy.floor == "" && policy.root == "" {
		return nil
	}
	spec, err := decodeTerminalSpec(params)
	if err != nil {
		return err
	}
	if !meetsSandboxFloor(spec.Sandbox.Mode, policy.floor) {
		return ErrSandboxDowngrade
	}
	return clampSpecPaths(policy.root, spec.Dir, spec.Sandbox.WritableRoots)
}

func clampSpecPaths(root, dir string, writableRoots []string) error {
	if root == "" {
		return nil
	}
	if dir != "" {
		if err := clampPathInsideRoot(root, dir); err != nil {
			return err
		}
	}
	for _, entry := range writableRoots {
		if err := clampPathInsideRoot(root, entry); err != nil {
			return err
		}
	}
	return nil
}

func checkMutatingFSPath(params jsontext.Value, policy execPolicy, extract func(jsontext.Value) (string, error)) error {
	if policy.floor == SandboxReadOnly {
		return ErrSandboxDowngrade
	}
	return checkReadOnlyFSPath(params, policy, extract)
}

func checkReadOnlyFSPath(params jsontext.Value, policy execPolicy, extract func(jsontext.Value) (string, error)) error {
	if policy.root == "" {
		return nil
	}
	path, err := extract(params)
	if err != nil {
		return err
	}
	return clampPathInsideRoot(policy.root, path)
}

func rpcRunOutput(ctx context.Context, runsRoot, method string, params jsontext.Value) (jsontext.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := requirePath(params)
	if err != nil {
		return nil, err
	}
	file, err := openRunOutput(runsRoot, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errRootEscape
	}
	if method == "fs/getMetadata" {
		return encodeFileInfo(fileInfo(info))
	}
	return encodeRunOutputPage(file, params)
}

func openRunOutput(runsRoot, path string) (*os.File, error) {
	id := filepath.Base(filepath.Dir(path))
	if !filepath.IsAbs(path) || validateProcessID(id) != nil || path != filepath.Join(runsRoot, id, "out") {
		return nil, errRootEscape
	}
	if !recordedRun(runsRoot, id) {
		return nil, errRootEscape
	}
	file, err := fsutil.OpenPinned(runsRoot, filepath.Join(id, "out"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, errRootEscape
	}
	return file, nil
}

func encodeRunOutputPage(file *os.File, params jsontext.Value) (jsontext.Value, error) {
	page, err := decodeReadFileParams(params)
	if err != nil {
		return nil, err
	}
	if page.offset < 0 {
		return nil, errors.New("runner: negative file offset")
	}
	data, err := io.ReadAll(io.NewSectionReader(file, page.offset, page.limit))
	if err != nil {
		return nil, err
	}
	return encodeData(data, page.offset+int64(len(data)))
}

func recordedRun(runsRoot, id string) bool {
	root, err := os.OpenRoot(runsRoot)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	for _, name := range []string{"pid", "exit", runIDFile} {
		info, err := root.Lstat(filepath.Join(id, name))
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func checkRenamePolicy(params jsontext.Value, policy execPolicy) error {
	if policy.floor == SandboxReadOnly {
		return ErrSandboxDowngrade
	}
	if policy.root == "" {
		return nil
	}
	from, to, err := decodeRenameParams(params)
	if err != nil {
		return err
	}
	if err := clampPathInsideRoot(policy.root, from); err != nil {
		return err
	}
	return clampPathInsideRoot(policy.root, to)
}

func decodeWritePath(params jsontext.Value) (string, error) {
	write, err := decodeWriteFile(params)
	if err != nil {
		return "", err
	}
	return write.path, nil
}

func decodeReadFilePath(params jsontext.Value) (string, error) {
	page, err := decodeReadFileParams(params)
	if err != nil {
		return "", err
	}
	return page.path, nil
}

func clampPathInsideRoot(rootDir, target string) error {
	if strings.TrimSpace(target) == "" {
		return errRootEscape
	}
	canonicalRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return errRootEscape
	}
	canonicalRoot = filepath.Clean(canonicalRoot)
	rel, err := relativeToRoot(rootDir, canonicalRoot, target)
	if err != nil {
		return errRootEscape
	}
	root, err := os.OpenRoot(canonicalRoot)
	if err != nil {
		return errRootEscape
	}
	defer func() { _ = root.Close() }()
	return verifyRootContainment(root, rel)
}

func relativeToRoot(rawRoot, canonicalRoot, target string) (string, error) {
	if !filepath.IsAbs(target) {
		rel := filepath.Clean(target)
		if escapesRelative(rel) {
			return "", errRootEscape
		}
		return rel, nil
	}
	cleaned := filepath.Clean(target)
	if rel, err := filepath.Rel(canonicalRoot, cleaned); err == nil && !escapesRelative(rel) {
		return rel, nil
	}
	rawClean := filepath.Clean(rawRoot)
	if rawClean != canonicalRoot {
		if rel, err := filepath.Rel(rawClean, cleaned); err == nil && !escapesRelative(rel) {
			return rel, nil
		}
	}
	return "", errRootEscape
}

func escapesRelative(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func verifyRootContainment(root *os.Root, rel string) error {
	if rel == "." {
		return nil
	}
	cur := rel
	for {
		info, err := root.Lstat(cur)
		if err == nil {
			return verifyRootLeaf(root, cur, info)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return errRootEscape
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "." {
			return nil
		}
		cur = parent
	}
}

func verifyRootLeaf(root *os.Root, rel string, info fs.FileInfo) error {
	if info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	if _, err := root.Stat(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errRootEscape
	}
	return nil
}

func rpcStatus(err error) (int, string) {
	if status, ok := errors.AsType[rpcStatusError](err); ok {
		return status.code, status.msg
	}
	if errors.Is(err, ErrSandboxDowngrade) {
		return rpcInvalidParams, err.Error()
	}
	if errors.Is(err, ErrProcessNotFound) {
		return rpcProcessMissing, ErrProcessNotFound.Error()
	}
	if errors.Is(err, fs.ErrNotExist) {
		return rpcFileMissing, err.Error()
	}
	return rpcInternal, err.Error()
}

var rpcMethods = map[string]func(context.Context, *Local, jsontext.Value) (jsontext.Value, error){
	"initialize":         rpcInitialize,
	"process/start":      rpcStart,
	"process/read":       rpcRead,
	"process/signal":     rpcSignal,
	"process/renewLease": rpcRenewLease,
	"process/terminate":  rpcTerminate,
	"fs/readFile":        rpcReadFile,
	"fs/writeFile":       rpcWriteFile,
	"fs/rename":          rpcRename,
	"fs/getMetadata":     rpcMetadata,
	"fs/readDirectory":   rpcReadDir,
	"fs/remove":          rpcRemove,
	"workspace/call":     rpcWorkspace,
	"workspace/open":     rpcWorkspaceOpen,
	"workspace/close":    rpcWorkspaceClose,
	"workspace/check":    rpcWorkspaceCheck,
	"terminal/open":      rpcTerminalOpen,
	"terminal/read":      rpcTerminalRead,
	"terminal/write":     rpcTerminalWrite,
	"terminal/resize":    rpcTerminalResize,
	"terminal/signal":    rpcTerminalSignal,
	"terminal/close":     rpcTerminalClose,
}

func rpcInitialize(context.Context, *Local, jsontext.Value) (jsontext.Value, error) {
	return encodeInitialize()
}

func rpcStart(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	spec, err := decodeProcessSpec(params)
	if err != nil {
		return nil, err
	}
	if err := local.Start(ctx, spec); err != nil {
		return nil, err
	}
	return emptyObject(), nil
}

func rpcRead(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	page, err := decodeReadParams(params)
	if err != nil {
		return nil, err
	}
	out, err := local.ReadPage(ctx, page.id, page.offset, page.limit)
	if err != nil {
		return nil, err
	}
	return encodeOutput(out)
}

func rpcSignal(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	id, signal, err := decodeSignalParams(params)
	if err != nil {
		return nil, err
	}
	if err := local.Signal(ctx, id, signal); err != nil {
		return nil, err
	}
	return emptyObject(), nil
}

func rpcRenewLease(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	id, lease, err := decodeRenewLeaseParams(params)
	if err != nil {
		return nil, err
	}
	if err := local.RenewLease(ctx, id, lease); err != nil {
		return nil, err
	}
	return emptyObject(), nil
}

func rpcTerminate(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	id, err := requireProcessID(params)
	if err != nil {
		return nil, err
	}
	if signalErr := local.Signal(ctx, id, SignalKill); signalErr != nil {
		return nil, signalErr
	}
	state, err := local.ReadPage(ctx, id, 0, 1)
	if err != nil {
		return nil, err
	}
	return encodeRunning(state.Alive)
}

func rpcReadFile(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	page, err := decodeReadFileParams(params)
	if err != nil {
		return nil, err
	}
	data, next, err := local.ReadFilePage(ctx, page.path, page.offset, page.limit)
	if err != nil {
		return nil, err
	}
	return encodeData(data, next)
}

func rpcWriteFile(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	write, err := decodeWriteFile(params)
	if err != nil {
		return nil, err
	}
	if write.offset == 0 {
		if writeErr := local.WriteFile(ctx, write.path, write.data, write.mode); writeErr != nil {
			return nil, writeErr
		}
	} else if writeErr := local.writeFileAt(ctx, write.path, write.data, write.offset, write.mode); writeErr != nil {
		return nil, writeErr
	}
	if syncErr := syncFS(); syncErr != nil {
		return nil, fmt.Errorf("runner: sync filesystem: %w", syncErr)
	}
	return emptyObject(), nil
}

func rpcRename(ctx context.Context, _ *Local, params jsontext.Value) (jsontext.Value, error) {
	from, to, err := decodeRenameParams(params)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, fmt.Errorf("runner: rename: %w", err)
	}
	if err = publishStagedRename(from, to); err != nil {
		return nil, err
	}
	if err := syncDir(filepath.Dir(to)); err != nil {
		return nil, fmt.Errorf("runner: sync parent: %w", err)
	}
	if syncErr := syncFS(); syncErr != nil {
		return nil, fmt.Errorf("runner: sync filesystem: %w", syncErr)
	}
	return emptyObject(), nil
}

func publishStagedRename(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return fmt.Errorf("runner: rename %s: %w", from, err)
	}
	if err := publishReplace(from, to, info.Mode().Perm()); err != nil {
		return fmt.Errorf("runner: rename %s: %w", from, err)
	}
	if from != to {
		if _, err := os.Lstat(from); err == nil {
			if err := os.Remove(from); err != nil {
				return fmt.Errorf("runner: remove staged file %s: %w", from, err)
			}
		}
	}
	return nil
}

func rpcMetadata(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	path, err := requirePath(params)
	if err != nil {
		return nil, err
	}
	info, err := local.Stat(ctx, path)
	if err != nil {
		return nil, err
	}
	return encodeFileInfo(info)
}

func rpcReadDir(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	path, err := requirePath(params)
	if err != nil {
		return nil, err
	}
	entries, err := local.ReadDir(ctx, path)
	if err != nil {
		return nil, err
	}
	return encodeFileInfos(entries)
}

func rpcRemove(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	path, err := requirePath(params)
	if err != nil {
		return nil, err
	}
	if err := local.Remove(ctx, path); err != nil {
		return nil, err
	}
	return emptyObject(), nil
}
