package rpcserver

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

type fsEntry struct {
	FileName    string `json:"fileName"`
	IsDirectory bool   `json:"isDirectory"`
	IsFile      bool   `json:"isFile"`
}

func TestFsMethodsRoundTrip(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	sub := filepath.Join(dir, "sub")

	c.ok("fs/writeFile", map[string]any{"path": file, "dataBase64": base64.StdEncoding.EncodeToString([]byte("hello"))}, nil)

	var read struct {
		DataBase64 string `json:"dataBase64"`
	}
	c.ok("fs/readFile", map[string]any{"path": file}, &read)
	if got, _ := base64.StdEncoding.DecodeString(read.DataBase64); string(got) != "hello" {
		t.Fatalf("fs/readFile data=%q, want hello", got)
	}

	var meta struct {
		IsDirectory bool `json:"isDirectory"`
		IsFile      bool `json:"isFile"`
		IsSymlink   bool `json:"isSymlink"`
	}
	c.ok("fs/getMetadata", map[string]any{"path": file}, &meta)
	if !meta.IsFile || meta.IsDirectory || meta.IsSymlink {
		t.Fatalf("fs/getMetadata=%+v, want a regular file", meta)
	}

	c.ok("fs/createDirectory", map[string]any{"path": sub}, nil)
	var listing struct {
		Entries []fsEntry `json:"entries"`
	}
	c.ok("fs/readDirectory", map[string]any{"path": dir}, &listing)
	names := make([]string, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		names = append(names, entry.FileName)
	}
	if want := []string{"a.txt", "sub"}; !slices.Equal(names, want) {
		t.Fatalf("fs/readDirectory names=%v, want %v", names, want)
	}

	c.fails("fs/copy", map[string]any{"sourcePath": sub, "destinationPath": filepath.Join(dir, "copy")}, -32602, "copying a directory needs recursive")
	c.ok("fs/copy", map[string]any{"sourcePath": file, "destinationPath": filepath.Join(sub, "b.txt")}, nil)
	c.ok("fs/remove", map[string]any{"path": file}, nil)
	c.fails("fs/readFile", map[string]any{"path": file}, -32602, "no such file: "+file)
	c.fails("fs/readFile", map[string]any{"path": "relative.txt"}, -32602, "path must be absolute")
}

func TestFsCopyRecursiveCopiesTheTree(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"top.txt": "top", "deep/leaf.txt": "leaf"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(dir, "dst")
	c.ok("fs/copy", map[string]any{"sourcePath": src, "destinationPath": dst, "recursive": true}, nil)
	for name, want := range map[string]string{"top.txt": "top", "deep/leaf.txt": "leaf"} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != want {
			t.Fatalf("copied %s = %q (%v), want %q", name, got, err, want)
		}
	}
}
