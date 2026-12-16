//go:build gui

package transcript

import (
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestNarrowToolFailureKeepsExitAndFirstDiagnosticBeforeDisclosure(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("turn", rpc.StatusCompleted,
			d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusFailed, "exitCode": 17, "durationMs": 531},
				fieldData{name: "command", data: "check " + strings.Repeat("target", 100)},
				fieldData{name: "aggregatedOutput", data: "\r\n  \nfirst failure\r\n" + strings.Repeat("later\n", 30)}))}
	}, func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 320)
		h.ax = accesstest.New()
		h.settle()
		for _, label := range []string{"Failed", "exit 17", "531 ms", "first failure", "Details"} {
			if _, ok := visibleLabelBounds(h, label); !ok {
				t.Fatalf("%q missing or clipped among %q", label, h.labels())
			}
		}
		if h.has("later") {
			t.Fatal("failure opened its output tail")
		}
		n := h.ax.Find(t, "Details", platform.RoleButton)
		if !n.Expandable || n.Expanded || !strings.Contains(n.Description, "Shell") {
			t.Fatalf("native disclosure lacks closed state or call context: %+v", n)
		}
		h.ax.Request(t, n, platform.ActionActivate)
		h.settleUntil("later")
		h.expect("Open full text")
	})
}

func TestToolDetailsSurviveCompletionWithoutFollowingAReusedID(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("old", rpc.StatusCompleted,
			d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}, fieldData{name: "aggregatedOutput", data: "other turn"}))}
	}, func(t *testing.T, h *harness) {
		h.d.event("t1", "turn/started", map[string]any{"turn": map[string]any{"id": "live", "status": rpc.StatusInProgress}})
		h.d.mu.Lock()
		live := h.d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress}, fieldData{name: "command", data: "make"})
		done := h.d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}, fieldData{name: "aggregatedOutput", data: "finished"})
		h.d.mu.Unlock()
		done.ItemRevision += "-done"
		publishLiveTail(h, live, "progress")
		h.settle()
		h.expect("Working", "Done")
		if h.has("progress") {
			t.Fatal("a delta opened the call")
		}
		p := h.tr.panes[h.key]
		tag := &p.rows[identity(h.key, "live", "cmd")].toggle
		h.router.Source().Execute(key.FocusCmd{Tag: tag})
		h.frame()
		h.router.Queue(key.Event{Name: key.NameReturn, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Release})
		h.settleUntil("progress")
		h.d.event("t1", "item/completed", map[string]any{"turnId": "live", "item": done})
		h.size = image.Pt(320, 512)
		h.settleUntil("finished")
		if h.has("other turn") || h.has("progress") || !h.router.Source().Focused(tag) {
			t.Fatalf("completion moved disclosure, output or focus: %q", h.labels())
		}
	})
}

func TestMCPAskKeepsDetailsResultAndFailure(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		failed := d.header("failed", rpc.KindMCP, map[string]any{"tool": "ask", "server": "support", "status": rpc.StatusFailed, "error": map[string]string{"message": "Support unavailable"}})
		done := d.header("done", rpc.KindMCP, map[string]any{"tool": "ask", "server": "support", "status": rpc.StatusCompleted},
			fieldData{name: "arguments", data: `{"topic":"billing"}`, json: true},
			fieldData{name: "result", data: `{"content":[{"text":"Support response"}]}`, json: true})
		return []rpc.HistoryTurn{frozenTurn("turn", rpc.StatusCompleted, failed, done)}
	}, func(t *testing.T, h *harness) {
		h.expect("Failed", "Support unavailable", "Details", "Done")
		if h.has("Support response") {
			t.Fatal("the MCP result was expanded without a user action")
		}
		p := h.tr.panes[h.key]
		p.rows[identity(h.key, "turn", "done")].toggle.Click()
		h.settleUntil("Support response")
		h.expect("Open full text")
		h.keyPress("O", key.ModShortcut)
		h.settle()
		if h.tr.review == nil || !h.has("Support response") {
			t.Fatalf("MCP ask did not open its full result: %q", h.labels())
		}
	})
}

func TestAskNeverBindsPrivateFieldsEvenWhenHistoryOffersThem(t *testing.T) {
	const marker = "hidden-private-marker"
	withTranscriptAt(t, "high", func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("old", rpc.StatusCompleted,
			d.header("ask", rpc.KindDynamic, map[string]any{"status": rpc.StatusCompleted, "tool": "ask"},
				fieldData{name: "arguments", data: `{"questions":["hidden-private-marker"]}`, json: true},
				fieldData{name: "contentItems", data: `[{"text":"hidden-private-marker"}]`, json: true},
				fieldData{name: fieldSpill, data: marker}))}
	}, func(t *testing.T, h *harness) {
		h.expect("Ask", "Done")
		h.keyPress("O", key.ModShortcut)
		h.settle()
		h.keyPress("A", key.ModShortcut)
		h.keyPress("C", key.ModShortcut)
		h.settle()
		if _, b, ok := h.router.WriteClipboard(); ok && strings.Contains(string(b), marker) {
			t.Fatal("generic copy included a private field")
		}
		if h.has("Details") || h.has("1 question") || h.has("Answered") || strings.Contains(strings.Join(h.labels(), " "), marker) {
			t.Fatalf("generic history exposed or inferred a question: %q", h.labels())
		}
		for _, ref := range h.d.turns[0].Items[0].Contents {
			if len(h.d.readsOf(ref.ContentID)) != 0 {
				t.Fatalf("private %s entered the generic reader", ref.Field)
			}
		}
	})
}

func reusedAskTurn(d *daemon) []rpc.HistoryTurn {
	turns := questionTurn(d)
	old := d.header("q1", rpc.KindDynamic, map[string]any{"status": rpc.StatusCompleted, "tool": "ask"})
	return append([]rpc.HistoryTurn{frozenTurn("old", rpc.StatusCompleted, old)}, turns...)
}

func TestFreshTranscriptShowsOnlyTheVerifiedTimedOutAsk(t *testing.T) {
	withTranscript(t, reusedAskTurn, func(t *testing.T, h *harness) {
		h.tr.Close()
		h.d.event("t1", "serverRequest/resolved", map[string]any{"threadId": "t1", "requestId": "req-1", "resolution": "timedOut"})
		h.wait()
		h.tr = New(Deps{})
		h.settle()
		h.expect("Timed out", "Done", "2 questions")
		labels := strings.Join(h.labels(), "|")
		if strings.Count(labels, "Timed out") != 1 || strings.Count(labels, "2 questions") != 1 || strings.Contains(labels, "private-question") {
			t.Fatalf("resolution borrowed another turn or exposed private content: %q", labels)
		}
	})
}

func TestObservedAskCountAndResolutionStayOnTheirOwnTurn(t *testing.T) {
	withTranscript(t, reusedAskTurn, func(t *testing.T, h *harness) {
		h.expect("Waiting", "2 questions", "Done")
		h.d.event("t1", "serverRequest/resolved", map[string]any{"threadId": "t1", "requestId": "req-1", "resolution": "answered"})
		h.settle()
		h.expect("Answered", "Done", "2 questions")
		labels := strings.Join(h.labels(), "|")
		if strings.Count(labels, "Answered") != 1 || strings.Count(labels, "2 questions") != 1 || strings.Contains(labels, "private-question") {
			t.Fatalf("ask facts crossed turn identity or exposed a prompt: %q", labels)
		}
	})
}

func TestToolTargetsComeOnlyFromKnownProjectedFields(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		call := func(id, name, args string) rpc.ItemHeader {
			return d.header(id, rpc.KindDynamic, map[string]any{"tool": name, "status": rpc.StatusCompleted},
				fieldData{name: "arguments", data: args, json: true},
				fieldData{name: "contentItems", data: `[{"text":"result text"}]`, json: true})
		}
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
			call("read", "read", `{"path":"docs/[redacted].txt"}`),
			call("unknown", "other", `{"path":"not-a-known-target"}`),
			call("omitted", "read", `{"omitted":"Arguments unavailable"}`))}
	}, func(t *testing.T, h *harness) {
		h.expect("docs/[redacted].txt", "other", "Arguments unavailable")
		if strings.Contains(strings.Join(h.labels(), "|"), "not-a-known-target") || h.has("result text") {
			t.Fatal("closed tool showed unknown arguments or output")
		}
		p := h.tr.panes[h.key]
		p.rows[identity(h.key, "u1", "unknown")].toggle.Click()
		h.settle()
		if !strings.Contains(strings.Join(h.labels(), "|"), "not-a-known-target") || !h.has("result text") {
			t.Fatal("explicit disclosure lost the masked arguments or result")
		}
	})
}

func TestToolCompletionPreservesDetachedReaderAboveTheCall(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("old", rpc.StatusCompleted, d.header("message", rpc.KindAgent, nil,
			fieldData{name: "text", data: strings.Repeat("paragraph\n\n", 60)}))}
	}, func(t *testing.T, h *harness) {
		h.d.event("t1", "turn/started", map[string]any{"turn": map[string]any{"id": "live", "status": rpc.StatusInProgress}})
		h.d.mu.Lock()
		live := h.d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress})
		done := h.d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusFailed, "exitCode": 1},
			fieldData{name: "aggregatedOutput", data: "first fault\n" + strings.Repeat("line\n", 1000)})
		h.d.mu.Unlock()
		done.ItemRevision += "-failed"
		publishLiveTail(h, live, "one\n")
		h.settle()
		h.scroll(-720)
		h.frame()
		p := h.tr.panes[h.key]
		before := p.vp.Offset()
		if before == 0 || p.vp.Following() {
			t.Fatal("expected a detached reader partway through the transcript")
		}
		h.d.event("t1", "item/completed", map[string]any{"turnId": "live", "item": done})
		h.settle()
		if p.vp.Following() || p.vp.Offset() != before {
			t.Fatalf("completion moved reader from %v to %v", before, p.vp.Offset())
		}
	})
}

func TestFailedSpillSummarizesTheFirstDiagnosticAndOpensTheTail(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u", rpc.StatusCompleted,
			d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusFailed, "exitCode": 5},
				fieldData{name: "aggregatedOutput", data: "projection with omitted path"},
				fieldData{name: fieldSpill, data: "first error\n" + strings.Repeat("another line\n", 30000) + "last result"}))}
	}, func(t *testing.T, h *harness) {
		h.settleUntil("first error")
		h.expect("Failed", "exit 5")
		if h.has("last result") || h.has("projection with omitted path") {
			t.Fatal("a preview or tail replaced the first diagnostic")
		}
		h.click("Details")
		h.settleUntil("last result")
		h.expect("Open full text")
	})
}
