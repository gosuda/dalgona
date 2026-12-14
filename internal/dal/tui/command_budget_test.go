package tui

import "testing"

func TestCommandCompletionAllocationBudget(t *testing.T) {
	for _, machines := range []bool{false, true} {
		var items []listItem
		allocs := testing.AllocsPerRun(20, func() { items = commandItems("mod", machines) })
		if len(items) == 0 || items[0].id != "model" {
			t.Fatalf("mod matches = %v", itemIDs(items))
		}
		if allocs > 24 {
			t.Fatalf("mod completion made %.0f allocations per keystroke, want at most 24", allocs)
		}
	}
}
