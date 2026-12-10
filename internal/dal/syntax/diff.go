package syntax

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

const (
	AdaptiveCollapseThreshold = 24
	maxSignatureDisplayBytes  = 200
)

type SymbolChange string

const (
	SymbolAdded     SymbolChange = "added"
	SymbolRemoved   SymbolChange = "removed"
	SymbolSignature SymbolChange = "signature"
)

type SymbolDelta struct {
	Kind            Kind
	Name            string
	Change          SymbolChange
	SignatureBefore string
	SignatureAfter  string
	Line            int
}

type DiffSummary struct {
	Path           string
	Language       string
	ChangedLines   int
	CollapseBody   bool
	Symbols        []SymbolDelta
	ImportsAdded   []string
	ImportsRemoved []string
	CallsChanged   []string
}

func (s DiffSummary) HasStructuralDelta() bool {
	return len(s.Symbols) > 0 || len(s.ImportsAdded) > 0 || len(s.ImportsRemoved) > 0 || len(s.CallsChanged) > 0
}

type symbolKey struct {
	kind Kind
	name string
}

type sigSymbol struct {
	symbol  Symbol
	key     symbolKey
	normSig string
	display string
}

type diffSnap struct {
	symbols []sigSymbol
	refs    []Ref
	imports []Import
	report  Report
}

type scopedCall struct {
	scope string
	name  string
}

type diffRequest struct {
	path         string
	pre          []byte
	post         []byte
	changedLines int
}

func DiffFile(ctx context.Context, path string, pre, post []byte, changedLines int) (DiffSummary, error) {
	return diffFileWith(ctx, diffRequest{path: path, pre: pre, post: post, changedLines: changedLines}, nil)
}

type diffPair struct {
	pre     diffSnap
	post    diffSnap
	stopped bool
}

func diffFileWith(ctx context.Context, req diffRequest, onParse func()) (DiffSummary, error) {
	if err := ctx.Err(); err != nil {
		return DiffSummary{}, fmt.Errorf("syntax: %w", err)
	}
	lang, ok := ForPath(req.path)
	summary := DiffSummary{Path: req.path, ChangedLines: req.changedLines}
	if ok {
		summary.Language = lang.Name()
	}
	if !ok || !lang.HasGraph() || bytes.Equal(req.pre, req.post) {
		return summary, nil
	}
	pair, err := parseDiffPair(ctx, lang, req, onParse)
	if err != nil || pair.stopped {
		return summary, err
	}
	summary.Symbols = diffSymbols(pair.pre.symbols, pair.post.symbols)
	summary.ImportsAdded, summary.ImportsRemoved = diffImports(pair.pre.imports, pair.post.imports)
	summary.CallsChanged = diffCalls(pair.pre, pair.post)
	summary.CollapseBody = shouldCollapseDiff(summary, pair.pre.report, pair.post.report)
	return summary, nil
}

func parseDiffPair(ctx context.Context, lang Language, req diffRequest, onParse func()) (diffPair, error) {
	query, err := lang.l.graphQuery()
	if err != nil {
		return diffPair{}, err
	}
	parser := lang.NewParser()
	preSnap, err := parser.diffSnapshot(ctx, query, req.pre, onParse)
	if err != nil {
		return diffPair{}, err
	}
	postSnap, err := parser.diffSnapshot(ctx, query, req.post, onParse)
	if err != nil {
		return diffPair{}, err
	}
	return diffPair{
		pre:     preSnap,
		post:    postSnap,
		stopped: preSnap.report.Stopped || postSnap.report.Stopped,
	}, nil
}

func shouldCollapseDiff(summary DiffSummary, preReport, postReport Report) bool {
	if summary.ChangedLines <= AdaptiveCollapseThreshold {
		return false
	}
	if preReport.SyntaxErrors || postReport.SyntaxErrors {
		return false
	}
	return summary.HasStructuralDelta()
}

func (p *Parser) diffSnapshot(ctx context.Context, query *Query, src []byte, onParse func()) (diffSnap, error) {
	if len(src) == 0 {
		return diffSnap{}, nil
	}
	if onParse != nil {
		onParse()
	}
	tree, report, err := p.parse(ctx, src)
	if ctx.Err() != nil {
		tree.Release()
		return diffSnap{}, fmt.Errorf("syntax: %w", ctx.Err())
	}
	if err != nil {
		return diffSnap{report: Report{Stopped: true}}, nil
	}
	if tree == nil {
		return diffSnap{report: report}, nil
	}
	defer tree.Release()
	return p.diffSnapshotOfTree(src, tree, query, report)
}

func (p *Parser) diffSnapshotOfTree(src []byte, tree *gotreesitter.Tree, query *Query, report Report) (diffSnap, error) {
	outline, err := p.outlineTree(tree)
	if err != nil {
		return diffSnap{}, err
	}
	if outline.stopped {
		return diffSnap{report: Report{Stopped: true}}, nil
	}
	captures := capturesTree(query, tree)
	return diffSnap{
		symbols: extractSigSymbols(tree.RootNode(), p.grammar, src, outline.symbols),
		refs:    graphRefs(p.lang.name, src, outline, captures),
		imports: graphImports(p.lang.name, src, captures),
		report:  report,
	}, nil
}

func extractSigSymbols(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte, symbols []outlinedSymbol) []sigSymbol {
	out := make([]sigSymbol, 0, len(symbols))
	for _, sym := range symbols {
		end := signatureEnd(root, lang, sym)
		norm := normalizeSignature(src, sym.start, end)
		out = append(out, sigSymbol{
			symbol:  sym.symbol,
			key:     symbolKey{kind: sym.symbol.Kind, name: sym.symbol.Qualified()},
			normSig: norm,
			display: clipSignature(norm, maxSignatureDisplayBytes),
		})
	}
	return out
}

var bodyStrippedKinds = map[Kind]bool{
	kindFunction:  true,
	kindMethod:    true,
	kindClass:     true,
	kindInterface: true,
	kindModule:    true,
}

func signatureEnd(root *gotreesitter.Node, lang *gotreesitter.Language, sym outlinedSymbol) int {
	if root == nil || !bodyStrippedKinds[sym.symbol.Kind] {
		return sym.end
	}
	node := root.NamedDescendantForByteRange(sym.startByte, sym.endByte)
	for node != nil {
		if pos, ok := bodyStartByte(node, lang, sym); ok {
			return pos
		}
		parent := node.Parent()
		if parent == nil || parent.StartByte() != sym.startByte || parent.EndByte() != sym.endByte {
			break
		}
		node = parent
	}
	return sym.end
}

func bodyStartByte(node *gotreesitter.Node, lang *gotreesitter.Language, sym outlinedSymbol) (int, bool) {
	body := bodyNode(node, lang)
	if body == nil {
		return 0, false
	}
	pos := int(body.StartByte())
	if pos < sym.start || pos > sym.end {
		return 0, false
	}
	return pos, true
}

func bodyNode(node *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	if body := node.ChildByFieldName("body", lang); body != nil {
		return body
	}
	if def := node.ChildByFieldName("definition", lang); def != nil {
		if body := def.ChildByFieldName("body", lang); body != nil {
			return body
		}
	}
	if val := node.ChildByFieldName("value", lang); val != nil {
		return val.ChildByFieldName("body", lang)
	}
	return nil
}

func normalizeSignature(src []byte, start, end int) string {
	if start < 0 || end < start || end > len(src) {
		return ""
	}
	norm := strings.Join(strings.Fields(string(src[start:end])), " ")
	return strings.TrimSpace(strings.TrimSuffix(norm, ":"))
}

func clipSignature(sig string, limit int) string {
	if len(sig) <= limit || limit < 4 {
		return sig
	}
	cut := limit - 3
	for cut > 0 && (sig[cut]&0xc0) == 0x80 {
		cut--
	}
	return sig[:cut] + "..."
}

func diffSymbols(pre, post []sigSymbol) []SymbolDelta {
	preMap := groupSymbols(pre)
	postMap := groupSymbols(post)
	keySet := make(map[symbolKey]struct{}, len(preMap)+len(postMap))
	for k := range preMap {
		keySet[k] = struct{}{}
	}
	for k := range postMap {
		keySet[k] = struct{}{}
	}
	keys := slices.SortedFunc(maps.Keys(keySet), compareSymbolKey)
	var deltas []SymbolDelta
	for _, key := range keys {
		deltas = append(deltas, diffSymbolBucket(preMap[key], postMap[key])...)
	}
	slices.SortFunc(deltas, compareSymbolDelta)
	return deltas
}

func groupSymbols(symbols []sigSymbol) map[symbolKey][]sigSymbol {
	out := make(map[symbolKey][]sigSymbol, len(symbols))
	for _, s := range symbols {
		out[s.key] = append(out[s.key], s)
	}
	return out
}

func diffSymbolBucket(pre, post []sigSymbol) []SymbolDelta {
	remPre, remPost := cancelMatchingSignatures(pre, post)
	paired := min(len(remPre), len(remPost))
	deltas := make([]SymbolDelta, 0, max(len(remPre), len(remPost)))
	for i := range paired {
		deltas = append(deltas, SymbolDelta{
			Kind:            remPost[i].symbol.Kind,
			Name:            remPost[i].key.name,
			Change:          SymbolSignature,
			SignatureBefore: remPre[i].display,
			SignatureAfter:  remPost[i].display,
			Line:            remPost[i].symbol.Start,
		})
	}
	for _, added := range remPost[paired:] {
		deltas = append(deltas, SymbolDelta{
			Kind:           added.symbol.Kind,
			Name:           added.key.name,
			Change:         SymbolAdded,
			SignatureAfter: added.display,
			Line:           added.symbol.Start,
		})
	}
	for _, removed := range remPre[paired:] {
		deltas = append(deltas, SymbolDelta{
			Kind:            removed.symbol.Kind,
			Name:            removed.key.name,
			Change:          SymbolRemoved,
			SignatureBefore: removed.display,
			Line:            removed.symbol.Start,
		})
	}
	return deltas
}

func cancelMatchingSignatures(pre, post []sigSymbol) ([]sigSymbol, []sigSymbol) {
	postUsed := make([]bool, len(post))
	remPre := make([]sigSymbol, 0, len(pre))
	for _, p := range pre {
		if idx := findMatchingSignature(post, postUsed, p.normSig); idx >= 0 {
			postUsed[idx] = true
			continue
		}
		remPre = append(remPre, p)
	}
	remPost := make([]sigSymbol, 0, len(post))
	for i, q := range post {
		if !postUsed[i] {
			remPost = append(remPost, q)
		}
	}
	return remPre, remPost
}

func findMatchingSignature(items []sigSymbol, used []bool, sig string) int {
	for i, item := range items {
		if !used[i] && item.normSig == sig {
			return i
		}
	}
	return -1
}

func compareSymbolKey(a, b symbolKey) int {
	return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.kind, b.kind))
}

func compareSymbolDelta(a, b SymbolDelta) int {
	return cmp.Or(
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Name, b.Name),
		cmp.Compare(a.Change, b.Change),
		cmp.Compare(a.Kind, b.Kind),
	)
}

func diffImports(pre, post []Import) ([]string, []string) {
	preSet := importSpecSet(pre)
	postSet := importSpecSet(post)
	var added, removed []string
	for spec := range postSet {
		if _, ok := preSet[spec]; !ok {
			added = append(added, spec)
		}
	}
	for spec := range preSet {
		if _, ok := postSet[spec]; !ok {
			removed = append(removed, spec)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	return added, removed
}

func importSpecSet(items []Import) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		set[item.Spec] = struct{}{}
	}
	return set
}

func diffCalls(pre, post diffSnap) []string {
	preCounts := callMultiset(pre)
	postCounts := callMultiset(post)
	var changed []string
	for key, count := range preCounts {
		if postCounts[key] != count {
			changed = append(changed, key.name)
		}
	}
	for key, count := range postCounts {
		if preCounts[key] != count {
			changed = append(changed, key.name)
		}
	}
	slices.Sort(changed)
	return slices.Compact(changed)
}

func callMultiset(snap diffSnap) map[scopedCall]int {
	counts := make(map[scopedCall]int)
	for _, ref := range snap.refs {
		if ref.Kind != RefCall {
			continue
		}
		scope := ""
		if ref.Scope >= 0 && ref.Scope < len(snap.symbols) {
			scope = snap.symbols[ref.Scope].key.name
		}
		counts[scopedCall{scope: scope, name: ref.Name}]++
	}
	return counts
}
