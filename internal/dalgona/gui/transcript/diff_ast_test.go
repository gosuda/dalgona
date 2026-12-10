package transcript

import (
	json "encoding/json/v2"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func astDiffFixture(t *testing.T) change {
	t.Helper()
	patch := "@@ -1,3 +1,3 @@\n-old\n+new\n ctx\n"
	largeStructural := rpc.ASTDiffSummary{
		Path:         "internal/a.go",
		Language:     "go",
		ChangedLines: 40,
		CollapseBody: true,
		Symbols: []rpc.ASTSymbolDelta{
			{Kind: "func", Name: "Parse", Change: "signature", Line: 10},
			{Kind: "func", Name: "Validate", Change: "added", Line: 42},
		},
		ImportsAdded: []string{"slices"},
		CallsChanged: []string{"Parse", "Validate"},
	}
	raw, err := json.Marshal([]map[string]any{{
		"path":       "internal/a.go",
		"kind":       map[string]string{"type": "update"},
		"additions":  25,
		"deletions":  15,
		"diff":       patch,
		"astSummary": largeStructural,
	}})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := parseChanges(raw)
	if err != nil || len(changes) != 1 || changes[0].ASTSummary == nil {
		t.Fatalf("parseChanges = %+v, %v", changes, err)
	}
	return changes[0]
}

func TestASTStructuralDiffHeaderAdaptiveCollapse(t *testing.T) {
	base := astDiffFixture(t)
	collapsed := presentChanges([]change{base}, diffView{})
	src, _ := collapsed.source()
	if !collapsed.limited || !strings.Contains(src, "AST · go · signature changed Parse, added Validate · +1 import · 2 calls") || strings.Contains(src, "-old") {
		t.Fatalf("collapsed structural diff unexpected:\n%s", src)
	}
	expanded := presentChanges([]change{base}, diffView{expandAST: true})
	expSrc, _ := expanded.source()
	if expanded.limited || !strings.Contains(expSrc, "-old") || !strings.Contains(expSrc, "AST · go") {
		t.Fatalf("expanded structural diff did not reveal verbatim hunks:\n%s", expSrc)
	}
	checkASTDiffNoCollapseCases(t, base)
	checkLiveChangesForwardsASTSummary(t, base)
}

func checkLiveChangesForwardsASTSummary(t *testing.T, base change) {
	t.Helper()
	live := liveChanges([]rpc.FileChange{{
		Path:       base.Path,
		Kind:       rpc.KindUpdate,
		Diff:       base.Diff,
		Additions:  25,
		Deletions:  15,
		ASTSummary: base.ASTSummary,
	}})
	if len(live) != 1 || live[0].ASTSummary == nil {
		t.Fatalf("liveChanges dropped ASTSummary: %+v", live)
	}
	src, _ := presentChanges(live, diffView{}).source()
	if !strings.Contains(src, "signature changed Parse") {
		t.Fatalf("live AST diff header missing signature classification:\n%s", src)
	}
}

func checkASTDiffNoCollapseCases(t *testing.T, base change) {
	t.Helper()
	intraFunction := base
	intraFunction.ASTSummary = &rpc.ASTDiffSummary{Path: "internal/a.go", Language: "go", ChangedLines: 40, CollapseBody: true}
	intraRes := presentChanges([]change{intraFunction}, diffView{})
	if src, _ := intraRes.source(); intraRes.limited || !strings.Contains(src, "-old") {
		t.Fatalf("zero-symbol-delta intra-function edit must not collapse:\n%s", src)
	}
	smallEdit := base
	smallEdit.ASTSummary = &rpc.ASTDiffSummary{
		Path: "internal/a.go", Language: "go", ChangedLines: 12, CollapseBody: true,
		Symbols: []rpc.ASTSymbolDelta{{Kind: "func", Name: "Parse", Change: "signature"}},
	}
	smallRes := presentChanges([]change{smallEdit}, diffView{})
	if src, _ := smallRes.source(); smallRes.limited || !strings.Contains(src, "-old") {
		t.Fatalf("<=24 line diff must not collapse:\n%s", src)
	}
}
