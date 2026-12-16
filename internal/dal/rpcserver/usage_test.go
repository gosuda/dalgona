package rpcserver

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	model "github.com/gosuda/dalgona/llm"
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
	_, writeErr := f.WriteString(strings.Repeat("x", (16<<20)+1024) + "\n")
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

func TestUsageReadExcludesRevertedAndInheritedForkSpendAndRejectsOversizedRecords(t *testing.T) {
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
		t.Fatalf("usage/read with oversized journal line succeeded (%s), want a journal read error", res.Result)
	}
}

func TestUsageReadStopsAtDamagedRecordWithoutCachingThePrefix(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	const modelID = "openai/gpt-test"
	r.cfg.Config.Models = map[string]config.ModelSpec{modelID: {Price: &model.Price{InputMicros: 1_000_000}}}
	reopen(t, r)
	const marker = "unique second prompt"
	id := seedUsageThread(t, r, modelID,
		event.TurnStarted{TurnID: "one"},
		event.UserMessage{TurnID: "one", ItemID: "u1", Kind: "prompt", Text: "first"},
		event.AssistantMessage{TurnID: "one", ItemID: "a1", Text: "first answer", StopReason: "stop", Usage: event.Usage{Input: 1_000_000}},
		event.TurnCompleted{TurnID: "one", Status: "completed"},
		event.TurnStarted{TurnID: "two"},
		event.UserMessage{TurnID: "two", ItemID: "u2", Kind: "prompt", Text: marker},
		event.AssistantMessage{TurnID: "two", ItemID: "a2", Text: "second answer", StopReason: "stop", Usage: event.Usage{Input: 1_000_000}},
		event.TurnCompleted{TurnID: "two", Status: "completed"},
	)
	path := filepath.Join(r.cfg.Config.Home, "sessions", id, "journal.jsonl")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(original, []byte(marker)) != 1 {
		t.Fatal("expected a unique second prompt in the test journal")
	}
	damaged := bytes.Replace(original, []byte(marker), []byte("edited second prompt"), 1)
	c := r.connect()
	for _, tc := range []struct {
		records []byte
		cost    string
		input   int64
	}{
		{damaged, "1.0000", 1_000_000},
		{original, "2.0000", 2_000_000},
	} {
		if err := os.WriteFile(path, tc.records, 0o600); err != nil {
			t.Fatal(err)
		}
		var got rpc.UsageReadResult
		c.ok(rpc.MethodUsageRead, map[string]any{"threadId": id}, &got)
		if got.TotalCostUSD != tc.cost || got.ThreadCostUSD != tc.cost || len(got.Models) != 1 || got.Models[0].InputTokens != tc.input {
			t.Errorf("verified spend = %s/%s, models %+v; want %s for %d input tokens", got.TotalCostUSD, got.ThreadCostUSD, got.Models, tc.cost, tc.input)
		}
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

type declaredEffortTestProvider struct {
	base model.Provider
}

func (p declaredEffortTestProvider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	return p.base.Stream(ctx, req)
}

func (p declaredEffortTestProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "gpt-test", Efforts: []string{"low", "high"}}}, nil
}

func TestPresetListProjectsBuiltinsAndCustom(t *testing.T) {
	clearUsageProviderKeys(t, auth.Providers())
	r := newRig(t, config.ApprovalAuto)
	if err := r.cfg.Auth.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-oai"}); err != nil {
		t.Fatal(err)
	}
	r.cfg.Config.Preset = "Deep"
	r.cfg.Config.Presets = map[string]config.PresetSpec{
		"Team": {Name: "Team", Default: "openai/gpt-6.1-sol", Slow: "openai/gpt-6-astra", Smol: "openai/gpt-6-luna"},
	}
	reopen(t, r)
	list := callPresetListValidated(t, r.connect(), map[string]any{})
	if list.Active != "Deep" || len(list.Presets) != 4 {
		t.Fatalf("PresetList = %+v", list)
	}
	if !list.Presets[1].Active || list.Presets[1].Name != "Deep" || !list.Presets[1].Builtin {
		t.Fatalf("Deep preset item = %+v", list.Presets[1])
	}
	if list.Presets[3].Name != "Team" || list.Presets[3].Builtin {
		t.Fatalf("custom preset item = %+v", list.Presets[3])
	}
}

func newPresetTestRig(t *testing.T) (*rig, *wireClient, string) {
	t.Helper()
	r := newRig(t, config.ApprovalYolo)
	if err := os.WriteFile(filepath.Join(r.home, "config.toml"), []byte("[presets.Focus]\ndefault = \"openai/gpt-test\"\nslow = \"openai/gpt-test\"\nsmol = \"openai/gpt-test\"\nadvisor = \"openai/gpt-test\"\neffort = \"low\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.cfg.Config.Presets = map[string]config.PresetSpec{
		"Focus": {
			Name:    "Focus",
			Default: "openai/gpt-test",
			Slow:    "openai/gpt-test",
			Smol:    "openai/gpt-test",
			Advisor: "openai/gpt-test",
			Effort:  "low",
		},
	}
	baseProviders := r.cfg.Providers
	r.cfg.Providers = func(onRetry agent.RetryFunc) (*model.Registry, error) {
		reg, err := baseProviders(onRetry)
		if err != nil {
			return nil, err
		}
		prov, _ := reg.Provider("openai")
		wrapped := model.NewRegistry()
		return wrapped, wrapped.Register("openai", declaredEffortTestProvider{base: prov})
	}
	reopen(t, r)
	c := r.connect()
	threadID := startThread(t, r, c, nil)
	return r, c, threadID
}

func TestPresetSetThreadAndGlobalScopeWithReset(t *testing.T) {
	r, c, threadID := newPresetTestRig(t)

	listed := callPresetListValidated(t, c, map[string]any{"threadId": threadID})
	assertThreadPresetState(t, listed, config.PresetBalanced, "", true)
	assertPresetSetInvalidCases(t, c, threadID)

	threadSet := callPresetSetValidated(t, c, map[string]any{"threadId": threadID, "name": "Focus", "scope": rpc.PresetScopeThread})
	assertThreadPresetState(t, threadSet, "Focus", "Focus", false)
	if role := threadSet.Roles[rpc.PresetRoleDefault]; !role.Inherited || role.Scope != rpc.PresetScopeGlobal || role.Effort != "low" {
		t.Fatalf("thread preset default role = %+v, want inherited global scope with low effort", role)
	}
	if r.host.Config().Preset == "Focus" {
		t.Fatalf("thread-scoped preset/set mutated global host preset: %q", r.host.Config().Preset)
	}

	threadReset := callPresetSetValidated(t, c, map[string]any{"threadId": threadID, "scope": rpc.PresetScopeThread, "reset": true})
	assertThreadPresetState(t, threadReset, config.PresetBalanced, "", true)

	assertGlobalPresetSetAndReset(t, r, c)
}

func assertThreadPresetState(t *testing.T, got rpc.PresetListResult, wantActive, wantThreadPreset string, wantInherited bool) {
	t.Helper()
	if got.Scope != rpc.PresetScopeThread || got.Active != wantActive {
		t.Fatalf("thread preset state = %+v, want active %q in thread scope", got, wantActive)
	}
	if got.ThreadPreset != wantThreadPreset || got.PresetInherited != wantInherited {
		t.Fatalf("thread preset inheritance = %+v, want threadPreset=%q inherited=%v", got, wantThreadPreset, wantInherited)
	}
}

func assertGlobalPresetSetAndReset(t *testing.T, r *rig, c *wireClient) {
	t.Helper()
	globalSet := callPresetSetValidated(t, c, map[string]any{"name": "Focus", "scope": rpc.PresetScopeGlobal})
	if globalSet.Active != "Focus" || r.host.Config().Preset != "Focus" {
		t.Fatalf("global preset/set = %+v, host=%q", globalSet, r.host.Config().Preset)
	}
	globalReset := callPresetSetValidated(t, c, map[string]any{"scope": rpc.PresetScopeGlobal, "reset": true})
	if globalReset.Active != config.PresetBalanced || r.host.Config().Preset != "" {
		t.Fatalf("global preset reset = %+v, host=%q", globalReset, r.host.Config().Preset)
	}
}

func assertPresetSetInvalidCases(t *testing.T, c *wireClient, threadID string) {
	t.Helper()
	bad := []map[string]any{
		{"scope": rpc.PresetScopeThread, "name": "Focus"},
		{"scope": "bogus", "name": "Focus"},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "name": "Focus", "reset": true},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "name": "DoesNotExist"},
	}
	for _, params := range bad {
		res := c.call(rpc.MethodPresetSet, params)
		if res.Error == nil || res.Error.Code != rpc.CodeInvalidParams {
			t.Fatalf("invalid preset/set %v = %+v, want invalid params", params, res.Error)
		}
	}
}

func callPresetListValidated(t *testing.T, c *wireClient, params map[string]any) rpc.PresetListResult {
	t.Helper()
	res := c.call(rpc.MethodPresetList, params)
	if res.Error != nil {
		t.Fatalf("preset/list %v failed: %+v", params, res.Error)
	}
	if err := validateDalgona(t, "dalgona.preset.list.result.json", res.Result); err != nil {
		t.Fatalf("preset/list schema rejected %s: %v", res.Result, err)
	}
	var out rpc.PresetListResult
	mustUnmarshal(t, res.Result, &out)
	return out
}

func callPresetSetValidated(t *testing.T, c *wireClient, params map[string]any) rpc.PresetListResult {
	t.Helper()
	res := c.call(rpc.MethodPresetSet, params)
	if res.Error != nil {
		t.Fatalf("preset/set %v failed: %+v", params, res.Error)
	}
	if err := validateDalgona(t, "dalgona.preset.set.result.json", res.Result); err != nil {
		t.Fatalf("preset/set schema rejected %s: %v", res.Result, err)
	}
	var out rpc.PresetListResult
	mustUnmarshal(t, res.Result, &out)
	return out
}

func callRoleSetValidated(t *testing.T, c *wireClient, params map[string]any) rpc.RoleSetResult {
	t.Helper()
	res := c.call(rpc.MethodRoleSet, params)
	if res.Error != nil {
		t.Fatalf("role/set %v failed: %+v", params, res.Error)
	}
	if err := validateDalgona(t, "dalgona.role.set.result.json", res.Result); err != nil {
		t.Fatalf("role/set schema rejected %s: %v", res.Result, err)
	}
	var out rpc.RoleSetResult
	mustUnmarshal(t, res.Result, &out)
	return out
}

func TestRoleSetFourRolesScopedAndNegativeControls(t *testing.T) {
	r, c, threadID := newPresetTestRig(t)
	assertRoleSetNegativeControls(t, c, threadID)

	for _, role := range []string{rpc.PresetRoleDefault, rpc.PresetRoleSlow, rpc.PresetRoleSmol, rpc.PresetRoleAdvisor} {
		setRes := callRoleSetValidated(t, c, map[string]any{
			"threadId": threadID,
			"scope":    rpc.PresetScopeThread,
			"role":     role,
			"model":    "openai/gpt-test",
			"effort":   "high",
		})
		if setRes.Inherited || setRes.Scope != rpc.PresetScopeThread || setRes.Model != "openai/gpt-test" || setRes.Effort != "high" {
			t.Fatalf("thread role/set %s = %+v", role, setRes)
		}
		resolved, err := r.host.ResolveRoleForThread(t.Context(), threadID, role, "")
		if err != nil || resolved != "openai/gpt-test" {
			t.Fatalf("ResolveRoleForThread(%s) = %q, %v; want openai/gpt-test", role, resolved, err)
		}
		resetRes := callRoleSetValidated(t, c, map[string]any{
			"threadId": threadID,
			"scope":    rpc.PresetScopeThread,
			"role":     role,
			"reset":    true,
		})
		if !resetRes.Inherited {
			t.Fatalf("thread role/set reset %s = %+v, want inherited true", role, resetRes)
		}
	}

	assertGlobalRoleSetAndReset(t, c)
}

func assertRoleSetNegativeControls(t *testing.T, c *wireClient, threadID string) {
	t.Helper()
	bad := []map[string]any{
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "role": "wizard", "model": "openai/gpt-test"},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "role": rpc.PresetRoleAdvisor, "effort": "turbo"},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "role": rpc.PresetRoleDefault, "model": "openai/gpt-test", "effort": "medium"},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "role": rpc.PresetRoleAdvisor, "model": "openai/gpt-test", "reset": true},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "role": rpc.PresetRoleAdvisor, "effort": "high", "reset": true},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "role": rpc.PresetRoleAdvisor},
		{"threadId": threadID, "scope": rpc.PresetScopeThread, "role": rpc.PresetRoleSlow, "model": "bare-model"},
		{"scope": rpc.PresetScopeThread, "role": rpc.PresetRoleSlow, "model": "openai/gpt-test"},
		{"scope": "bogus", "role": rpc.PresetRoleSlow, "model": "openai/gpt-test"},
	}
	for _, params := range bad {
		res := c.call(rpc.MethodRoleSet, params)
		if res.Error == nil || res.Error.Code != rpc.CodeInvalidParams {
			t.Fatalf("invalid role/set %v = %+v, want invalid params", params, res.Error)
		}
	}
}

func assertGlobalRoleSetAndReset(t *testing.T, c *wireClient) {
	t.Helper()
	setRes := callRoleSetValidated(t, c, map[string]any{
		"scope": rpc.PresetScopeGlobal,
		"role":  rpc.PresetRoleAdvisor,
		"model": "openai/gpt-test",
	})
	if setRes.Inherited || setRes.Scope != rpc.PresetScopeGlobal || setRes.Model != "openai/gpt-test" {
		t.Fatalf("global role/set advisor = %+v", setRes)
	}
	listed := callPresetListValidated(t, c, map[string]any{})
	if listed.Roles[rpc.PresetRoleAdvisor].Model != "openai/gpt-test" || listed.Roles[rpc.PresetRoleAdvisor].Inherited {
		t.Fatalf("preset/list after global advisor set = %+v", listed.Roles[rpc.PresetRoleAdvisor])
	}
	resetRes := callRoleSetValidated(t, c, map[string]any{
		"scope": rpc.PresetScopeGlobal,
		"role":  rpc.PresetRoleAdvisor,
		"reset": true,
	})
	if !resetRes.Inherited {
		t.Fatalf("global role/set advisor reset = %+v, want inherited true", resetRes)
	}
}

func TestUsageReadFourKindQuotasAndNegativeControls(t *testing.T) {
	clearUsageProviderKeys(t, auth.QuotaProviders())
	quotaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/chatgpt":
			_, _ = w.Write([]byte(`{"plan_type":"Pro","rate_limit":{"primary_window":{"used_percent":42.5,"limit_window_seconds":18000,"reset_at":1797000000},"secondary_window":{"used_percent":12,"limit_window_seconds":604800,"reset_at":1797500000}}}`))
		case "/openrouter":
			_, _ = w.Write([]byte(`{"data":{"usage":4,"limit":20,"limit_remaining":16}}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(quotaSrv.Close)

	r := newRig(t, config.ApprovalYolo)
	store := r.host.Auth()
	seedFourKindQuotaCreds(t, store)
	quotas := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:  store,
		Client: quotaSrv.Client(),
		Endpoints: map[string]string{
			"chatgpt":    quotaSrv.URL + "/chatgpt",
			"openrouter": quotaSrv.URL + "/openrouter",
			"deepseek":   quotaSrv.URL + "/deepseek-down",
		},
	})
	c := r.connectWith(ServeOptions{Quotas: quotas})

	res := c.call(rpc.MethodUsageRead, map[string]any{"refresh": true})
	if res.Error != nil {
		t.Fatalf("usage/read failed: %+v", res.Error)
	}
	if err := validateDalgona(t, "dalgona.usage.read.result.json", res.Result); err != nil {
		t.Fatalf("usage/read schema rejected %s: %v", res.Result, err)
	}
	var usage rpc.UsageReadResult
	mustUnmarshal(t, res.Result, &usage)
	assertFourKindSnapshots(t, usage.Quotas)

	c.fails(rpc.MethodUsageRead, map[string]any{"threadId": "missing-thread"}, rpc.CodeInvalidParams, "unknown thread missing-thread")
}

func seedFourKindQuotaCreds(t *testing.T, store *auth.Store) {
	t.Helper()
	if err := store.AddSlot("chatgpt", auth.Credential{Type: "oauth", Access: "cg-tok", Email: "ada@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddSlot("openrouter", auth.Credential{Type: "api_key", Key: "sk-or-test"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddSlot("qwen", auth.Credential{Type: "api_key", Key: "sk-qwen-test"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddSlot("deepseek", auth.Credential{Type: "api_key", Key: "sk-ds-test"}); err != nil {
		t.Fatal(err)
	}
}

func assertFourKindSnapshots(t *testing.T, quotas []rpc.ProviderQuotaSnapshot) {
	t.Helper()
	byProvider := make(map[string]rpc.ProviderQuotaSnapshot, len(quotas))
	for _, snap := range quotas {
		byProvider[snap.Provider] = snap
	}
	assertWindowsQuotaSnapshot(t, byProvider["chatgpt"])
	assertBalanceQuotaSnapshot(t, byProvider["openrouter"])
	assertEmptyQuotaSnapshot(t, byProvider["qwen"], rpc.QuotaKindLocalOnly, auth.QuotaStatusLocalOnly)
	assertEmptyQuotaSnapshot(t, byProvider["deepseek"], rpc.QuotaKindUnavailable, auth.QuotaStatusUnavailable)
}

func assertWindowsQuotaSnapshot(t *testing.T, snap rpc.ProviderQuotaSnapshot) {
	t.Helper()
	if snap.Kind != rpc.QuotaKindWindows || snap.Status != auth.QuotaStatusOK {
		t.Fatalf("chatgpt snapshot = %+v, want windows/ok", snap)
	}
	if snap.Plan != "Pro" || len(snap.Windows) != 2 {
		t.Fatalf("chatgpt snapshot = %+v, want Pro plan and 2 windows", snap)
	}
	if !snap.Windows[0].HasUsedPct || snap.Windows[0].UsedPct != 42.5 || !snap.Windows[1].HasUsedPct || snap.Windows[1].UsedPct != 12 {
		t.Fatalf("chatgpt windows = %+v, want 42.5%% and 12%%", snap.Windows)
	}
}

func assertBalanceQuotaSnapshot(t *testing.T, snap rpc.ProviderQuotaSnapshot) {
	t.Helper()
	if snap.Kind != rpc.QuotaKindBalance || snap.Status != auth.QuotaStatusOK {
		t.Fatalf("openrouter snapshot = %+v, want balance/ok", snap)
	}
	if snap.Balance == nil || snap.Balance.Amount != 16 {
		t.Fatalf("openrouter balance = %+v, want amount 16", snap.Balance)
	}
	if !snap.Balance.HasLimit || snap.Balance.Limit != 20 || snap.Balance.Used != 4 || snap.Balance.Currency != "USD" {
		t.Fatalf("openrouter balance = %+v, want 4 / 20 USD", snap.Balance)
	}
}

func assertEmptyQuotaSnapshot(t *testing.T, snap rpc.ProviderQuotaSnapshot, wantKind, wantStatus string) {
	t.Helper()
	if snap.Kind != wantKind || snap.Status != wantStatus {
		t.Fatalf("%s snapshot = %+v, want %s/%s", snap.Provider, snap, wantKind, wantStatus)
	}
	if len(snap.Windows) != 0 || snap.Balance != nil {
		t.Fatalf("%s snapshot = %+v, want empty windows and nil balance", snap.Provider, snap)
	}
}

func TestGlobalNamedRoleEffortPersistsAndResets(t *testing.T) {
	r, c, _ := newPresetTestRig(t)
	setRes := callRoleSetValidated(t, c, map[string]any{
		"scope":  rpc.PresetScopeGlobal,
		"role":   rpc.PresetRoleSlow,
		"model":  "openai/gpt-test",
		"effort": "high",
	})
	assertRoleSetState(t, setRes, "openai/gpt-test", "high", false)
	resolved, err := r.host.ResolveRoleSpecForThread(t.Context(), "", rpc.PresetRoleSlow, "")
	if err != nil || resolved.Model != "openai/gpt-test" || resolved.Effort != "high" {
		t.Fatalf("ResolveRoleSpecForThread(slow) = %+v, %v; want openai/gpt-test high", resolved, err)
	}
	effortOnly := callRoleSetValidated(t, c, map[string]any{
		"scope":  rpc.PresetScopeGlobal,
		"role":   rpc.PresetRoleSmol,
		"effort": "low",
	})
	assertRoleSetState(t, effortOnly, "", "low", false)
	assertGlobalRoleEffortListAndReset(t, r, c)
}

func assertRoleSetState(t *testing.T, got rpc.RoleSetResult, wantModel, wantEffort string, wantInherited bool) {
	t.Helper()
	if got.Inherited != wantInherited || got.Effort != wantEffort {
		t.Fatalf("role/set = %+v, want effort=%q inherited=%v", got, wantEffort, wantInherited)
	}
	if wantModel != "" && got.Model != wantModel {
		t.Fatalf("role/set model = %q, want %q", got.Model, wantModel)
	}
}

func assertGlobalRoleEffortListAndReset(t *testing.T, r *rig, c *wireClient) {
	t.Helper()
	listed := callPresetListValidated(t, c, map[string]any{})
	if listed.Roles[rpc.PresetRoleSlow].Effort != "high" || listed.Roles[rpc.PresetRoleSmol].Effort != "low" || listed.Roles[rpc.PresetRoleSmol].Inherited {
		t.Fatalf("preset/list roles = %+v", listed.Roles)
	}
	resetRes := callRoleSetValidated(t, c, map[string]any{
		"scope": rpc.PresetScopeGlobal,
		"role":  rpc.PresetRoleSlow,
		"reset": true,
	})
	if !resetRes.Inherited {
		t.Fatalf("global slow reset = %+v, want inherited true", resetRes)
	}
	t.Setenv("DALGONA_HOME", r.host.Config().Home)
	reloaded, loadErr := config.Load(config.ProductDalgona, r.cwd, config.Flags{})
	if loadErr != nil || reloaded.Roles.Slow != "" || reloaded.Roles.SlowEffort != "" || reloaded.Roles.SmolEffort != "low" {
		t.Fatalf("reloaded roles = %+v, err=%v", reloaded.Roles, loadErr)
	}
}

func TestConcurrentAuthLogoutSlotByIdentityNeverDeletesNeighbor(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	store := r.host.Auth()
	credA := auth.Credential{Type: "api_key", Key: "key-rpc-a"}
	credB := auth.Credential{Type: "api_key", Key: "key-rpc-b"}
	credC := auth.Credential{Type: "api_key", Key: "key-rpc-c"}
	for _, cred := range []auth.Credential{credA, credB, credC} {
		if err := store.AddSlot("openai", cred); err != nil {
			t.Fatal(err)
		}
	}
	c1 := r.connect()
	c2 := r.connect()
	p1 := map[string]any{
		"target":      map[string]any{"kind": rpc.AuthKindProvider, "id": "openai"},
		"slotId":      credB.IdentityKey(),
		"operationId": rpc.NewOperationID(),
	}
	p2 := map[string]any{
		"target":      map[string]any{"kind": rpc.AuthKindProvider, "id": "openai"},
		"slotId":      credB.IdentityKey(),
		"operationId": rpc.NewOperationID(),
	}
	results := make(chan message, 2)
	go func() { results <- c1.call(rpc.MethodAuthLogout, p1) }()
	go func() { results <- c2.call(rpc.MethodAuthLogout, p2) }()
	assertConcurrentLogoutMessages(t, store, []message{<-results, <-results})
}

func assertConcurrentLogoutMessages(t *testing.T, store *auth.Store, msgs []message) {
	t.Helper()
	okCount, invalidCount := 0, 0
	for _, m := range msgs {
		switch {
		case m.Error == nil:
			okCount++
		case m.Error.Code == rpc.CodeInvalidParams:
			invalidCount++
		default:
			t.Fatalf("unexpected auth/logout error: %+v", m.Error)
		}
	}
	if okCount != 1 || invalidCount != 1 {
		t.Fatalf("concurrent auth/logout ok=%d invalid=%d, want 1 and 1", okCount, invalidCount)
	}
	assertRemainingRPCOpenAISlots(t, store)
}

func assertRemainingRPCOpenAISlots(t *testing.T, store *auth.Store) {
	t.Helper()
	remaining, err := store.StoredSlots(t.Context(), "openai")
	if err != nil || len(remaining) != 2 || remaining[0].Key != "key-rpc-a" || remaining[1].Key != "key-rpc-c" {
		t.Fatalf("remaining openai slots = %+v, err=%v; want [key-rpc-a, key-rpc-c]", remaining, err)
	}
}
