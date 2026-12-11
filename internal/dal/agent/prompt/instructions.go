package prompt

import (
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	instructionLimit       = 32 * 1024
	nestedInstructionLimit = 8 * 1024
)

func Instructions(home, cwd string) string {
	var wsRoot, resolvedCWD string
	if cwd != "" {
		resolvedCWD = resolveClean(cwd)
		wsRoot = resolveClean(repositoryRoot(resolvedCWD))
	}
	paths := collectInstructionPaths(home, wsRoot, resolvedCWD)
	rendered := renderInstructionFiles(paths, instructionLimit)
	return joinNonEmptySections(rendered, alwaysOnRules(home, wsRoot, resolvedCWD))
}

func resolveClean(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

func collectInstructionPaths(home, wsRoot, resolvedCWD string) []string {
	paths := make([]string, 0, 3)
	homeFile := ""
	if homeRoot, err := filepath.EvalSymlinks(filepath.Clean(home)); err == nil {
		if resolved, ok := regularWorkspaceFile(homeRoot, filepath.Join(homeRoot, "AGENTS.md")); ok {
			paths = append(paths, resolved)
			homeFile = resolved
		}
	}
	if wsRoot == "" {
		return paths
	}
	for _, dir := range directoriesDown(wsRoot, resolvedCWD) {
		if resolved, ok := firstInstruction(wsRoot, dir); ok && resolved != homeFile {
			paths = append(paths, resolved)
		}
	}
	return paths
}

func Nested(cwd, readPath string, seen map[string]bool) (string, []string) {
	root, resolved, ok := resolvedReadPath(cwd, readPath)
	if !ok {
		return "", nil
	}
	relFile, err := filepath.Rel(root, resolved)
	if err != nil || outsidePath(relFile) {
		return "", nil
	}
	nestedText, added := renderNewInstructions(collectNestedInstructionFiles(root, relFile), seen)
	ruleText, ruleAdded := matchedPathRules(root, relFile, seen)
	return joinNonEmptySections(nestedText, ruleText), append(added, ruleAdded...)
}

func collectNestedInstructionFiles(root, relFile string) []string {
	relDir := filepath.Dir(relFile)
	if relDir == "." || outsidePath(relDir) {
		return nil
	}
	var kept []string
	for _, candidate := range nestedInstructionPaths(root, relDir) {
		if target, found := regularWorkspaceFile(root, candidate); found {
			kept = append(kept, target)
		}
	}
	return kept
}

func joinNonEmptySections(left, right string) string {
	if left == "" {
		return right
	}
	if right == "" {
		return left
	}
	return left + "\n\n" + right
}

func repositoryRoot(cwd string) string {
	current := filepath.Clean(cwd)
	for {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(cwd)
		}
		current = parent
	}
}

func directoriesDown(root, cwd string) []string {
	rel, err := filepath.Rel(root, cwd)
	if err != nil || outsidePath(rel) {
		return []string{filepath.Clean(cwd)}
	}
	if rel == "." {
		return []string{filepath.Clean(root)}
	}
	dirs := make([]string, 0, strings.Count(rel, string(filepath.Separator))+2)
	current := filepath.Clean(root)
	dirs = append(dirs, current)
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		dirs = append(dirs, current)
	}
	return dirs
}

func firstInstruction(root, dir string) (string, bool) {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if resolved, ok := regularWorkspaceFile(root, filepath.Join(dir, name)); ok {
			return resolved, true
		}
	}
	return "", false
}

func renderInstructionFiles(paths []string, limit int) string {
	sections := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		if text, ok := readCapped(path, limit); ok {
			sections = append(sections, wrapInstruction(path, text))
		}
	}
	return strings.Join(sections, "\n\n")
}

func renderNewInstructions(paths []string, seen map[string]bool) (string, []string) {
	sections := make([]string, 0, len(paths))
	newlySeen := make([]string, 0, len(paths))
	for _, path := range paths {
		if seen[path] {
			continue
		}
		if text, ok := readCapped(path, nestedInstructionLimit); ok {
			seen[path] = true
			newlySeen = append(newlySeen, path)
			sections = append(sections, wrapInstruction(path, text))
		}
	}
	return strings.Join(sections, "\n\n"), newlySeen
}

func nestedInstructionPaths(root, rel string) []string {
	parts := strings.Split(rel, string(filepath.Separator))
	paths := make([]string, 0, len(parts)*2)
	current := root
	for _, part := range parts {
		current = filepath.Join(current, part)
		paths = append(paths, filepath.Join(current, "AGENTS.md"), filepath.Join(current, "CLAUDE.md"))
	}
	return paths
}

func resolvedReadPath(cwd, readPath string) (string, string, bool) {
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", "", false
	}
	candidate := readPath
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", "", false
	}
	return root, resolved, true
}

func outsidePath(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
}

func readCapped(path string, limit int) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	data, readErr := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return "", false
	}
	if len(data) <= limit {
		return string(data), true
	}
	return truncateInstruction(data, limit), true
}

func truncateInstruction(data []byte, limit int) string {
	text := truncateUTF8Bytes(data, limit)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return fmt.Sprintf("%s[instructions truncated at %d KiB]\n", text, limit/1024)
}

func wrapInstruction(path, text string) string {
	return `<instructions path="` + html.EscapeString(path) + `">` + text + `</instructions>`
}
