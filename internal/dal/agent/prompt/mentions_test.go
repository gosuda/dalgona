package prompt_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
)

func TestMentionsAttachWorkspaceFile(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "go.mod"), "module example.com/project")
	mentions := prompt.Mentions("explain @go.mod", cwd, nil)
	if len(mentions) != 1 {
		t.Fatalf("mention count = %d, want 1", len(mentions))
	}
	if mentions[0].Path != "go.mod" || mentions[0].Text != "module example.com/project" {
		t.Fatalf("mention = %#v", mentions[0])
	}
	if got := prompt.Mentions("mail@go.mod", cwd, nil); len(got) != 0 {
		t.Fatalf("email-like token produced mentions: %#v", got)
	}
}

func TestMentionsRejectOutsidePath(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cwd := filepath.Join(base, "cwd")
	writeTestFile(t, filepath.Join(cwd, "inside.txt"), "inside")
	writeTestFile(t, filepath.Join(base, "outside.txt"), "outside")
	if got := prompt.Mentions("explain @inside.txt", cwd, nil); len(got) != 1 || got[0].Text != "inside" {
		t.Fatalf("inside control produced mentions: %#v", got)
	}
	if got := prompt.Mentions("explain @../outside.txt", cwd, nil); len(got) != 0 {
		t.Fatalf("outside path produced mentions: %#v", got)
	}
	absoluteOutside := filepath.Join(base, "outside.txt")
	if got := prompt.Mentions("explain @"+absoluteOutside, cwd, nil); len(got) != 0 {
		t.Fatalf("absolute outside path produced mentions: %#v", got)
	}
}

func TestMentionsRejectEscapingSymlink(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cwd := filepath.Join(base, "cwd")
	writeTestFile(t, filepath.Join(cwd, "inside.txt"), "inside")
	outside := filepath.Join(base, "outside.txt")
	writeTestFile(t, outside, "outside")
	if err := os.Symlink(filepath.Join(cwd, "inside.txt"), filepath.Join(cwd, "inlink.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(cwd, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := prompt.Mentions("explain @inlink.txt", cwd, nil); len(got) != 1 || got[0].Text != "inside" {
		t.Fatalf("in-workspace symlink produced mentions: %#v", got)
	}
	if got := prompt.Mentions("explain @link.txt", cwd, nil); len(got) != 0 {
		t.Fatalf("escaping symlink produced mentions: %#v", got)
	}
}

func TestMentionsProjectLargeText(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "large.txt"), strings.Repeat("x", 70*1024))
	mentions := prompt.Mentions("@large.txt", cwd, nil)
	if len(mentions) != 1 {
		t.Fatalf("mention count = %d, want 1", len(mentions))
	}
	text := mentions[0].Text
	if len(text) >= 70*1024 {
		t.Fatalf("large mention was not projected: %d bytes", len(text))
	}
	if !strings.HasPrefix(text, strings.Repeat("x", 4096)) {
		t.Fatal("projection did not keep the file head")
	}
	if !strings.Contains(text, "[output truncated: 71680 bytes total; full output: ") {
		t.Fatalf("projection lacks total-size notice: %s", text)
	}
}

func TestMentionsMarkBinaryFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		data []byte
	}{
		{name: "nul", data: []byte{'a', 0, 'b'}},
		{name: "invalid UTF-8", data: []byte{0xff, 0x01}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			path := filepath.Join(cwd, "blob.bin")
			if err := os.WriteFile(path, test.data, 0o644); err != nil {
				t.Fatalf("write binary file: %v", err)
			}
			mentions := prompt.Mentions("@blob.bin", cwd, nil)
			if len(mentions) != 1 || mentions[0].Text != "[binary file skipped]" {
				t.Fatalf("binary mentions = %#v", mentions)
			}
		})
	}
}

func listedCatalog(listed ...string) func(string) (string, bool) {
	return func(token string) (string, bool) {
		for _, id := range listed {
			if id == token {
				return id, true
			}
		}
		return "", false
	}
}

func TestMentionsWorkspaceFileNamedLikeModelWins(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "openai", "gpt-5"), "notes")
	got := prompt.Mentions("read @openai/gpt-5", cwd, listedCatalog("openai/gpt-5"))
	if len(got) != 1 || got[0].Path != "openai/gpt-5" || got[0].Text != "notes" || got[0].Model != "" {
		t.Fatalf("mentions = %#v, want the workspace file", got)
	}
}

func TestMentionsModelOnlyWhenCatalogListsIt(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	catalog := listedCatalog("openai/gpt-5:high")
	got := prompt.Mentions("ask @openai/gpt-5:high then @openai/gpt-5:high and @a/b", cwd, catalog)
	if len(got) != 1 || got[0].Model != "openai/gpt-5:high" || got[0].Path != "" {
		t.Fatalf("mentions = %#v, want one model mention and @a/b as text", got)
	}
}
