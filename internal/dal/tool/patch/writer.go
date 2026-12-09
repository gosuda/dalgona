package patch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type writeState struct {
	file   *stagedFile
	temp   string
	backup string
	dest   *dirPin
	src    *dirPin
}

type writeEffect struct {
	state         *writeState
	target        string
	created       bool
	replaced      bool
	removedSource bool
}

func applyBatch(ctx context.Context, env tool.Env, batch stagedBatch) (tool.Result, error) {
	result, outcome, err := commitBatch(ctx, env, batch)
	if !batch.style.profile() {
		return result, err
	}
	outcome = stamped(batch.style, outcome)
	result.Meta = outcomeMeta(outcome)
	if err == nil {
		return result, nil
	}
	return result, &tool.OutcomeError{Outcome: outcome, Err: err}
}

func commitBatch(ctx context.Context, env tool.Env, batch stagedBatch) (tool.Result, tool.Outcome, error) {
	if len(batch.files) == 0 {
		return tool.Result{Output: []byte("no_change\n"), OK: true}, noChangeOutcome, nil
	}
	defer batch.closePins()
	locked := lockPaths(batch.files)
	pathLocks.acquire(locked)
	defer pathLocks.release(locked)
	if err := verifyBatch(ctx, env, batch.files); err != nil {
		return failedBatch(ctx, err)
	}
	if err := checkNoReplaceSupport(env, batch.files); err != nil {
		return failedBatch(ctx, err)
	}
	states, err := stageWriteSet(ctx, env, batch.files)
	if err != nil {
		return failedBatch(ctx, err)
	}
	effects, failed, commitErr := commitWriteSet(ctx, env, states)
	if commitErr != nil {
		run := commitRun{files: batch.files, states: states, effects: effects, failed: failed, cause: commitErr}
		outcome, err := failCommit(context.WithoutCancel(ctx), env, batch.style, run)
		return tool.Result{Failure: commitFailure(ctx, outcome, commitErr)}, outcome, err
	}
	if outcome, err := settleCommit(context.WithoutCancel(ctx), env, batch, states); err != nil {
		return tool.Result{Failure: commitFailure(ctx, outcome, err)}, outcome, err
	}
	refs := recordSnapshots(env, batch.files)
	return tool.Result{Output: appliedOutput(batch, refs), OK: true}, appliedOutcome, nil
}

func failedBatch(ctx context.Context, err error) (tool.Result, tool.Outcome, error) {
	outcome := outcomeOf(err)
	return tool.Result{Failure: commitFailure(ctx, outcome, err)}, outcome, err
}

func commitFailure(ctx context.Context, outcome tool.Outcome, cause error) tool.FailureKind {
	switch {
	case ctx.Err() != nil:
		return tool.FailureNone
	case outcome.Status != tool.StatusWriteError && outcome.Status != tool.StatusIndeterminate:
		return tool.FailureNone
	case outcome.Reason != tool.ReasonWriteFailed:
		return tool.FailureInternal
	case requestedPathRefusal(cause):
		return tool.FailureNone
	}
	return tool.MachineryFailure(ctx, cause)
}

func requestedPathRefusal(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotRegular)
}

func settleCommit(ctx context.Context, env tool.Env, batch stagedBatch, states []*writeState) (tool.Outcome, error) {
	if !batch.style.profile() {
		cleanupStates(ctx, env, states)
		return appliedOutcome, nil
	}
	cleanupTempStates(ctx, env, states)
	defer closeStates(states)
	if err := syncStates(states); err != nil {
		return syncFailure(ctx, env, batch.files, states, err)
	}
	cleanupBackupStates(ctx, env, states)
	if err := syncStates(states); err != nil {
		return syncFailureAfterCleanup(ctx, env, batch.files, states, err)
	}
	return appliedOutcome, nil
}

func syncFailureOutcome(ctx context.Context, env tool.Env, files []*stagedFile, states []*writeState, cause error) (tool.Outcome, string) {
	paths := verifiedStates(ctx, env, writtenPaths(files))
	outcome := writeOutcome(paths, len(states), 0)
	invalidateAll(env, outcome.Paths)
	head := fmt.Sprintf("patch: the files were written but a directory sync failed: %s. Affected paths: %s.", cause, strings.Join(affectedPaths(states), ", "))
	return outcome, head
}

func syncFailure(ctx context.Context, env tool.Env, files []*stagedFile, states []*writeState, cause error) (tool.Outcome, error) {
	outcome, head := syncFailureOutcome(ctx, env, files, states, cause)
	var out strings.Builder
	out.WriteString(head)
	if outcome.Commit == tool.CommitUnknown {
		for _, state := range states {
			if state.backup == "" {
				continue
			}
			fmt.Fprintf(&out, "\nRetained backup for %s: %s", state.file.path, state.backup)
		}
		return outcome, errors.New(out.String())
	}
	cleanupBackupStates(ctx, env, states)
	return outcome, errors.New(out.String())
}

type keptBackup struct {
	path string
	file string
}

func syncFailureAfterCleanup(ctx context.Context, env tool.Env, files []*stagedFile, states []*writeState, cause error) (tool.Outcome, error) {
	outcome, head := syncFailureOutcome(ctx, env, files, states, cause)
	var out strings.Builder
	out.WriteString(head)
	if outcome.Commit == tool.CommitUnknown {
		kept, failures, recreated := retainCleanupBackups(ctx, env, states)
		for _, backup := range kept {
			fmt.Fprintf(&out, "\nRetained backup for %s: %s", backup.path, backup.file)
		}
		for _, failure := range failures {
			fmt.Fprintf(&out, "\n%s", failure)
		}
		if recreated {
			if err := syncStates(states); err != nil {
				for _, backup := range kept {
					fmt.Fprintf(&out, "\npatch: cannot confirm the retention of the backup for %s: %v", backup.path, err)
				}
			}
		}
	}
	return outcome, errors.New(out.String())
}

func retainCleanupBackups(ctx context.Context, env tool.Env, states []*writeState) (kept []keptBackup, failures []string, recreated bool) {
	for _, state := range states {
		if state.backup == "" {
			continue
		}
		if !backupPresent(ctx, env, state) {
			if err := state.stageWrite(ctx, env, state.src, state.backup, state.file.before); err != nil {
				failures = append(failures, fmt.Sprintf("patch: cannot restore the backup for %s: %v", state.file.path, err))
				continue
			}
			recreated = true
		}
		if backupPresent(ctx, env, state) {
			kept = append(kept, keptBackup{path: state.file.path, file: state.backup})
			continue
		}
		failures = append(failures, fmt.Sprintf("patch: cannot restore the backup for %s", state.file.path))
	}
	return kept, failures, recreated
}

func backupPresent(ctx context.Context, env tool.Env, state *writeState) bool {
	if state.src != nil {
		present, err := state.src.leafExists(filepath.Base(state.backup))
		return err == nil && present
	}
	_, err := env.Runner.Stat(ctx, state.backup)
	return err == nil
}

var syncPinnedDir = func(p *dirPin) error { return p.syncDir() }

func syncStates(states []*writeState) error {
	var failures []error
	for _, state := range states {
		failures = append(failures, syncPinTree(state.dest)...)
		if state.src != state.dest {
			failures = append(failures, syncPinTree(state.src)...)
		}
	}
	return errors.Join(failures...)
}

func syncPinTree(pin *dirPin) []error {
	var failures []error
	failures = append(failures, syncPin(pin))
	for _, parent := range pin.parentPins() {
		failures = append(failures, syncPin(parent))
	}
	return failures
}

func syncPin(pin *dirPin) error {
	if pin == nil {
		return nil
	}
	return syncPinnedDir(pin)
}

type commitRun struct {
	files   []*stagedFile
	states  []*writeState
	effects []*writeEffect
	failed  *writeState
	cause   error
}

func failCommit(ctx context.Context, env tool.Env, style Style, run commitRun) (tool.Outcome, error) {
	rollbackFailures := rollback(ctx, env, run.effects)
	paths := verifiedStates(ctx, env, writtenPaths(run.files))
	outcome := failedCommit(run.cause, paths, len(run.effects), len(rollbackFailures))
	if !style.profile() {
		cleanBackups(ctx, env, run.states, len(rollbackFailures) > 0)
		return outcome, writeError(run.failed, run.cause, run.states, rollbackFailures, false)
	}
	keepAll := outcome.Commit == tool.CommitUnknown
	cleanBackups(ctx, env, run.states, keepAll || len(rollbackFailures) > 0)
	invalidatePaths(env, outcome)
	return outcome, writeError(run.failed, run.cause, run.states, rollbackFailures, keepAll)
}

func cleanBackups(ctx context.Context, env tool.Env, states []*writeState, keep bool) {
	if keep {
		cleanupStatesKeepBackups(ctx, env, states)
		return
	}
	cleanupStates(ctx, env, states)
}

func invalidatePaths(env tool.Env, outcome tool.Outcome) {
	if !slices.Contains([]tool.CommitState{tool.CommitPartial, tool.CommitUnknown, tool.CommitComplete}, outcome.Commit) {
		return
	}
	invalidateAll(env, outcome.Paths)
}

func invalidateAll(env tool.Env, paths []tool.PathState) {
	for _, item := range paths {
		env.Snapshots.Invalidate(item.Path)
	}
}

type pathCheck struct {
	path     string
	absolute string
	pin      *dirPin
	before   string
	after    string
}

func writtenPaths(files []*stagedFile) []pathCheck {
	checks := make([]pathCheck, 0, len(files)*2)
	for _, file := range files {
		after := ""
		if !file.deleted && file.renameTo == "" {
			after = file.afterSHA
		}
		checks = append(checks, pathCheck{path: file.path, absolute: file.absolute, pin: file.pin, before: file.beforeSHA, after: after})
		if file.renameTo != "" {
			checks = append(checks, pathCheck{path: file.renameTo, absolute: file.renameAbs, pin: file.renamePin, after: file.afterSHA})
		}
	}
	return checks
}

func verifiedStates(ctx context.Context, env tool.Env, checks []pathCheck) []tool.PathState {
	states := make([]tool.PathState, 0, len(checks))
	for _, check := range checks {
		current, readable := currentSHA(ctx, env, check)
		states = append(states, tool.PathState{Path: check.path, State: tool.PathStateOf(current, check.before, check.after, readable)})
	}
	return states
}

func currentSHA(ctx context.Context, env tool.Env, check pathCheck) (string, bool) {
	data, err := readPinned(ctx, env, check.pin, check.absolute)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", true
	case err != nil:
		return "", false
	}
	return snapshot.Digest(data), true
}

func verifyBatch(ctx context.Context, env tool.Env, files []*stagedFile) error {
	for _, file := range files {
		if err := verifySource(ctx, env, file); err != nil {
			return err
		}
		if file.renameTo != "" {
			if err := verifyAbsent(ctx, env, file.renamePin, file.renameAbs, file.renameTo); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifySource(ctx context.Context, env tool.Env, file *stagedFile) error {
	if !file.exists {
		return verifyAbsent(ctx, env, file.pin, file.absolute, file.path)
	}
	current, err := readPinned(ctx, env, file.pin, file.absolute)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return reasoned(tool.ReasonPathChanged, fmt.Errorf("patch: %s changed while you were approving. Nothing was written. Try again: %w", file.path, err))
		}
		return fmt.Errorf("patch: cannot read %s before commit: %w", file.path, err)
	}
	if !bytes.Equal(current, file.before) {
		return reasoned(tool.ReasonTargetChanged, fmt.Errorf("patch: %s changed while you were approving. Nothing was written. Try again", file.path))
	}
	return nil
}

func readPinned(ctx context.Context, env tool.Env, pin *dirPin, path string) ([]byte, error) {
	if pin != nil {
		return pin.readFileAt(filepath.Base(path))
	}
	return env.Runner.ReadFile(ctx, path)
}

func verifyAbsent(ctx context.Context, env tool.Env, pin *dirPin, absolute, display string) error {
	if pin != nil {
		return verifyAbsentAt(pin, absolute, display)
	}
	return verifyAbsentPath(ctx, env, absolute, display)
}

func verifyAbsentAt(pin *dirPin, absolute, display string) error {
	exists, err := pin.leafExistsAfterChain(filepath.Base(absolute), display)
	if err != nil {
		return fmt.Errorf("patch: cannot inspect %s: %w", display, err)
	}
	if exists {
		return reasoned(tool.ReasonPathChanged, fmt.Errorf("patch: %s already exists", display))
	}
	return nil
}

func verifyAbsentPath(ctx context.Context, env tool.Env, absolute, display string) error {
	_, err := env.Runner.Stat(ctx, absolute)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		return reasoned(tool.ReasonPathChanged, fmt.Errorf("patch: %s already exists", display))
	}
	return fmt.Errorf("patch: cannot inspect %s: %w", display, err)
}

type linkFileRunner interface {
	LinkFile(ctx context.Context, oldpath, newpath string) error
}

func supportsNoReplace(run runner.Runner) bool {
	if tool.IsLocalRunner(run) {
		return true
	}
	_, ok := run.(linkFileRunner)
	return ok
}

func checkNoReplaceSupport(env tool.Env, files []*stagedFile) error {
	if supportsNoReplace(env.Runner) {
		return nil
	}
	for _, file := range files {
		if !file.exists || file.renameTo != "" {
			return reasoned(tool.ReasonNoReplaceUnavailable, errors.New("patch: no_replace_unavailable on this runner"))
		}
	}
	return nil
}

func stageWriteSet(ctx context.Context, env tool.Env, files []*stagedFile) ([]*writeState, error) {
	states := make([]*writeState, 0, len(files))
	for _, file := range files {
		state, err := stageOneWrite(ctx, env, file)
		if err != nil {
			cleanupStates(ctx, env, states)
			return nil, err
		}
		states = append(states, state)
		if err := ctx.Err(); err != nil {
			cleanupStates(ctx, env, states)
			return nil, err
		}
	}
	return states, nil
}

func stageOneWrite(ctx context.Context, env tool.Env, file *stagedFile) (*writeState, error) {
	suffix, err := tempSuffix()
	if err != nil {
		return nil, err
	}
	state := &writeState{file: file, dest: file.publishPin(), src: file.pin}
	target := file.absolute
	if file.renameTo != "" {
		target = file.renameAbs
	}
	if !file.deleted {
		if err := state.dest.mkdirChain(file.path, 0o700); err != nil {
			state.closePins()
			return nil, err
		}
		state.temp = target + ".dalgona-tmp-" + suffix
		if err := state.stageWrite(ctx, env, state.dest, state.temp, file.after); err != nil {
			state.closePins()
			return nil, fmt.Errorf("patch: cannot stage %s: %w", file.path, err)
		}
	}
	if file.exists {
		state.backup = file.absolute + ".dalgona-backup-" + suffix
		if err := state.stageWrite(ctx, env, state.src, state.backup, file.before); err != nil {
			if state.temp != "" {
				_ = state.removeAt(ctx, env, state.dest, state.temp)
			}
			state.closePins()
			return nil, fmt.Errorf("patch: cannot back up %s: %w", file.path, err)
		}
	}
	return state, nil
}

func (s *writeState) stageWrite(ctx context.Context, env tool.Env, pin *dirPin, path string, data []byte) error {
	if pin != nil {
		return pin.writeFileAt(filepath.Base(path), data, s.file.mode)
	}
	return env.Runner.WriteFile(ctx, path, data, s.file.mode)
}

func (s *writeState) removeAt(ctx context.Context, env tool.Env, pin *dirPin, path string) error {
	if pin != nil {
		return pin.unlinkFileAt(filepath.Base(path))
	}
	return env.Runner.Remove(ctx, path)
}

func (s *writeState) closePins() {
	s.dest.close()
	s.src.close()
}

func tempSuffix() (string, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("patch: allocate temporary name: %w", err)
	}
	return hex.EncodeToString(random[:]), nil
}

func commitWriteSet(ctx context.Context, env tool.Env, states []*writeState) ([]*writeEffect, *writeState, error) {
	commitCtx := context.WithoutCancel(ctx)
	var effects []*writeEffect
	for _, state := range states {
		if len(effects) == 0 {
			if err := ctx.Err(); err != nil {
				return effects, state, err
			}
		}
		effect, err := commitOne(commitCtx, env, state)
		if err != nil {
			if effect != nil {
				effects = append(effects, effect)
			}
			return effects, state, err
		}
		effects = append(effects, effect)
	}
	return effects, nil, nil
}

func commitOne(ctx context.Context, env tool.Env, state *writeState) (*writeEffect, error) {
	file := state.file
	if file.deleted {
		if err := state.removeAt(ctx, env, state.src, file.absolute); err != nil {
			return nil, fmt.Errorf("patch: cannot delete %s: %w", file.path, err)
		}
		return &writeEffect{state: state, target: file.absolute, removedSource: true}, nil
	}
	if file.renameTo != "" {
		return commitRename(ctx, env, state)
	}
	publish := publishExisting
	if !file.exists {
		publish = publishAbsent
	}
	if err := publish(ctx, env, state, file.absolute); err != nil {
		return nil, fmt.Errorf("patch: cannot write %s: %w", file.absolute, err)
	}
	return &writeEffect{state: state, target: file.absolute, created: !file.exists, replaced: file.exists}, nil
}

func commitRename(ctx context.Context, env tool.Env, state *writeState) (*writeEffect, error) {
	file := state.file
	if err := publishAbsent(ctx, env, state, file.renameAbs); err != nil {
		return nil, fmt.Errorf("patch: cannot write %s: %w", file.renameAbs, err)
	}
	effect := &writeEffect{state: state, target: file.renameAbs, created: true}
	if err := state.removeAt(ctx, env, state.src, file.absolute); err != nil {
		return effect, fmt.Errorf("patch: cannot remove rename source %s: %w", file.path, err)
	}
	effect.removedSource = true
	return effect, nil
}

func publishExisting(ctx context.Context, env tool.Env, state *writeState, target string) error {
	if state.dest != nil {
		if err := state.dest.renameFileAt(filepath.Base(state.temp), filepath.Base(target)); err != nil {
			return err
		}
		state.temp = ""
		return nil
	}
	return env.Runner.WriteFile(ctx, target, state.file.after, state.file.mode)
}

func publishAbsent(ctx context.Context, env tool.Env, state *writeState, target string) error {
	if state.dest != nil {
		return state.dest.linkFileAt(filepath.Base(state.temp), filepath.Base(target))
	}
	if linker, ok := env.Runner.(linkFileRunner); ok {
		return linker.LinkFile(ctx, state.temp, target)
	}
	if !tool.IsLocalRunner(env.Runner) {
		return reasoned(tool.ReasonNoReplaceUnavailable, errors.New("no_replace_unavailable"))
	}
	return os.Link(state.temp, target)
}

func rollback(ctx context.Context, env tool.Env, effects []*writeEffect) []string {
	var failures []string
	for _, effect := range slices.Backward(effects) {
		if err := restoreEffect(ctx, env, effect); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v (backup %s)", effect.target, err, effect.state.backup))
		}
	}
	return failures
}

func restoreEffect(ctx context.Context, env tool.Env, effect *writeEffect) error {
	state := effect.state
	file := state.file
	var failures []error
	if effect.created {
		if err := state.removeAt(ctx, env, state.dest, effect.target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	if effect.replaced {
		if err := state.restoreAt(ctx, env, state.dest, effect.target); err != nil {
			failures = append(failures, err)
		}
	}
	if effect.removedSource || file.deleted {
		if err := state.restoreAt(ctx, env, state.src, file.absolute); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *writeState) restoreAt(ctx context.Context, env tool.Env, pin *dirPin, path string) error {
	if pin == nil {
		return env.Runner.WriteFile(ctx, path, s.file.before, s.file.mode)
	}
	suffix, err := tempSuffix()
	if err != nil {
		return err
	}
	base := filepath.Base(path)
	temp := base + ".dalgona-restore-" + suffix
	if err := pin.writeFileAt(temp, s.file.before, s.file.mode); err != nil {
		return err
	}
	if err := pin.renameFileAt(temp, base); err != nil {
		_ = pin.unlinkFileAt(temp)
		return err
	}
	return nil
}

func cleanupStates(ctx context.Context, env tool.Env, states []*writeState) {
	removeScratch(ctx, env, states)
	closeStates(states)
}

func removeScratch(ctx context.Context, env tool.Env, states []*writeState) {
	for _, state := range states {
		cleanupTempState(ctx, env, state)
		cleanupBackupState(ctx, env, state)
	}
}

func cleanupTempStates(ctx context.Context, env tool.Env, states []*writeState) {
	for _, state := range states {
		cleanupTempState(ctx, env, state)
	}
}

func cleanupBackupStates(ctx context.Context, env tool.Env, states []*writeState) {
	for _, state := range states {
		cleanupBackupState(ctx, env, state)
	}
}

func closeStates(states []*writeState) {
	for _, state := range states {
		state.closePins()
	}
}

func cleanupStatesKeepBackups(ctx context.Context, env tool.Env, states []*writeState) {
	for _, state := range states {
		cleanupTempState(ctx, env, state)
		state.closePins()
	}
}

func cleanupTempState(ctx context.Context, env tool.Env, state *writeState) {
	if state.temp != "" {
		_ = state.removeAt(ctx, env, state.dest, state.temp)
	}
}

func cleanupBackupState(ctx context.Context, env tool.Env, state *writeState) {
	if state.backup != "" {
		_ = state.removeAt(ctx, env, state.src, state.backup)
	}
}

func writeError(failed *writeState, cause error, states []*writeState, rollbackFailures []string, keepAll bool) error {
	var out strings.Builder
	if failed != nil {
		fmt.Fprintf(&out, "patch: commit failed at %s: %v. ", failed.file.path, cause)
	} else {
		fmt.Fprintf(&out, "patch: commit failed: %v. ", cause)
	}
	if len(rollbackFailures) == 0 {
		out.WriteString("All completed writes were restored. ")
	} else {
		out.WriteString("Rollback was incomplete. ")
	}
	fmt.Fprintf(&out, "Affected paths: %s.", strings.Join(affectedPaths(states), ", "))
	for _, failure := range rollbackFailures {
		fmt.Fprintf(&out, "\n%s", failure)
	}
	if len(rollbackFailures) > 0 || keepAll {
		for _, state := range states {
			if state.backup != "" {
				fmt.Fprintf(&out, "\nRetained backup for %s: %s", state.file.path, state.backup)
			}
		}
	}
	return errors.New(out.String())
}

func affectedPaths(states []*writeState) []string {
	paths := make([]string, 0, len(states)*2)
	for _, state := range states {
		paths = append(paths, state.file.path)
		if state.file.renameTo != "" {
			paths = append(paths, state.file.renameTo)
		}
	}
	return paths
}

func recordSnapshots(env tool.Env, files []*stagedFile) map[string]string {
	refs := make(map[string]string)
	if env.Snapshots == nil {
		return refs
	}
	for _, file := range files {
		path := file.path
		switch {
		case file.deleted:
			env.Snapshots.Remove(path, file.before)
			continue
		case file.renameTo != "":
			path = file.renameTo
			refs[path] = env.Snapshots.Rename(file.path, path, file.before, file.after, file.splices)
		case file.sound:
			refs[path] = env.Snapshots.Record(path, file.before, file.after, file.splices)
		default:
			refs[path] = env.Snapshots.Put(path, file.after, nil)
		}
	}
	return refs
}

func appliedOutput(batch stagedBatch, refs map[string]string) []byte {
	var out strings.Builder
	if batch.summary == "" {
		fmt.Fprintf(&out, "patch: applied %d file(s)\n", len(batch.files))
	} else {
		out.WriteString(batch.summary)
	}
	for _, file := range batch.files {
		path := file.path
		if file.renameTo != "" {
			path = file.renameTo
		}
		if file.deleted {
			fmt.Fprintf(&out, "[%s#DELETED]\n", path)
			continue
		}
		fmt.Fprintf(&out, "[%s#%s]\n", path, snapshot.Tag("whole", file.after))
		writeAppliedLines(&out, file)
		if ref := refs[path]; ref != "" {
			fmt.Fprintf(&out, "[%s@%s]\n", snapshot.HeaderPath(path), ref)
			continue
		}
		if batch.style.profile() {
			fmt.Fprintf(&out, "patch: %s has no new reference. Read it again before the next edit\n", path)
		}
	}
	return []byte(out.String())
}

func writeAppliedLines(out *strings.Builder, file *stagedFile) {
	text := strings.TrimPrefix(string(file.after), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		if i == 2000 {
			fmt.Fprintf(out, "[Truncated: %d more lines]\n", len(lines)-i)
			return
		}
		fmt.Fprintf(out, "%d:%s\n", i+1, line)
	}
}
