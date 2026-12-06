package gui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const inputSize = "unit.Sp(theme.InputTextSize)"

var formPackages = []string{"composer", "decision", "manage", "panel"}

func editorStyleSize(n ast.Node) (string, bool) {
	lit, ok := n.(*ast.CompositeLit)
	if !ok || lit.Type == nil || types.ExprString(lit.Type) != "platform.EditorStyle" {
		return "", false
	}
	size := ""
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok && types.ExprString(kv.Key) == "Size" {
			size = types.ExprString(kv.Value)
		}
	}
	return size, true
}

func editorSizes(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	found := map[string]string{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if size, ok := editorStyleSize(n); ok {
				found[fset.Position(n.Pos()).String()] = size
			}
			return true
		})
	}
	return found
}

func TestV05EditableFormTextUsesInputTextSize(t *testing.T) {
	if theme.InputTextSize != 16 {
		t.Fatalf("inputTextSize is %v sp, want 16", theme.InputTextSize)
	}
	for _, dir := range formPackages {
		sizes := editorSizes(t, dir)
		if len(sizes) == 0 {
			t.Errorf("%s lays out no platform.EditorStyle; the scan proves nothing there", dir)
		}
		for at, size := range sizes {
			if size != inputSize {
				t.Errorf("%s sets the editor text size to %q, want %s", at, size, inputSize)
			}
		}
	}
}

func TestV05FollowDistanceMatchesItsRegisteredToken(t *testing.T) {
	if theme.FollowDistance != 32 || document.FollowDistance != 32 {
		t.Fatalf("followDistance is %v dp in the theme and %d in the viewport, want 32 in both", theme.FollowDistance, document.FollowDistance)
	}
}
