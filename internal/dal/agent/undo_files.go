package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

var (
	ErrUndoNothing         = errors.New("undo-files: no completed turn with file edits to undo")
	ErrUndoExecRan         = errors.New("undo-files: refused because last turn ran exec")
	ErrUndoFileDrift       = errors.New("undo-files: refused because file drifted externally")
	ErrUndoMissingPreImage = errors.New("undo-files: refused because pre-image blob is missing or masked")
	ErrUndoUnsafePath      = errors.New("undo-files: refused unsafe target path")
)

type UndoFileEntry struct {
	Path        string
	RestoredSHA string
}

type UndoFilesResult struct {
	TurnID string
	Files  []UndoFileEntry
}

type undoTarget struct {
	path         string
	firstPreSHA  string
	firstPreBlob *event.BlobRef
	lastPostSHA  string
}

type undoPlan struct {
	relPath     string
	absPath     string
	remove      bool
	data        []byte
	perm        fs.FileMode
	restoredSHA string
	liveExisted bool
	liveData    []byte
	livePerm    fs.FileMode
}

type undoStart struct {
	view view
	err  error
}

func (t *Thread) idleView(ctx context.Context) (view, error) {
	return t.beginUndo(ctx, false)
}

func (t *Thread) beginUndo(ctx context.Context, reserve bool) (view, error) {
	res, err := ask(ctx, t, func(a *actor) undoStart { return a.beginUndo(reserve) })
	if err != nil {
		return view{}, err
	}
	return res.view, res.err
}

func (a *actor) requireIdle() error {
	if a.closing {
		return ErrClosed
	}
	if a.damage != nil {
		return fmt.Errorf("%w: %w", ErrDamaged, a.damage)
	}
	if a.busy || a.undoing || a.state.Status == event.StatusTurnRunning || a.state.Status == event.StatusAwaitingApproval {
		return runningError(a.t.id)
	}
	return nil
}

func (a *actor) beginUndo(reserve bool) undoStart {
	if err := a.requireIdle(); err != nil {
		return undoStart{err: err}
	}
	if reserve {
		a.undoing = true
	}
	return undoStart{view: a.view()}
}

func (t *Thread) endUndo() {
	if err := t.do(context.Background(), func(a *actor) { a.undoing = false }); err != nil {
		t.host.log.Debug("agent: clear undo reservation after close", "thread", t.id)
	}
}

func (t *Thread) UndoFiles(ctx context.Context, dryRun bool) (UndoFilesResult, error) {
	v, err := t.beginUndo(ctx, !dryRun)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if !dryRun {
		defer t.endUndo()
	}
	turnID, turnEvents, ok := lastCompletedTurnEvents(event.ActivePath(v.records))
	if !ok {
		return UndoFilesResult{}, ErrUndoNothing
	}
	targets, err := collectUndoTargets(turnEvents)
	if err != nil {
		return UndoFilesResult{}, err
	}
	plans, entries, err := t.verifyUndoTargets(ctx, v, targets)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if dryRun {
		return UndoFilesResult{TurnID: turnID, Files: entries}, nil
	}
	if err := t.applyUndoPlans(ctx, plans); err != nil {
		return UndoFilesResult{}, err
	}
	return UndoFilesResult{TurnID: turnID, Files: entries}, nil
}

func lastCompletedTurnEvents(path []event.Seqd) (string, []event.Event, bool) {
	endIdx := -1
	turnID := ""
	for i := len(path) - 1; i >= 0; i-- {
		if done, ok := path[i].Event.(event.TurnCompleted); ok {
			endIdx = i
			turnID = done.TurnID
			break
		}
	}
	if endIdx < 0 {
		return "", nil, false
	}
	startIdx := 0
	for i := endIdx; i >= 0; i-- {
		if started, ok := path[i].Event.(event.TurnStarted); ok && started.TurnID == turnID {
			startIdx = i
			break
		}
	}
	out := make([]event.Event, 0, endIdx-startIdx+1)
	for i := startIdx; i <= endIdx; i++ {
		out = append(out, path[i].Event)
	}
	return turnID, out, true
}

func collectUndoTargets(turnEvents []event.Event) ([]undoTarget, error) {
	completedOK := completedOKCalls(turnEvents)
	byPath := make(map[string]*undoTarget)
	for _, item := range turnEvents {
		started, ok := item.(event.ToolStarted)
		if !ok {
			continue
		}
		if started.Class == "exec" {
			return nil, ErrUndoExecRan
		}
		if completedOK[started.CallID] {
			recordTurnFileChanges(byPath, started.Files)
		}
	}
	targets := sortedUndoTargets(byPath)
	if len(targets) == 0 {
		return nil, ErrUndoNothing
	}
	return targets, nil
}

func completedOKCalls(turnEvents []event.Event) map[string]bool {
	out := make(map[string]bool)
	for _, item := range turnEvents {
		if done, ok := item.(event.ToolCompleted); ok && done.OK {
			out[done.CallID] = true
		}
	}
	return out
}

func sortedUndoTargets(byPath map[string]*undoTarget) []undoTarget {
	paths := make([]string, 0, len(byPath))
	for path, target := range byPath {
		if target.firstPreSHA == "" && target.lastPostSHA == "" {
			continue
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	out := make([]undoTarget, 0, len(paths))
	for _, path := range paths {
		out = append(out, *byPath[path])
	}
	return out
}

func recordTurnFileChanges(byPath map[string]*undoTarget, files []event.FileChange) {
	for _, fc := range files {
		existing, ok := byPath[fc.Path]
		if !ok {
			byPath[fc.Path] = &undoTarget{
				path:         fc.Path,
				firstPreSHA:  fc.PreSHA,
				firstPreBlob: fc.PreBlob,
				lastPostSHA:  fc.PostSHA,
			}
			continue
		}
		existing.lastPostSHA = fc.PostSHA
	}
}

func (t *Thread) checkUndoBoundary(v view, targets []undoTarget) error {
	switch requestedSandboxMode(t.SettingsAt(v.records), false) {
	case config.SandboxOff:
		return nil
	case config.SandboxReadOnly:
		return fmt.Errorf("%w: %s: read-only sandbox", ErrUndoUnsafePath, targets[0].path)
	case config.SandboxWorkspaceWrite:
		roots, err := t.host.unmaskSandboxRoots(v.state.SandboxRoots)
		if err != nil {
			return fmt.Errorf("%w: restoring writable roots: %w", ErrUndoUnsafePath, err)
		}
		paths := make([]string, len(targets))
		for i, target := range targets {
			paths[i] = target.path
		}
		if outside := t.host.outsideRoots(t.created.Cwd, roots, paths); len(outside) != 0 {
			return fmt.Errorf("%w: %s: outside current writable roots", ErrUndoUnsafePath, outside[0])
		}
		return nil
	default:
		return fmt.Errorf("%w: %s: unknown sandbox mode", ErrUndoUnsafePath, targets[0].path)
	}
}

func (t *Thread) verifyUndoTargets(ctx context.Context, v view, targets []undoTarget) ([]undoPlan, []UndoFileEntry, error) {
	if err := t.checkUndoBoundary(v, targets); err != nil {
		return nil, nil, err
	}
	plans := make([]undoPlan, 0, len(targets))
	entries := make([]UndoFileEntry, 0, len(targets))
	for _, target := range targets {
		plan, err := t.verifySingleUndoTarget(ctx, target)
		if err != nil {
			return nil, nil, err
		}
		plans = append(plans, plan)
		entries = append(entries, UndoFileEntry{Path: plan.relPath, RestoredSHA: plan.restoredSHA})
	}
	return plans, entries, nil
}

type liveUndoState struct {
	data    []byte
	existed bool
	perm    fs.FileMode
}

func (t *Thread) verifySingleUndoTarget(ctx context.Context, target undoTarget) (undoPlan, error) {
	absPath, err := resolveUndoPath(t.created.Cwd, target.path)
	if err != nil {
		return undoPlan{}, err
	}
	live, err := t.verifyLivePostSHA(ctx, absPath, target.path, target.lastPostSHA)
	if err != nil {
		return undoPlan{}, err
	}
	if target.firstPreSHA == "" {
		return undoPlan{
			relPath:     target.path,
			absPath:     absPath,
			remove:      true,
			liveExisted: live.existed,
			liveData:    live.data,
			livePerm:    live.perm,
		}, nil
	}
	preBytes, err := t.loadVerifiedPreBlob(target)
	if err != nil {
		return undoPlan{}, err
	}
	return undoPlan{
		relPath:     target.path,
		absPath:     absPath,
		data:        preBytes,
		perm:        live.perm,
		restoredSHA: target.firstPreSHA,
		liveExisted: live.existed,
		liveData:    live.data,
		livePerm:    live.perm,
	}, nil
}

func (t *Thread) verifyLivePostSHA(ctx context.Context, absPath, relPath, wantPostSHA string) (liveUndoState, error) {
	if wantPostSHA == "" {
		_, err := t.runner.Stat(ctx, absPath)
		if errors.Is(err, os.ErrNotExist) {
			return liveUndoState{perm: 0o644}, nil
		}
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	live, err := t.runner.ReadFile(ctx, absPath)
	if err != nil {
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, err)
	}
	if snapshot.Digest(live) != wantPostSHA {
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	perm := fs.FileMode(0o644)
	if info, statErr := t.runner.Stat(ctx, absPath); statErr == nil && info.Mode.Perm() != 0 {
		perm = info.Mode.Perm()
	}
	return liveUndoState{data: live, existed: true, perm: perm}, nil
}

func (t *Thread) loadVerifiedPreBlob(target undoTarget) ([]byte, error) {
	if target.firstPreBlob == nil || target.firstPreBlob.Blob != target.firstPreSHA {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	preBytes, err := t.host.journal.Blob(target.firstPreBlob.Blob)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUndoMissingPreImage, target.path, err)
	}
	if snapshot.Digest(preBytes) != target.firstPreSHA {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	return preBytes, nil
}

func (t *Thread) applyUndoPlans(ctx context.Context, plans []undoPlan) error {
	applied := make([]undoPlan, 0, len(plans))
	for _, plan := range plans {
		if err := t.applySingleUndoPlan(ctx, plan); err != nil {
			rbErr := t.rollbackUndoPlans(context.WithoutCancel(ctx), applied)
			return errors.Join(err, rbErr)
		}
		t.snapshots.Invalidate(plan.relPath)
		applied = append(applied, plan)
	}
	return nil
}

func (t *Thread) applySingleUndoPlan(ctx context.Context, plan undoPlan) error {
	if plan.remove {
		if err := t.runner.Remove(ctx, plan.absPath); err != nil {
			return fmt.Errorf("undo-files: remove %s: %w", plan.relPath, err)
		}
		return nil
	}
	if err := t.runner.WriteFile(ctx, plan.absPath, plan.data, plan.perm); err != nil {
		return fmt.Errorf("undo-files: write %s: %w", plan.relPath, err)
	}
	return nil
}

func (t *Thread) rollbackUndoPlans(ctx context.Context, applied []undoPlan) error {
	var errs []error
	for i := len(applied) - 1; i >= 0; i-- {
		plan := applied[i]
		if !plan.liveExisted {
			if err := t.runner.Remove(ctx, plan.absPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("undo-files: rollback remove %s: %w", plan.relPath, err))
			}
		} else if err := t.runner.WriteFile(ctx, plan.absPath, plan.liveData, plan.livePerm); err != nil {
			errs = append(errs, fmt.Errorf("undo-files: rollback write %s: %w", plan.relPath, err))
		}
		t.snapshots.Invalidate(plan.relPath)
	}
	return errors.Join(errs...)
}

func resolveUndoPath(cwd, target string) (string, error) {
	if target == "" {
		return "", ErrUndoUnsafePath
	}
	if filepath.IsAbs(target) {
		return filepath.Clean(target), nil
	}
	clean := filepath.Clean(filepath.FromSlash(target))
	if clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrUndoUnsafePath, target)
	}
	return filepath.Join(cwd, clean), nil
}
