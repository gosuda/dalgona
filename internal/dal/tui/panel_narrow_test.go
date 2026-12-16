package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const maskedQuestionJSON = `{"threadId":"t1","turnId":"turn-1","itemId":"q","isBlocking":true,"questions":[{"id":"q1","header":"Secret","question":"Which token?","isOther":true,"isSecret":true,"multiSelect":false,"options":[]}]}`

type panelOpener struct {
	name   string
	inline bool
	open   func(t *testing.T, m model) model
}

func openSlash(name string) func(*testing.T, model) model {
	return func(_ *testing.T, m model) model {
		m.executeSlash(name, "")
		return m
	}
}

func openResult(name, op string, value any) panelOpener {
	return panelOpener{name: name, open: func(t *testing.T, m model) model {
		m, _ = drive(t, m, resultMsg{op: op, value: value})
		return m
	}}
}

func openRequest(name string, request func() serverRequestMsg) panelOpener {
	return panelOpener{name: name, open: func(t *testing.T, m model) model {
		m, _ = drive(t, m, request())
		return m
	}}
}

func openTyped(name, text string, popup bool) panelOpener {
	return panelOpener{name: name, inline: !popup, open: func(t *testing.T, m model) model {
		return typeText(t, m, text)
	}}
}

func narrowThreads() *rpc.ThreadListResponse {
	return &rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "t1", Name: "demo", Preview: "a preview with a tab\tinside"}, {ID: "t2"}}}
}

func narrowTree() *rpc.ThreadTreeResponse {
	return &rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{{TurnID: "turn-8", Preview: "old", Active: true}, {TurnID: "turn-9", Preview: "work", Active: true}}}
}

func narrowPanelOpeners() []panelOpener {
	argument := make(chan requestAnswer, 4)
	return []panelOpener{
		{name: "composer", inline: true, open: func(_ *testing.T, m model) model { return m }},
		openTyped("draft", "hello world", false),
		openTyped("shell draft", "!ls -la", false),
		openTyped("slash popup", "/", true),
		openTyped("file popup", "@", true),
		{name: "history", open: func(t *testing.T, m model) model {
			m, _ = drive(t, m, press('r', tea.ModCtrl, ""))
			return m
		}},
		{name: "help", open: openSlash("help")},
		{name: "settings", open: openSlash("settings")},
		{name: "login loading", open: openSlash("login")},
		{name: "login providers", open: func(t *testing.T, m model) model {
			m.executeSlash("login", "")
			m, _ = drive(t, m, resultMsg{op: "providers", value: providerList()})
			return m
		}},
		{name: "login api key", open: func(t *testing.T, m model) model {
			m.executeSlash("login", "openai")
			m, _ = drive(t, m, resultMsg{op: "providers", value: providerList()})
			m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
			return typeText(t, m, "sk-live-test")
		}},
		{name: "confirm new", open: openSlash("new")},
		{name: "confirm compact", open: openSlash("compact")},
		{name: "list review", open: openSlash("review")},
		openResult("list models", "models", &rpc.ModelListResponse{Data: []rpc.Model{{ID: "model-1"}, {ID: "한글-model"}}}),
		openResult("list resume", "threads", narrowThreads()),
		openResult("list tree", "tree", narrowTree()),
		openResult("list revert", "revertTree", narrowTree()),
		openResult("list fork", "forkTree", narrowTree()),
		openResult("list advisor", "advisorPanel", &[]rpc.AdvisorState{{Name: "advisor", Status: "disabled", Model: "gpt-test"}}),
		openResult("list presets", "presets", &rpc.PresetListResult{Active: "Balanced", Presets: []rpc.PresetItem{{Name: "Balanced", Default: "sonnet", Active: true}}}),
		{name: "info usage", open: func(t *testing.T, m model) model {
			m.executeSlash("usage", "")
			m, _ = drive(t, m, resultMsg{op: "usageRead", seq: m.info.seq, value: &rpc.UsageReadResult{TotalCostUSD: "1.20", ThreadCostUSD: "0.20", Quotas: []rpc.ProviderQuotaSnapshot{{Provider: "anthropic", Status: "ok", UsedPct: 40}, {Provider: "openai", Status: "unavailable"}}}})
			return m
		}},
		{name: "info flow", open: func(t *testing.T, m model) model {
			m.executeSlash("flow", "")
			m, _ = drive(t, m, resultMsg{op: "flowQuery", seq: m.info.seq, value: &rpc.FlowQueryResult{Symbols: []string{"Foo"}, Untouched: []rpc.FlowCaller{{Path: "a.go", Line: 1, Symbol: "Bar"}}}})
			return m
		}},
		{name: "info agents", open: func(t *testing.T, m model) model {
			m.executeSlash("agents", "")
			m, _ = drive(t, m, resultMsg{op: "agentsRead", seq: m.info.seq, value: &rpc.TopologyReadResult{Recipe: "r", ActiveCount: 1, Nodes: []rpc.TopologyNode{{ID: "w1", Label: "worker", State: "running"}}}})
			return m
		}},
		{name: "info btw", open: openSlash("btw")},
		{name: "info bug", open: func(t *testing.T, m model) model {
			m.executeSlash("bug", "")
			m, _ = drive(t, m, resultMsg{op: "bugPreview", seq: m.info.seq, value: &rpc.BugBundleResult{BundlePath: "/tmp/b.tgz", RedactedCount: 2}})
			return m
		}},
		{name: "info handoff", open: openSlash("handoff")},
		{name: "info mcp", open: func(t *testing.T, m model) model {
			m.executeSlash("mcp", "")
			m, _ = drive(t, m, resultMsg{op: "mcpRead", seq: m.info.seq, value: &mcpHealthResult{Version: "v1", Servers: []mcpHealthRow{{Name: "docs", Enabled: true, Editable: true, Healthy: true, RuntimeStatus: "connected", ToolCount: 1}}}})
			return m
		}},
		{name: "info keywords", open: openSlash("keywords")},
		openRequest("approval command", func() serverRequestMsg { return commandApprovalRequest(argument) }),
		openRequest("approval file", func() serverRequestMsg { return fileApprovalRequest(argument) }),
		openRequest("approval long command", func() serverRequestMsg {
			command := strings.Repeat("go test ./internal/tui/... -run TestFrame -count=1\\n", 40)
			return serverRequestMsg{method: "item/commandExecution/requestApproval", requestID: "r2", answer: argument, params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd2","startedAtMs":1,"command":"` + command + `","cwd":"/work","reason":"한글 reason\twith a tab"}`)}
		}),
		openRequest("question", func() serverRequestMsg { return questionRequest(argument, questionParamsJSON) }),
		openRequest("secret question", func() serverRequestMsg { return questionRequest(argument, maskedQuestionJSON) }),
	}
}

func narrowPanelModel(t *testing.T, width, height int) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	m.thread.id = "t1"
	return m
}

func requireDockWithin(t *testing.T, m model, opener panelOpener, width, height int) {
	t.Helper()
	if !opener.inline && !m.panelOpen() && !m.popupShown() {
		t.Fatalf("%s left no panel open", opener.name)
	}
	lines := strings.Split(m.View().Content, "\n")
	assertFrame(t, lines, max(width, 2), height)
}

func TestPanelRowsFitNarrowWindows(t *testing.T) {
	t.Parallel()
	for _, opener := range narrowPanelOpeners() {
		t.Run(opener.name, func(t *testing.T) {
			t.Parallel()
			for _, height := range []int{24, 8, 7, 6, 5, 4} {
				for width := 1; width <= 5; width++ {
					t.Run(fmt.Sprintf("%dx%d resized after opening", width, height), func(t *testing.T) {
						m := opener.open(t, narrowPanelModel(t, 80, 24))
						m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: height})
						requireDockWithin(t, m, opener, width, height)
					})
					t.Run(fmt.Sprintf("%dx%d opened after resizing", width, height), func(t *testing.T) {
						m := opener.open(t, narrowPanelModel(t, width, height))
						requireDockWithin(t, m, opener, width, height)
					})
				}
			}
		})
	}
}

func narrowOpenerNamed(name string) panelOpener {
	for _, candidate := range narrowPanelOpeners() {
		if candidate.name == name {
			return candidate
		}
	}
	return panelOpener{}
}

func panelHeadRow(m model) string {
	for _, line := range m.dockLines() {
		if head := stripANSI(line); strings.HasPrefix(head, "╭─ ") {
			return head
		}
	}
	return ""
}

func TestPanelHeadFillsTheRowWhenTheTitleIsCut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, title string }{
		{"approval long command", "╭─ Approval · Run command"},
		{"approval file", "╭─ Approval · Apply file changes"},
	} {
		opener := narrowOpenerNamed(tc.name)
		for _, width := range []int{8, 12, 20, 30, 40} {
			t.Run(fmt.Sprintf("%s/%dcols", tc.name, width), func(t *testing.T) {
				t.Parallel()
				m := opener.open(t, narrowPanelModel(t, width, 12))
				checkPanelHeadFit(t, m, tc.title, width)
			})
		}
	}
}

func checkPanelHeadFit(t *testing.T, m model, title string, width int) {
	t.Helper()
	head := panelHeadRow(m)
	room := terminalWidth(width)
	if cellCount(m, title) <= room {
		if head != title {
			t.Fatalf("panel head at %d columns = %q, want full title %q", width, head, title)
		}
		return
	}
	if got := cellCount(m, head); got != room || !strings.HasSuffix(head, "...") {
		t.Fatalf("cut panel head %q holds %d cells at %d columns, want %d with ellipsis", head, got, width, room)
	}
}

func widestPanelBodyRow(m model) int {
	maxBody := 0
	for _, line := range m.dockLines() {
		plain := stripANSI(line)
		if strings.HasPrefix(plain, "┃ ") || strings.HasPrefix(plain, "│ ") {
			maxBody = max(maxBody, cellCount(m, plain))
		}
	}
	return maxBody
}

func TestResponsivePanelWidthCapAcrossViewports(t *testing.T) {
	t.Parallel()
	longID := "provider/" + strings.Repeat("model-name-", 8)
	cases := []struct {
		width, height int
		wantCap       int
	}{
		{120, 36, 78},
		{80, 24, 78},
		{60, 24, 59},
		{40, 24, 39},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%dx%d", tc.width, tc.height), func(t *testing.T) {
			t.Parallel()
			m := narrowPanelModel(t, tc.width, tc.height)
			m, _ = drive(t, m, resultMsg{op: "models", value: &rpc.ModelListResponse{Data: []rpc.Model{{ID: longID, DisplayName: "Long Model"}}}})
			assertFrame(t, m.dockLines(), tc.width, tc.height)
			if got := cellCount(m, panelHeadRow(m)); got != tc.wantCap {
				t.Fatalf("%dx%d: panel head is %d cells, want %d", tc.width, tc.height, got, tc.wantCap)
			}
			if got := widestPanelBodyRow(m); got != tc.wantCap {
				t.Fatalf("%dx%d: widest panel body row is %d cells, want %d", tc.width, tc.height, got, tc.wantCap)
			}
		})
	}
}

func TestPanelFooterCappedAt78CellsOnWideViewports(t *testing.T) {
	t.Parallel()
	s := screenState{width: 120, height: 36, color: true, theme: newTheme(themeNight, true)}
	longAction := strings.Repeat("action-hint ", 12)
	lines := framePanel(&s, panelView{
		kind:    "confirm",
		layout:  panelConfirm,
		title:   "Confirm",
		body:    []string{"body line"},
		actions: []string{longAction},
		cursor:  -1,
	}, 6)
	footer := stripANSI(lines[len(lines)-1])
	if got := s.cells(footer); got > panelRowCells {
		t.Fatalf("panel footer has %d cells on 120-col viewport, want at most %d: %q", got, panelRowCells, footer)
	}
}
