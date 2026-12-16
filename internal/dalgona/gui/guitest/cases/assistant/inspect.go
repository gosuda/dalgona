//go:build gui

package assistant

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
)

func inspectionCases() []cases.Case {
	topology := func(result any) exchange {
		return call(rpc.MethodTopologyRead, rpc.TopologyReadParams{ThreadID: guitest.ThreadID}, result)
	}
	query := func(symbol string, result any) exchange {
		return call(rpc.MethodFlowQuery, rpc.FlowQueryParams{ThreadID: guitest.ThreadID, Symbol: symbol}, result)
	}
	var out []cases.Case
	for _, tc := range []struct {
		panel
		loading, busy, failure, empty string
		read                          func(any) exchange
		result                        any
	}{
		{agents, "Loading subagent topology", "Refreshing", "Could not load agent topology", "No subagents are running", topology, rpc.TopologyReadResult{}},
		{flow, "Inspecting callers", "Checking", "Could not inspect callers", "No untouched callers found", func(x any) exchange { return query("", x) }, rpc.FlowQueryResult{}},
	} {
		fault := tc.read(&rpc.RPCError{Code: rpc.CodeInternal, Message: "Index unavailable"})
		out = append(out,
			tc.screen("loading", "read", tc.loading, script(tc.read(pending{})), func(t *testing.T, r *guitest.Rig) {
				button(t, r, tc.busy, disabled)
			}),
			tc.screen("failed", "refresh-offered", tc.failure, script(fault), func(t *testing.T, r *guitest.Rig) {
				panelError(t, r, tc.failure+": Index unavailable")
				button(t, r, "Refresh", enabled)
			}),
			tc.screen("empty", "refresh", tc.empty, script(fault, tc.read(tc.result)), func(t *testing.T, r *guitest.Rig) {
				must(t, r.Wait(tc.failure))
				must(t, r.Click("Refresh"))
				must(t, r.Wait(tc.empty))
				button(t, r, "Refresh", enabled)
				if r.HasLabel(tc.failure) {
					t.Fatal("stale error after refresh")
				}
			}),
		)
	}
	out = append(out,
		agents.screen("topology", "cards", "Wave 1 (2)", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Recipe: diamond", "Working 2 · Done 2 · Failed 1", "Planner", "Scoped module interfaces"))
			button(t, r, "Graph", enabled)
			if r.HasLabel("Zoom in") || r.HasLabel("Rendering topology diagram") {
				t.Fatal("graph activated before opt-in")
			}
		}),
		agents.screen("topology", "graph", "Graph", nil, showGraph),
		flow.screen("ready", "callers", "Untouched callers (1)", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Changed symbols: barSheenY", "shell.go:451", "Updated callers (1)", "surface.go:92"))
			button(t, r, "Quote", enabled)
		}),
		flow.screen("filtered-empty", "submit", "No updated callers found", script(
			query("", rpc.FlowQueryResult{Symbols: []string{"barSheenY"}}), query("missingSymbol", rpc.FlowQueryResult{})), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Changed symbols: barSheenY"))
			edit(t, r, "Symbol filter", "missingSymbol")
			must(t, r.Key(key.NameReturn, 0))
			must(t, r.Until("filtered caller groups", func() bool {
				return r.HasLabel("No untouched callers found") && r.HasLabel("No updated callers found") && !r.HasLabel("Changed symbols") && !r.HasLabel("Checking")
			}))
		}),
	)
	return out
}

func showGraph(t *testing.T, r *guitest.Rig) {
	t.Helper()
	must(t, r.Wait("Graph", "Wave 1 (2)"))
	must(t, r.Click("Graph"))
	if r.Size.X < 480 {
		must(t, r.Wait("Wave lanes", "[Done] Planner", "[Working] Builder"))
		if r.HasLabel("Zoom in") {
			t.Fatal("narrow graph offered a canvas instead of lane rows")
		}
		return
	}
	must(t, r.Wait("Zoom in", "Zoom out", "Fit", "Drag to pan"))
	button(t, r, "Fit", enabled)
	if r.HasLabel("Rendering topology diagram") || r.HasLabel("fallback active") {
		t.Fatal("topology did not finish compiling")
	}
}

func sideQuestionCases() []cases.Case {
	const (
		question = "What changes the sheen?"
		answer   = "The edge controls the sheen position."
		askError = "Side question model unavailable"
	)
	ask := func(result any) exchange {
		return call(rpc.MethodBtwAsk, rpc.BtwAskParams{ThreadID: guitest.ThreadID, Question: question}, result)
	}
	var out []cases.Case
	out = append(out,
		btw.screen("empty", "open", "Answers stay outside the thread journal", nil, func(t *testing.T, r *guitest.Rig) {
			button(t, r, "Ask", enabled)
			if r.HasLabel("Copy answer") {
				t.Fatal("empty question offered an answer")
			}
		}),
		btw.screen("blank", "submit", "Enter a question first", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Click("Ask"))
			panelError(t, r, "Enter a question first")
		}),
	)
	for _, tc := range []struct {
		state, detail string
		result        any
	}{
		{"asking", "Asking", pending{}},
		{"failed", askError, &rpc.RPCError{Code: rpc.CodeInternal, Message: askError}},
		{"answered", answer, rpc.BtwAskResult{Answer: answer, Model: "claude-sonnet-4"}},
	} {
		prepare := script(ask(tc.result))
		if tc.state == "answered" {
			prepare = script(ask(&rpc.RPCError{Code: rpc.CodeInternal, Message: askError}), ask(tc.result))
		}
		out = append(out, btw.screen(tc.state, "submit", tc.detail, prepare, func(t *testing.T, r *guitest.Rig) {
			before, _ := r.View.Thread(r.Shell.Open())
			edit(t, r, "Side question", question)
			must(t, r.Key(key.NameReturn, 0))
			if tc.state == "answered" {
				panelError(t, r, askError)
				must(t, r.Click("Ask"))
			}
			must(t, r.Wait(tc.detail))
			after, ok := r.View.Thread(r.Shell.Open())
			if !ok || after.Applied != before.Applied || len(after.Turns) != len(before.Turns) || after.ActiveTurn != "" {
				t.Fatal("side question changed the active thread journal")
			}
			checkQuestionResult(t, r, tc.state, askError)
		}))
	}
	return out
}

func checkQuestionResult(t *testing.T, r *guitest.Rig, condition, askError string) {
	t.Helper()
	switch condition {
	case "asking":
		button(t, r, "Asking", disabled)
	case "failed":
		panelError(t, r, askError)
		button(t, r, "Ask", enabled)
	case "answered":
		if !panelBounds(r, askError).Empty() {
			t.Fatal("answered side question still shows the failed attempt")
		}
		must(t, r.Wait("Answered by claude-sonnet-4"))
		button(t, r, "Copy answer", enabled)
		button(t, r, "Quote", enabled)
	}
}
