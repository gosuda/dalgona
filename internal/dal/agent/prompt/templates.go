package prompt

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	maxPromptTemplates     = 64
	maxPromptTemplateBytes = 16 * 1024
)

type Template struct {
	Name        string
	Description string
	Path        string
	Body        string
}

func LoadTemplates(home, cwd string) ([]Template, error) {
	roots := templateRoots(home, cwd)
	out := make([]Template, 0)
	seen := make(map[string]struct{})
	for _, root := range roots {
		found := scanTemplateDir(root.base, root.dir, seen, maxPromptTemplates-len(out))
		out = append(out, found...)
		if len(out) >= maxPromptTemplates {
			break
		}
	}
	slices.SortFunc(out, func(a, b Template) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

type scopedDir struct {
	base string
	dir  string
}

func templateRoots(home, cwd string) []scopedDir {
	var roots []scopedDir
	if cwd != "" {
		if resolved, err := filepath.EvalSymlinks(filepath.Clean(cwd)); err == nil {
			roots = append(roots, scopedDir{base: resolved, dir: filepath.Join(resolved, ".dalgona", "prompts")})
		}
	}
	if home != "" {
		if resolved, err := filepath.EvalSymlinks(filepath.Clean(home)); err == nil {
			roots = append(roots, scopedDir{base: resolved, dir: filepath.Join(resolved, "prompts")})
		}
	}
	return roots
}

func scanTemplateDir(root, dir string, seen map[string]struct{}, limit int) []Template {
	if limit <= 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	out := make([]Template, 0, min(len(entries), limit))
	for _, entry := range entries {
		if len(out) >= limit {
			break
		}
		if tmpl, ok := loadTemplateEntry(root, dir, entry, seen); ok {
			out = append(out, tmpl)
		}
	}
	return out
}

func loadTemplateEntry(root, dir string, entry os.DirEntry, seen map[string]struct{}) (Template, bool) {
	if !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
		return Template{}, false
	}
	name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
	if name == "" {
		return Template{}, false
	}
	if _, dup := seen[name]; dup {
		return Template{}, false
	}
	resolved, ok := regularWorkspaceFile(root, filepath.Join(dir, entry.Name()))
	if !ok {
		return Template{}, false
	}
	raw, ok := readCapped(resolved, maxPromptTemplateBytes)
	if !ok {
		return Template{}, false
	}
	desc, body := parseTemplateDoc(raw)
	seen[name] = struct{}{}
	return Template{Name: name, Description: desc, Path: resolved, Body: body}, true
}

func parseTemplateDoc(raw string) (string, string) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", strings.TrimSpace(normalized)
	}
	header, body, found := strings.Cut(normalized[4:], "\n---\n")
	if !found {
		return "", strings.TrimSpace(normalized)
	}
	var desc string
	for line := range strings.SplitSeq(header, "\n") {
		if key, val, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && strings.EqualFold(strings.TrimSpace(key), "description") {
			desc = cleanFrontmatterScalar(val)
		}
	}
	return desc, strings.TrimSpace(body)
}

func ExpandTemplate(body, args string) string {
	trimmedArgs := strings.TrimSpace(args)
	fields := strings.Fields(trimmedArgs)
	expanded := strings.ReplaceAll(body, "$ARGUMENTS", trimmedArgs)
	for i := len(fields); i >= 1; i-- {
		expanded = strings.ReplaceAll(expanded, "$"+strconv.Itoa(i), fields[i-1])
	}
	return expanded
}
