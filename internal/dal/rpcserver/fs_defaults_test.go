package rpcserver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

type fsDefaultCase struct {
	name    string
	method  string
	target  string
	extra   map[string]any
	code    int
	message string
	present []string
	absent  []string
}

func fsDefaultCases(root string) []fsDefaultCase {
	nested := func(name string) string { return filepath.Join(root, name, "a", "b") }
	full := func(name string) string { return filepath.Join(root, name) }
	child := func(name string) string { return filepath.Join(root, name, "child.txt") }
	missing := func(name string) string { return filepath.Join(root, name, "gone") }
	return []fsDefaultCase{
		{name: "createDirectory makes missing parents when recursive is absent", method: "fs/createDirectory", target: nested("mk-default"), present: []string{nested("mk-default")}},
		{name: "createDirectory makes missing parents with recursive true", method: "fs/createDirectory", target: nested("mk-true"), extra: map[string]any{"recursive": true}, present: []string{nested("mk-true")}},
		{name: "createDirectory refuses missing parents with recursive false", method: "fs/createDirectory", target: nested("mk-false"), extra: map[string]any{"recursive": false}, code: -32603, absent: []string{full("mk-false")}},
		{name: "createDirectory makes one level with recursive false", method: "fs/createDirectory", target: full("mk-one"), extra: map[string]any{"recursive": false}, present: []string{full("mk-one")}},
		{name: "remove deletes a directory with content when recursive is absent", method: "fs/remove", target: full("rm-default"), absent: []string{full("rm-default")}},
		{name: "remove deletes a directory with content with recursive true", method: "fs/remove", target: full("rm-true"), extra: map[string]any{"recursive": true}, absent: []string{full("rm-true")}},
		{name: "remove keeps a directory with content with recursive false", method: "fs/remove", target: full("rm-false"), extra: map[string]any{"recursive": false}, code: -32603, present: []string{child("rm-false")}},
		{name: "remove accepts a missing path when force is absent", method: "fs/remove", target: missing("rm-false")},
		{name: "remove accepts a missing path with force true", method: "fs/remove", target: missing("rm-false"), extra: map[string]any{"force": true}},
		{name: "remove refuses a missing path with force false", method: "fs/remove", target: missing("rm-false"), extra: map[string]any{"force": false}, code: -32602, message: "no such file: " + missing("rm-false")},
	}
}

func TestFsCreateDirectoryAndRemoveDefaults(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"rm-default", "rm-true", "rm-false"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "child.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := newRig(t, config.ApprovalYolo).connect()
	for _, tc := range fsDefaultCases(root) {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{"path": tc.target}
			for key, value := range tc.extra {
				params[key] = value
			}
			m := c.call(tc.method, params)
			checkFsDefault(t, tc, m)
		})
	}
}

func checkFsDefault(t *testing.T, tc fsDefaultCase, m message) {
	t.Helper()
	code, text := 0, ""
	if m.Error != nil {
		code, text = m.Error.Code, m.Error.Message
	}
	if code != tc.code || tc.code == 0 && string(m.Result) != "{}" {
		t.Fatalf("%s gave code %d %q result %s, want code %d", tc.method, code, text, m.Result, tc.code)
	}
	if tc.message != "" && text != tc.message {
		t.Fatalf("%s message = %q, want %q", tc.method, text, tc.message)
	}
	checkFsPaths(t, tc)
}

func checkFsPaths(t *testing.T, tc fsDefaultCase) {
	t.Helper()
	for _, path := range tc.present {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("%s is missing after %s: %v", path, tc.method, err)
		}
	}
	for _, path := range tc.absent {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s exists after %s: %v", path, tc.method, err)
		}
	}
}
