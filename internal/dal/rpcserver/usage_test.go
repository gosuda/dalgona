package rpcserver

import (
	json "encoding/json/v2"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestTokenUsageCarriesContextWindowAndSurvivesResume(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 200000}}
	reopen(t, r)
	r.llm.push(llmReply{body: sseText("hi")})
	first := r.connect()
	threadID := startThread(t, r, first, nil)
	startTurn(t, first, threadID, "hello")

	var live struct {
		TokenUsage struct {
			ModelContextWindow int `json:"modelContextWindow"`
		} `json:"tokenUsage"`
	}
	mustUnmarshal(t, first.await("thread/tokenUsage/updated", nil).Params, &live)
	if live.TokenUsage.ModelContextWindow != 200000 {
		t.Fatalf("live modelContextWindow = %d, want 200000", live.TokenUsage.ModelContextWindow)
	}
	first.await("turn/completed", nil)

	second := r.connect()
	var resumed struct {
		TokenUsage *struct {
			Total struct {
				TotalTokens int `json:"totalTokens"`
			} `json:"total"`
			ModelContextWindow int `json:"modelContextWindow"`
		} `json:"tokenUsage"`
	}
	second.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	if resumed.TokenUsage == nil {
		t.Fatal("thread/resume has no tokenUsage member")
	}
	if resumed.TokenUsage.Total.TotalTokens != 27 {
		t.Fatalf("resumed total tokens = %d, want 27", resumed.TokenUsage.Total.TotalTokens)
	}
	if resumed.TokenUsage.ModelContextWindow != 200000 {
		t.Fatalf("resumed modelContextWindow = %d, want 200000", resumed.TokenUsage.ModelContextWindow)
	}
}

func TestTokenUsageOmittedWithoutUsage(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 200000}}
	reopen(t, r)
	first := r.connect()
	threadID := startThread(t, r, first, nil)

	second := r.connect()
	resumed := second.call("thread/resume", map[string]any{"threadId": threadID})
	if resumed.Error != nil {
		t.Fatalf("thread/resume failed: %d %s", resumed.Error.Code, resumed.Error.Message)
	}
	var fields map[string]any
	if err := json.Unmarshal(resumed.Result, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["tokenUsage"]; ok {
		t.Fatalf("resumed result %s carries tokenUsage, want it omitted", resumed.Result)
	}
}

type usageSink struct {
	notes []string
	usage []rpc.ThreadTokenUsageUpdatedNotification
}

func (s *usageSink) turn(string, rpc.Turn) {}

func (s *usageSink) item(string, string, *rpc.Item) {}

func (s *usageSink) notify(method string, build func() rpc.Encoder) {
	s.notes = append(s.notes, method)
	if method == "thread/tokenUsage/updated" {
		if n, ok := build().(rpc.ThreadTokenUsageUpdatedNotification); ok {
			s.usage = append(s.usage, n)
		}
	}
}

func newUsageTracker() *tracker {
	return newTracker("t1", nil, nil, nil, slog.New(slog.DiscardHandler))
}

func requireNoUsageNotification(t *testing.T, sink *usageSink) {
	t.Helper()
	if len(sink.usage) != 0 {
		t.Fatalf("assistant without usage notified %d times", len(sink.usage))
	}
}

func requireProviderUsageNotification(t *testing.T, sink *usageSink) {
	t.Helper()
	if len(sink.usage) != 1 || sink.usage[0].TokenUsage.EstimatedContextTokens != nil {
		t.Fatalf("provider usage notification = %+v, want no estimate", sink.usage)
	}
}

func requireZeroEstimateNotification(t *testing.T, sink *usageSink) {
	t.Helper()
	if len(sink.usage) != 2 {
		t.Fatalf("compaction notifications = %d, want 2", len(sink.usage))
	}
	zero := sink.usage[1].TokenUsage
	if zero.EstimatedContextTokens == nil || *zero.EstimatedContextTokens != 0 {
		t.Fatalf("genuine zero estimate = %v, want non-nil 0", zero.EstimatedContextTokens)
	}
	want := rpc.TokenUsageBreakdown{InputTokens: 7000, OutputTokens: 5, TotalTokens: 7005}
	if zero.Last != want || zero.Total != want {
		t.Fatalf("compaction last/total = %+v/%+v, want %+v", zero.Last, zero.Total, want)
	}
	raw, err := rpc.Marshal(rpc.ThreadTokenUsageUpdatedNotification{ThreadID: "t1", TurnID: "turn-1", TokenUsage: zero})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"estimatedContextTokens":0`) {
		t.Fatalf("codec wrote %s, want estimatedContextTokens 0", raw)
	}
}

func requireEstimateOnlySnapshot(t *testing.T) {
	t.Helper()
	fresh := newTracker("t2", nil, nil, nil, slog.New(slog.DiscardHandler))
	fresh.sink = &usageSink{}
	fresh.apply(1, event.Compaction{FirstKeptSeq: 1, Summary: "s", Method: "manual", TokensBefore: 7032, TokensAfter: 2179})
	snap := fresh.usageSnapshot()
	if snap == nil || snap.EstimatedContextTokens == nil || *snap.EstimatedContextTokens != 2179 {
		t.Fatalf("estimate-only snapshot = %+v, want 2179", snap)
	}
}

func requireEstimateRetainedWithoutUsage(t *testing.T, tr *tracker, sink *usageSink) {
	t.Helper()
	tr.apply(5, event.AssistantMessage{TurnID: "turn-1", ItemID: "m3", Text: "quiet"})
	if len(sink.usage) != 2 {
		t.Fatalf("assistant without usage notified %d times, want 2", len(sink.usage))
	}
	if tr.usage.EstimatedContextTokens == nil || *tr.usage.EstimatedContextTokens != 0 {
		t.Fatalf("no-usage assistant cleared the estimate: %v", tr.usage.EstimatedContextTokens)
	}
}

func requireRealUsageClearsEstimate(t *testing.T, tr *tracker, sink *usageSink) {
	t.Helper()
	tr.apply(6, event.AssistantMessage{TurnID: "turn-1", ItemID: "m2", Usage: event.Usage{Input: 20, Output: 7}})
	if len(sink.usage) != 3 {
		t.Fatalf("post-usage notifications = %d, want 3", len(sink.usage))
	}
	if sink.usage[2].TokenUsage.EstimatedContextTokens != nil || tr.usage.EstimatedContextTokens != nil {
		t.Fatalf("real usage did not clear the estimate: notification %+v tracker %+v", sink.usage[2].TokenUsage.EstimatedContextTokens, tr.usage.EstimatedContextTokens)
	}
}

func TestCompactionEstimateLifecycle(t *testing.T) {
	t.Parallel()
	sink := &usageSink{}
	tr := newUsageTracker()
	tr.sink = sink
	tr.apply(1, event.TurnStarted{TurnID: "turn-1"})
	tr.apply(2, event.AssistantMessage{TurnID: "turn-1", ItemID: "m0", Text: "hi"})
	requireNoUsageNotification(t, sink)
	tr.apply(3, event.AssistantMessage{TurnID: "turn-1", ItemID: "m1", Usage: event.Usage{Input: 7000, Output: 5}})
	requireProviderUsageNotification(t, sink)
	tr.apply(4, event.Compaction{FirstKeptSeq: 1, Summary: "s", Method: "manual", TokensBefore: 7032})
	requireZeroEstimateNotification(t, sink)
	requireEstimateOnlySnapshot(t)
	requireEstimateRetainedWithoutUsage(t, tr, sink)
	requireRealUsageClearsEstimate(t, tr, sink)
}

type tokenUsageLast struct {
	InputTokens int `json:"inputTokens"`
	TotalTokens int `json:"totalTokens"`
}

type tokenUsageTotals struct {
	TotalTokens int `json:"totalTokens"`
}

type compactionUsagePayload struct {
	TokenUsage struct {
		Last                   tokenUsageLast   `json:"last"`
		Total                  tokenUsageTotals `json:"total"`
		EstimatedContextTokens *int             `json:"estimatedContextTokens"`
	} `json:"tokenUsage"`
}

type liveCompactionUsage struct {
	TurnID     string `json:"turnId"`
	TokenUsage struct {
		Last                   tokenUsageLast   `json:"last"`
		Total                  tokenUsageTotals `json:"total"`
		EstimatedContextTokens *int             `json:"estimatedContextTokens"`
	} `json:"tokenUsage"`
}

type resumedCompactionUsage struct {
	TokenUsage *struct {
		Last                   tokenUsageLast   `json:"last"`
		Total                  tokenUsageTotals `json:"total"`
		ModelContextWindow     int              `json:"modelContextWindow"`
		EstimatedContextTokens *int             `json:"estimatedContextTokens"`
	} `json:"tokenUsage"`
}

func requireTurnUsageReport(t *testing.T, c *wireClient, wantInput, wantTotal int) {
	t.Helper()
	var first compactionUsagePayload
	mustUnmarshal(t, c.await("thread/tokenUsage/updated", nil).Params, &first)
	if first.TokenUsage.Last.InputTokens != wantInput || first.TokenUsage.Last.TotalTokens != wantTotal {
		t.Fatalf("turn usage = %+v, want %d/%d", first.TokenUsage.Last, wantInput, wantTotal)
	}
}

func requireLiveCompactionEstimate(t *testing.T, c *wireClient, turnID string) {
	t.Helper()
	var live liveCompactionUsage
	c.await("thread/tokenUsage/updated", func(m message) bool {
		mustUnmarshal(t, m.Params, &live)
		return live.TokenUsage.EstimatedContextTokens != nil
	})
	if live.TurnID != turnID {
		t.Fatalf("compaction turnId = %q, want %q", live.TurnID, turnID)
	}
	if live.TokenUsage.EstimatedContextTokens == nil || *live.TokenUsage.EstimatedContextTokens != 2179 {
		t.Fatalf("live estimate = %v, want 2179", live.TokenUsage.EstimatedContextTokens)
	}
	if live.TokenUsage.Last.InputTokens != 7000 || live.TokenUsage.Total.TotalTokens != 7005 {
		t.Fatalf("compaction changed last/total: %+v", live.TokenUsage)
	}
}

func resumedEstimate(t *testing.T, c *wireClient, req map[string]any) *resumedCompactionUsage {
	t.Helper()
	var out resumedCompactionUsage
	c.ok("thread/resume", req, &out)
	if out.TokenUsage == nil || out.TokenUsage.EstimatedContextTokens == nil || *out.TokenUsage.EstimatedContextTokens != 2179 {
		t.Fatalf("resume estimate = %+v, want 2179", out.TokenUsage)
	}
	return &out
}

func requireFullResumeEstimate(t *testing.T, c *wireClient, threadID string) *resumedCompactionUsage {
	t.Helper()
	return resumedEstimate(t, c, map[string]any{"threadId": threadID})
}

func requireReplayResumeEstimate(t *testing.T, c *wireClient, threadID string) {
	t.Helper()
	resumedEstimate(t, c, map[string]any{"threadId": threadID, "excludeTurns": true})
}

func TestCompactionEstimateReplacesStaleUsage(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	r.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 32000}}
	reopen(t, r)
	c := r.connect()
	threadID := startThread(t, r, c, nil)
	reply := sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"delta":`+quoted("hi")+`}`) +
		sseEvent("response.completed", `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":7000,"output_tokens":5}}}`)
	r.llm.push(llmReply{body: reply})
	turnID := startTurn(t, c, threadID, "hello")
	requireTurnUsageReport(t, c, 7000, 7005)
	c.await("turn/completed", nil)

	thread, err := r.host.Resume(t.Context(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	if err := thread.Append(t.Context(), event.Compaction{FirstKeptSeq: 14, Summary: "Summary: the user read a.txt and edited notes.md", Method: "manual", TokensBefore: 7032, TokensAfter: 2179}); err != nil {
		t.Fatal(err)
	}
	requireLiveCompactionEstimate(t, c, turnID)

	second := r.connect()
	full := requireFullResumeEstimate(t, second, threadID)
	if full.TokenUsage.Last.InputTokens != 7000 || full.TokenUsage.Total.TotalTokens != 7005 || full.TokenUsage.ModelContextWindow != 32000 {
		t.Fatalf("full resume usage = %+v, want stale last plus window 32000", full.TokenUsage)
	}
	third := r.connect()
	requireReplayResumeEstimate(t, third, threadID)

	requireEstimateClearedByNextUsage(t, r, c, threadID)
}

func requireEstimateClearedByNextUsage(t *testing.T, r *rig, c *wireClient, threadID string) {
	t.Helper()
	r.llm.push(llmReply{body: sseText("again")})
	startTurn(t, c, threadID, "more")
	var cleared struct {
		TokenUsage struct {
			EstimatedContextTokens *int `json:"estimatedContextTokens"`
			Last                   struct {
				InputTokens int `json:"inputTokens"`
			} `json:"last"`
		} `json:"tokenUsage"`
	}
	c.await("thread/tokenUsage/updated", func(m message) bool {
		mustUnmarshal(t, m.Params, &cleared)
		return cleared.TokenUsage.Last.InputTokens == 20
	})
	if cleared.TokenUsage.EstimatedContextTokens != nil {
		t.Fatalf("estimate after next real usage = %v, want absent", *cleared.TokenUsage.EstimatedContextTokens)
	}
}

func usageReply(text string) llmReply {
	return llmReply{
		body: sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"delta":`+quoted(text)+`}`) +
			sseEvent("response.completed", `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":50000,"output_tokens":25000}}}`),
	}
}

func appendOversizedJournalLine(t *testing.T, home, threadID string) {
	t.Helper()
	journalPath := filepath.Join(home, "sessions", threadID, "journal.jsonl")
	f, err := os.OpenFile(journalPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString(strings.Repeat("x", maxJournalScanBytes+1024) + "\n")
	_ = f.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
}

func assertRevertedForkUsage(t *testing.T, c *wireClient, parentID, childID string) {
	t.Helper()
	var parentUsage rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": parentID}, &parentUsage)
	if parentUsage.ThreadCostUSD != "0.1000" || parentUsage.TotalCostUSD != "0.2000" {
		t.Fatalf("parent usage = thread:%s total:%s, want 0.1000 / 0.2000", parentUsage.ThreadCostUSD, parentUsage.TotalCostUSD)
	}
	if len(parentUsage.Models) != 1 || parentUsage.Models[0].InputTokens != 100000 || parentUsage.Models[0].CostUSD != "0.2000" {
		t.Fatalf("parent usage models = %+v, want 100000/0.2000", parentUsage.Models)
	}
	var childUsage rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": childID}, &childUsage)
	if childUsage.ThreadCostUSD != "0.2000" || childUsage.TotalCostUSD != "0.2000" {
		t.Fatalf("child usage = thread:%s total:%s, want 0.2000 / 0.2000", childUsage.ThreadCostUSD, childUsage.TotalCostUSD)
	}
}

func TestUsageReadExcludesRevertedAndInheritedForkSpendAndChecksScannerErr(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Models = map[string]config.ModelSpec{
		"openai/gpt-test": {Price: &model.Price{InputMicros: 1_000_000, OutputMicros: 2_000_000}},
	}
	reopen(t, r)
	c := r.connect()

	parentID := startThread(t, r, c, nil)
	r.llm.push(usageReply("turn-1"), usageReply("turn-2-reverted"))
	t1 := startTurn(t, c, parentID, "keep me")
	c.await("turn/completed", nil)
	t2 := startTurn(t, c, parentID, "revert me")
	c.await("turn/completed", nil)

	var forked rpc.ThreadForkResponse
	c.ok("thread/fork", map[string]any{"threadId": parentID, "lastTurnId": t1}, &forked)
	r.llm.push(usageReply("child-own"))
	startTurn(t, c, forked.Thread.ID, "child work")
	c.await("turn/completed", nil)
	c.ok("thread/revert", map[string]any{"threadId": parentID, "beforeTurnId": t2}, nil)

	assertRevertedForkUsage(t, c, parentID, forked.Thread.ID)
	hits, misses := r.host.SpendCache().Stats()
	if hits != 2 || misses != 2 {
		t.Fatalf("SpendCache stats = hits:%d misses:%d, want 2 hits and 2 misses", hits, misses)
	}

	bigThread := startThread(t, r, c, nil)
	appendOversizedJournalLine(t, r.home, bigThread)
	res := c.call(rpc.MethodUsageRead, map[string]any{})
	if res.Error == nil {
		t.Fatalf("usage/read with oversized journal line succeeded (%s), want error from scanner.Err()", res.Result)
	}
}

func TestUsageReadTotalCostUnchangedAfterThreadFork(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Models = map[string]config.ModelSpec{
		"openai/gpt-test": {Price: &model.Price{InputMicros: 1_000_000, OutputMicros: 2_000_000}},
	}
	reopen(t, r)
	c := r.connect()

	parentID := startThread(t, r, c, nil)
	r.llm.push(usageReply("parent-turn"))
	t1 := startTurn(t, c, parentID, "hello")
	c.await("turn/completed", nil)

	var before rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": parentID}, &before)
	if before.TotalCostUSD != "0.1000" || before.ThreadCostUSD != "0.1000" {
		t.Fatalf("usage before fork = total:%s thread:%s, want 0.1000 / 0.1000", before.TotalCostUSD, before.ThreadCostUSD)
	}

	var child rpc.ThreadForkResponse
	c.ok("thread/fork", map[string]any{"threadId": parentID, "lastTurnId": t1}, &child)
	assertForkUsageDeduplicated(t, c, parentID, child.Thread.ID, before.TotalCostUSD)

	var grandchild rpc.ThreadForkResponse
	c.ok("thread/fork", map[string]any{"threadId": child.Thread.ID, "lastTurnId": t1}, &grandchild)
	assertForkUsageDeduplicated(t, c, parentID, grandchild.Thread.ID, before.TotalCostUSD)

	r.llm.push(usageReply("child-extra"))
	startTurn(t, c, child.Thread.ID, "more")
	c.await("turn/completed", nil)

	var afterChild rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": child.Thread.ID}, &afterChild)
	if afterChild.TotalCostUSD != "0.2000" || afterChild.ThreadCostUSD != "0.2000" {
		t.Fatalf("usage after child turn = total:%s thread:%s, want 0.2000 / 0.2000", afterChild.TotalCostUSD, afterChild.ThreadCostUSD)
	}
}

func assertForkUsageDeduplicated(t *testing.T, c *wireClient, parentID, forkedID, wantTotal string) {
	t.Helper()
	var global rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{}, &global)
	if global.TotalCostUSD != wantTotal || len(global.Models) != 1 || global.Models[0].InputTokens != 50000 {
		t.Fatalf("global usage after fork = total:%s models:%+v, want %s / 50000 input tokens", global.TotalCostUSD, global.Models, wantTotal)
	}
	var parentUsage, forkedUsage rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": parentID}, &parentUsage)
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": forkedID}, &forkedUsage)
	if parentUsage.TotalCostUSD != wantTotal || forkedUsage.TotalCostUSD != wantTotal {
		t.Fatalf("totalCostUsd changed after fork: parent=%s forked=%s, want %s", parentUsage.TotalCostUSD, forkedUsage.TotalCostUSD, wantTotal)
	}
	if forkedUsage.ThreadCostUSD != wantTotal {
		t.Fatalf("forked threadCostUsd = %s, want %s", forkedUsage.ThreadCostUSD, wantTotal)
	}
}
