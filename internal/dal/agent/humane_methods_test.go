package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestAskSideQuestionAppendsZeroJournalRecordsAndSendsZeroTools(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(text("main reply"), text("side answer"))
	thread := h.start()
	h.submit(thread, "hello main")
	h.waitIdle(thread)

	beforeEvents := len(h.events(thread.ID()))
	journalPath := filepath.Join(h.home, "sessions", thread.ID(), "journal.jsonl")
	rawBefore := mustReadDisk(t, journalPath)

	ans, err := thread.AskSideQuestion(t.Context(), "what did we say?")
	if err != nil {
		t.Fatalf("AskSideQuestion: %v", err)
	}
	assertSideAnswerClean(t, h, sideCheck{threadID: thread.ID(), ans: ans, beforeEvents: beforeEvents, rawBefore: rawBefore})
}

type sideCheck struct {
	threadID     string
	ans          SideAnswer
	beforeEvents int
	rawBefore    string
}

func assertSideAnswerClean(t *testing.T, h *harness, c sideCheck) {
	t.Helper()
	if c.ans.Answer != "side answer" || c.ans.Model != "openai/gpt-test" {
		t.Fatalf("SideAnswer = %+v", c.ans)
	}
	if afterEvents := len(h.events(c.threadID)); afterEvents != c.beforeEvents {
		t.Fatalf("journal events grew from %d to %d", c.beforeEvents, afterEvents)
	}
	journalPath := filepath.Join(h.home, "sessions", c.threadID, "journal.jsonl")
	if rawAfter := mustReadDisk(t, journalPath); rawAfter != c.rawBefore {
		t.Fatal("AskSideQuestion wrote to journal file")
	}
	sideReq := h.model.request(1)
	if tools := requestToolNames(sideReq); len(tools) != 0 {
		t.Fatalf("AskSideQuestion offered tools %v, want 0", tools)
	}
	if sideReq["instructions"] != h.model.request(0)["instructions"] {
		t.Fatal("AskSideQuestion mutated system prompt prefix")
	}
}

func TestHandoffCreatesLinkedThreadSeededWithLedgerAndGoal(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("notes.txt", "important state\n")
	h.model.push(
		calls(call{id: "r1", name: "read", args: `{"path":"notes.txt"}`}),
		text("read notes"),
		text("continuing cleanly"),
	)
	parent := h.start()
	h.submit(parent, "inspect notes")
	h.waitIdle(parent)

	res, err := parent.Handoff(t.Context(), "finish migration")
	if err != nil {
		t.Fatalf("Handoff: %v", err)
	}
	assertHandoffMetadata(t, parent.ID(), res)
	assertHandoffFirstRequest(t, h, res.Thread)
}

func assertHandoffMetadata(t *testing.T, parentID string, res HandoffResult) {
	t.Helper()
	if res.Thread == nil || res.NewThreadID == "" || res.NewThreadID == parentID {
		t.Fatalf("Handoff result = %+v", res)
	}
	if res.Thread.created.ForkOf != parentID {
		t.Fatalf("ForkOf = %q, want %q", res.Thread.created.ForkOf, parentID)
	}
	if !strings.Contains(res.Brief, "finish migration") || !strings.Contains(res.Brief, "notes.txt") {
		t.Fatalf("Brief = %q, want goal and read file", res.Brief)
	}
}

func assertHandoffFirstRequest(t *testing.T, h *harness, child *Thread) {
	t.Helper()
	h.submit(child, "proceed")
	h.waitIdle(child)
	reqTexts := userTexts(h.model.request(h.model.count() - 1))
	if len(reqTexts) == 0 || !strings.Contains(reqTexts[0], "finish migration") || !strings.Contains(reqTexts[0], "notes.txt") {
		t.Fatalf("handoff child first request = %q", reqTexts)
	}
}

func TestGateCommandRetriesUntilGreenAndFailsAfterLimit(t *testing.T) {
	t.Parallel()
	t.Run("passes after fix", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
			h.cfg.GateCommand = "test -f ready.flag"
		})
		h.model.push(
			text("initial attempt without flag"),
			calls(call{id: "e1", name: "exec", args: `{"command":"touch ready.flag"}`}),
			text("flag created"),
		)
		thread := h.start()
		h.submit(thread, "complete gated task")
		h.waitIdle(thread)
		if turn := lastTurn(h.events(thread.ID())); turn.Status != statusCompleted {
			t.Fatalf("turn = %+v, want completed", turn)
		}
		if h.model.count() != 3 {
			t.Fatalf("model calls = %d, want 3", h.model.count())
		}
	})

	t.Run("fails after max gate attempts", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, func(h *harness) {
			h.cfg.GateCommand = "echo gate-broken >&2; exit 2"
		})
		h.model.push(text("try 1"), text("try 2"), text("try 3"))
		thread := h.start()
		h.submit(thread, "never fixes gate")
		h.waitIdle(thread)
		turn := lastTurn(h.events(thread.ID()))
		if turn.Status != statusFailed || !strings.Contains(turn.Error, "gate command") {
			t.Fatalf("turn = %+v, want failed gate error", turn)
		}
	})
}

func TestTopologySnapshotBuildsNodesEdgesAndD2(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	script := newChildScript(map[string][]response{
		"worker-a": {yieldData("ya", `"done-a"`)},
	})
	h.model.route = script.route
	h.model.push(calls(call{id: "t1", name: "task", args: `{"prompt":"worker-a"}`}), text("parent complete"))
	thread := h.start()
	h.submit(thread, "spawn worker")
	h.waitIdle(thread)

	snap, err := thread.Topology(t.Context())
	if err != nil {
		t.Fatalf("Topology: %v", err)
	}
	if snap.DoneCount != 1 || snap.ActiveCount != 0 || snap.FailedCount != 0 {
		t.Fatalf("counts = active:%d done:%d failed:%d, want 0/1/0", snap.ActiveCount, snap.DoneCount, snap.FailedCount)
	}
	if len(snap.Nodes) != 2 || len(snap.Edges) != 1 {
		t.Fatalf("nodes=%d edges=%d, want 2 and 1", len(snap.Nodes), len(snap.Edges))
	}
	if snap.Edges[0].Kind != "spawn" || !strings.Contains(snap.D2Source, "->") {
		t.Fatalf("edges=%+v d2=%q", snap.Edges, snap.D2Source)
	}
}

func TestHandoffPreservesActivePathSettings(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(text("override accepted"))
	parent, err := h.host.Start(t.Context(), ThreadSpec{Effort: config.ReasoningHigh})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err = parent.Submit(t.Context(), Input{
		Kind:     InputPrompt,
		Text:     "use overridden settings",
		Model:    "openai/gpt-alt",
		Approval: config.ApprovalAuto,
		Sandbox:  config.SandboxOff,
	}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	h.waitIdle(parent)

	res, err := parent.Handoff(t.Context(), "keep active settings")
	if err != nil {
		t.Fatalf("Handoff: %v", err)
	}
	got := res.Thread.created
	if got.Model != "openai/gpt-alt" || got.Approval != string(config.ApprovalAuto) || got.Sandbox != string(config.SandboxOff) || got.Effort != string(config.ReasoningHigh) {
		t.Fatalf("handoff created = %+v", got)
	}
}
