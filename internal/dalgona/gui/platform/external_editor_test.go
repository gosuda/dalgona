package platform

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeEditorScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEditExternalRunsEditorAndRestoresOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script fixture")
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	if got, err := EditExternal(t.Context(), "draft"); !errors.Is(err, ErrNoExternalEditor) || got != "draft" {
		t.Fatalf("missing editor = (%q, %v), want ErrNoExternalEditor", got, err)
	}

	dir := t.TempDir()
	t.Setenv("EDITOR", writeEditorScript(t, dir, "edit-ok.sh", "#!/bin/sh\nprintf 'edited draft' > \"$1\"\n"))
	got, err := EditExternal(t.Context(), "original")
	if err != nil || got != "edited draft" {
		t.Fatalf("EditExternal ok = (%q, %v), want edited draft", got, err)
	}

	t.Setenv("EDITOR", writeEditorScript(t, dir, "edit-fail.sh", "#!/bin/sh\nprintf 'corrupt' > \"$1\"\nexit 1\n"))
	got, err = EditExternal(t.Context(), "keep original")
	if err == nil || got != "keep original" {
		t.Fatalf("EditExternal fail = (%q, %v), want original draft restored", got, err)
	}
}
