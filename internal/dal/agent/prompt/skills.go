package prompt

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxLoadedSkills = 64
	maxSkillBytes   = 32 * 1024
)

func LoadSkills(home, cwd string) ([]Skill, error) {
	roots := skillRoots(home, cwd)
	out := make([]Skill, 0)
	seen := make(map[string]struct{})
	for _, root := range roots {
		found, err := scanSkillRoot(root, seen, maxLoadedSkills-len(out))
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
		if len(out) >= maxLoadedSkills {
			break
		}
	}
	return out, nil
}

func skillRoots(home, cwd string) []string {
	var roots []string
	if home != "" {
		roots = append(roots, filepath.Join(home, "skills"))
	}
	if cwd != "" {
		roots = append(roots,
			filepath.Join(cwd, ".dal", "skills"),
			filepath.Join(cwd, ".dalgona", "skills"),
			filepath.Join(cwd, ".agents", "skills"),
		)
	}
	return roots
}

func scanSkillRoot(root string, seen map[string]struct{}, limit int) ([]Skill, error) {
	if limit <= 0 {
		return nil, nil
	}
	entries, err := skillDirEntries(root)
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	out := make([]Skill, 0, min(len(entries), limit))
	for _, entry := range entries {
		if len(out) >= limit {
			break
		}
		skill, ok, err := readSkillEntry(root, entry)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if _, dup := seen[skill.Name]; dup {
			continue
		}
		seen[skill.Name] = struct{}{}
		out = append(out, skill)
	}
	return out, nil
}

func skillDirEntries(root string) ([]os.DirEntry, error) {
	info, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.IsDir()) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("skills: stat %s: %w", root, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("skills: read %s: %w", root, err)
	}
	return entries, nil
}

func readSkillEntry(root string, entry os.DirEntry) (Skill, bool, error) {
	if !skillEntryIsDir(root, entry) {
		return Skill{}, false, nil
	}
	skillPath := filepath.Join(root, entry.Name(), "SKILL.md")
	raw, ok := readCapped(skillPath, maxSkillBytes)
	if !ok {
		return Skill{}, false, nil
	}
	name, desc, err := parseSkillFrontmatter(skillPath, raw)
	if err != nil {
		return Skill{}, false, err
	}
	return Skill{Name: cmp.Or(name, entry.Name()), Description: desc, Path: skillPath}, true, nil
}

func skillEntryIsDir(root string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&os.ModeSymlink == 0 {
		return false
	}
	info, err := os.Stat(filepath.Join(root, entry.Name()))
	return err == nil && info.IsDir()
}

func parseSkillFrontmatter(path, raw string) (string, string, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", "", fmt.Errorf("skills: malformed frontmatter: %s", path)
	}
	header, _, found := strings.Cut(normalized[4:], "\n---")
	if !found {
		return "", "", fmt.Errorf("skills: malformed frontmatter: %s", path)
	}
	var name, desc string
	for line := range strings.SplitSeq(header, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "name":
			name = cleanFrontmatterScalar(val)
		case "description":
			desc = cleanFrontmatterScalar(val)
		}
	}
	if desc == "" {
		return "", "", fmt.Errorf("skills: missing description in %s", path)
	}
	return name, desc, nil
}
