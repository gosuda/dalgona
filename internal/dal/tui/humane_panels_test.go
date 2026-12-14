package tui

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type humaneCaller struct {
	fakeCaller
	presets   rpc.PresetListResult
	usage     rpc.UsageReadResult
	flow      rpc.FlowQueryResult
	topology  rpc.TopologyReadResult
	btw       rpc.BtwAskResult
	undoDry   rpc.UndoFilesResult
	undoRun   rpc.UndoFilesResult
	bugPre    rpc.BugBundleResult
	bugSub    rpc.BugBundleResult
	handoff   rpc.HandoffResult
	mcpHealth mcpHealthResult
	mcpToggle mcpToggleResult
	mcpReconn mcpReconnectResult
	symbols   rpc.SymbolSearchResult
	files     []fileHit
	resumed   rpc.ThreadResumeResponse
	shellRes  rpc.CommandExecResponse
}

func (c *humaneCaller) Call(ctx context.Context, method string, params, result any) error {
	c.calls = append(c.calls, callRecord{method: method, params: params})
	if c.callReadMethod(method, result) || c.callActionMethod(method, params, result) {
		return nil
	}
	return c.fakeCaller.Call(ctx, method, params, result)
}

func (c *humaneCaller) callReadMethod(method string, result any) bool {
	switch method {
	case rpc.MethodPresetList:
		*result.(*rpc.PresetListResult) = c.presets
	case rpc.MethodUsageRead:
		*result.(*rpc.UsageReadResult) = c.usage
	case rpc.MethodFlowQuery:
		*result.(*rpc.FlowQueryResult) = c.flow
	case rpc.MethodTopologyRead:
		*result.(*rpc.TopologyReadResult) = c.topology
	case rpc.MethodBtwAsk:
		*result.(*rpc.BtwAskResult) = c.btw
	case methodMCPHealth:
		*result.(*mcpHealthResult) = c.mcpHealth
	case methodMCPReconnect:
		*result.(*mcpReconnectResult) = c.mcpReconn
	default:
		return c.callSearchOrSession(method, result)
	}
	return true
}

func (c *humaneCaller) callSearchOrSession(method string, result any) bool {
	switch method {
	case rpc.MethodSymbolSearch:
		*result.(*rpc.SymbolSearchResult) = c.symbols
	case "fuzzyFileSearch":
		result.(*fileSearchReply).Files = c.files
	case "thread/resume":
		*result.(*rpc.ThreadResumeResponse) = c.resumed
	case "command/exec":
		*result.(*rpc.CommandExecResponse) = c.shellRes
	default:
		return false
	}
	return true
}

func (c *humaneCaller) callActionMethod(method string, params, result any) bool {
	switch method {
	case rpc.MethodPresetSet, "config/value/write":
		return true
	case methodMCPToggle:
		p := params.(mcpToggleParams)
		res := c.mcpToggle
		res.Name = p.Name
		res.Enabled = p.Enabled
		*result.(*mcpToggleResult) = res
		return true
	case rpc.MethodHandoff:
		*result.(*rpc.HandoffResult) = c.handoff
		return true
	case rpc.MethodUndoFiles:
		if params.(rpc.UndoFilesParams).DryRun {
			*result.(*rpc.UndoFilesResult) = c.undoDry
		} else {
			*result.(*rpc.UndoFilesResult) = c.undoRun
		}
		return true
	case rpc.MethodBugBundle:
		if params.(rpc.BugBundleParams).Submit {
			*result.(*rpc.BugBundleResult) = c.bugSub
		} else {
			*result.(*rpc.BugBundleResult) = c.bugPre
		}
		return true
	default:
		return false
	}
}

func humaneModel(t *testing.T, caller caller, cwd string) model {
	t.Helper()
	m := newTestModel(caller, Options{Cwd: cwd})
	m.thread.id = "t1"
	m.thread.cwd = cwd
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	return m
}

func TestSharedSlashCommandsParity(t *testing.T) {
	t.Parallel()
	if commands[0].name != "model" || commands[1].name != "resume" {
		t.Fatalf("first two commands = %q, %q; want model, resume", commands[0].name, commands[1].name)
	}
	want := []string{"preset", "usage", "flow", "agents", "btw", "undo-files", "bug", "handoff", "copy", "mcp", "keywords"}
	for _, name := range want {
		if !slices.ContainsFunc(commands, func(c command) bool { return c.name == name }) {
			t.Fatalf("shared slash command %q missing from commands", name)
		}
	}
}

func TestPresetPickerListsAndSetsPreset(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{
		presets: rpc.PresetListResult{
			Active: "Balanced",
			Presets: []rpc.PresetItem{
				{Name: "Balanced", Default: "sonnet", Slow: "opus", Smol: "haiku", Active: true, Builtin: true},
				{Name: "Deep", Default: "opus", Slow: "opus", Smol: "sonnet", Builtin: true},
				{Name: "Light", Default: "haiku", Slow: "sonnet", Smol: "haiku", Builtin: true},
			},
		},
	}
	m := humaneModel(t, caller, "")
	m, cmd := submitSlash(t, m, "/preset")
	m = runCommand(t, m, cmd, "/preset produced no command")
	if m.list == nil || m.list.kind != presetKind {
		t.Fatalf("expected preset list panel, got %#v", m.list)
	}
	assertContains(t, dockText(m), "Choose a preset", "Balanced (active)", "Deep", "Light")
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "Enter on preset sent no command")
	if m.list != nil {
		t.Fatal("preset picker stayed open after selection")
	}
	if !strings.Contains(m.notice, "preset set to Deep") {
		t.Fatalf("notice = %q, want preset set to Deep", m.notice)
	}
	if got := callMethods(caller.calls); !slices.Contains(got, rpc.MethodPresetSet) {
		t.Fatalf("calls = %q, want %s", got, rpc.MethodPresetSet)
	}
}

func TestUsagePanelShowsSpendAndDegradesUnavailableQuotas(t *testing.T) {
	t.Parallel()
	quotas := make([]rpc.ProviderQuotaSnapshot, 0, 24)
	quotas = append(quotas,
		rpc.ProviderQuotaSnapshot{Provider: "anthropic", Status: "ok", UsedPct: 42, Remaining: "58% left"},
		rpc.ProviderQuotaSnapshot{Provider: "openai", Status: "unavailable"},
		rpc.ProviderQuotaSnapshot{Provider: "vertex", Status: "ok", UsedPct: math.NaN()},
	)
	for i := len(quotas); i < 24; i++ {
		quotas = append(quotas, rpc.ProviderQuotaSnapshot{Provider: "prov-" + string(rune('a'+(i%26))), Status: "ok", UsedPct: float64((i * 4) % 100)})
	}
	caller := &humaneCaller{
		usage: rpc.UsageReadResult{
			ReservePct:    15,
			TotalCostUSD:  "12.34",
			ThreadCostUSD: "0.45",
			Models: []rpc.ModelSpendRow{
				{Provider: "anthropic", Model: "claude-sonnet", InputTokens: 1200, OutputTokens: 300, CostUSD: "0.45"},
			},
			Quotas: quotas,
		},
	}
	m := humaneModel(t, caller, "")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 36})
	m, cmd := submitSlash(t, m, "/usage")
	m = runCommand(t, m, cmd, "/usage produced no command")
	if m.info == nil || m.info.kind != infoUsage {
		t.Fatalf("expected usage info panel, got %#v", m.info)
	}
	view := dockText(m)
	assertContains(t, view, "Usage & Quotas", "Thread $0.45 · Total $12.34", "anthropic/claude-sonnet", "Provider quotas (24)")
	joined := strings.Join(m.info.body, "\n")
	if strings.Contains(joined, "NaN") {
		t.Fatalf("usage body contains NaN:\n%s", joined)
	}
	if !strings.Contains(stripANSI(joined), "unavailable") {
		t.Fatalf("usage body missing degraded unavailable row:\n%s", stripANSI(joined))
	}
	if got := widestPanelBodyRow(m); got > panelRowCells {
		t.Fatalf("usage panel body width = %d, want <= %d", got, panelRowCells)
	}
	m, cmd = drive(t, m, press('r', 0, "r"))
	runCommand(t, m, cmd, "r refresh produced no command")
	last := caller.calls[len(caller.calls)-1]
	if params, ok := last.params.(rpc.UsageReadParams); !ok || !params.Refresh {
		t.Fatalf("refresh params = %#v, want Refresh:true", last.params)
	}
}

func TestFlowPanelSeparatesUntouchedAndUpdatedCallers(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{
		flow: rpc.FlowQueryResult{
			Symbols:   []string{"VerifyToken"},
			Updated:   []rpc.FlowCaller{{Path: "auth/handler.go", Line: 42, Symbol: "Login", Updated: true, Snippet: "VerifyToken(ctx, tok)"}},
			Untouched: []rpc.FlowCaller{{Path: "api/middleware.go", Line: 19, Symbol: "Guard", Updated: false, Snippet: "VerifyToken(tok)"}},
		},
	}
	m := humaneModel(t, caller, "")
	m, cmd := submitSlash(t, m, "/flow VerifyToken")
	m = runCommand(t, m, cmd, "/flow produced no command")
	if m.info == nil || m.info.kind != infoFlow {
		t.Fatalf("expected flow panel, got %#v", m.info)
	}
	body := stripANSI(strings.Join(m.info.body, "\n"))
	assertContains(t, body, "VerifyToken", "Untouched (1)", "api/middleware.go:19", "Updated (1)", "auth/handler.go:42")
	assertFrame(t, m.dockLines(), 100, 30)
}

func TestSubagentDockFixedHeight150msBatchingAndWaitingPromotion(t *testing.T) {
	t.Parallel()
	m := humaneModel(t, new(humaneCaller), "")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m.commit("msg:1", []string{"  Immutable committed row", ""})
	entriesBefore := slices.Clone(m.out.entries)
	idleHeight := len(m.dockLines())
	if idleHeight != 4 {
		t.Fatalf("idle dock height = %d, want 4", idleHeight)
	}
	m = assertSubagentBurstBatch(t, m, idleHeight)
	assertSubagentWaitingAndReset(t, m, idleHeight, entriesBefore)
}

func assertSubagentBurstBatch(t *testing.T, m model, idleHeight int) model {
	t.Helper()
	m, _ = drive(t, m, newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","item":{"type":"dynamicToolCall","id":"sub-1","tool":"task","status":"inProgress","arguments":{"prompt":"auth worker"}}}`)))
	if got := len(m.dockLines()); got != idleHeight {
		t.Fatalf("active subagent dock height = %d, want %d", got, idleHeight)
	}
	assertContains(t, dockText(m), "Agents · 0 waiting · 1 working")

	m, cmd2 := drive(t, m, newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","item":{"type":"dynamicToolCall","id":"sub-2","tool":"task","status":"inProgress","arguments":{"prompt":"test worker"}}}`)))
	if !m.live.subagents.timerActive || cmd2 == nil {
		t.Fatal("second burst update did not arm 150ms batch timer")
	}
	if len(m.dockLines()) != idleHeight || strings.Contains(dockText(m), "2 working") {
		t.Fatalf("burst update changed height or painted before 150ms tick:\n%s", dockText(m))
	}

	tickSeq := m.live.subagents.tickSeq
	m, _ = drive(t, m, newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","item":{"type":"dynamicToolCall","id":"sub-3","tool":"task","status":"inProgress","arguments":{"prompt":"lint worker"}}}`)))
	if m.live.subagents.tickSeq != tickSeq {
		t.Fatalf("third burst reset pending batch timer: seq %d != %d", m.live.subagents.tickSeq, tickSeq)
	}
	m, _ = drive(t, m, subagentDockTickMsg{seq: tickSeq})
	if m.live.subagents.timerActive || len(m.dockLines()) != idleHeight {
		t.Fatalf("post-tick subagent dock invalid: timer=%v height=%d want=%d", m.live.subagents.timerActive, len(m.dockLines()), idleHeight)
	}
	assertContains(t, dockText(m), "Agents · 0 waiting · 3 working")
	return m
}

func assertSubagentWaitingAndReset(t *testing.T, m model, idleHeight int, entriesBefore []entry) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, serverRequestMsg{
		method: "item/commandExecution/requestApproval", requestID: "req-child", answer: answer,
		params: []byte(`{"threadId":"child-auth","turnId":"turn-1","itemId":"cmd1","command":"go test"}`),
	})
	if !strings.Contains(dockText(m), "Agents · 1 waiting · 3 working") {
		t.Fatalf("waiting subagent did not promote immediately:\n%s", dockText(m))
	}
	if !slices.Equal(m.out.entries, entriesBefore) {
		t.Fatalf("subagent dock mutated committed transcript entries: got %d, want %d", len(m.out.entries), len(entriesBefore))
	}
	m, _ = drive(t, m, newNotification("serverRequest/resolved", []byte(`{"threadId":"child-auth","requestId":"req-child","resolution":"answered"}`)))
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	if m.live.subagents.rendered != "" || m.live.subagents.timerActive {
		t.Fatalf("turn end left subagent dock active: %+v", m.live.subagents)
	}
	if len(m.dockLines()) != idleHeight {
		t.Fatalf("dock height after turn end = %d, want %d", len(m.dockLines()), idleHeight)
	}
}

func TestAgentsPanelAndTopologyViewerLaneTreeFallback(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{
		topology: rpc.TopologyReadResult{
			Recipe:      "diamond-2",
			ActiveCount: 1,
			DoneCount:   1,
			D2Source:    "coord -> auth: owns\ncoord -> tui: owns",
			Nodes: []rpc.TopologyNode{
				{ID: "auth", Label: "auth", Role: "worker", State: "running", Writes: []string{"auth.go"}, Summary: "Editing oauth"},
				{ID: "tui", Label: "tui", Role: "worker", State: "done", Summary: "Tests passed"},
			},
			Edges: []rpc.TopologyEdge{{From: "coord", To: "auth", Kind: "owns"}},
		},
	}
	m := humaneModel(t, caller, "")
	m.screen.env = tea.EnvMsg{"SSH_CONNECTION=10.0.0.1 5555 10.0.0.2 22"}
	m.screen.imgProto = "kitty"
	m, cmd := submitSlash(t, m, "/agents")
	m = runCommand(t, m, cmd, "/agents produced no command")
	if m.info == nil || m.info.kind != infoAgents {
		t.Fatalf("expected agents panel, got %#v", m.info)
	}
	assertContains(t, dockText(m), "Agents & Topology", "diamond-2", "auth (worker)")
	if m.shouldRenderTopologyImage(caller.topology.D2Source) {
		t.Fatal("SSH session must fall back to lane-tree instead of Kitty image")
	}

	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil || m.review.live == nil {
		t.Fatal("Ctrl+O from /agents did not open topology review")
	}
	view := stripANSI(m.reviewView())
	assertContains(t, view, "Review · Topology", "[Working] auth", "[Done] tui", "coord -> auth (owns)")
	m, _ = drive(t, m, press('m', 0, "m"))
	assertContains(t, stripANSI(m.reviewView()), "coord -> auth: owns")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.review != nil {
		t.Fatal("Esc did not close topology review")
	}

	m.screen.env = tea.EnvMsg{"TERM=xterm-kitty"}
	m.screen.width = 79
	if m.shouldRenderTopologyImage(caller.topology.D2Source) {
		t.Fatal("narrow <80-col viewport must fall back to lane-tree")
	}
	m.screen.width = 100
	if !m.shouldRenderTopologyImage(caller.topology.D2Source) {
		t.Fatal("local >=80-col Kitty terminal should enable D2 image rendering")
	}
}

func TestBtwModalZeroTranscriptMutationAndActions(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{
		btw: rpc.BtwAskResult{Answer: "Acquire conn lock before state lock.", Model: "claude-haiku"},
	}
	m := humaneModel(t, caller, "")
	m.commit("msg:existing", []string{"  Prior committed transcript row", ""})
	m = settleFrames(m)
	m.input.history.add("earlier user prompt", "turn-0")
	entriesBefore := slices.Clone(m.out.entries)
	pendingBefore := slices.Clone(m.out.pending)
	historyBefore := slices.Clone(m.input.history.allEntries())

	m, cmd := submitSlash(t, m, "/btw what is the lock order?")
	m = runCommand(t, m, cmd, "/btw produced no command")
	if m.info == nil || m.info.kind != infoBtw {
		t.Fatalf("expected btw modal, got %#v", m.info)
	}
	assertContains(t, dockText(m), "Side question (/btw)", "Acquire conn lock before state lock.", "claude-haiku")
	assertBtwUnchanged(t, m, entriesBefore, pendingBefore, historyBefore)
	assertBtwActions(t, m, entriesBefore, pendingBefore)
}

func assertBtwUnchanged(t *testing.T, m model, entries []entry, pending []pendingRow, history []historyEntry) {
	t.Helper()
	if !slices.Equal(m.out.entries, entries) {
		t.Fatalf("/btw mutated committed transcript entries: got %+v, want %+v", m.out.entries, entries)
	}
	if !slices.Equal(m.out.pending, pending) {
		t.Fatalf("/btw mutated pending transcript print queue: got %v, want %v", m.out.pending, pending)
	}
	if !slices.Equal(m.input.history.allEntries(), history) {
		t.Fatalf("/btw mutated prompt history: got %+v, want %+v", m.input.history.allEntries(), history)
	}
}

func assertBtwActions(t *testing.T, m model, entries []entry, pending []pendingRow) {
	t.Helper()
	m, cmd := drive(t, m, press('c', 0, "c"))
	if got := clipboardText(t, cmd); got != "Acquire conn lock before state lock." {
		t.Fatalf("copied btw text = %q", got)
	}
	m, _ = drive(t, m, press('i', 0, "i"))
	if m.info != nil {
		t.Fatal("i insert quote did not close btw modal")
	}
	if got := m.input.composer.Value(); !strings.Contains(got, "> Acquire conn lock before state lock.") {
		t.Fatalf("composer after btw insert = %q", got)
	}
	if !slices.Equal(m.out.entries, entries) || !slices.Equal(m.out.pending, pending) {
		t.Fatal("closing/quoting /btw mutated transcript entries or pending rows")
	}
}

func TestBtwInlineRequiresThreadReady(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*model)
	}{
		{
			name:  "empty thread id",
			setup: func(m *model) { m.thread.id = "" },
		},
		{
			name: "remote thread not open",
			setup: func(m *model) {
				m.thread.id = "t1"
				m.conn.link.Endpoint = "remote"
				m.conn.threadOpen = false
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			caller := &humaneCaller{btw: rpc.BtwAskResult{Answer: "should not run"}}
			m := humaneModel(t, caller, "")
			tc.setup(&m)

			m, cmd := submitSlash(t, m, "/btw what is the lock order?")
			if cmd != nil {
				m = runCommand(t, m, cmd, "")
			}
			if m.info != nil {
				t.Fatalf("inline /btw opened modal when thread was not ready: %#v", m.info)
			}
			if !strings.Contains(m.notice, "thread is not ready") {
				t.Fatalf("notice = %q, want thread is not ready", m.notice)
			}
			if len(caller.calls) != 0 {
				t.Fatalf("calls = %q, want no RPC calls", callMethods(caller.calls))
			}
		})
	}
}

func TestBtwInteractiveSubmitChecksEndpointOpen(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{btw: rpc.BtwAskResult{Answer: "should not run"}}
	m := humaneModel(t, caller, "")
	m.conn.link.Endpoint = "remote"
	m.conn.threadOpen = false

	m, _ = submitSlash(t, m, "/btw")
	if m.info == nil || m.info.kind != infoBtw || !m.infoTyping() {
		t.Fatalf("bare /btw info = %#v, want active btw prompt", m.info)
	}
	m = typeText(t, m, "status?")
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd != nil {
		m = runCommand(t, m, cmd, "")
	}
	if m.info.err != "Thread is not ready" {
		t.Fatalf("info.err = %q, want Thread is not ready", m.info.err)
	}
	if len(caller.calls) != 0 {
		t.Fatalf("calls = %q, want no RPC calls", callMethods(caller.calls))
	}
}

func TestUndoFilesDryRunPreviewAndArmedConfirm(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	caller := &humaneCaller{
		undoDry: rpc.UndoFilesResult{
			TurnID: "turn-7",
			Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "deadbeef123456"}},
		},
		undoRun: rpc.UndoFilesResult{
			TurnID: "turn-7",
			Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "deadbeef123456"}},
		},
	}
	m := humaneModel(t, caller, "")
	m.conn.clock = func() time.Time { return now }
	m, cmd := submitSlash(t, m, "/undo-files")
	m = runCommand(t, m, cmd, "/undo-files dry-run produced no command")
	if m.confirm == nil || m.confirm.kind != confirmUndoFiles {
		t.Fatalf("expected undo-files confirm panel, got %#v", m.confirm)
	}
	assertContains(t, dockText(m), "Restore 1 file from last turn?", "main.go · deadbeef")

	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.confirm == nil || cmd != nil {
		t.Fatal("disarmed Enter bypassed 500ms arming window on /undo-files")
	}
	now = now.Add(decisionArmWindow)
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "armed Enter on /undo-files produced no command")
	if m.confirm != nil {
		t.Fatal("confirm panel stayed open after armed Enter")
	}
	if !strings.Contains(m.notice, "Restored 1 file from turn turn-7") {
		t.Fatalf("notice = %q, want Restored 1 file from turn turn-7", m.notice)
	}
}

func TestBugTwoTierPreviewAndOptInSubmit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	caller := &humaneCaller{
		bugPre: rpc.BugBundleResult{BundlePath: "/tmp/dal-bug-1.tar.gz", IssueURL: "https://github.com/example/repo/issues/new", RedactedCount: 4},
		bugSub: rpc.BugBundleResult{BundlePath: "/tmp/dal-bug-1.tar.gz", IssueURL: "https://github.com/example/repo/issues/99", RedactedCount: 4},
	}
	m := humaneModel(t, caller, "")
	m.conn.clock = func() time.Time { return now }
	m, cmd := submitSlash(t, m, "/bug dock drift")
	m = runCommand(t, m, cmd, "/bug preview produced no command")
	if m.info == nil || m.info.kind != infoBug || m.info.bugSubmitted {
		t.Fatalf("expected tier-1 bug preview panel, got %#v", m.info)
	}
	assertContains(t, dockText(m), "Tier 1 · Redacted local bundle ready", "/tmp/dal-bug-1.tar.gz", "4 secrets", "Tier 2 · GitHub issue (opt-in)")

	m, cmd = drive(t, m, press('c', 0, "c"))
	if got := clipboardText(t, cmd); got != "/tmp/dal-bug-1.tar.gz" {
		t.Fatalf("c copied %q, want bundle path", got)
	}
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd != nil {
		t.Fatal("disarmed Enter submitted GitHub issue before arming window")
	}
	now = now.Add(decisionArmWindow)
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "armed Enter on /bug produced no submit command")
	if !m.info.bugSubmitted {
		t.Fatal("bug panel did not transition to submitted state")
	}
	assertContains(t, dockText(m), "https://github.com/example/repo/issues/99")
}

func TestHandoffGoalPromptSwitchesThread(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{
		handoff: rpc.HandoffResult{NewThreadID: "t-next", Brief: "Continue parser tests"},
		resumed: rpc.ThreadResumeResponse{Thread: rpc.Thread{ID: "t-next", Name: "Parser handoff", Status: rpc.ThreadStatus{Type: "idle"}}},
	}
	m := humaneModel(t, caller, "")
	m, _ = submitSlash(t, m, "/handoff")
	if m.info == nil || m.info.kind != infoHandoff || !m.infoTyping() {
		t.Fatalf("expected interactive handoff goal prompt, got %#v", m.info)
	}
	m = typeText(t, m, "finish parser tests")
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd == nil {
		t.Fatal("handoff submit produced no command")
	}
	for _, msg := range flatten(cmd) {
		var next tea.Cmd
		m, next = drive(t, m, msg)
		if next != nil {
			m = runCommand(t, m, next, "")
		}
	}
	if !slices.Contains(callMethods(caller.calls), rpc.MethodHandoff) {
		t.Fatalf("calls = %q, want %s", callMethods(caller.calls), rpc.MethodHandoff)
	}
	if m.thread.id != "t-next" {
		t.Fatalf("thread id = %q, want t-next after handoff resume", m.thread.id)
	}
}

func runChainedCmd(t *testing.T, m model, cmd tea.Cmd, missing string) model {
	t.Helper()
	if cmd == nil {
		t.Fatal(missing)
	}
	for _, msg := range flatten(cmd) {
		var next tea.Cmd
		m, next = drive(t, m, msg)
		if next != nil {
			m = runCommand(t, m, next, "")
		}
	}
	return m
}

func lastMCPToggleParams(t *testing.T, calls []callRecord) mcpToggleParams {
	t.Helper()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].method == methodMCPToggle {
			return calls[i].params.(mcpToggleParams)
		}
	}
	t.Fatalf("expected %s call, got %q", methodMCPToggle, callMethods(calls))
	return mcpToggleParams{}
}

func TestMCPPanelInspectToggleAndReconnect(t *testing.T) {
	t.Parallel()
	connected := mcpHealthRow{Name: "docs", Source: "user", Enabled: true, Editable: true, Healthy: true, RuntimeStatus: "connected", AuthStatus: "ok", ToolCount: 1}
	disabled := mcpHealthRow{Name: "docs", Source: "user", Enabled: false, Editable: true, Healthy: false, RuntimeStatus: "disabled", AuthStatus: "unsupported"}
	caller := &humaneCaller{
		mcpHealth: mcpHealthResult{Version: "v1", Servers: []mcpHealthRow{connected}},
		mcpReconn: mcpReconnectResult{Version: "v2", Reconnected: []string{"docs"}, Servers: []mcpHealthRow{connected}},
	}
	m := humaneModel(t, caller, "")
	m, cmd := submitSlash(t, m, "/mcp")
	m = runCommand(t, m, cmd, "/mcp produced no command")
	if m.info == nil || m.info.kind != infoMCP {
		t.Fatalf("expected mcp panel, got %#v", m.info)
	}
	assertContains(t, dockText(m), "MCP servers", "docs · connected · 1 tool")

	caller.mcpHealth.Servers = []mcpHealthRow{disabled}
	m, cmd = drive(t, m, press(' ', 0, " "))
	m = runChainedCmd(t, m, cmd, "space toggle off produced no command")
	off := lastMCPToggleParams(t, caller.calls)
	if off.Name != "docs" || off.Enabled {
		t.Fatalf("toggle off params = %+v, want docs enabled=false", off)
	}
	assertContains(t, dockText(m), "Disabled docs", "docs · disabled")

	caller.mcpHealth.Servers = []mcpHealthRow{connected}
	m, cmd = drive(t, m, press(' ', 0, " "))
	m = runChainedCmd(t, m, cmd, "space toggle on produced no command")
	on := lastMCPToggleParams(t, caller.calls)
	if on.Name != "docs" || !on.Enabled {
		t.Fatalf("toggle on params = %+v, want docs enabled=true", on)
	}
	assertContains(t, dockText(m), "Enabled docs", "docs · connected")

	m, cmd = drive(t, m, press('r', 0, "r"))
	m = runCommand(t, m, cmd, "r reconnect produced no command")
	if !slices.Contains(callMethods(caller.calls), methodMCPReconnect) {
		t.Fatalf("calls = %q, want %s", callMethods(caller.calls), methodMCPReconnect)
	}
	if slices.Contains(callMethods(caller.calls), rpc.MethodMCPConfigWrite) {
		t.Fatalf("unexpected %s call in %q", rpc.MethodMCPConfigWrite, callMethods(caller.calls))
	}
	assertContains(t, dockText(m), "Reconnected 1 server")
}

func TestKeywordsInspectorAndDoubleBangContextExclusion(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{shellRes: rpc.CommandExecResponse{Stdout: "secret-local-out\n"}}
	m := humaneModel(t, caller, "")
	m.input.keywords = []keyword{{Word: "ultrathink"}, {Word: "verify"}}
	m = typeText(t, m, "please verify this")
	m.input.marks = []keywordSpan{{start: 7, end: 13}}
	m.input.marksFor = m.input.composer.Value()
	m.openInfo(&infoPanel{kind: infoKeywords, title: "Magic keywords", cursor: -1, body: m.renderKeywordsBody()})
	assertContains(t, dockText(m), "Magic keywords", "verify (active)", "ultrathink")
	m.closeInfo()

	m2 := humaneModel(t, caller, "")
	m2.input.keywords = []keyword{{Word: "verify"}}
	m2 = shellType(t, m2, "!!echo verify")
	if !m2.input.shellExcluded || m2.promptGlyph() != "!!" {
		t.Fatalf("expected !! excluded shell mode, got excluded=%v glyph=%q", m2.input.shellExcluded, m2.promptGlyph())
	}
	if cmd := m2.matchKeywords(); cmd != nil || len(m2.matchedKeywordWords()) != 0 {
		t.Fatal("!! shell escape must stay fenced out of magic keyword matching")
	}
	m2 = shellSubmit(t, m2)
	if len(m2.input.composer.chips) != 0 {
		t.Fatalf("!! shell escape attached a chip to composer: %#v", m2.input.composer.chips)
	}
	assertContains(t, lastEntry(t, m2), "!!", "echo verify")
}

func TestAdaptiveASTDiffHeaderPreservesVerbatimDiff(t *testing.T) {
	t.Parallel()
	const diff = "--- a/auth.go\n+++ b/auth.go\n@@ -1,3 +1,4 @@\n package auth\n-func Old() {}\n+func New(ctx Context) {}\n+func Helper() {}\n"
	summary := rpc.ASTDiffSummary{
		Path:         "auth.go",
		Language:     "go",
		ChangedLines: 3,
		CollapseBody: false,
		Symbols: []rpc.ASTSymbolDelta{
			{Kind: "func", Name: "New", Change: "signature", SignatureBefore: "Old()", SignatureAfter: "New(ctx Context)"},
			{Kind: "func", Name: "Helper", Change: "added"},
		},
		ImportsAdded: []string{"context"},
		CallsChanged: []string{"Verify"},
	}
	change := rpc.FileChange{Path: "auth.go", Kind: "update", Diff: diff, Additions: 2, Deletions: 1, ASTSummary: &summary}

	m := humaneModel(t, new(humaneCaller), "")
	item := rpc.Item{Type: "fileChange", ID: "fc1", Status: "completed", Changes: []rpc.FileChange{change}}
	rendered := stripANSI(strings.Join(m.renderFileChange(item, verbosityMedium), "\n"))
	assertContains(t, rendered, "AST · +1 symbol · ~1 signature · +1 import · 1 call", "+func New(ctx Context) {}", "-func Old() {}")

	approvalLines := stripANSI(strings.Join(m.approvalChangeLines(change), "\n"))
	assertContains(t, approvalLines, "AST · +1 symbol · ~1 signature · +1 import · 1 call", "+func New(ctx Context) {}")

	collapsedSummary := summary
	collapsedSummary.CollapseBody = true
	changeCollapsed := change
	changeCollapsed.ASTSummary = &collapsedSummary
	item2 := rpc.Item{Type: "fileChange", ID: "fc2", Status: "completed", Changes: []rpc.FileChange{changeCollapsed}}
	collapsed := stripANSI(strings.Join(m.renderFileChange(item2, verbosityMedium), "\n"))
	assertContains(t, collapsed, "AST · +1 symbol · ~1 signature", "changed lines collapsed · ctrl+o full diff")
	if strings.Contains(collapsed, "+func Helper() {}") {
		t.Fatalf("collapsed inline diff leaked unified hunk line:\n%s", collapsed)
	}
	expanded := stripANSI(strings.Join(m.renderFileChange(item2, verbosityHigh), "\n"))
	assertContains(t, expanded, "AST · +1 symbol · ~1 signature", "+func Helper() {}")
}

func TestASTSummaryWireDecodeOnItemAndPatchNotifications(t *testing.T) {
	t.Parallel()
	m := humaneModel(t, new(humaneCaller), "")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	const startedPayload = `{"threadId":"t1","turnId":"turn-1","item":{"type":"fileChange","id":"fc-wire","status":"inProgress","changes":[{"path":"auth.go","kind":{"type":"update"},"diff":"--- a/auth.go\n+++ b/auth.go\n@@ -1 +1 @@\n-func Old()\n+func Old(id string)\n","additions":1,"deletions":1,"astSummary":{"path":"auth.go","language":"go","changedLines":2,"collapseBody":false,"symbols":[{"kind":"func","name":"Old","change":"signature","signatureBefore":"Old()","signatureAfter":"Old(id string)","line":1}],"importsAdded":[],"importsRemoved":[],"callsChanged":[]}}]}}`
	m, _ = drive(t, m, newNotification("item/started", []byte(startedPayload)))
	live := m.liveEntry()
	if live == nil {
		t.Fatal("expected live entry after item/started")
	}
	assertContains(t, stripANSI(live.text), "AST · ~1 signature", "+func Old(id string)")

	const patchPayload = `{"threadId":"t1","turnId":"turn-1","itemId":"fc-wire","changes":[{"path":"auth.go","kind":{"type":"update"},"diff":"--- a/auth.go\n+++ b/auth.go\n@@ -1 +1 @@\n-func Old()\n+func Old(ctx int)\n","additions":1,"deletions":1,"astSummary":{"path":"auth.go","language":"go","changedLines":2,"collapseBody":false,"symbols":[{"kind":"func","name":"Old","change":"signature","signatureBefore":"Old()","signatureAfter":"Old(ctx int)","line":1}],"importsAdded":[],"importsRemoved":[],"callsChanged":[]}}]}`
	m, _ = drive(t, m, newNotification("item/fileChange/patchUpdated", []byte(patchPayload)))
	live = m.liveEntry()
	if live == nil {
		t.Fatal("expected live entry after item/fileChange/patchUpdated")
	}
	assertContains(t, stripANSI(live.text), "AST · ~1 signature", "+func Old(ctx int)")

	const completedPayload = `{"threadId":"t1","turnId":"turn-1","item":{"type":"fileChange","id":"fc-wire","status":"completed","changes":[{"path":"auth.go","kind":{"type":"update"},"diff":"--- a/auth.go\n+++ b/auth.go\n@@ -1 +1 @@\n-func Old()\n+func Old(ctx int)\n","additions":1,"deletions":1,"astSummary":{"path":"auth.go","language":"go","changedLines":2,"collapseBody":false,"symbols":[{"kind":"func","name":"Old","change":"signature","signatureBefore":"Old()","signatureAfter":"Old(ctx int)","line":1}],"importsAdded":[],"importsRemoved":[],"callsChanged":[]}}]}}`
	m, _ = drive(t, m, newNotification("item/completed", []byte(completedPayload)))
	assertContains(t, lastEntry(t, m), "AST · ~1 signature", "+func Old(ctx int)")
}

func TestExternalEditorAndPerWorkspaceDraftRestore(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	ws := t.TempDir()
	m := humaneModel(t, new(humaneCaller), ws)
	m.screen.env = tea.EnvMsg{"EDITOR=ed"}
	m = typeText(t, m, "draft before crash")
	path, ok := workspaceDraftPath(ws)
	if !ok {
		t.Fatal("workspaceDraftPath returned false for real directory")
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "draft before crash" {
		t.Fatalf("saved workspace draft = %q, %v; want draft before crash", raw, err)
	}

	tmp := filepath.Join(t.TempDir(), "edited.md")
	if err := os.WriteFile(tmp, []byte("edited in external editor\n"), 0o600); err != nil {
		t.Fatalf("write temp edited draft: %v", err)
	}
	m, _ = drive(t, m, externalEditorMsg{path: tmp})
	if got := m.input.composer.Value(); got != "edited in external editor" {
		t.Fatalf("composer after external editor = %q", got)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("external editor temp file was not cleaned up: %v", err)
	}

	restarted := newTestModel(new(humaneCaller), Options{Cwd: ws})
	restarted, _ = drive(t, restarted, resultMsg{op: "new", value: &rpc.ThreadStartResponse{
		Cwd:    ws,
		Thread: rpc.Thread{ID: "t2", Name: "restarted"},
	}})
	if got := restarted.input.composer.Value(); got != "edited in external editor" {
		t.Fatalf("restored workspace draft = %q, want edited in external editor", got)
	}

	restarted.acceptComposer()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("workspace draft file was not cleared on accept: %v", err)
	}
}

func TestShiftTabCyclesEffortAndApprovalMode(t *testing.T) {
	t.Parallel()
	caller := new(humaneCaller)
	m := humaneModel(t, caller, "")
	m.thread.modelName = "gpt-test"
	m.thread.effort = "low"
	m.thread.levels = map[string][]string{"gpt-test": {"low", "medium", "high"}}

	m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	runCommand(t, m, cmd, "shift+tab effort cycle sent no command")
	if m.thread.effort != "medium" {
		t.Fatalf("effort after shift+tab = %q, want medium", m.thread.effort)
	}

	m.thread.levels = nil
	m.thread.approvalMode = "ask"
	m, cmd = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	runCommand(t, m, cmd, "shift+tab mode cycle sent no command")
	if m.thread.approvalMode != "auto" {
		t.Fatalf("approvalMode after shift+tab = %q, want auto", m.thread.approvalMode)
	}
	m, _ = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	if m.thread.approvalMode != "yolo" || m.thread.sandbox != "workspace-write" {
		t.Fatalf("approvalMode/sandbox = %q/%q, want yolo/workspace-write", m.thread.approvalMode, m.thread.sandbox)
	}
}

func TestAtFolderLineRangeAndSymbolCompletion(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "pkg", "sub"), 0o700); err != nil {
		t.Fatalf("mkdir pkg/sub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "pkg", "model.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatalf("write model.go: %v", err)
	}
	caller := &humaneCaller{
		files: []fileHit{{Path: "pkg/model.go"}},
		symbols: rpc.SymbolSearchResult{
			Symbols: []rpc.SymbolMatch{{Name: "HandleAuth", Kind: "func", Path: "pkg/model.go", Line: 10, EndLine: 25}},
		},
	}

	m := humaneModel(t, caller, ws)
	m, cmd := typeCommand(t, m, "@pkg/")
	m = runFileSearch(t, m, cmd)
	assertContains(t, dockText(m), "pkg/sub/", "folder")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if got := m.input.composer.Value(); !strings.HasPrefix(got, "@pkg/") {
		t.Fatalf("folder completion gave %q", got)
	}

	m2 := humaneModel(t, caller, ws)
	m2, cmd = typeCommand(t, m2, "@modl:L10-L20")
	m2 = runFileSearch(t, m2, cmd)
	assertContains(t, dockText(m2), "pkg/model.go:L10-L20")
	m2, _ = drive(t, m2, tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m2.input.composer.Value(); got != "@pkg/model.go:L10-L20 " {
		t.Fatalf("line-range completion gave %q, want @pkg/model.go:L10-L20 ", got)
	}

	m3 := humaneModel(t, caller, ws)
	caller.files = nil
	m3, cmd = typeCommand(t, m3, "@HandleAuth")
	m3 = runFileSearch(t, m3, cmd)
	assertContains(t, dockText(m3), "HandleAuth", "func · pkg/model.go:L10-25")
	m3, _ = drive(t, m3, tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m3.input.composer.Value(); got != "@HandleAuth " {
		t.Fatalf("symbol completion gave %q, want @HandleAuth ", got)
	}
}
