package tui

import (
	"context"
	"encoding/json/jsontext"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type runAgentsCaller struct {
	fakeCaller
	recipeRun  rpc.RecipeRunResult
	topology   rpc.TopologyReadResult
	threadRead map[string]rpc.Thread
	resumed    map[string]rpc.Thread
}

func (c *runAgentsCaller) Call(ctx context.Context, method string, params, result any) error {
	c.calls = append(c.calls, callRecord{method: method, params: params})
	switch method {
	case rpc.MethodRecipeRun:
		*result.(*rpc.RecipeRunResult) = c.recipeRun
		return nil
	case rpc.MethodTopologyRead:
		*result.(*rpc.TopologyReadResult) = c.topology
		return nil
	case "thread/read":
		id := params.(rpc.ThreadReadParams).ThreadID
		if thread, ok := c.threadRead[id]; ok {
			*result.(*rpc.ThreadReadResponse) = rpc.ThreadReadResponse{Thread: thread}
			return nil
		}
	case "thread/resume":
		id := params.(rpc.ThreadResumeParams).ThreadID
		if thread, ok := c.resumed[id]; ok {
			*result.(*rpc.ThreadResumeResponse) = rpc.ThreadResumeResponse{Thread: thread}
			return nil
		}
	}
	return c.fakeCaller.Call(ctx, method, params, result)
}

func newRunAgentsModel(t *testing.T, caller caller, width, height int) model {
	t.Helper()
	m := newTestModel(caller, Options{Cwd: "/work/repo"})
	m.thread.id = "t1"
	m.thread.cwd = "/work/repo"
	m.thread.title = "Main thread"
	m.thread.modelName = "gpt-test"
	m.thread.approvalMode = "auto"
	m.thread.sandbox = "workspace-write"
	m.conn.product = "dalgona"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func TestRunSlashParsesTargetsAndSendsRecipeRun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		input      string
		wantTarget string
		wantPrompt string
	}{
		{input: "/run boost", wantTarget: "boost", wantPrompt: ""},
		{input: "/run boost fix auth tests", wantTarget: "boost", wantPrompt: "fix auth tests"},
		{input: "/run teamwork review PR 42", wantTarget: "teamwork", wantPrompt: "review PR 42"},
		{input: "/run swarm audit pkg/", wantTarget: "swarm", wantPrompt: "audit pkg/"},
		{input: "/run scripts/ci.star check lint", wantTarget: "scripts/ci.star", wantPrompt: "check lint"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			caller := &runAgentsCaller{
				recipeRun: rpc.RecipeRunResult{
					RunID:    "run-7",
					ThreadID: "t1",
					Target:   tc.wantTarget,
					Status:   rpc.RecipeRunStatusStarted,
				},
			}
			m := newRunAgentsModel(t, caller, 100, 30)
			m, cmd := submitSlash(t, m, tc.input)
			m = runCommand(t, m, cmd, tc.input+" produced no RPC command")
			if len(caller.calls) != 1 || caller.calls[0].method != rpc.MethodRecipeRun {
				t.Fatalf("calls = %#v, want single %s", caller.calls, rpc.MethodRecipeRun)
			}
			params, ok := caller.calls[0].params.(rpc.RecipeRunParams)
			if !ok {
				t.Fatalf("params type = %T, want rpc.RecipeRunParams", caller.calls[0].params)
			}
			if params.ThreadID != "t1" || params.Target != tc.wantTarget || params.Prompt != tc.wantPrompt || params.Cwd != "/work/repo" {
				t.Fatalf("params = %+v, want thread=t1 target=%q prompt=%q cwd=/work/repo", params, tc.wantTarget, tc.wantPrompt)
			}
			assertContains(t, m.notice, tc.wantTarget, rpc.RecipeRunStatusStarted, "run-7")
		})
	}
}

func TestRunSlashRejectsMissingOrInvalidTarget(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"/run", "/run   ", "/run unknown", "/run .star"} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			caller := new(runAgentsCaller)
			m := newRunAgentsModel(t, caller, 100, 30)
			m, cmd := submitSlash(t, m, input)
			if cmd != nil {
				m = runCommand(t, m, cmd, "")
			}
			if len(caller.calls) != 0 {
				t.Fatalf("%q sent unexpected RPC calls: %#v", input, caller.calls)
			}
			assertContains(t, m.notice, "usage: /run <boost|teamwork|swarm|path.star> [prompt]")
		})
	}
}

func TestRunSlashRefusesWhenThreadBusy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		state string
		word  string
	}{
		{state: stateRunning, word: "working"},
		{state: stateAwaitingApproval, word: "waiting for approval"},
		{state: stateAwaitingInput, word: "waiting for an answer"},
	}
	for _, tc := range tests {
		t.Run(tc.state, func(t *testing.T) {
			t.Parallel()
			caller := new(runAgentsCaller)
			m := newRunAgentsModel(t, caller, 100, 30)
			m.thread.state = tc.state
			m, cmd := submitSlash(t, m, "/run boost fix tests")
			if cmd != nil {
				m = runCommand(t, m, cmd, "")
			}
			if len(caller.calls) != 0 {
				t.Fatalf("/run while %s sent unexpected RPC calls: %#v", tc.state, caller.calls)
			}
			assertContains(t, m.notice, "/run is unavailable while a turn is "+tc.word+"; wait for it to finish or interrupt it first")
		})
	}
}

func TestDockFixedSlotZeroHeightShiftAcrossAgents(t *testing.T) {
	t.Parallel()
	m := newRunAgentsModel(t, new(runAgentsCaller), 120, 30)
	m.screen.theme = newTheme(themeNight, true)
	idleHeight := len(m.dockLines())
	if idleHeight != 4 || m.live.subagents.timerActive {
		t.Fatalf("idle dock height = %d timer=%v, want 4 and false", idleHeight, m.live.subagents.timerActive)
	}
	m = assertSingleAndDuplicateAgentDock(t, m, idleHeight)
	m = assertFiveAndFailedAgentDock(t, m, idleHeight)
	assertDoneAgentDockQuiescent(t, m, idleHeight)
}

func assertSingleAndDuplicateAgentDock(t *testing.T, m model, idleHeight int) model {
	t.Helper()
	oneAgent := `{"threadId":"t1","recipe":"boost","activeCount":1,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[{"id":"t1","label":"root","role":"root","state":"running"},{"id":"w1","label":"worker-1","role":"worker","state":"running"}],"edges":[]}`
	m, _ = drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(oneAgent)))
	if len(m.dockLines()) != idleHeight {
		t.Fatalf("1-agent dock height = %d, want %d (0 shift)", len(m.dockLines()), idleHeight)
	}
	assertContains(t, stripANSI(m.bandRow()), "Agents   1 Working   0 Waiting   0 Failed")

	m, dupCmd := drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(oneAgent)))
	if dupCmd != nil || m.live.subagents.timerActive {
		t.Fatalf("unchanged topology update triggered redraw/timer: cmd=%v timer=%v", dupCmd != nil, m.live.subagents.timerActive)
	}
	return m
}

func assertFiveAndFailedAgentDock(t *testing.T, m model, idleHeight int) model {
	t.Helper()
	fiveAgents := `{"threadId":"t1","recipe":"swarm","activeCount":5,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[` +
		`{"id":"w1","label":"w1","role":"worker","state":"waiting"},` +
		`{"id":"w2","label":"w2","role":"worker","state":"waiting"},` +
		`{"id":"w3","label":"w3","role":"worker","state":"running"},` +
		`{"id":"w4","label":"w4","role":"worker","state":"running"},` +
		`{"id":"w5","label":"w5","role":"worker","state":"running"}],"edges":[]}`
	m, _ = drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(fiveAgents)))
	if len(m.dockLines()) != idleHeight {
		t.Fatalf("5-agent dock height = %d, want %d (0 shift)", len(m.dockLines()), idleHeight)
	}
	assertContains(t, stripANSI(m.bandRow()), "Agents   3 Working   2 Waiting   0 Failed")
	assertNoBackgroundSGR(t, "dock band", m.bandRow())

	withFailure := `{"threadId":"t1","recipe":"swarm","activeCount":3,"doneCount":0,"failedCount":1,"d2Source":"","nodes":[` +
		`{"id":"w1","label":"w1","role":"worker","state":"waiting"},` +
		`{"id":"w2","label":"w2","role":"worker","state":"running"},` +
		`{"id":"w3","label":"w3","role":"worker","state":"running"},` +
		`{"id":"w4","label":"w4","role":"worker","state":"failed"}],"edges":[]}`
	m, _ = drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(withFailure)))
	if len(m.dockLines()) != idleHeight {
		t.Fatalf("failed-agent dock height = %d, want %d (0 shift)", len(m.dockLines()), idleHeight)
	}
	band := m.bandRow()
	assertContains(t, stripANSI(band), "Agents   2 Working   1 Waiting   1 Failed")
	if !strings.Contains(band, m.screen.theme.paintBold(roleFailedText, "1 Failed")) {
		t.Fatalf("failed count not painted bold failed-text: %q", band)
	}
	assertNoBackgroundSGR(t, "failed dock band", band)
	return m
}

func assertDoneAgentDockQuiescent(t *testing.T, m model, idleHeight int) {
	t.Helper()
	allDone := `{"threadId":"t1","recipe":"swarm","activeCount":0,"doneCount":4,"failedCount":0,"d2Source":"","nodes":[{"id":"w1","label":"w1","role":"worker","state":"done"}],"edges":[]}`
	m, doneCmd := drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(allDone)))
	if len(m.dockLines()) != idleHeight || doneCmd != nil || m.live.subagents.timerActive || m.agentsCapsuleText() != "" {
		t.Fatalf("post-done dock not quiescent: height=%d cmd=%v timer=%v capsule=%q", len(m.dockLines()), doneCmd != nil, m.live.subagents.timerActive, m.agentsCapsuleText())
	}
}

func TestDockChildThreadBackHeaderAndAltBNavigation(t *testing.T) {
	t.Parallel()
	caller := &runAgentsCaller{
		threadRead: map[string]rpc.Thread{
			"parent-cold": {ID: "parent-cold", Name: "Release audit"},
		},
		resumed: map[string]rpc.Thread{
			"parent-cold": {ID: "parent-cold", Name: "Release audit", Status: rpc.ThreadStatus{Type: "idle"}},
		},
	}
	m := newRunAgentsModel(t, caller, 100, 24)
	rootHeight := len(m.dockLines())
	m.rememberThreadTitle("parent-warm", "Auth refactor")

	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{
		Thread: rpc.Thread{ID: "child-1", Name: "Worker 1", ParentThreadID: "parent-warm", Status: rpc.ThreadStatus{Type: "idle"}},
	}})
	warmLines := m.dockLines()
	if len(warmLines) != rootHeight {
		t.Fatalf("child dock height = %d, want %d", len(warmLines), rootHeight)
	}
	assertContains(t, stripANSI(warmLines[0]), "Back to Auth refactor", "Alt+B")
	assertNoBackgroundSGR(t, "child back header", warmLines[0])

	m, cmd := drive(t, m, resultMsg{op: "resumed", value: &resumedThread{
		Thread: rpc.Thread{ID: "child-2", Name: "Worker 2", ParentThreadID: "parent-cold", Status: rpc.ThreadStatus{Type: "idle"}},
	}})
	assertContains(t, stripANSI(m.dockLines()[0]), "Back to parent-cold")
	m = runCommand(t, m, cmd, "cold child resume did not fetch parent metadata")
	assertContains(t, stripANSI(m.dockLines()[0]), "Back to Release audit")

	m.thread.state = stateRunning
	callsBefore := len(caller.calls)
	m, _ = drive(t, m, press('b', tea.ModAlt, ""))
	if len(caller.calls) != callsBefore {
		t.Fatalf("Alt+B navigated while child thread was busy: %#v", caller.calls[callsBefore:])
	}
	assertContains(t, m.notice, "/resume is unavailable while a turn is working")

	m.thread.state = stateIdle
	m, backCmd := drive(t, m, press('b', tea.ModAlt, ""))
	m = runCommand(t, m, backCmd, "Alt+B did not resume parent thread")
	if m.thread.id != "parent-cold" || m.thread.parentID != "" {
		t.Fatalf("after Alt+B: thread=%q parent=%q, want parent-cold with empty parent", m.thread.id, m.thread.parentID)
	}
	if strings.Contains(stripANSI(m.dockLines()[0]), "Back to") {
		t.Fatalf("root thread still shows back bar: %q", stripANSI(m.dockLines()[0]))
	}
}

func TestTopologyUpdatedStrictFlatDecodingDropsLegacyNested(t *testing.T) {
	t.Parallel()
	m := newRunAgentsModel(t, new(runAgentsCaller), 100, 30)

	legacy := `{"threadId":"t1","topology":{"recipe":"legacy","activeCount":2,"doneCount":0,"failedCount":0,"d2Source":"a -> b","nodes":[{"id":"legacy-1","label":"legacy","role":"worker","state":"running"}],"edges":[]}}`
	m, _ = drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(legacy)))
	if m.live.topology == nil {
		t.Fatal("expected topology state after notification")
	}
	if len(m.live.topology.Nodes) != 0 || m.live.topology.Recipe != "" || m.agentsCapsuleText() != "" {
		t.Fatalf("legacy nested topology field was decoded: topo=%+v capsule=%q", m.live.topology, m.agentsCapsuleText())
	}

	flat := `{"threadId":"t1","recipe":"teamwork","activeCount":2,"doneCount":1,"failedCount":0,"d2Source":"\"plan\" -> \"auth\"","nodes":[{"id":"plan","label":"plan","role":"planner","state":"done","durationMs":450},{"id":"auth","label":"auth","role":"worker","state":"running","needs":["plan"]},{"id":"lint","label":"lint","role":"worker","state":"waiting","needs":["plan"]}],"edges":[{"from":"plan","to":"auth","kind":"needs"}]}`
	m, _ = drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(flat)))
	if m.live.topology.Recipe != "teamwork" || len(m.live.topology.Nodes) != 3 {
		t.Fatalf("flat topology not applied: %+v", m.live.topology)
	}
	assertContains(t, m.agentsCapsuleText(), "Agents · 1 waiting · 1 working")

	before := bandRowOf(m)
	foreign := `{"threadId":"other-thread","recipe":"foreign","activeCount":1,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[{"id":"x","label":"x","state":"running"}],"edges":[]}`
	m, _ = drive(t, m, newNotification(rpc.MethodTopologyUpdated, jsontext.Value(foreign)))
	if got := bandRowOf(m); got != before {
		t.Fatalf("foreign topology changed worker counts: %q -> %q", before, got)
	}
	if m.live.topology.Recipe != "teamwork" {
		t.Fatalf("foreign thread topology overwrote active thread: %+v", m.live.topology)
	}
}

func TestAgentsWaveGroupedFourLineCardsAndGraphTabFallback(t *testing.T) {
	t.Parallel()
	topo := sampleWaveTopology()
	m := newRunAgentsModel(t, &runAgentsCaller{topology: topo}, 100, 36)
	m.screen.theme = newTheme(themeNight, true)
	m.screen.env = tea.EnvMsg{"TERM=xterm-kitty"}
	m.screen.imgProto = "kitty"

	m, cmd := submitSlash(t, m, "/agents")
	m = runCommand(t, m, cmd, "/agents produced no command")
	assertAgentsCardsTab(t, m, topo)
	assertAgentsGraphTabAndFallbacks(t, m, topo)
}

func sampleWaveTopology() rpc.TopologyReadResult {
	return rpc.TopologyReadResult{
		Recipe:      "teamwork",
		ActiveCount: 2,
		DoneCount:   1,
		FailedCount: 1,
		D2Source:    "\"plan\" -> \"auth\": needs\n\"auth\" -> \"verify\": needs",
		Nodes: []rpc.TopologyNode{
			{ID: "t1", Label: "root", Role: "root", State: "running"},
			{ID: "plan", Label: "plan", Role: "planner", Model: "sonnet", State: "done", DurationMs: 450, Summary: "Scoped 2 modules"},
			{ID: "auth", Label: "auth", Role: "worker", Model: "opus", State: "running", Needs: []string{"plan"}, Writes: []string{"auth/*.go"}, DurationMs: 12000, Summary: "Patching OAuth"},
			{ID: "tui", Label: "tui", Role: "worker", Model: "haiku", State: "waiting", Needs: []string{"plan"}, DurationMs: 125000, Summary: "Awaiting approval"},
			{ID: "verify", Label: "verify", Role: "reviewer", State: "failed", Needs: []string{"auth", "tui"}, DurationMs: 3900000, Summary: "TestAuth failed"},
		},
		Edges: []rpc.TopologyEdge{
			{From: "plan", To: "auth", Kind: "needs"},
			{From: "plan", To: "tui", Kind: "needs"},
			{From: "auth", To: "verify", Kind: "needs"},
			{From: "tui", To: "verify", Kind: "needs"},
		},
	}
}

func assertAgentsCardsTab(t *testing.T, m model, topo rpc.TopologyReadResult) {
	t.Helper()
	if m.info == nil || m.info.kind != infoAgents || m.live.agentsTab != agentsTabCards {
		t.Fatalf("expected /agents on default Cards tab, got info=%#v tab=%v", m.info, m.live.agentsTab)
	}
	if m.live.subagents.timerActive {
		t.Fatal("/agents default Cards tab armed a redraw timer; want 0 FPS")
	}
	rawBody := strings.Join(m.info.body, "\n")
	plainBody := stripANSI(rawBody)
	assertContains(t, plainBody, "[Cards] Graph", "teamwork", "Wave 1", "Wave 2", "Wave 3", "450 ms", "12s", "2m 05s", "1h 05m", "model opus · needs plan", "writes auth/*.go", "Patching OAuth", "TestAuth failed")
	if strings.Contains(plainBody, "root (root)") {
		t.Fatalf("root node leaked into worker cards:\n%s", plainBody)
	}
	if !strings.Contains(rawBody, m.screen.theme.paintBold(roleFailedText, m.screen.pad("Failed", 8))) {
		t.Fatalf("Failed state not painted bold failed-text:\n%s", rawBody)
	}
	assertNoBackgroundSGR(t, "agents cards", rawBody)
	if card := m.renderAgentCard(topo.Nodes[2]); len(card) != 4 {
		t.Fatalf("card has %d lines, want 4: %q", len(card), card)
	}
}

func assertAgentsGraphTabAndFallbacks(t *testing.T, m model, topo rpc.TopologyReadResult) {
	t.Helper()
	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	if m.live.agentsTab != agentsTabGraph {
		t.Fatalf("Tab did not switch to Graph tab: %v", m.live.agentsTab)
	}
	graphWide := stripANSI(strings.Join(m.info.body, "\n"))
	assertContains(t, graphWide, "Cards [Graph]", "local >=80 cols", "Wave 1", "Wave 2", "Wave 3", "plan -> auth (needs)")

	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 79, Height: 30})
	graphNarrow := stripANSI(strings.Join(m.info.body, "\n"))
	assertContains(t, graphNarrow, "Fallback (<80 cols)", "Unicode wave lanes", "Wave 1", "[Done] plan")
	if m.shouldRenderTopologyImage(topo.D2Source) {
		t.Fatal("<80 cols must not render Kitty D2 image")
	}

	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 110, Height: 30})
	m.screen.env = tea.EnvMsg{"TMUX=/tmp/tmux-1000/default,123,0"}
	m.refreshAgentsPanel()
	graphTmux := stripANSI(strings.Join(m.info.body, "\n"))
	assertContains(t, graphTmux, "Fallback (SSH/tmux)", "Unicode wave lanes")
	if m.shouldRenderTopologyImage(topo.D2Source) {
		t.Fatal("tmux session must fall back to Unicode wave lanes")
	}

	m, _ = drive(t, m, press('c', 0, "c"))
	if m.live.agentsTab != agentsTabCards {
		t.Fatalf("c key did not return to Cards tab: %v", m.live.agentsTab)
	}
}

func TestFormatAgentsCapsuleFixedSlots(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		waiting int
		working int
		failed  int
		want    string
	}{
		{name: "all zero", waiting: 0, working: 0, failed: 0, want: ""},
		{name: "working only", waiting: 0, working: 1, failed: 0, want: "Agents · 0 waiting · 1 working"},
		{name: "waiting only", waiting: 2, working: 0, failed: 0, want: "Agents · 2 waiting · 0 working"},
		{name: "failed only", waiting: 0, working: 0, failed: 1, want: "Agents · 0 waiting · 0 working · 1 failed"},
		{name: "all non-zero", waiting: 1, working: 2, failed: 3, want: "Agents · 1 waiting · 2 working · 3 failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatAgentsCapsule(tc.waiting, tc.working, tc.failed); got != tc.want {
				t.Fatalf("formatAgentsCapsule(%d, %d, %d) = %q, want %q", tc.waiting, tc.working, tc.failed, got, tc.want)
			}
		})
	}
}
