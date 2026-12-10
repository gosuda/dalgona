package agent

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

func TestReserveAndShouldCompact(t *testing.T) {
	if got := compactReserve(200000); got != 30000 {
		t.Fatalf("compactReserve() = %d", got)
	}
	assertCompactReserveFloor(t)
	if !shouldCompact(200000, 170000, 0.8) {
		t.Fatal("expected compaction")
	}
	if shouldCompact(200000, 130000, 0.8) {
		t.Fatal("unexpected compaction")
	}
	if !shouldCompact(200000, 136001, 0.8) {
		t.Fatal("missed compaction one token past the threshold")
	}
	if shouldCompact(200000, 136000, 0.8) {
		t.Fatal("compacted at exactly the threshold")
	}
	if shouldCompact(200000, 135999, 0.8) {
		t.Fatal("compacted one token under the threshold")
	}
	if shouldCompact(0, 170000, 0.8) {
		t.Fatal("non-positive window compacted")
	}
}

func assertCompactReserveFloor(t *testing.T) {
	t.Helper()
	if got := compactReserve(100000); got != 16384 {
		t.Fatalf("compactReserve() = %d, want the 16384 floor", got)
	}
	if got := compactReserve(0); got != 16384 {
		t.Fatalf("compactReserve(0) = %d, want the 16384 floor", got)
	}
}

func TestCutKeepsTurnBoundary(t *testing.T) {
	entries := []compactEntry{
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactAssistantMessage, Bytes: 20, CallIDs: []string{"a"}},
		{Kind: compactToolStarted, Bytes: 20, CallID: "a"},
		{Kind: compactToolCompleted, Bytes: 20, CallID: "a"},
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactAssistantMessage, Bytes: 20},
	}
	cut, ok := compactCut(entries, 11, 0)
	if !ok || cut != 1 {
		t.Fatalf("compactCut() = %d, %t", cut, ok)
	}
	if _, ok := compactCut(entries, 100, 0); ok {
		t.Fatal("compacted history shorter than keep target")
	}
	if _, ok := compactCut(entries, 11, 1); ok {
		t.Fatal("compacted at or before the previous compaction boundary")
	}
}

func TestCutSkipsSteerInsideToolBatch(t *testing.T) {
	entries := []compactEntry{
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactAssistantMessage, Bytes: 20, CallIDs: []string{"a"}},
		{Kind: compactToolStarted, Bytes: 20, CallID: "a"},
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactToolCompleted, Bytes: 20, CallID: "a"},
		{Kind: compactUserMessage, Bytes: 20},
	}
	cut, ok := compactCut(entries, 8, 0)
	if !ok {
		t.Fatal("compactCut() reported no boundary")
	}
	if cut != 1 {
		t.Fatalf("compactCut() = %d, want the assistant call at 1", cut)
	}
	if entries[cut].Kind != compactAssistantMessage {
		t.Fatalf("cut starts at %v", entries[cut].Kind)
	}
	if _, ok := compactCut(entries[:2], 8, 0); ok {
		t.Fatal("compactCut() found a boundary while a tool batch stayed pending with no call to keep")
	}
}

func TestPruneSelectLargestOlderOutputs(t *testing.T) {
	entries := []compactEntry{
		{Kind: compactToolCompleted, CallID: "old-small", OutputBytes: 9000},
		{Kind: compactToolCompleted, CallID: "old-large", OutputBytes: 20000},
		{Kind: compactToolCompleted, CallID: "newest", OutputBytes: 40000},
	}
	got := pruneSelect(entries, 10000, 2000, 20, 5000)
	if len(got) != 1 || got[0] != "old-large" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
	assertPruneSelectionLimits(t, entries)
	assertPruneSelectionThresholds(t, entries)
}

func assertPruneSelectionLimits(t *testing.T, entries []compactEntry) {
	t.Helper()
	if got := pruneSelect(entries, 10000, 2000, 20, 5001); len(got) != 2 || got[0] != "old-large" || got[1] != "old-small" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
	if got := pruneSelect(entries, 10000, 2000, 1, 5001); len(got) != 1 || got[0] != "old-large" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
	if got := pruneSelect(entries, 1, 2000, 20, 5001); len(got) != 2 || got[0] != "old-large" || got[1] != "old-small" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
}

func assertPruneSelectionThresholds(t *testing.T, entries []compactEntry) {
	t.Helper()
	if got := pruneSelect(entries, 0, 2000, 20, 5001); len(got) != 1 || got[0] != "newest" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
	if got := pruneSelect(entries, 10000, 9001, 20, 5001); len(got) != 1 || got[0] != "old-large" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
	if got := pruneSelect(entries, 10000, 9000, 20, 5001); len(got) != 2 || got[0] != "old-large" || got[1] != "old-small" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
	assertPruneDisabledLimits(t, entries)
}

func assertPruneDisabledLimits(t *testing.T, entries []compactEntry) {
	t.Helper()
	if got := pruneSelect(entries, 10000, 2000, 0, 5001); got != nil {
		t.Fatalf("pruneSelect() = %#v, want nil", got)
	}
	if got := pruneSelect(entries, 10000, 2000, 20, 0); got != nil {
		t.Fatalf("pruneSelect() = %#v, want nil", got)
	}
}

func TestPruneSelectSkipsUnprunableOutputs(t *testing.T) {
	entries := []compactEntry{
		{Kind: compactToolCompleted, CallID: "too-small", OutputBytes: 1999},
		{Kind: compactToolCompleted, CallID: "", OutputBytes: 25000},
		{Kind: compactOther, CallID: "not-a-tool", OutputBytes: 30000},
		{Kind: compactToolCompleted, CallID: "prunable", OutputBytes: 5000},
	}
	got := pruneSelect(entries, 0, 2000, 20, 5001)
	if len(got) != 1 || got[0] != "prunable" {
		t.Fatalf("pruneSelect() = %#v", got)
	}
}

func TestCutPropertyNeverSplitsToolBatch(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for range 500 {
		entries := randomCompactEntries(rng)
		cut, ok := compactCut(entries, rng.Intn(30)+1, 0)
		if !ok {
			continue
		}
		assertCompactCutKeepsScopes(t, entries, cut)
	}
}

func randomCompactEntries(rng *rand.Rand) []compactEntry {
	entries := make([]compactEntry, 0, 40)
	for turn := range 5 {
		entries = append(entries, compactEntry{Kind: compactUserMessage, Bytes: rng.Intn(20) + 1})
		ids := randomCompactCallIDs(rng, turn)
		entries = append(entries, compactEntry{Kind: compactAssistantMessage, Bytes: rng.Intn(20) + 1, CallIDs: ids})
		if len(ids) == 2 && rng.Intn(2) == 0 {
			entries = append(entries, declinedCompactSiblingBatch(rng, ids)...)
			continue
		}
		for _, id := range ids {
			if rng.Intn(4) == 0 {
				entries = append(entries, nestedCompactScriptBatch(rng, id)...)
				continue
			}
			entries = append(entries, compactEntry{Kind: compactToolStarted, Bytes: rng.Intn(20) + 1, CallID: id})
			if rng.Intn(4) == 0 {
				entries = append(entries, compactEntry{Kind: compactUserMessage, Bytes: rng.Intn(20) + 1})
			}
			entries = append(entries, compactEntry{Kind: compactToolCompleted, Bytes: rng.Intn(20) + 1, CallID: id})
		}
		if rng.Intn(5) == 0 {
			entries = append(entries, compactEntry{Kind: compactOther, Bytes: rng.Intn(20) + 1})
		}
	}
	return entries
}

func nestedCompactScriptBatch(rng *rand.Rand, id string) []compactEntry {
	out := []compactEntry{
		{Kind: compactToolStarted, Bytes: rng.Intn(20) + 1, CallID: id},
		{Kind: compactOther, Bytes: rng.Intn(20) + 1, RunID: id},
	}
	for n := range rng.Intn(3) {
		call := id + "/" + strconv.Itoa(n)
		if rng.Intn(3) != 0 {
			out = append(out, compactEntry{Kind: compactToolStarted, Bytes: rng.Intn(20) + 1, CallID: call})
		}
		out = append(out, compactEntry{Kind: compactToolCompleted, Bytes: rng.Intn(20) + 1, CallID: call})
	}
	if rng.Intn(3) == 0 {
		out = append(out, compactEntry{Kind: compactOther, Bytes: rng.Intn(20) + 1, CallID: id + "/spawn"})
	}
	return append(out,
		compactEntry{Kind: compactOther, Bytes: rng.Intn(20) + 1, RunID: id},
		compactEntry{Kind: compactToolCompleted, Bytes: rng.Intn(20) + 1, CallID: id},
	)
}

func randomCompactCallIDs(rng *rand.Rand, turn int) []string {
	count := rng.Intn(3)
	ids := make([]string, 0, count)
	for call := range count {
		ids = append(ids, fmt.Sprintf("t%dc%d", turn, call))
	}
	return ids
}

func declinedCompactSiblingBatch(rng *rand.Rand, ids []string) []compactEntry {
	return []compactEntry{
		{Kind: compactToolStarted, Bytes: rng.Intn(20) + 1, CallID: ids[0]},
		{Kind: compactToolCompleted, Bytes: rng.Intn(20) + 1, CallID: ids[1]},
		{Kind: compactUserMessage, Bytes: rng.Intn(20) + 1},
		{Kind: compactToolCompleted, Bytes: rng.Intn(20) + 1, CallID: ids[0]},
	}
}

func assertCompactCutKeepsScopes(t *testing.T, entries []compactEntry, cut int) {
	t.Helper()
	if entries[cut].Kind != compactUserMessage && entries[cut].Kind != compactAssistantMessage {
		t.Fatalf("cut %d starts at %v", cut, entries[cut].Kind)
	}
	before := make(map[string]struct{})
	for _, entry := range entries[:cut] {
		for _, id := range compactEntryIDs(entry) {
			before[compactTestRoot(id)] = struct{}{}
		}
	}
	for _, entry := range entries[cut:] {
		for _, id := range compactEntryIDs(entry) {
			if _, ok := before[compactTestRoot(id)]; ok {
				t.Fatalf("cut %d splits scope of %q", cut, id)
			}
		}
	}
}

func compactEntryIDs(entry compactEntry) []string {
	ids := make([]string, 0, 3)
	if entry.CallID != "" {
		ids = append(ids, entry.CallID)
	}
	for _, id := range entry.CallIDs {
		if id != "" {
			ids = append(ids, id)
		}
	}
	if entry.RunID != "" {
		ids = append(ids, entry.RunID)
	}
	return ids
}

func compactTestRoot(id string) string {
	root, _, _ := strings.Cut(id, "/")
	return root
}

func TestCutKeepsNestedScriptFamily(t *testing.T) {
	entries := []compactEntry{
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactAssistantMessage, Bytes: 20, CallIDs: []string{"e"}},
		{Kind: compactToolStarted, Bytes: 20, CallID: "e"},
		{Kind: compactOther, Bytes: 20, RunID: "e"},
		{Kind: compactToolStarted, Bytes: 20, CallID: "e/1"},
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactToolCompleted, Bytes: 20, CallID: "e/1"},
		{Kind: compactOther, Bytes: 20, RunID: "e"},
		{Kind: compactToolCompleted, Bytes: 20, CallID: "e"},
		{Kind: compactUserMessage, Bytes: 20},
	}
	for _, tc := range []struct {
		name       string
		keepTokens int
		wantCut    int
		wantOK     bool
	}{
		{"whole history fits keep target", 50, 0, false},
		{"cut lands on family head", 45, 1, true},
		{"cut inside family walks back to head", 40, 1, true},
		{"cut on run entry walks back to head", 35, 1, true},
		{"nested call entry walks back to head", 30, 1, true},
		{"user message boundary inside family walks back to head", 25, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cut, ok := compactCut(entries, tc.keepTokens, 0)
			if ok != tc.wantOK || cut != tc.wantCut {
				t.Fatalf("compactCut() = %d, %t; want %d, %t", cut, ok, tc.wantCut, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			assertCompactCutRetainsFamilyIssuer(t, entries, cut)
			assertNoCompactFamilyScopeBeforeCut(t, entries, cut)
		})
	}
}

func TestCutRefusesCutThatSplitsRunScope(t *testing.T) {
	entries := []compactEntry{
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactOther, Bytes: 20, RunID: "s-root"},
		{Kind: compactAssistantMessage, Bytes: 20},
		{Kind: compactToolStarted, Bytes: 20, CallID: "s-root/1"},
		{Kind: compactToolCompleted, Bytes: 20, CallID: "s-root/1"},
		{Kind: compactUserMessage, Bytes: 20},
		{Kind: compactAssistantMessage, Bytes: 20},
	}
	cut, ok := compactCut(entries, 15, 0)
	if ok {
		t.Fatalf("compactCut() = %d, %t; want no cut when every boundary would split the run scope", cut, ok)
	}
}

func assertCompactCutRetainsFamilyIssuer(t *testing.T, entries []compactEntry, cut int) {
	t.Helper()
	if entries[cut].Kind != compactAssistantMessage || len(entries[cut].CallIDs) != 1 || entries[cut].CallIDs[0] != "e" {
		t.Fatalf("cut %d does not retain the family issuer: %+v", cut, entries[cut])
	}
}

func assertNoCompactFamilyScopeBeforeCut(t *testing.T, entries []compactEntry, cut int) {
	t.Helper()
	for i := range cut {
		for _, id := range compactEntryIDs(entries[i]) {
			if compactTestRoot(id) == "e" {
				t.Fatalf("entry %d drops family scope %q retained from cut %d", i, id, cut)
			}
		}
	}
}
