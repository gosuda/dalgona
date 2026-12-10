package rpcserver

import (
	"context"
	"log/slog"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/syntax"
	"github.com/gosuda/dalgona/internal/dal/textdiff"
)

func diffChange(path, kind string, pre, post []byte) rpc.FileChange {
	diff, stats, err := textdiff.Unified("a/"+path, "b/"+path, pre, post, 3)
	if err != nil {
		slog.Default().Warn("file change diff failed", "path", path, "error", err)
		return omittedChange(path, kind)
	}
	return rpc.FileChange{
		Path:       path,
		Kind:       kind,
		Diff:       diff,
		Additions:  stats.Added,
		Deletions:  stats.Removed,
		ASTSummary: diffASTSummary(path, pre, post, stats.Added+stats.Removed),
	}
}

func omittedChange(path, kind string) rpc.FileChange {
	return rpc.FileChange{Path: path, Kind: kind, DiffOmitted: true}
}

func diffASTSummary(path string, pre, post []byte, changedLines int) *rpc.ASTDiffSummary {
	summary, err := syntax.DiffFile(context.Background(), path, pre, post, changedLines)
	if err != nil || summary.Language == "" {
		return nil
	}
	return astDiffSummaryRPC(summary)
}

func astDiffSummaryRPC(summary syntax.DiffSummary) *rpc.ASTDiffSummary {
	symbols := make([]rpc.ASTSymbolDelta, 0, len(summary.Symbols))
	for _, sym := range summary.Symbols {
		symbols = append(symbols, rpc.ASTSymbolDelta{
			Kind:            string(sym.Kind),
			Name:            sym.Name,
			Change:          string(sym.Change),
			SignatureBefore: sym.SignatureBefore,
			SignatureAfter:  sym.SignatureAfter,
			Line:            sym.Line,
		})
	}
	return &rpc.ASTDiffSummary{
		Path:           summary.Path,
		Language:       summary.Language,
		ChangedLines:   summary.ChangedLines,
		CollapseBody:   summary.CollapseBody,
		Symbols:        symbols,
		ImportsAdded:   nonNilStrings(summary.ImportsAdded),
		ImportsRemoved: nonNilStrings(summary.ImportsRemoved),
		CallsChanged:   nonNilStrings(summary.CallsChanged),
	}
}

func nonNilStrings(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	return slices.Clone(items)
}
