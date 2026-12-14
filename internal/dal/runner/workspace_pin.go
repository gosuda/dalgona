package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

type workspaceRootWatch interface {
	check() error
	close() error
}

var watchWorkspaceRoot func(*os.Root) (workspaceRootWatch, error)

type localWorkspaceHandle struct {
	root    *os.Root
	path    string
	display string
	watch   workspaceRootWatch
}

var _ WorkspaceHandle = (*localWorkspaceHandle)(nil)

var _ WorkspaceOpener = (*Local)(nil)

var _ Workspace = (*localWorkspaceHandle)(nil)

func openWorkspaceHandle(ctx context.Context, cwd string) (*localWorkspaceHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("runner: open workspace: %w", err)
	}
	root, err := fsutil.OpenRootDir(cwd)
	if err != nil {
		return nil, fmt.Errorf("runner: open workspace root: %w", err)
	}
	handle := &localWorkspaceHandle{root: root, path: cwd, display: root.Name()}
	if watchWorkspaceRoot != nil {
		handle.watch, err = watchWorkspaceRoot(root)
		if err == nil {
			err = handle.VerifyExec(ctx)
		}
		if err != nil {
			_ = handle.Close()
			return nil, fmt.Errorf("runner: watch workspace root: %w", err)
		}
	}
	return handle, nil
}

func (l *Local) OpenWorkspace(ctx context.Context, cwd string) (WorkspaceHandle, error) {
	return openWorkspaceHandle(ctx, cwd)
}

func (h *localWorkspaceHandle) Workspace(ctx context.Context, req WorkspaceRequest) (WorkspaceResult, error) {
	if err := ctx.Err(); err != nil {
		return WorkspaceResult{}, fmt.Errorf("runner: workspace: %w", err)
	}
	op, ok := workspaceOps[req.Op]
	if !ok {
		return WorkspaceResult{}, ErrWorkspaceRequest
	}
	if h.watch != nil {
		if err := h.watch.check(); err != nil {
			return WorkspaceResult{Root: h.display}, err
		}
	}
	result, err := op(h.root, req)
	result.Root = h.display
	return result, workspaceError(err)
}

func (h *localWorkspaceHandle) DisplayRoot() string {
	return h.display
}

func (h *localWorkspaceHandle) VerifyExec(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return ErrWorkspaceChanged
	}
	pinned, err := h.root.Lstat(".")
	if err != nil {
		return ErrWorkspaceChanged
	}
	live, err := os.Stat(h.path)
	if err != nil {
		return ErrWorkspaceChanged
	}
	if !os.SameFile(pinned, live) {
		return ErrWorkspaceChanged
	}
	return nil
}

func (h *localWorkspaceHandle) Close() error {
	if h.watch != nil {
		return errors.Join(h.watch.close(), h.root.Close())
	}
	return h.root.Close()
}

type pinTable struct {
	mu    sync.Mutex
	roots map[string]*localWorkspaceHandle
}

func newPinTable() *pinTable {
	return &pinTable{roots: map[string]*localWorkspaceHandle{}}
}

func (p *pinTable) store(handle *localWorkspaceHandle) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("runner: workspace token: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	p.mu.Lock()
	p.roots[token] = handle
	p.mu.Unlock()
	return token, nil
}

func (p *pinTable) load(token string) (*localWorkspaceHandle, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	handle, ok := p.roots[token]
	return handle, ok
}

func (p *pinTable) remove(token string) (*localWorkspaceHandle, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	handle, ok := p.roots[token]
	if ok {
		delete(p.roots, token)
	}
	return handle, ok
}

func (p *pinTable) closeAll() {
	p.mu.Lock()
	handles := make([]*localWorkspaceHandle, 0, len(p.roots))
	for token, handle := range p.roots {
		handles = append(handles, handle)
		delete(p.roots, token)
	}
	p.mu.Unlock()
	for _, handle := range handles {
		_ = handle.Close()
	}
}

type pinTableKey struct{}

func contextWithPinTable(ctx context.Context) (context.Context, *pinTable) {
	table := newPinTable()
	return context.WithValue(ctx, pinTableKey{}, table), table
}

func pinTableFromContext(ctx context.Context) (*pinTable, bool) {
	table, ok := ctx.Value(pinTableKey{}).(*pinTable)
	return table, ok && table != nil
}

func openBoxPin(ctx context.Context, table *pinTable, cwd string) (string, string, error) {
	handle, err := openWorkspaceHandle(ctx, cwd)
	if err != nil {
		return "", "", err
	}
	token, err := table.store(handle)
	if err != nil {
		_ = handle.Close()
		return "", "", err
	}
	return token, handle.display, nil
}

func callBoxPin(ctx context.Context, table *pinTable, token string, req WorkspaceRequest) (WorkspaceResult, error) {
	if err := ctx.Err(); err != nil {
		return WorkspaceResult{}, fmt.Errorf("runner: workspace: %w", err)
	}
	handle, ok := table.load(token)
	if !ok {
		return WorkspaceResult{}, fmt.Errorf("runner: workspace pin missing: %w", ErrWorkspaceChanged)
	}
	return handle.Workspace(ctx, req)
}

func checkBoxPin(ctx context.Context, table *pinTable, token string) error {
	handle, ok := table.load(token)
	if !ok {
		return ErrWorkspaceChanged
	}
	return handle.VerifyExec(ctx)
}

func closeBoxPin(table *pinTable, token string) {
	handle, ok := table.remove(token)
	if ok {
		_ = handle.Close()
	}
}
