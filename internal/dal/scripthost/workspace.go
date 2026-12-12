package scripthost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type RecipeWorkspace struct {
	Root   string
	Subdir string
}

func ResolveRecipeWorkspace(dir string) (RecipeWorkspace, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return RecipeWorkspace{}, err
	}
	cwd, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return RecipeWorkspace{}, err
	}
	for root := cwd; ; root = filepath.Dir(root) {
		_, err := os.Lstat(filepath.Join(root, ".git"))
		if err == nil {
			rel, relErr := filepath.Rel(root, cwd)
			return RecipeWorkspace{Root: root, Subdir: rel}, relErr
		}
		if !errors.Is(err, os.ErrNotExist) {
			return RecipeWorkspace{}, err
		}
		if root == filepath.Dir(root) {
			return RecipeWorkspace{}, ErrNotGitRepo
		}
	}
}

const worktreeCreationMarker = "dalgona-worktree-id"

type NodeWorktree struct {
	Dir  string `json:"dir"`
	Base string `json:"base"`
	ID   string `json:"id"`
}

func (ws RecipeWorkspace) CreateNodeWorktree(ctx context.Context, parent, nodeID, base string) (NodeWorktree, error) {
	tmp, err := os.MkdirTemp(parent, "dalgona-wt-"+nodeID+"-*")
	if err != nil {
		return NodeWorktree{}, fmt.Errorf("scripthost: create worktree dir: %w", err)
	}
	abs, err := filepath.Abs(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return NodeWorktree{}, err
	}
	wt := NodeWorktree{Dir: filepath.Join(abs, "tree"), Base: base, ID: rand.Text()}
	if err := CreateWorktree(ctx, ws.Root, wt.Dir, base); err != nil {
		_ = os.RemoveAll(tmp)
		return NodeWorktree{}, err
	}
	if err := wt.stampCreation(ctx); err != nil {
		wt.Remove(ws)
		return NodeWorktree{}, err
	}
	if err := os.MkdirAll(wt.Workspace(ws), 0o700); err != nil {
		wt.Remove(ws)
		return NodeWorktree{}, err
	}
	return wt, nil
}

func (wt NodeWorktree) stampCreation(ctx context.Context) error {
	marker, err := wt.creationMarker(ctx)
	if err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(wt.ID), 0o600)
}

func (wt NodeWorktree) creationMarker(ctx context.Context) (string, error) {
	gitDir, err := gitRun(ctx, wt.Dir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSuffix(string(gitDir), "\n"), worktreeCreationMarker), nil
}

func (wt NodeWorktree) Workspace(ws RecipeWorkspace) string {
	if wt.Dir == "" {
		return ""
	}
	return filepath.Join(wt.Dir, ws.Subdir)
}

func (wt NodeWorktree) Remove(ws RecipeWorkspace) {
	RemoveWorktree(ws.Root, wt.Dir)
	_ = os.Remove(filepath.Dir(wt.Dir))
}
