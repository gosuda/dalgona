//go:build gui

package composer

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestExternalEditorUpdatesDraftAndRestoresOnFailure(t *testing.T) {
	h := idleHarness(t, Host{
		EditExternal: func(_ context.Context, text string) (string, error) {
			return text + " refined", nil
		},
	})
	h.typeText("initial")
	h.press("G", key.ModCtrl)
	h.awaitWake()
	if h.text() != "initial refined" {
		t.Fatalf("external edit text = %q, want %q", h.text(), "initial refined")
	}

	hFail := idleHarness(t, Host{
		EditExternal: func(_ context.Context, text string) (string, error) {
			return text, errors.New("editor exited with status 1")
		},
	})
	hFail.typeText("keep this draft")
	hFail.press("G", key.ModCtrl)
	hFail.awaitWake()
	if hFail.text() != "keep this draft" || !hFail.shows("editor exited with status 1") {
		t.Fatalf("failed external edit: text=%q notices=%v", hFail.text(), hFail.dock.notice.text)
	}
}

func TestDoubleBangShellExcludesOutputFromAgentContext(t *testing.T) {
	h := idleHarness(t, Host{})
	h.typeText("!!git status")
	if !h.shows("Local shell (excluded from context)") {
		t.Fatal("missing excluded local shell header")
	}
	h.press(key.NameReturn, 0)
	runs := intentsOf[state.RunShell](h)
	if len(runs) != 1 || runs[0].Command != "git status" {
		t.Fatalf("RunShell intents = %+v", runs)
	}
	code := 0
	h.view.runs[testKey] = []state.ShellRun{{
		Ticket:   runs[0].Ticket,
		N:        1,
		Command:  "git status",
		Phase:    state.ShellExited,
		ExitCode: &code,
		Output:   "clean\n",
	}}
	h.frame()
	h.frame()
	if len(h.dock.draft.chips) != 0 {
		t.Fatalf("!!cmd attached %d context chips, want 0", len(h.dock.draft.chips))
	}
}

func TestShiftTabCyclesEffortAndFallsBackToApproval(t *testing.T) {
	h := idleHarness(t, Host{})
	h.view.endpoints = []state.EndpointView{{
		ID:       testEndpoint,
		Approval: "ask",
		Config:   rpc.ConfigValues{Model: "claude-sonnet-4", ModelReasoningEffort: "low"},
		Models: []rpc.Model{{
			ID:                     "claude-sonnet-4",
			DefaultReasoningEffort: "low",
			SupportedReasoningEfforts: []rpc.ReasoningEffortOption{
				{ReasoningEffort: "low"},
				{ReasoningEffort: "high"},
			},
		}},
	}}
	h.frame()
	h.press(key.NameTab, key.ModShift)
	calls := intentsOf[state.Call](h)
	if len(calls) != 1 || calls[0].Method != "config/batchWrite" {
		t.Fatalf("Shift+Tab effort cycle calls = %+v", calls)
	}
	raw, err := json.Marshal(calls[0].Params)
	if err != nil || !strings.Contains(string(raw), `"high"`) {
		t.Fatalf("expected effort high in batchWrite params: %s (%v)", raw, err)
	}

	hApproval := idleHarness(t, Host{})
	hApproval.view.endpoints = []state.EndpointView{{
		ID:       testEndpoint,
		Approval: "ask",
		Config:   rpc.ConfigValues{Model: "simple-model"},
		Models:   []rpc.Model{{ID: "simple-model"}},
	}}
	hApproval.frame()
	hApproval.press(key.NameTab, key.ModShift)
	appCalls := intentsOf[state.Call](hApproval)
	if len(appCalls) != 1 || appCalls[0].Method != "config/batchWrite" {
		t.Fatalf("Shift+Tab approval cycle calls = %+v", appCalls)
	}
	appRaw, err := json.Marshal(appCalls[0].Params)
	if err != nil || !strings.Contains(string(appRaw), `"auto"`) {
		t.Fatalf("expected approval auto in batchWrite params: %s (%v)", appRaw, err)
	}
}

func TestCtrlRReverseHistorySearchAcceptsAndCancelsCleanly(t *testing.T) {
	h := idleHarness(t, Host{})
	h.view.prompts[testThreadKey] = []string{"fix parser bug", "deploy release", "fix layout jitter"}
	h.typeText("in progress")
	h.press("R", key.ModCtrl)
	if !h.dock.search.open || !h.showsPrefix("Reverse history search") {
		t.Fatal("Ctrl+R did not open reverse history search")
	}
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "fix"})
	h.frame()
	h.frame()
	if !h.shows("Reverse history search (Ctrl+R) · Match 1/2") {
		t.Fatal("reverse search did not narrow to 2 matches")
	}
	h.press("R", key.ModCtrl)
	if !h.shows("Reverse history search (Ctrl+R) · Match 2/2") {
		t.Fatal("second Ctrl+R did not step to older match")
	}
	h.press(key.NameReturn, 0)
	if h.dock.search.open || h.text() != "fix parser bug" {
		t.Fatalf("accepted reverse search: open=%v text=%q", h.dock.search.open, h.text())
	}

	h.press("R", key.ModCtrl)
	h.press(key.NameEscape, 0)
	if h.dock.search.open || h.text() != "fix parser bug" {
		t.Fatalf("cancelled reverse search did not restore draft: open=%v text=%q", h.dock.search.open, h.text())
	}
}

func TestWebPPasteConvertsToPNGAttachmentChip(t *testing.T) {
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if err != nil {
		t.Fatal(err)
	}
	h := idleHarness(t, Host{}).withClipboard(platform.ClipboardContent{Image: webpBytes, ImageType: "image/webp"})
	h.press("V", key.ModShortcut|key.ModShift)
	h.awaitWake()
	if len(h.dock.draft.chips) != 1 || !strings.HasPrefix(h.dock.draft.chips[0].URL, "data:image/png;base64,") {
		t.Fatalf("WebP paste chips = %+v, want converted image/png chip", h.dock.draft.chips)
	}
}

func TestHistorySearchRanksPrefixBeforeNewerSubsequence(t *testing.T) {
	h := idleHarness(t, Host{})
	h.view.prompts[testThreadKey] = []string{"abc job", "a_b_c"}
	h.press("R", key.ModCtrl)
	h.router.Queue(key.EditEvent{Text: "abc"})
	h.frame()
	h.frame()
	if !h.shows("abc job") {
		t.Fatal("newer subsequence displaced the prefix")
	}
	h.press("R", key.ModCtrl)
	h.press(key.NameReturn, 0)
	if h.text() != "a_b_c" {
		t.Fatalf("Ctrl+R lost the subsequence: %q", h.text())
	}
}

func TestMentionCompletionSupportsFoldersLineRangesAndSymbols(t *testing.T) {
	hRange := idleHarness(t, Host{})
	hRange.typeText("check @src/ma:L10-L24")
	req := searchReady(hRange, "src/main.go")
	if req.Query != "src/ma" {
		t.Fatalf("line-range search query = %q, want src/ma", req.Query)
	}
	hRange.press(key.NameReturn, 0)
	if hRange.text() != "check @src/main.go:L10-L24 " {
		t.Fatalf("line-range insert = %q", hRange.text())
	}

	hFolder := idleHarness(t, Host{})
	hFolder.typeText("look @internal/dal/")
	searchReady(hFolder, "internal/dal/rpc/types.go", "internal/dal/tui/app.go")
	hFolder.press(key.NameReturn, 0)
	if hFolder.text() != "look @internal/dal/rpc/ " {
		t.Fatalf("folder insert = %q, want @internal/dal/rpc/ ", hFolder.text())
	}
	checkSymbolMentionCompletion(t)
}

func checkSymbolMentionCompletion(t *testing.T) {
	t.Helper()
	hSym := idleHarness(t, Host{})
	hSym.typeText("fix @Parse")
	hSym.wait(settleDelay)
	symCall := findMethodCall(intentsOf[state.Call](hSym), rpc.MethodSymbolSearch)
	if symCall.ID == "" {
		t.Fatalf("no %s call submitted", rpc.MethodSymbolSearch)
	}
	raw, err := json.Marshal(rpc.SymbolSearchResult{
		Symbols: []rpc.SymbolMatch{{Name: "ParseToken", Kind: "func", Path: "internal/parser.go", Line: 18, EndLine: 40}},
	})
	if err != nil {
		t.Fatal(err)
	}
	hSym.view.calls[symCall.ID] = state.CallView{ID: symCall.ID, State: state.CallSucceeded, Result: jsontext.Value(raw)}
	hSym.frame()
	hSym.frame()
	if !hSym.shows("ParseToken") {
		t.Fatal("symbol search result not shown in completion list")
	}
	hSym.press(key.NameReturn, 0)
	if hSym.text() != "fix @internal/parser.go:L18-L40 " {
		t.Fatalf("symbol insert = %q", hSym.text())
	}
}

func findMethodCall(calls []state.Call, method string) state.Call {
	for _, c := range calls {
		if c.Method == method {
			return c
		}
	}
	return state.Call{}
}
