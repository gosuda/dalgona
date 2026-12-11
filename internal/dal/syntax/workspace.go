package syntax

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	defaultWorkspaceMaxWalkFiles  = 10_000
	defaultWorkspaceMaxParseFiles = 256
	defaultWorkspaceMaxFileBytes  = 256 << 10
	defaultWorkspaceMaxParseBytes = 2 << 20
	workspaceParseWorkers         = 4
)

var skippedWorkspaceDirs = map[string]bool{
	".git":          true,
	".hg":           true,
	".svn":          true,
	".references":   true,
	".outline":      true,
	".omp":          true,
	".svelte-kit":   true,
	".cache":        true,
	".venv":         true,
	".ruff_cache":   true,
	".build-target": true,
	"node_modules":  true,
	"vendor":        true,
	"target":        true,
	"dist":          true,
	"bin":           true,
	"__pycache__":   true,
}

type scanBudget struct {
	maxWalkFiles  int
	maxParseFiles int
	maxFileBytes  int64
	maxParseBytes int64
}

type workspaceScan struct {
	root   string
	budget scanBudget
	accept func(Language) bool
	match  func([]byte) bool
}

type workspaceCandidate struct {
	rel  string
	abs  string
	lang Language
}

type workspaceJob struct {
	rel  string
	lang Language
	data []byte
}

func normalizeBudget(maxFiles int, maxBytes int64) scanBudget {
	b := scanBudget{
		maxWalkFiles:  defaultWorkspaceMaxWalkFiles,
		maxParseFiles: defaultWorkspaceMaxParseFiles,
		maxFileBytes:  defaultWorkspaceMaxFileBytes,
		maxParseBytes: defaultWorkspaceMaxParseBytes,
	}
	if maxFiles > 0 {
		b.maxParseFiles = maxFiles
	}
	if maxBytes > 0 {
		b.maxParseBytes = maxBytes
	}
	return b
}

func resolveWorkspaceRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errors.New("syntax: workspace root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("syntax: resolve root: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("syntax: stat root: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("syntax: %s is not a directory", abs)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("syntax: resolve root: %w", err)
	}
	return resolved, nil
}

func collectWorkspaceJobs(ctx context.Context, scan workspaceScan) ([]workspaceJob, bool, error) {
	candidates, walkTruncated, err := walkWorkspaceCandidates(ctx, scan)
	if err != nil {
		return nil, false, err
	}
	jobs, parseTruncated, err := admitWorkspaceJobs(ctx, candidates, scan)
	if err != nil {
		return nil, false, err
	}
	return jobs, walkTruncated || parseTruncated, nil
}

type workspaceWalker struct {
	scan       workspaceScan
	walked     int
	truncated  bool
	candidates []workspaceCandidate
}

func walkWorkspaceCandidates(ctx context.Context, scan workspaceScan) ([]workspaceCandidate, bool, error) {
	w := &workspaceWalker{scan: scan}
	err := filepath.WalkDir(scan.root, func(path string, d fs.DirEntry, walkErr error) error {
		return w.walkEntry(ctx, path, d, walkErr)
	})
	if err != nil {
		return nil, false, err
	}
	slices.SortFunc(w.candidates, func(a, b workspaceCandidate) int {
		return cmp.Compare(a.rel, b.rel)
	})
	return w.candidates, w.truncated, nil
}

func (w *workspaceWalker) walkEntry(ctx context.Context, path string, d fs.DirEntry, walkErr error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("syntax: %w", ctxErr)
	}
	if walkErr != nil {
		if path == w.scan.root {
			return walkErr
		}
		return nil
	}
	if path == w.scan.root {
		return nil
	}
	return w.visit(path, d)
}

func (w *workspaceWalker) visit(path string, d fs.DirEntry) error {
	if d.Type()&fs.ModeSymlink != 0 {
		return nil
	}
	if d.IsDir() {
		if skippedWorkspaceDirs[d.Name()] {
			return fs.SkipDir
		}
		return nil
	}
	if !d.Type().IsRegular() {
		return nil
	}
	if w.walked >= w.scan.budget.maxWalkFiles {
		w.truncated = true
		return filepath.SkipAll
	}
	w.walked++
	return w.appendCandidate(path)
}

func (w *workspaceWalker) appendCandidate(path string) error {
	rel, err := filepath.Rel(w.scan.root, path)
	if err != nil {
		return nil
	}
	rel = filepath.ToSlash(rel)
	lang, ok := ForPath(rel)
	if !ok || !w.scan.accept(lang) {
		return nil
	}
	w.candidates = append(w.candidates, workspaceCandidate{rel: rel, abs: path, lang: lang})
	return nil
}

func admitWorkspaceJobs(ctx context.Context, candidates []workspaceCandidate, scan workspaceScan) ([]workspaceJob, bool, error) {
	var jobs []workspaceJob
	var parsedBytes int64
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, false, fmt.Errorf("syntax: %w", err)
		}
		data, ok := readBoundedWithinRoot(scan.root, cand.abs, scan.budget.maxFileBytes)
		if !ok || (scan.match != nil && !scan.match(data)) {
			continue
		}
		if len(jobs) >= scan.budget.maxParseFiles || parsedBytes+int64(len(data)) > scan.budget.maxParseBytes {
			return jobs, true, nil
		}
		parsedBytes += int64(len(data))
		jobs = append(jobs, workspaceJob{rel: cand.rel, lang: cand.lang, data: data})
	}
	return jobs, false, nil
}

func isBoundedRegularInfo(info fs.FileInfo, maxBytes int64) bool {
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	return info.Size() <= maxBytes
}

func readBoundedWithinRoot(absRoot, path string, maxBytes int64) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !isBoundedRegularInfo(info, maxBytes) {
		return nil, false
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil || !withinWorkspaceRoot(absRoot, realPath) {
		return nil, false
	}
	return readBoundedRegular(realPath, maxBytes)
}

func withinWorkspaceRoot(absRoot, target string) bool {
	rel, err := filepath.Rel(absRoot, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func readBoundedRegular(path string, maxBytes int64) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !isBoundedRegularInfo(info, maxBytes) {
		return nil, false
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes || bytes.IndexByte(data, 0) >= 0 {
		return nil, false
	}
	return data, true
}

func runWorkspaceJobs[T any](jobs []workspaceJob, fn func(*Parser, workspaceJob) (T, error)) ([]T, error) {
	results := make([]T, len(jobs))
	if len(jobs) == 0 {
		return results, nil
	}
	errs := make([]error, len(jobs))
	pending := make(chan int, len(jobs))
	for i := range jobs {
		pending <- i
	}
	close(pending)
	var wg sync.WaitGroup
	for range min(workspaceParseWorkers, len(jobs)) {
		wg.Go(func() {
			parsers := make(map[string]*Parser)
			for i := range pending {
				job := jobs[i]
				parser, ok := parsers[job.lang.Name()]
				if !ok {
					parser = job.lang.NewParser()
					parsers[job.lang.Name()] = parser
				}
				results[i], errs[i] = fn(parser, job)
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

func containsAnyBytes(data []byte, needles [][]byte) bool {
	if len(needles) == 0 {
		return true
	}
	for _, needle := range needles {
		if len(needle) > 0 && bytes.Contains(data, needle) {
			return true
		}
	}
	return false
}

func containsFold(data []byte, lowerNeedle string) bool {
	if lowerNeedle == "" {
		return true
	}
	if !isASCII(lowerNeedle) {
		return strings.Contains(strings.ToLower(string(data)), lowerNeedle)
	}
	n := len(lowerNeedle)
	if len(data) < n {
		return false
	}
	first := lowerNeedle[0]
	for i := 0; i <= len(data)-n; i++ {
		if toLowerASCII(data[i]) != first {
			continue
		}
		if matchASCIIFold(data[i:i+n], lowerNeedle) {
			return true
		}
	}
	return false
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func toLowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func matchASCIIFold(chunk []byte, lowerNeedle string) bool {
	for i := 1; i < len(lowerNeedle); i++ {
		if toLowerASCII(chunk[i]) != lowerNeedle[i] {
			return false
		}
	}
	return true
}
