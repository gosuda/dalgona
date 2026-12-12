package prompt_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
)

func TestLoadSkillsRejectsOutsideWorkspaceSymlinks(t *testing.T) {
	t.Parallel()
	home, cwd := seedSkillSymlinkWorkspace(t)
	skills, err := prompt.LoadSkills(home, cwd)
	if err != nil {
		t.Fatalf("LoadSkills = %v", err)
	}
	names := skillNames(skills)
	for _, forbidden := range []string{"evil-dir", "evil-file", "root-escape"} {
		if slices.Contains(names, forbidden) {
			t.Fatalf("outside workspace symlink %q loaded: %v", forbidden, names)
		}
	}
	for _, want := range []string{"home-link", "in-repo"} {
		if !slices.Contains(names, want) {
			t.Fatalf("expected allowed skill %q missing from %v", want, names)
		}
	}
}

func seedSkillSymlinkWorkspace(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	repo := filepath.Join(base, "repo")
	cwd := filepath.Join(repo, "sub")
	outside := filepath.Join(base, "outside")
	mkdirAll(t, filepath.Join(repo, ".git"), cwd, filepath.Join(home, "skills"))
	mkdirAll(t, filepath.Join(cwd, ".dal", "skills"), filepath.Join(cwd, ".dalgona", "skills", "evil-file"), filepath.Join(cwd, ".agents"))

	writeTestFile(t, filepath.Join(outside, "evil-dir", "SKILL.md"), "---\nname: evil-dir\ndescription: Outside dir skill\n---\nsecret\n")
	writeTestFile(t, filepath.Join(outside, "evil-file", "SKILL.md"), "---\nname: evil-file\ndescription: Outside file skill\n---\nsecret\n")
	writeTestFile(t, filepath.Join(outside, "evil-root", "root-escape", "SKILL.md"), "---\nname: root-escape\ndescription: Outside root skill\n---\nsecret\n")
	writeTestFile(t, filepath.Join(outside, "user-skill", "SKILL.md"), "---\nname: home-link\ndescription: Home symlink skill\n---\nallowed\n")
	writeTestFile(t, filepath.Join(repo, "shared-skills", "in-repo", "SKILL.md"), "---\nname: in-repo\ndescription: In-repo symlink skill\n---\nallowed\n")

	symlinkOrSkip(t, filepath.Join(outside, "user-skill"), filepath.Join(home, "skills", "home-link"))
	symlinkOrSkip(t, filepath.Join(outside, "evil-dir"), filepath.Join(cwd, ".dal", "skills", "evil-dir"))
	symlinkOrSkip(t, filepath.Join(repo, "shared-skills", "in-repo"), filepath.Join(cwd, ".dal", "skills", "in-repo"))
	symlinkOrSkip(t, filepath.Join(outside, "evil-file", "SKILL.md"), filepath.Join(cwd, ".dalgona", "skills", "evil-file", "SKILL.md"))
	symlinkOrSkip(t, filepath.Join(outside, "evil-root"), filepath.Join(cwd, ".agents", "skills"))
	return home, cwd
}

func TestLoadSkillsRejectsOutsideSymlinkAtRepoRoot(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	mkdirAll(t, filepath.Join(repo, ".git"), filepath.Join(repo, ".dal", "skills"))
	writeTestFile(t, filepath.Join(outside, "escaped", "SKILL.md"), "---\nname: escaped\ndescription: Outside repo root skill\n---\nsecret\n")
	symlinkOrSkip(t, filepath.Join(outside, "escaped"), filepath.Join(repo, ".dal", "skills", "escaped"))

	skills, err := prompt.LoadSkills("", repo)
	if err != nil {
		t.Fatalf("LoadSkills = %v", err)
	}
	if len(skills) != 0 {
		t.Fatalf("outside symlink at repo root loaded: %+v", skills)
	}
}

func mkdirAll(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func skillNames(skills []prompt.Skill) []string {
	names := make([]string, 0, len(skills))
	for _, s := range skills {
		names = append(names, s.Name)
	}
	return names
}
