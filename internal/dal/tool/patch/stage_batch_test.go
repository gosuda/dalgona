package patch

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func TestStagedBatchValidatesShapesBeforeEvidence(t *testing.T) {
	const input = "[a.go@r0123456789abcdef0123456789abcdef.1]\nPUT 1:\n+package b\n[b.go#NEW]\nPUT >$:\n+one\n[b.go#NEW]\nPUT >$:\n+two"
	args := []byte(`{"input":` + snapshot.JSONString(input) + `}`)
	for _, style := range profileStyles {
		t.Run(string(style), func(t *testing.T) {
			env, cwd := editTestEnv(t)
			writeFixture(t, cwd, "a.go", "package a\n")
			plan, err := New(string(style)).Plan(t.Context(), tool.Call{ID: "call", Args: args}, env)
			if err == nil {
				plan.Discard()
				t.Fatal("invalid batch shape was accepted")
			}
			requireWrappedOutcome(t, err, style, rejected(tool.ReasonInvalidShape, tool.ErrClassFile))
			if got := readFixture(t, cwd, "a.go"); got != "package a\n" {
				t.Fatalf("refused plan changed a.go to %q", got)
			}
			if _, statErr := os.Stat(filepath.Join(cwd, "b.go")); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("refused plan created b.go: %v", statErr)
			}
		})
	}
}

func TestStagedBatchReplaceOwnsApprovedBytes(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "a.go", "old\n")
	after := []byte("new\n")
	plan, err := PlanReplace(t.Context(), env, "rewrite", []ReplacedFile{{Path: "a.go", Before: []byte("old\n"), After: after}})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Discard()
	after[0] = 'X'
	plan.Files[0].Post[0] = 'Y'
	if _, err := plan.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, cwd, "a.go"); got != "new\n" {
		t.Fatalf("caller mutated approved bytes: %q", got)
	}
}
