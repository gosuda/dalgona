//go:build gui

package panel

import (
	"fmt"
	"testing"
	"time"

	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestPresetPanelListsAndSwitchesPreset(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "preset", Thread: threadA})
	listCall := h.call(rpc.MethodPresetList)
	h.answer(listCall, rpc.PresetListResult{
		Active: "balanced",
		Presets: []rpc.PresetItem{
			{Name: "balanced", Default: "claude-sonnet-4", Active: true, Builtin: true},
			{Name: "deep", Default: "claude-opus-4", Slow: "o3", Smol: "haiku"},
		},
	})
	h.want("balanced", "deep", "Active preset: balanced")
	h.choose("deep")
	h.take()
	h.click("Apply preset")
	setCall := h.call(rpc.MethodPresetSet)
	got := params[rpc.PresetSetParams](t, setCall)
	if got.Name != "deep" || got.ThreadID != threadA.Thread {
		t.Fatalf("PresetSetParams = %+v", got)
	}
	h.answer(setCall, struct{}{})
	if h.closed != 1 {
		t.Fatalf("closed = %d, want 1", h.closed)
	}
}

func TestUsagePanelDisplaysSpendAndTwentyFourProviderQuotas(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "usage", Thread: threadA})
	quotas := make([]rpc.ProviderQuotaSnapshot, 24)
	for i := range quotas {
		quotas[i] = rpc.ProviderQuotaSnapshot{
			Provider:  fmt.Sprintf("provider-%02d", i+1),
			Status:    "ok",
			UsedPct:   float64(i * 4),
			Remaining: "120 req",
		}
	}
	call := h.call(rpc.MethodUsageRead)
	h.answer(call, rpc.UsageReadResult{
		ReservePct:    22,
		TotalCostUSD:  "4.50",
		ThreadCostUSD: "0.75",
		Models:        []rpc.ModelSpendRow{{Provider: "anthropic", Model: "claude-sonnet-4", InputTokens: 1000, OutputTokens: 500, CostUSD: "0.75"}},
		Quotas:        quotas,
	})
	h.want("Thread $0.75", "Total $4.50", "Context reserve 22%", "Provider quotas (24)", "provider-01", "provider-24")
	h.take()
	h.click("Refresh")
	ref := params[rpc.UsageReadParams](t, h.call(rpc.MethodUsageRead))
	if !ref.Refresh {
		t.Fatal("Refresh did not set refresh=true")
	}
}

func TestFlowPanelSplitsUpdatedAndUntouchedCallersAndQuotes(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "flow", Thread: threadA, Context: "internal/a.go"})
	call := h.call(rpc.MethodFlowQuery)
	if got := params[rpc.FlowQueryParams](t, call); got.Path != "internal/a.go" {
		t.Fatalf("FlowQueryParams = %+v", got)
	}
	h.answer(call, rpc.FlowQueryResult{
		Symbols:   []string{"Parse"},
		Updated:   []rpc.FlowCaller{{Path: "internal/b.go", Line: 20, Symbol: "Parse", Updated: true, Snippet: "Parse(ctx, s)"}},
		Untouched: []rpc.FlowCaller{{Path: "internal/c.go", Line: 42, Symbol: "Parse", Updated: false, Snippet: "Parse(s)"}},
	})
	h.want("Untouched callers (1)", "Updated callers (1)", "internal/c.go:42", "internal/b.go:20")
	h.click("Quote")
	if len(h.quotes) != 1 || h.quotes[0] != "@internal/c.go:42 inspect untouched caller of Parse" {
		t.Fatalf("quotes = %v", h.quotes)
	}
}

func TestAgentsPanelCompilesTopologyD2WithZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "agents", Thread: threadA})
	call := h.call(rpc.MethodTopologyRead)
	h.answer(call, rpc.TopologyReadResult{
		Recipe:      "diamond",
		ActiveCount: 1,
		DoneCount:   1,
		D2Source:    "direction: right\nplan -> build: needs\n",
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", State: "done", Model: "claude-sonnet-4"},
			{ID: "build", Label: "Builder", State: "working", Model: "gpt-5.4"},
		},
		Edges: []rpc.TopologyEdge{{From: "plan", To: "build", Kind: "needs"}},
	})
	h.want("Recipe: diamond", "Working 1 · Done 1 · Failed 0", "Wave 1 (1)", "Wave 2 (1)", "Planner", "Builder")
	if h.panels.agents.viewer.Ready() {
		t.Fatal("default Cards tab started D2 Graph compilation without opt-in")
	}
	h.wait(theme.MotionEnter)
	_, _ = h.router.WakeupTime()
	for i := range 3 {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("settled Agents Cards frame %d requested an idle wakeup at %v (now=%v)", i, wake, h.now)
		}
	}
	h.click("Graph")
	if !h.waitFrame(5*time.Second, h.panels.agents.viewer.Ready) {
		t.Fatal("TopologyViewer did not compile D2 via svgrender")
	}
	h.want("Zoom out", "Zoom in", "Fit", "Drag to pan")
	h.reject(topologyRenderingMsg)
	h.wait(theme.MotionEnter)
	_, _ = h.router.WakeupTime()
	for i := range 3 {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("settled Agents topology panel frame %d requested an idle wakeup at %v (now=%v)", i, wake, h.now)
		}
	}
}

func TestBtwPanelAsksWithoutJournalAndQuotesAnswer(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "btw", Thread: threadA})
	h.want("Answers stay outside the thread journal.")
	h.typeInto(&h.panels.btw.question, "What does this flag do?")
	h.take()
	h.click("Ask")
	call := h.call(rpc.MethodBtwAsk)
	if got := params[rpc.BtwAskParams](t, call); got.Question != "What does this flag do?" {
		t.Fatalf("BtwAskParams = %+v", got)
	}
	h.answer(call, rpc.BtwAskResult{Answer: "It enables dry-run mode.", Model: "claude-sonnet-4"})
	h.want("It enables dry-run mode.", "Answered by claude-sonnet-4")
	h.click("Quote")
	if len(h.quotes) != 1 || h.quotes[0] != "It enables dry-run mode." {
		t.Fatalf("quotes = %v", h.quotes)
	}
}

func TestUndoFilesPanelPreviewsDryRunThenRestoresExplicitly(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "undo-files", Thread: threadA})
	dryCall := h.call(rpc.MethodUndoFiles)
	if got := params[rpc.UndoFilesParams](t, dryCall); !got.DryRun {
		t.Fatalf("initial preview must pass dryRun=true: %+v", got)
	}
	h.answer(dryCall, rpc.UndoFilesResult{
		TurnID: "turn-9",
		Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "abcdef1234567890"}},
	})
	h.want("Turn turn-9 · 1 files ready to restore", "main.go · abcdef123456")
	h.take()
	h.click("Restore files")
	applyCall := h.call(rpc.MethodUndoFiles)
	if got := params[rpc.UndoFilesParams](t, applyCall); got.DryRun {
		t.Fatalf("explicit restore must pass dryRun=false: %+v", got)
	}
	h.answer(applyCall, rpc.UndoFilesResult{
		TurnID: "turn-9",
		Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "abcdef1234567890"}},
	})
	h.want("Turn turn-9 · Restored 1 files")
}

func TestBugPanelTwoTierLocalBundleAndConsentedSubmit(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	var openedURL string
	h.panels.SetOpenLink(func(u string) error { openedURL = u; return nil })
	h.open(shell.Route{Panel: "bug", Thread: threadA})
	h.typeInto(&h.panels.bug.note, "Layout clipped on narrow screen")
	h.take()
	h.click("Create masked bundle")
	localCall := h.call(rpc.MethodBugBundle)
	if got := params[rpc.BugBundleParams](t, localCall); got.Submit || got.Note != "Layout clipped on narrow screen" {
		t.Fatalf("Tier 1 BugBundleParams = %+v", got)
	}
	h.answer(localCall, rpc.BugBundleResult{
		BundlePath:    "/tmp/dalgona-bug.json",
		IssueURL:      "https://github.com/gosuda/dalgona/issues/new?title=bug",
		RedactedCount: 4,
	})
	h.want("Bundle ready · 4 secrets masked", "/tmp/dalgona-bug.json")
	h.click("Open issue draft")
	if openedURL != "https://github.com/gosuda/dalgona/issues/new?title=bug" {
		t.Fatalf("openedURL = %q", openedURL)
	}
	h.clickNode(semantic.CheckBox, "I consent to sending the masked diagnostic bundle")
	h.take()
	h.click("Submit with consent")
	subCall := h.call(rpc.MethodBugBundle)
	if got := params[rpc.BugBundleParams](t, subCall); !got.Submit {
		t.Fatalf("Tier 2 BugBundleParams = %+v, want submit=true", got)
	}
}

func TestHandoffAndCopyPanels(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "handoff", Thread: threadA})
	h.typeInto(&h.panels.handoff.goal, "Finish verification")
	h.take()
	h.click("Create handoff thread")
	hoCall := h.call(rpc.MethodHandoff)
	h.answer(hoCall, rpc.HandoffResult{NewThreadID: "thread-next", Brief: "Summary brief"})
	h.want("New thread: thread-next", "Summary brief")
	h.click("Open new thread")
	if len(h.navigated) != 1 || h.navigated[0].Thread != "thread-next" {
		t.Fatalf("navigated = %+v", h.navigated)
	}

	h.open(shell.Route{Panel: "copy", Thread: threadA})
	h.take()
	h.click("Copy Markdown")
	expCall := h.call(rpc.MethodThreadExport)
	if got := params[rpc.ThreadExportParams](t, expCall); got.Format != "markdown" {
		t.Fatalf("ThreadExportParams = %+v", got)
	}
	h.answer(expCall, rpc.ThreadExportResult{Content: "# Export", Filename: "thread-a.md"})
	h.want("Copied thread-a.md")
}

func TestKeywordsPanelInspectsAndPreviewsMatches(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "keywords", Thread: threadA})
	kwCall := h.call("dalgona/keywords/list")
	h.answer(kwCall, []rpc.Keyword{{Word: "ultrathink", Hue: [2]int{30, 60}}})
	h.want("Active keywords (1)", "ultrathink")
	h.typeInto(&h.panels.keywords.sampleField, "please ultrathink this")
	h.take()
	h.click("Preview match")
	matchCall := h.call("dalgona/keywords/match")
	gotMatch := params[keywordMatchParams](t, matchCall)
	if gotMatch.Text != "please ultrathink this" || gotMatch.Kind != "prompt" {
		t.Fatalf("dalgona/keywords/match params = %+v", gotMatch)
	}
	h.answer(matchCall, keywordMatchResult{Matches: []keywordMatchEntry{{
		Word:    "ultrathink",
		Effort:  "max",
		Summary: "Deep reasoning mode",
	}}})
	h.want("Matched keywords (1)", "ultrathink · effort max · Deep reasoning mode")
	h.click("Insert")
	if len(h.quotes) != 1 || h.quotes[0] != "ultrathink" {
		t.Fatalf("quotes = %v, want [ultrathink]", h.quotes)
	}
}

func TestChangesPanelForwardsLiveASTSummaryAndSignatureLabel(t *testing.T) {
	h := newHarness(t)
	tv := idleThread(threadA, "Main")
	tv.Turns = []state.TurnView{{
		ID:     "turn-1",
		Status: "completed",
		Items: []state.ItemView{{
			Key:    state.ItemKey{Turn: "turn-1", Item: "fc-1"},
			Header: rpc.ItemHeader{ID: "fc-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{
				Path:      "internal/a.go",
				Kind:      rpc.KindUpdate,
				Diff:      "@@ -1,2 +1,2 @@\n-func Parse(s string)\n+func Parse(ctx context.Context, s string)\n",
				Additions: 1,
				Deletions: 1,
				ASTSummary: &rpc.ASTDiffSummary{
					Path:         "internal/a.go",
					Language:     "go",
					ChangedLines: 2,
					Symbols:      []rpc.ASTSymbolDelta{{Kind: "func", Name: "Parse", Change: "signature", Line: 1}},
					CallsChanged: []string{"Parse"},
				},
			}},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.thread = threadA
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("internal/a.go", "AST · go · signature changed Parse · 1 call")
}
