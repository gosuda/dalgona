package textdiff

import (
	"context"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/syntax"
)

type AdaptiveResult struct {
	Unified string
	Stats   Stats
	Summary syntax.DiffSummary
	Header  string
}

type symbolCounts struct {
	addedFuncs   int
	addedOther   int
	removedFuncs int
	removedOther int
	signatures   int
}

func Adaptive(ctx context.Context, path string, pre, post []byte, contextLines int) (AdaptiveResult, error) {
	unified, stats, err := Unified("a/"+path, "b/"+path, pre, post, contextLines)
	if err != nil {
		return AdaptiveResult{}, err
	}
	summary, err := syntax.DiffFile(ctx, path, pre, post, stats.Added+stats.Removed)
	if err != nil {
		return AdaptiveResult{}, err
	}
	return AdaptiveResult{
		Unified: unified,
		Stats:   stats,
		Summary: summary,
		Header:  FormatHeader(summary),
	}, nil
}

func (r AdaptiveResult) Render() string {
	if r.Summary.CollapseBody && r.Header != "" {
		return r.Header
	}
	return r.Unified
}

func FormatHeader(summary syntax.DiffSummary) string {
	if !summary.HasStructuralDelta() {
		return ""
	}
	counts := countSymbolDeltas(summary.Symbols)
	var parts []string
	parts = appendCountPart(parts, "+", counts.addedFuncs, "func", "funcs")
	parts = appendCountPart(parts, "+", counts.addedOther, "symbol", "symbols")
	parts = appendCountPart(parts, "-", counts.removedFuncs, "func", "funcs")
	parts = appendCountPart(parts, "-", counts.removedOther, "symbol", "symbols")
	parts = appendCountPart(parts, "~", counts.signatures, "signature", "signatures")
	parts = appendCountPart(parts, "+", len(summary.ImportsAdded), "import", "imports")
	parts = appendCountPart(parts, "-", len(summary.ImportsRemoved), "import", "imports")
	parts = appendCountPart(parts, "", len(summary.CallsChanged), "call", "calls")
	return strings.Join(parts, " · ")
}

func countSymbolDeltas(deltas []syntax.SymbolDelta) symbolCounts {
	var counts symbolCounts
	for _, delta := range deltas {
		isFunc := delta.Kind == "function" || delta.Kind == "method"
		switch delta.Change {
		case syntax.SymbolAdded:
			addFuncOrOther(&counts.addedFuncs, &counts.addedOther, isFunc)
		case syntax.SymbolRemoved:
			addFuncOrOther(&counts.removedFuncs, &counts.removedOther, isFunc)
		case syntax.SymbolSignature:
			counts.signatures++
		}
	}
	return counts
}

func addFuncOrOther(funcs, other *int, isFunc bool) {
	if isFunc {
		*funcs++
		return
	}
	*other++
}

func appendCountPart(parts []string, prefix string, n int, singular, plural string) []string {
	if n <= 0 {
		return parts
	}
	unit := plural
	if n == 1 {
		unit = singular
	}
	return append(parts, fmt.Sprintf("%s%d %s", prefix, n, unit))
}
