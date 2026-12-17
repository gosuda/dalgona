package scripthost

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/script"
)

func (st *runState) removeWaveWorktrees() {
	for _, wt := range st.worktrees {
		wt.Remove(st.workspace)
	}
	st.worktrees = st.worktrees[:0]
}

func (st *runState) nodeWorktree(ctx context.Context, work scheduledNode, base string) (NodeWorktree, error) {
	if len(work.node.Writes) == 0 || st.workspace.Root == "" || st.waveApplied {
		return NodeWorktree{}, nil
	}
	if st.fx == nil || st.spec.Worker != nil {
		return st.createWorktree(ctx, work, base)
	}
	return st.durableWorktree(ctx, work, base)
}

func (st *runState) durableWorktree(ctx context.Context, work scheduledNode, base string) (NodeWorktree, error) {
	slot := script.Slot{Run: st.runID, N: maxNodes + work.slotN, Op: "worktree", ArgsSHA: script.ArgsSHA(quoteJSON(work.node.ID + "\n" + st.workspace.Root + "\n" + st.workspace.Subdir))}
	if rec, ok := st.fx.Lookup(slot.Run, slot.N); ok {
		wt, err := st.restoreWorktree(ctx, slot, rec)
		if err != nil {
			return NodeWorktree{}, fmt.Errorf("scripthost: node %s: recover worktree: %w", work.node.ID, err)
		}
		st.worktrees = append(st.worktrees, wt)
		return wt, nil
	}
	if err := st.requireUnspawned(work); err != nil {
		return NodeWorktree{}, err
	}
	wt, err := st.createWorktree(ctx, work, base)
	if err != nil {
		return NodeWorktree{}, err
	}
	raw, err := encodeWorktree(wt)
	if err != nil {
		return NodeWorktree{}, err
	}
	return wt, st.fx.Record(slot, raw)
}

func (st *runState) createWorktree(ctx context.Context, work scheduledNode, base string) (NodeWorktree, error) {
	wt, err := st.workspace.CreateNodeWorktree(ctx, st.spec.WorktreeRoot, work.node.ID, base)
	if err != nil {
		return NodeWorktree{}, err
	}
	st.worktrees = append(st.worktrees, wt)
	return wt, nil
}

func (st *runState) requireUnspawned(work scheduledNode) error {
	records, _, err := st.fx.t.Records()
	if err != nil {
		return err
	}
	id := callID(st.runID, work.slotN)
	for _, item := range scopedRecords(records) {
		if child, ok := item.Event.(event.ChildSpawned); ok && child.CallID == id {
			return fmt.Errorf("scripthost: node %s: missing recorded worktree", work.node.ID)
		}
	}
	if _, ok := st.fx.Lookup(st.runID, work.slotN); ok {
		return fmt.Errorf("scripthost: node %s: missing recorded worktree", work.node.ID)
	}
	return nil
}

func (st *runState) restoreWorktree(ctx context.Context, slot script.Slot, rec script.Recorded) (NodeWorktree, error) {
	if rec.Interrupted || rec.Op != slot.Op || rec.ArgsSHA != slot.ArgsSHA || rec.Error != "" {
		return NodeWorktree{}, fmt.Errorf("invalid worktree effect %d", slot.N)
	}
	wt, err := decodeWorktree(rec.Result)
	if err != nil {
		return NodeWorktree{}, fmt.Errorf("decode worktree effect %d: %w", slot.N, err)
	}
	if !hasWorktreeIdentity(wt) {
		return NodeWorktree{}, fmt.Errorf("invalid worktree identity at effect %d", slot.N)
	}
	if err = st.checkWorktreeSnapshot(ctx, wt); err != nil {
		return NodeWorktree{}, err
	}
	return wt, nil
}

func hasWorktreeIdentity(wt NodeWorktree) bool {
	return filepath.IsAbs(wt.Dir) && filepath.Base(wt.Dir) == "tree" && strings.HasPrefix(filepath.Base(filepath.Dir(wt.Dir)), "dalgona-wt-") && wt.Base != "" && wt.ID != ""
}

func (st *runState) checkWorktreeSnapshot(ctx context.Context, wt NodeWorktree) error {
	if info, err := os.Lstat(filepath.Join(wt.Dir, ".git")); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("missing original worktree at %q", wt.Dir)
	}
	dir, err := filepath.EvalSymlinks(wt.Dir)
	if err != nil {
		return err
	}
	matches, err := worktreeSnapshotMatches(ctx, st.workspace.Root, wt.Dir, dir, wt.Base)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("worktree at %q no longer matches its snapshot", wt.Dir)
	}
	return checkWorktreeCreation(ctx, wt)
}

func worktreeSnapshotMatches(ctx context.Context, root, wtDir, dir, base string) (bool, error) {
	head, err := gitRun(ctx, wtDir, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false, err
	}
	rootCommon, err := gitRevParsePath(ctx, root, "--git-common-dir")
	if err != nil {
		return false, err
	}
	worktreeCommon, err := gitRevParsePath(ctx, wtDir, "--git-common-dir")
	if err != nil {
		return false, err
	}
	admin, err := gitRevParsePath(ctx, wtDir, "--absolute-git-dir")
	if err != nil {
		return false, err
	}
	registered, err := readWorktreeGitdir(admin)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(head)) == base && rootCommon == worktreeCommon && registered == filepath.Join(dir, ".git"), nil
}

func gitRevParsePath(ctx context.Context, dir, arg string) (string, error) {
	raw, err := gitRun(ctx, dir, nil, "rev-parse", arg)
	if err != nil {
		return "", err
	}
	path := strings.TrimSpace(string(raw))
	if path == "" {
		return "", fmt.Errorf("git rev-parse %s: empty path", arg)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return filepath.EvalSymlinks(path)
}

func readWorktreeGitdir(admin string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return "", err
	}
	raw = bytes.TrimSuffix(raw, []byte("\n"))
	path := filepath.Clean(filepath.FromSlash(string(raw)))
	if !filepath.IsAbs(path) {
		path = filepath.Join(admin, path)
	}
	return filepath.EvalSymlinks(path)
}

func checkWorktreeCreation(ctx context.Context, wt NodeWorktree) error {
	marker, err := wt.creationMarker(ctx)
	if err != nil {
		return err
	}
	id, err := os.ReadFile(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if string(id) != wt.ID {
		return fmt.Errorf("worktree at %q is not its original creation", wt.Dir)
	}
	return nil
}

func encodeWorktree(wt NodeWorktree) (jsontext.Value, error) {
	out, err := jsontext.AppendQuote([]byte(`{"dir":`), wt.Dir)
	if err != nil {
		return nil, err
	}
	out, err = jsontext.AppendQuote(append(out, `,"base":`...), wt.Base)
	if err != nil {
		return nil, err
	}
	out, err = jsontext.AppendQuote(append(out, `,"id":`...), wt.ID)
	if err != nil {
		return nil, err
	}
	return append(out, '}'), nil
}

func decodeWorktree(raw jsontext.Value) (NodeWorktree, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.ReadToken()
	if err != nil {
		return NodeWorktree{}, err
	}
	if start.Kind() != jsontext.KindBeginObject {
		return NodeWorktree{}, errors.New("worktree record is not an object")
	}
	var wt NodeWorktree
	for decoder.PeekKind() != jsontext.KindEndObject {
		if err = readWorktreeMember(decoder, &wt); err != nil {
			return NodeWorktree{}, err
		}
	}
	if _, err = decoder.ReadToken(); err != nil {
		return NodeWorktree{}, err
	}
	if _, err = decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return NodeWorktree{}, errors.New("worktree record has trailing data")
	}
	return wt, nil
}

func readWorktreeMember(decoder *jsontext.Decoder, wt *NodeWorktree) error {
	name, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	member := name.String()
	var field *string
	switch member {
	case "dir":
		field = &wt.Dir
	case "base":
		field = &wt.Base
	case "id":
		field = &wt.ID
	default:
		return decoder.SkipValue()
	}
	value, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	if value.Kind() != jsontext.KindString {
		return fmt.Errorf("worktree member %q is not a string", member)
	}
	*field = value.String()
	return nil
}

func (st *runState) appliedSlot() script.Slot {
	return script.Slot{Run: st.runID, N: 2*maxNodes + st.nextSlot, Op: "wave-applied", ArgsSHA: script.ArgsSHA(quoteJSON(st.workspace.Root + "\n" + st.workspace.Subdir))}
}

func (st *runState) checkWaveApplied() error {
	st.waveApplied = false
	if st.fx == nil || st.spec.Worker != nil {
		return nil
	}
	slot := st.appliedSlot()
	rec, ok := st.fx.Lookup(slot.Run, slot.N)
	if !ok {
		return nil
	}
	if rec.Op != slot.Op || rec.ArgsSHA != slot.ArgsSHA || rec.Interrupted || !bytes.Equal(rec.Result, jsontext.Value("true")) {
		return fmt.Errorf("scripthost: invalid wave effect %d", slot.N)
	}
	st.waveApplied = true
	return nil
}
