package runner

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

const (
	runIDEnvironment = "DALGONA_RUN_ID"
	runIDFile        = "runid"
	leaseFile        = "lease"
)

var outputLimit int64 = 1 << 30

var ErrProcessNotFound = errors.New("runner: process not found")

type Local struct {
	dir           string
	afterSnapshot func()
	protectedPIDs [2]int
	shellEnv      *ShellEnvSnapshot
}

type processIdentity struct {
	pid   int
	start string
}

func NewLocal(dir string) (*Local, error) {
	return NewLocalWithShellEnv(dir, nil)
}

func NewLocalWithShellEnv(dir string, snapshot *ShellEnvSnapshot) (*Local, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("runner: create runs directory: %w", err)
	}
	return &Local{dir: dir, protectedPIDs: [2]int{os.Getpid(), os.Getppid()}, shellEnv: snapshot}, nil
}

func (l *Local) Start(ctx context.Context, spec ProcessSpec) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("runner: start: %w", err)
	}
	if err := CheckProcessKillGuard(spec.Argv, l.protectedPIDs[0], l.protectedPIDs[1]); err != nil {
		return err
	}
	if err := validateProcessSpec(spec); err != nil {
		return err
	}
	runDir := filepath.Join(l.dir, spec.ID)
	if err := os.Mkdir(runDir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return checkKeptRun(runDir, spec.ID)
		}
		return fmt.Errorf("runner: create process directory: %w", err)
	}
	spec.Env = l.startEnvironment(ctx, spec)
	return l.spawn(runDir, spec)
}

func (l *Local) startEnvironment(ctx context.Context, spec ProcessSpec) []string {
	if spec.EnvResolved || !l.shellEnv.snapshotEnabled() {
		return spec.Env
	}
	return overlayEnvironment(l.shellEnv.resolve(ctx, os.Environ()), spec.Env)
}

func removeRunDir(dir string) {
	_ = os.RemoveAll(dir)
}

func checkKeptRun(runDir string, id string) error {
	if runKept(runDir) {
		return fmt.Errorf("runner: start %s: run directory kept after unconfirmed stop: %s", id, runDir)
	}
	return nil
}

func runKept(runDir string) bool {
	_, err := os.Stat(filepath.Join(runDir, "aborted"))
	return err == nil
}

func validateProcessID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\\x00") {
		return errors.New("runner: process id must be one path component")
	}
	return nil
}

func validateProcessSpec(spec ProcessSpec) error {
	if spec.ID == "" || len(spec.Argv) == 0 {
		return errors.New("runner: process id and argv are required")
	}
	return validateProcessID(spec.ID)
}

func prepareRunDir(runDir string, lease time.Duration) (string, error) {
	runID, err := newRunID()
	if err != nil {
		removeRunDir(runDir)
		return "", err
	}
	if err = writeRunID(runDir, runID); err != nil {
		removeRunDir(runDir)
		return "", err
	}
	if lease > 0 {
		if err = writeLeaseDeadline(runDir, time.Now().Add(lease)); err != nil {
			removeRunDir(runDir)
			return "", err
		}
	}
	return runID, nil
}

func buildShimArgs(self, runDir string, specArgv []string) []string {
	argv := slices.Clone(specArgv)
	if argv[0] == "@self" {
		argv[0] = self
	}
	args := make([]string, 0, 4+len(argv))
	args = append(args, "__shim", "--dir", runDir, "--")
	return append(args, argv...)
}

func prepareSpawnEnv(spec ProcessSpec, runID string) ([]string, bool, error) {
	baseEnv := spec.Env
	if len(baseEnv) == 0 {
		baseEnv = os.Environ()
	}
	mode := cmp.Or(spec.Sandbox.Mode, SandboxWorkspaceWrite)
	compiled, err := CompilePolicy(PolicyInput{
		Mode:          mode,
		Network:       spec.Sandbox.Network,
		Profile:       spec.Sandbox.Profile,
		Cwd:           spec.Dir,
		ExtraRoots:    spec.Sandbox.WritableRoots,
		DeniedSockets: spec.Sandbox.DeniedSockets,
		Env:           baseEnv,
	})
	if err != nil {
		return nil, false, err
	}
	env := overlayEnvironment(baseEnv, compiled.EnvOverrides)
	stamped, err := stampRunEnvironment(env, spec.Dir, compiled.Sandbox(), runID)
	if err != nil {
		return nil, false, err
	}
	return stamped, compiled.Mode != SandboxOff, nil
}

func trackSpawnProcess(runDir string, cmd *exec.Cmd, confined bool) error {
	pid := cmd.Process.Pid
	if confined {
		RegisterConfinedShimPID(pid)
	}
	if writeErr := writeSpawnPIDFunc(runDir, pid); writeErr != nil {
		abortErr := abortSpawn(runDir, cmd)
		if confined {
			UnregisterConfinedShimPID(pid)
		}
		return errors.Join(writeErr, abortErr)
	}
	go waitSpawnProcess(cmd, pid, confined)
	return nil
}

func waitSpawnProcess(cmd *exec.Cmd, pid int, confined bool) {
	if confined {
		defer UnregisterConfinedShimPID(pid)
	}
	if err := cmd.Wait(); err != nil {
		slog.Debug("runner: shim exited without a clean status", "error", err)
	}
}

func (l *Local) spawn(runDir string, spec ProcessSpec) error {
	self, err := selfExe()
	if err != nil {
		return fmt.Errorf("runner: executable: %w", err)
	}
	runID, err := prepareRunDir(runDir, spec.Lease)
	if err != nil {
		return err
	}
	args := buildShimArgs(self, runDir, spec.Argv)
	stamped, confined, err := prepareSpawnEnv(spec, runID)
	if err != nil {
		removeRunDir(runDir)
		return err
	}
	spec.Env = stamped
	cmd, err := startDetached(context.Background(), self, args, spec)
	if err != nil {
		removeRunDir(runDir)
		return err
	}
	return trackSpawnProcess(runDir, cmd, confined)
}

func newRunID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("runner: generate run id: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func writeRunID(runDir string, runID string) error {
	if err := writeAtomic(filepath.Join(runDir, runIDFile), []byte(runID+"\n"), 0o600); err != nil {
		return fmt.Errorf("runner: write run id: %w", err)
	}
	if err := syncDir(runDir); err != nil {
		return fmt.Errorf("runner: sync run id directory: %w", err)
	}
	return nil
}

func readRunID(runDir string) string {
	data, err := readRunFile(filepath.Join(runDir, runIDFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func writeSpawnPID(dir string, pid int) error {
	start := processStartTime(pid)
	if start == "" {
		return fmt.Errorf("runner: process start time is unavailable for pid %d", pid)
	}
	return writePIDFile(dir, pid, start)
}

var writeSpawnPIDFunc = writeSpawnPID

func abortSpawn(runDir string, cmd *exec.Cmd) error {
	cancelErr := requestCancel(runDir, SignalKill)
	stopped := stopSpawnGroup(runDir, cmd.Process.Pid)
	reaped, reapErr := reapSpawn(cmd, 5*time.Second)
	if !reaped {
		markerErr := writeAbortMarker(runDir)
		return errors.Join(cancelErr, reapErr, markerErr)
	}
	if stopped || abortSpawnGroup(runDir, cmd.Process.Pid) {
		removeRunDir(runDir)
		return errors.Join(cancelErr, reapErr)
	}
	markerErr := writeAbortMarker(runDir)
	return errors.Join(cancelErr, reapErr, markerErr)
}

func reapSpawn(cmd *exec.Cmd, timeout time.Duration) (bool, error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case waitErr := <-done:
		return true, unexpectedWaitError(waitErr)
	case <-timer.C:
	}
	if killErr := cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
		go drainSpawnWait(done)
		return false, killErr
	}
	reapTimer := time.NewTimer(timeout)
	defer reapTimer.Stop()
	select {
	case waitErr := <-done:
		return true, unexpectedWaitError(waitErr)
	case <-reapTimer.C:
		go drainSpawnWait(done)
		return false, nil
	}
}

func drainSpawnWait(done <-chan error) {
	if waitErr := <-done; unexpectedWaitError(waitErr) != nil {
		slog.Debug("runner: abandoned shim wait failed", "error", waitErr)
	}
}

func unexpectedWaitError(waitErr error) error {
	if waitErr == nil {
		return nil
	}
	if _, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		return nil
	}
	return waitErr
}

func abortSpawnGroup(runDir string, shimPID int) bool {
	pgid, readErr := readProcessGroup(runDir)
	if readErr != nil {
		if !errors.Is(readErr, fs.ErrNotExist) {
			return false
		}
		return spawnNeverStarted(runDir)
	}
	return killSpawnRun(shimPID, pgid, readRunID(runDir))
}

func spawnNeverStarted(runDir string) bool {
	if exited, statErr := exitRecorded(runDir); statErr == nil && exited {
		return true
	}
	_, statErr := os.Stat(filepath.Join(runDir, "pid"))
	return errors.Is(statErr, fs.ErrNotExist)
}

func writeAbortMarker(runDir string) error {
	if writeErr := writeAtomic(filepath.Join(runDir, "aborted"), []byte("unconfirmed stop\n"), 0o600); writeErr != nil {
		return fmt.Errorf("runner: write abort marker: %w", writeErr)
	}
	if syncErr := syncDir(runDir); syncErr != nil {
		return fmt.Errorf("runner: sync abort marker directory: %w", syncErr)
	}
	return nil
}

func stampRunEnvironment(base []string, dir string, sandbox Sandbox, runID string) ([]string, error) {
	env, err := runnerEnvironment(base, dir, sandbox)
	if err != nil {
		return nil, err
	}
	if runID != "" {
		env = append(env, runIDEnvironment+"="+runID)
	}
	return env, nil
}

func runnerEnvironment(base []string, dir string, sandbox Sandbox) ([]string, error) {
	if len(base) == 0 {
		base = os.Environ()
	}
	rootsJSON, err := encodeRoots(sandbox.WritableRoots)
	if err != nil {
		return nil, err
	}
	deniedJSON, err := encodeRoots(sandbox.DeniedSockets)
	if err != nil {
		return nil, err
	}
	env := withoutRunnerEnvironment(base)
	if sandbox.Mode != SandboxOff {
		env = withoutHomeEnvironment(env)
	}
	env = append(env,
		"DALGONA_RUN_CWD="+dir,
		sandboxModeEnvironment+"="+string(sandbox.Mode),
		sandboxNetworkEnvironment+"="+string(sandbox.Network),
		sandboxProfileEnvironment+"="+string(sandbox.Profile),
		sandboxRootsEnvironment+"="+rootsJSON,
		sandboxDeniedEnvironment+"="+deniedJSON,
		sandboxCacheEnvironment+"="+sandbox.CacheDir,
		shimExecEnvironment+"=0",
	)
	return env, nil
}

func withoutHomeEnvironment(env []string) []string {
	result := make([]string, 0, len(env))
	for _, value := range env {
		key, _, ok := strings.Cut(value, "=")
		if ok && (key == "DALGONA_HOME" || key == "DAL_HOME") {
			continue
		}
		result = append(result, value)
	}
	return result
}

func encodeRoots(roots []string) (string, error) {
	if len(roots) == 0 {
		return "[]", nil
	}
	var buf strings.Builder
	enc := jsontext.NewEncoder(&buf)
	if err := enc.WriteToken(jsontext.BeginArray); err != nil {
		return "", err
	}
	for _, root := range roots {
		if err := enc.WriteToken(jsontext.String(root)); err != nil {
			return "", fmt.Errorf("runner: encode sandbox roots: %w", err)
		}
	}
	if err := enc.WriteToken(jsontext.EndArray); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func withoutRunnerEnvironment(env []string) []string {
	result := make([]string, 0, len(env)+4)
	for _, value := range env {
		key, _, ok := strings.Cut(value, "=")
		if ok && isRunnerEnvironment(key) {
			continue
		}
		result = append(result, value)
	}
	return result
}

func isRunnerEnvironment(key string) bool {
	return key == boxEnvironmentKey || key == runIDEnvironment || isShimEnvironment(key)
}

func (l *Local) Read(ctx context.Context, id string, offset int64) (Output, error) {
	first, err := l.ReadPage(ctx, id, offset, readPageSize)
	if err != nil {
		return Output{}, err
	}
	if first.Exit == nil || int64(len(first.Data)) < readPageSize {
		return first, nil
	}
	combined := first.Data
	next := first.Next
	var last Output
	for {
		page, err := l.ReadPage(ctx, id, next, readPageSize)
		if err != nil {
			return Output{}, err
		}
		combined = append(combined, page.Data...)
		next = page.Next
		last = page
		if page.Exit == nil || int64(len(page.Data)) < readPageSize {
			break
		}
	}
	last.Data = combined
	last.Next = next
	return last, nil
}

func (l *Local) ReadPage(ctx context.Context, id string, offset, limit int64) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, fmt.Errorf("runner: read: %w", err)
	}
	if err := validateProcessID(id); err != nil {
		return Output{}, err
	}
	if offset < 0 {
		return Output{}, errors.New("runner: negative output offset")
	}
	runDir := filepath.Join(l.dir, id)
	if _, err := os.Stat(runDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Output{}, ErrProcessNotFound
		}
		return Output{}, fmt.Errorf("runner: stat process: %w", err)
	}
	return l.readRun(runDir, offset, clampPage(limit))
}

func (l *Local) readRun(runDir string, offset, limit int64) (Output, error) {
	if runKept(runDir) {
		data, err := readAt(runDir, offset, limit)
		if err != nil {
			return Output{}, err
		}
		return Output{Data: data, Next: offset + int64(len(data)), Path: filepath.Join(runDir, "out")}, nil
	}
	exit, data, err := l.snapshot(runDir, offset, limit)
	if err != nil {
		return Output{}, err
	}
	if exit == nil {
		data, exit = backfillTail(runDir, offset, limit, data)
	}
	alive := exit == nil && processAlive(filepath.Join(runDir, "pid"))
	return Output{Data: data, Next: offset + int64(len(data)), Exit: exit, Alive: alive, Path: filepath.Join(runDir, "out")}, nil
}

func (l *Local) snapshot(runDir string, offset, limit int64) (*Exit, []byte, error) {
	exit, err := readExit(filepath.Join(runDir, "exit"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	data, err := readAt(runDir, offset, limit)
	if err != nil {
		return nil, nil, err
	}
	if hook := l.afterSnapshot; hook != nil {
		hook()
	}
	return exit, data, nil
}

func backfillTail(runDir string, offset, limit int64, data []byte) ([]byte, *Exit) {
	late, err := readExit(filepath.Join(runDir, "exit"))
	if err != nil || late == nil {
		return data, nil
	}
	fresh, err := readAt(runDir, offset, limit)
	if err != nil {
		return data, late
	}
	return fresh, late
}

func (l *Local) Signal(ctx context.Context, id string, signal Signal) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("runner: signal: %w", err)
	}
	if err := validateProcessID(id); err != nil {
		return err
	}
	runDir := filepath.Join(l.dir, id)
	if exited, err := exitRecorded(runDir); exited || err != nil {
		return err
	}
	if err := requestCancel(runDir, signal); err != nil {
		return err
	}
	return signalStarted(runDir, signal)
}

func exitRecorded(runDir string) (bool, error) {
	_, err := os.Stat(filepath.Join(runDir, "exit"))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("runner: stat exit: %w", err)
}

func requestCancel(runDir string, signal Signal) error {
	data := []byte("TERM\n")
	if signal == SignalKill {
		data = []byte("KILL\n")
	}
	if err := writeAtomic(filepath.Join(runDir, "cancel"), data, 0o600); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrProcessNotFound
		}
		return fmt.Errorf("runner: write cancel request: %w", err)
	}
	if err := syncDir(runDir); err != nil {
		return fmt.Errorf("runner: sync cancel request: %w", err)
	}
	return nil
}

func signalStarted(runDir string, signal Signal) error {
	identity, err := readIdentity(filepath.Join(runDir, "pid"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !identityAlive(identity) {
		return missingUnlessExited(runDir)
	}
	target, err := readProcessGroup(runDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return signalRun(identity, target, readRunID(runDir), signal)
}

func missingUnlessExited(runDir string) error {
	exited, err := exitRecorded(runDir)
	if err != nil || exited {
		return err
	}
	return ErrProcessNotFound
}

func readProcessGroup(runDir string) (int, error) {
	data, err := readRunFile(filepath.Join(runDir, "pgid"))
	if err != nil {
		return 0, fmt.Errorf("runner: read process group: %w", err)
	}
	target, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || target <= 0 {
		return 0, errors.New("runner: invalid process group")
	}
	return target, nil
}

func (l *Local) RenewLease(ctx context.Context, id string, lease time.Duration) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("runner: renew lease: %w", err)
	}
	if err := validateProcessID(id); err != nil {
		return err
	}
	if lease <= 0 {
		return errors.New("runner: lease duration must be positive")
	}
	runDir := filepath.Join(l.dir, id)
	if _, err := os.Stat(runDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrProcessNotFound
		}
		return fmt.Errorf("runner: stat process directory: %w", err)
	}
	if exited, err := exitRecorded(runDir); exited || err != nil {
		return err
	}
	return writeLeaseDeadline(runDir, time.Now().Add(lease))
}

func writeLeaseDeadline(runDir string, deadline time.Time) error {
	data := []byte(strconv.FormatInt(deadline.UnixNano(), 10) + "\n")
	if err := writeAtomic(filepath.Join(runDir, leaseFile), data, 0o600); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrProcessNotFound
		}
		return fmt.Errorf("runner: write lease deadline: %w", err)
	}
	if err := syncDir(runDir); err != nil {
		return fmt.Errorf("runner: sync lease deadline: %w", err)
	}
	return nil
}

func readLeaseDeadline(runDir string) (time.Time, bool) {
	data, err := readRunFile(filepath.Join(runDir, leaseFile))
	if err != nil {
		return time.Time{}, false
	}
	ns, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || ns <= 0 {
		return time.Time{}, false
	}
	return time.Unix(0, ns), true
}

func leaseExpired(runDir string, now time.Time) bool {
	deadline, ok := readLeaseDeadline(runDir)
	return ok && !now.Before(deadline)
}

func readCancel(runDir string) (Signal, bool) {
	data, err := readRunFile(filepath.Join(runDir, "cancel"))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false
	}
	if err == nil && strings.TrimSpace(string(data)) == "KILL" {
		return SignalKill, true
	}
	return SignalTerm, true
}

func (l *Local) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("runner: read file: %w", err)
	}
	file, err := fsutil.OpenNoFollow(path)
	if err != nil {
		return nil, fmt.Errorf("runner: read file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("runner: read file %s: %w", path, err)
	}
	return data, nil
}

func (l *Local) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("runner: write file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("runner: create parent: %w", err)
	}
	if err := writeAtomic(path, data, perm); err != nil {
		return fmt.Errorf("runner: write file %s: %w", path, err)
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("runner: sync parent: %w", err)
	}
	return nil
}

func (l *Local) ReadFilePage(ctx context.Context, path string, offset, limit int64) ([]byte, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, fmt.Errorf("runner: read file: %w", err)
	}
	if offset < 0 {
		return nil, 0, errors.New("runner: negative file offset")
	}
	file, err := fsutil.OpenNoFollow(path)
	if err != nil {
		return nil, 0, fmt.Errorf("runner: read file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	if _, seekErr := file.Seek(offset, io.SeekStart); seekErr != nil {
		return nil, 0, fmt.Errorf("runner: seek file %s: %w", path, seekErr)
	}
	data, err := io.ReadAll(io.LimitReader(file, clampPage(limit)))
	if err != nil {
		return nil, 0, fmt.Errorf("runner: read file %s: %w", path, err)
	}
	return data, offset + int64(len(data)), nil
}

func (l *Local) writeFileAt(ctx context.Context, path string, data []byte, offset int64, perm fs.FileMode) error {
	if offset == 0 {
		return l.WriteFile(ctx, path, data, perm)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("runner: write file: %w", err)
	}
	if offset < 0 {
		return errors.New("runner: negative file offset")
	}
	if _, err := fsutil.LstatNoFollow(path); err != nil {
		return fmt.Errorf("runner: write file %s: %w", path, err)
	}
	return appendFileAt(path, data, offset, perm)
}

func appendFileAt(path string, data []byte, offset int64, perm fs.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("runner: write file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return fmt.Errorf("runner: seek file %s: %w", path, err)
	}
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("runner: write file %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("runner: sync file %s: %w", path, err)
	}
	if err := file.Chmod(perm); err != nil {
		return fmt.Errorf("runner: chmod file %s: %w", path, err)
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("runner: sync parent: %w", err)
	}
	return nil
}

func (l *Local) Stat(ctx context.Context, path string) (FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return FileInfo{}, fmt.Errorf("runner: stat: %w", err)
	}
	st, err := fsutil.LstatNoFollow(path)
	if err != nil {
		return FileInfo{}, fmt.Errorf("runner: stat %s: %w", path, err)
	}
	return fileInfo(st), nil
}

func (l *Local) ReadDir(ctx context.Context, path string) ([]FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("runner: read directory: %w", err)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("runner: read directory %s: %w", path, err)
	}
	result := make([]FileInfo, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("runner: read directory entry: %w", err)
		}
		result = append(result, fileInfo(info))
	}
	return result, nil
}

func fileInfo(info fs.FileInfo) FileInfo {
	return FileInfo{Name: info.Name(), Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime()}
}

func (l *Local) Remove(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("runner: remove: %w", err)
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("runner: remove %s: %w", path, err)
	}
	return nil
}

func (l *Local) Close() error { return nil }

func readAt(dir string, offset, limit int64) ([]byte, error) {
	file, err := os.Open(filepath.Join(dir, "out"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("runner: open output: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("runner: stat output: %w", err)
	}
	data := make([]byte, min(limit, max(0, info.Size()-offset)))
	n, err := file.ReadAt(data, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("runner: read output: %w", err)
	}
	return data[:n], nil
}

func readIdentity(path string) (processIdentity, error) {
	data, err := readRunFile(path)
	if err != nil {
		return processIdentity{}, fmt.Errorf("runner: read pid: %w", err)
	}
	parts := strings.Fields(string(data))
	if len(parts) != 2 {
		return processIdentity{}, errors.New("runner: invalid pid file")
	}
	pid, err := strconv.Atoi(parts[0])
	if err != nil || pid <= 0 || parts[1] == "" {
		return processIdentity{}, errors.New("runner: invalid pid file")
	}
	return processIdentity{pid: pid, start: parts[1]}, nil
}

func processAlive(path string) bool {
	identity, err := readIdentity(path)
	return err == nil && identityAlive(identity)
}

func identityAlive(identity processIdentity) bool {
	if !processIsAlive(identity.pid) {
		return false
	}
	return processStartTime(identity.pid) == identity.start
}

func readExit(path string) (*Exit, error) {
	data, err := readRunFile(path)
	if err != nil {
		return nil, fmt.Errorf("runner: read exit: %w", err)
	}
	exit, err := parseExit(data)
	if err != nil {
		return nil, fmt.Errorf("runner: read exit: %w", err)
	}
	return exit, nil
}

func writeExit(path string, exit Exit) error {
	data := []byte(`{"code":` + strconv.Itoa(exit.Code) + `,"signal":"` + escapeJSON(exit.Signal) + `","ended_at":"` + exit.EndedAt.UTC().Format(time.RFC3339Nano) + `"}`)
	if err := writeAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("runner: write exit: %w", err)
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("runner: sync exit directory: %w", err)
	}
	return nil
}

func writeAtomic(path string, data []byte, perm fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dalgona-write-")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set temporary mode: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := publishReplace(name, path, perm); err != nil {
		return fmt.Errorf("rename temporary file: %w", err)
	}
	return nil
}

func escapeJSON(value string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`, "\b", `\b`, "\f", `\f`,
	)
	return replacer.Replace(value)
}
