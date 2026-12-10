package agent

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

type compactKind int

const (
	compactUserMessage compactKind = iota + 1
	compactAssistantMessage
	compactToolStarted
	compactToolCompleted
	compactOther
)

type compactEntry struct {
	Seq         uint64
	Kind        compactKind
	Bytes       int
	CallID      string
	CallIDs     []string
	RunID       string
	OutputBytes int
}

func compactReserve(window int) int {
	if window <= 0 {
		return 16384
	}
	percent := window/100*15 + (window%100)*15/100
	if percent < 16384 {
		return 16384
	}
	return percent
}

func shouldCompact(window, usedTokens int, threshold float64) bool {
	if window <= 0 || usedTokens <= 0 || math.IsNaN(threshold) {
		return false
	}
	available := window - compactReserve(window)
	return float64(usedTokens) > threshold*float64(available)
}

func compactCut(entries []compactEntry, keepTokens, prevCompactionIdx int) (int, bool) {
	cut, ok := findCompactCut(entries, tokensToBytes(keepTokens))
	if !ok {
		return 0, false
	}
	cut = compactTurnBoundary(entries, cut)
	if cut <= prevCompactionIdx || cut == 0 {
		return 0, false
	}
	return cut, true
}

func findCompactCut(entries []compactEntry, target int) (int, bool) {
	cut := len(entries)
	if target <= 0 {
		return cut, true
	}
	total := 0
	for i, entry := range slices.Backward(entries) {
		total = addCompactBytes(total, entry.Bytes)
		if total >= target {
			return i, true
		}
	}
	return 0, false
}

func compactTurnBoundary(entries []compactEntry, cut int) int {
	if cut <= 0 || cut >= len(entries) {
		return cut
	}
	first := compactScopeFirst(entries)
	earliest := len(entries)
	for i := len(entries) - 1; i >= cut; i-- {
		earliest = earliestCompactScope(first, entries[i], earliest)
	}
	for cut > 0 && (!isCompactBoundary(entries[cut].Kind) || earliest < cut) {
		cut--
		earliest = earliestCompactScope(first, entries[cut], earliest)
	}
	return cut
}

func compactScopeFirst(entries []compactEntry) map[string]int {
	first := make(map[string]int)
	for i, entry := range entries {
		noteCompactScope(first, entry.CallID, i)
		for _, id := range entry.CallIDs {
			noteCompactScope(first, id, i)
		}
		noteCompactScope(first, entry.RunID, i)
	}
	return first
}

func noteCompactScope(first map[string]int, id string, i int) {
	if id == "" {
		return
	}
	root := compactScopeRoot(id)
	if _, ok := first[root]; !ok {
		first[root] = i
	}
}

func earliestCompactScope(first map[string]int, entry compactEntry, earliest int) int {
	earliest = earliestCompactID(first, entry.CallID, earliest)
	for _, id := range entry.CallIDs {
		earliest = earliestCompactID(first, id, earliest)
	}
	return earliestCompactID(first, entry.RunID, earliest)
}

func earliestCompactID(first map[string]int, id string, earliest int) int {
	if id == "" {
		return earliest
	}
	if i, ok := first[compactScopeRoot(id)]; ok && i < earliest {
		return i
	}
	return earliest
}

func compactScopeRoot(id string) string {
	root, _, _ := strings.Cut(id, "/")
	return root
}

func pruneSelect(entries []compactEntry, protectTokens, minBytes, maxCount, targetTokens int) []string {
	if maxCount <= 0 || targetTokens <= 0 {
		return nil
	}
	protected := protectedCompactOutputs(entries, tokensToBytes(protectTokens))
	candidates := pruneCompactCandidates(entries, protected, minBytes)
	slices.SortStableFunc(candidates, func(left, right int) int {
		return cmp.Compare(entries[right].OutputBytes, entries[left].OutputBytes)
	})
	return selectCompactPrune(entries, candidates, maxCount, tokensToBytes(targetTokens))
}

func pruneCompactCandidates(entries []compactEntry, protected []bool, minBytes int) []int {
	candidates := make([]int, 0, len(entries))
	for i, entry := range entries {
		if entry.Kind == compactToolCompleted && entry.OutputBytes >= minBytes && entry.OutputBytes > 0 && !protected[i] && entry.CallID != "" {
			candidates = append(candidates, i)
		}
	}
	return candidates
}

func selectCompactPrune(entries []compactEntry, candidates []int, maxCount, target int) []string {
	selected := make([]string, 0, min(maxCount, len(candidates)))
	saved := 0
	for _, index := range candidates {
		selected = append(selected, entries[index].CallID)
		saved = addCompactBytes(saved, entries[index].OutputBytes)
		if len(selected) == maxCount || saved >= target {
			break
		}
	}
	return selected
}

func isCompactBoundary(kind compactKind) bool {
	return kind == compactUserMessage || kind == compactAssistantMessage
}

func tokensToBytes(tokens int) int {
	if tokens <= 0 {
		return 0
	}
	if tokens > math.MaxInt/4 {
		return math.MaxInt
	}
	return tokens * 4
}

func addCompactBytes(left, right int) int {
	if right <= 0 || left == math.MaxInt {
		return left
	}
	if right > math.MaxInt-left {
		return math.MaxInt
	}
	return left + right
}

func protectedCompactOutputs(entries []compactEntry, protectBytes int) []bool {
	protected := make([]bool, len(entries))
	if protectBytes <= 0 {
		return protected
	}
	remaining := protectBytes
	for i := len(entries) - 1; i >= 0 && remaining > 0; i-- {
		if entries[i].Kind != compactToolCompleted || entries[i].OutputBytes <= 0 {
			continue
		}
		protected[i] = true
		remaining -= entries[i].OutputBytes
	}
	return protected
}
