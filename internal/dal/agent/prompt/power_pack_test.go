package prompt_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
)

func TestMentionsSliceExpansion(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "code.go"), "line1\nline2\nline3\nline4\nline5\n")
	sliced := prompt.Mentions("inspect @code.go:L2-L4 and @code.go:3", cwd, nil)
	if len(sliced) != 2 {
		t.Fatalf("sliced mentions = %#v, want 2", sliced)
	}
	if sliced[0].Path != "code.go:L2-L4" || sliced[0].Text != "2:line2\n3:line3\n4:line4" {
		t.Fatalf("range mention = %#v", sliced[0])
	}
	if sliced[1].Path != "code.go:3" || sliced[1].Text != "3:line3" {
		t.Fatalf("single line mention = %#v", sliced[1])
	}
}

func TestMentionsFolderTreeExpansion(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "pkg", "a.go"), "package pkg\n")
	writeTestFile(t, filepath.Join(cwd, "pkg", "sub", "b.go"), "package sub\n")
	writeTestFile(t, filepath.Join(cwd, "pkg", "node_modules", "ignored.js"), "skip")

	tree := prompt.Mentions("look at @pkg/", cwd, nil)
	if len(tree) != 1 || tree[0].Path != "pkg/" {
		t.Fatalf("folder mention = %#v", tree)
	}
	if !strings.Contains(tree[0].Text, "a.go") || !strings.Contains(tree[0].Text, "sub/b.go") {
		t.Fatalf("folder tree = %q, want a.go and sub/b.go", tree[0].Text)
	}
	if strings.Contains(tree[0].Text, "node_modules") {
		t.Fatalf("folder tree leaked pruned dir: %q", tree[0].Text)
	}
}

func TestProjectMemoryLoader(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, ".dalgona", "MEMORY.md"), "remember invariant alpha\n")
	mem, exists, err := prompt.ReadProjectMemory(cwd, 1024)
	if err != nil || !exists || mem != "remember invariant alpha" {
		t.Fatalf("ReadProjectMemory = (%q, %v, %v)", mem, exists, err)
	}
}

func TestProjectMemoryTruncatesMultiByteUTF8Cleanly(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, ".dalgona", "MEMORY.md"), "hello \U0001f600 world\n")
	mem, exists, err := prompt.ReadProjectMemory(cwd, 8)
	if err != nil || !exists || mem != "hello" {
		t.Fatalf("ReadProjectMemory(8) = (%q, %v, %v), want (\"hello\", true, nil)", mem, exists, err)
	}
	badCwd := t.TempDir()
	writeTestFile(t, filepath.Join(badCwd, ".dalgona", "MEMORY.md"), string([]byte{'b', 'a', 'd', ' ', 0xff, 0xfe}))
	if _, exists, err := prompt.ReadProjectMemory(badCwd, 1024); !exists || err == nil {
		t.Fatalf("invalid UTF-8 ReadProjectMemory = (%v, %v), want (true, error)", exists, err)
	}
}

func TestRulesLoaderAlwaysOnAndPathScoped(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, ".dalgona", "rules", "always.md"), "Always run go vet.\n")
	writeTestFile(t, filepath.Join(cwd, ".dalgona", "rules", "go-files.md"), "---\npaths:\n  - \"internal/**/*.go\"\n---\nUse json/v2.\n")
	inst := prompt.Instructions(home, cwd)
	if !strings.Contains(inst, "Always run go vet.") || strings.Contains(inst, "Use json/v2.") {
		t.Fatalf("Instructions = %q, want always-on rule only", inst)
	}
	writeTestFile(t, filepath.Join(cwd, "internal", "sub", "x.go"), "package sub\n")
	seen := make(map[string]bool)
	nested, added := prompt.Nested(cwd, filepath.Join("internal", "sub", "x.go"), seen)
	if len(added) != 1 || !strings.Contains(nested, "Use json/v2.") {
		t.Fatalf("Nested = (%q, %v), want path-scoped rule", nested, added)
	}
	if nested2, _ := prompt.Nested(cwd, filepath.Join("internal", "sub", "x.go"), seen); nested2 != "" {
		t.Fatalf("Nested repeated seen rule: %q", nested2)
	}
}

func TestTemplatesAndSkillsLoaders(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(home, "prompts", "review.md"), "---\ndescription: Code review\n---\nReview $1 for $ARGUMENTS.\n")
	templates, err := prompt.LoadTemplates(home, cwd)
	if err != nil || len(templates) != 1 || templates[0].Name != "review" {
		t.Fatalf("LoadTemplates = (%+v, %v)", templates, err)
	}
	if got := prompt.ExpandTemplate(templates[0].Body, "auth.go races"); got != "Review auth.go for auth.go races." {
		t.Fatalf("ExpandTemplate = %q", got)
	}
	writeTestFile(t, filepath.Join(cwd, ".dal", "skills", "audit", "SKILL.md"), "---\nname: audit\ndescription: Audit invariants\n---\nCheck everything.\n")
	skills, err := prompt.LoadSkills(home, cwd)
	if err != nil || len(skills) != 1 || skills[0].Name != "audit" {
		t.Fatalf("LoadSkills = (%+v, %v)", skills, err)
	}
}
