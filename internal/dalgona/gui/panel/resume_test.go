//go:build gui

package panel

import (
	"errors"
	"slices"
	"testing"

	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func resumeHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected), endpointOf(box, "box", client.PhaseConnected))
	h.snap.Lanes[local] = state.LaneView{Loaded: true, Rows: []state.ThreadSummary{{ID: "t1", Name: "Parser"}, {ID: "t2", Preview: "fix the lexer"}}}
	h.snap.Lanes[box] = state.LaneView{Loaded: true, More: true, Rows: []state.ThreadSummary{{ID: "t0", Name: "Infra"}, {ID: "t1", Name: "Deploy"}}}
	h.open(shell.Route{Panel: "resume"})
	return h
}

func (h *harness) items() []string {
	var out []string
	for _, n := range h.nodes {
		if n.Desc.Class == semantic.Button && n.Desc.Description != "" {
			out = append(out, n.Desc.Label+" @ "+n.Desc.Description)
		}
	}
	return out
}

func TestPanelContextDistinguishesMissingFromUntitledThreads(t *testing.T) {
	snap := state.Snapshot{Endpoints: []state.EndpointView{endpointOf(box, "Build server", client.PhaseReconnecting)}}
	v := snap.View()
	if got := EndpointContext(v, box); got != "Endpoint: Build server · Reconnecting" {
		t.Fatalf("endpoint context %q", got)
	}
	if got := ThreadContext(v, threadB); got != "Thread: this thread on Build server" {
		t.Fatalf("missing thread context %q", got)
	}
	snap.Threads = []*state.ThreadView{{Key: threadB, Phase: client.PhaseReconnecting, Thread: state.ThreadSummary{ID: threadB.Thread}}}
	if got := ThreadContext(snap.View(), threadB); got != "Thread: Untitled thread on Build server" {
		t.Fatalf("untitled thread context %q", got)
	}
	if got := EndpointContext(v, "removed"); got != "Endpoint: removed" {
		t.Fatalf("unknown endpoint context %q", got)
	}
}

func TestEqualThreadIDsOnTwoEndpointsStaySeparate(t *testing.T) {
	h := resumeHarness(t)
	if got := h.items(); !slices.Contains(got, "Parser @ local") || !slices.Contains(got, "Deploy @ box") {
		t.Fatalf("lane rows %q", got)
	}
	h.click("Deploy")
	if len(h.navigated) != 1 || h.navigated[0] != (state.ThreadKey{Endpoint: box, Thread: "t1"}) {
		t.Fatalf("choosing box t1 opened %v", h.navigated)
	}
}

func TestFilterMatchesTitlePreviewIdentifierAndEndpointAtOnce(t *testing.T) {
	h := resumeHarness(t)
	h.typeInto(&h.panels.resume.filter, "LEXER")
	if got := h.items(); !slices.Equal(got, []string{"fix the lexer @ local"}) {
		t.Fatalf("filter LEXER kept %q", got)
	}
	h.panels.resume.filter.clear()
	h.typeInto(&h.panels.resume.filter, "box")
	if got := h.items(); !slices.Equal(got, []string{"Infra @ box", "Deploy @ box"}) {
		t.Fatalf("filter by endpoint kept %q", got)
	}
}

func TestResumeFilterRanksAcrossFieldsWithoutChangingTheOpenedThread(t *testing.T) {
	h := resumeHarness(t)
	h.snap.Lanes[local] = state.LaneView{Loaded: true, Rows: []state.ThreadSummary{
		{ID: "one", Name: "a_b_c"},
		{ID: "two", Name: "abc task"},
		{ID: "three", Name: "Top", Preview: "ABC"},
	}}
	h.typeInto(&h.panels.resume.filter, "abc")
	if got := h.items(); !slices.Equal(got, []string{"Top @ local", "abc task @ local", "a_b_c @ local"}) {
		t.Fatalf("resume omitted the subsequence or ranked by lane order: %q", got)
	}
	h.click("Top")
	if len(h.navigated) != 1 || h.navigated[0] != (state.ThreadKey{Endpoint: local, Thread: "three"}) {
		t.Fatalf("ranked choice opened the wrong thread: %v", h.navigated)
	}
}

func TestSearchStartsAfterTheDelayWithTheUnchangedQuery(t *testing.T) {
	h := resumeHarness(t)
	h.take()
	h.typeInto(&h.panels.resume.filter, " abc ")
	if slices.Contains(h.methods(), "dalgona/thread/search") {
		t.Fatal("search started before 300 milliseconds")
	}
	h.wait(searchDelay)
	var endpoints []client.EndpointID
	for _, c := range submitted[state.Call](h.intents) {
		if c.Method == "dalgona/thread/search" {
			endpoints = append(endpoints, c.Endpoint)
			if q := params[rpc.ThreadSearchParams](t, c).Query; q != " abc " {
				t.Fatalf("search sent %q, want the query unchanged", q)
			}
		}
	}
	slices.Sort(endpoints)
	if !slices.Equal(endpoints, []client.EndpointID{local, box}) && !slices.Equal(endpoints, []client.EndpointID{box, local}) {
		t.Fatalf("searched %v, want each connected endpoint once", endpoints)
	}
}

func TestShortTermsStayLocalFilters(t *testing.T) {
	for _, q := range []string{"ab ", "abc de"} {
		h := resumeHarness(t)
		h.typeInto(&h.panels.resume.filter, q)
		h.wait(searchDelay)
		if slices.Contains(h.methods(), "dalgona/thread/search") {
			t.Fatalf("%q started a conversation search", q)
		}
	}
}

func TestEachKeystrokeCancelsEarlierSearches(t *testing.T) {
	h := resumeHarness(t)
	h.typeInto(&h.panels.resume.filter, "parser")
	h.wait(searchDelay)
	first := submitted[state.Call](h.take())
	h.typeInto(&h.panels.resume.filter, "s")
	cancelled := submitted[state.CancelCall](h.intents)
	for _, c := range first {
		if c.Method == "dalgona/thread/search" && !slices.ContainsFunc(cancelled, func(x state.CancelCall) bool { return x.ID == c.ID }) {
			t.Fatalf("keystroke left search %s running", c.ID)
		}
	}
}

func searchCalls(h *harness) map[client.EndpointID]state.Call {
	out := map[client.EndpointID]state.Call{}
	for _, c := range submitted[state.Call](h.intents) {
		if c.Method == "dalgona/thread/search" {
			out[c.Endpoint] = c
		}
	}
	return out
}

func TestSearchOutcomesNameEndpointsAndKeepFailuresDistinct(t *testing.T) {
	h := resumeHarness(t)
	h.typeInto(&h.panels.resume.filter, "parser")
	h.wait(searchDelay)
	calls := searchCalls(h)
	h.answer(calls[local], rpc.ThreadSearchResponse{})
	h.fail(calls[box], "journal mirror is rebuilding")
	h.want("box · Search failed: journal mirror is rebuilding.")
	h.reject(noMentions)
	h.take()
	h.click("Try again")
	retry := searchCalls(h)
	if _, ok := retry[box]; !ok || len(retry) != 1 {
		t.Fatalf("Try again searched %v, want box only", retry)
	}
	h.answer(retry[box], rpc.ThreadSearchResponse{})
	h.want(noMentions)
}

func TestEndpointConnectingAfterTheDelayIsSearchedOnce(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected), endpointOf(box, "box", client.PhaseConnecting))
	h.open(shell.Route{Panel: "resume"})
	h.typeInto(&h.panels.resume.filter, "parser")
	h.wait(searchDelay)
	first := searchCalls(h)
	if _, early := first[box]; early || len(first) != 1 {
		t.Fatalf("searched %v while box was connecting, want local only", first)
	}
	h.answer(first[local], rpc.ThreadSearchResponse{})
	h.want("box is connecting. Search will include its threads once connected.")
	h.take()
	h.snap.Endpoints[1] = endpointOf(box, "box", client.PhaseConnected)
	h.settle()
	h.settle()
	var late []state.Call
	for _, c := range submitted[state.Call](h.intents) {
		if c.Method == "dalgona/thread/search" {
			late = append(late, c)
		}
	}
	if len(late) != 1 || late[0].Endpoint != box || params[rpc.ThreadSearchParams](t, late[0]).Query != "parser" {
		t.Fatalf("after box connected the panel searched %v, want one search for parser on box", late)
	}
	h.reject(noMentions)
	h.answer(late[0], rpc.ThreadSearchResponse{})
	h.want(noMentions)
}

func TestMatchesShowEndpointTitleAndSnippet(t *testing.T) {
	h := resumeHarness(t)
	h.typeInto(&h.panels.resume.filter, "parser")
	h.wait(searchDelay)
	calls := searchCalls(h)
	h.answer(calls[local], rpc.ThreadSearchResponse{Data: []rpc.ThreadSearchRow{{ThreadID: "t9", Name: "Old parser", Snippet: "the parser broke"}}})
	h.answer(calls[box], rpc.ThreadSearchResponse{Data: []rpc.ThreadSearchRow{{ThreadID: "t9", Name: "Box parser", Snippet: "parser on box"}}})
	got := h.items()
	if !slices.Contains(got, "Old parser @ local · the parser broke") || !slices.Contains(got, "Box parser @ box · parser on box") {
		t.Fatalf("matches %q", got)
	}
}

func TestResumeSearchFallbackTitlesKeepTheOriginalEndpointAndID(t *testing.T) {
	h := resumeHarness(t)
	h.typeInto(&h.panels.resume.filter, "needle")
	h.wait(searchDelay)
	calls := searchCalls(h)
	h.answer(calls[local], rpc.ThreadSearchResponse{Data: []rpc.ThreadSearchRow{{ThreadID: "shared", Preview: "Local preview", Snippet: "first needle"}}})
	h.answer(calls[box], rpc.ThreadSearchResponse{Data: []rpc.ThreadSearchRow{{ThreadID: "shared", Snippet: "second needle"}}})
	if got := h.items(); !slices.Contains(got, "Local preview @ local · first needle") || !slices.Contains(got, "Untitled thread @ box · second needle") {
		t.Fatalf("fallback titles %q", got)
	}
	h.click("Untitled thread")
	if !slices.Equal(h.navigated, []state.ThreadKey{{Endpoint: box, Thread: "shared"}}) {
		t.Fatalf("untitled match opened %v", h.navigated)
	}
}

func TestOpeningKeepsThePanelUntilTheThreadOpens(t *testing.T) {
	h := resumeHarness(t)
	h.click("Parser")
	h.want("local · Opening thread")
	if n, ok := h.button("fix the lexer"); !ok || !n.Desc.Disabled {
		t.Fatal("choices stay enabled while opening")
	}
	if h.closed != 0 {
		t.Fatal("the panel closed before the thread opened")
	}
	h.snap.Threads = []*state.ThreadView{idleThread(state.ThreadKey{Endpoint: local, Thread: "t1"}, "Parser")}
	h.settle()
	if h.closed != 1 {
		t.Fatal("the panel stayed open after the thread opened")
	}
}

func TestOpeningFailureKeepsFilterAndResults(t *testing.T) {
	h := resumeHarness(t)
	h.typeInto(&h.panels.resume.filter, "par")
	h.click("Parser")
	failed := idleThread(state.ThreadKey{Endpoint: local, Thread: "t1"}, "Parser")
	failed.Missing = true
	h.snap.Threads = []*state.ThreadView{failed}
	h.settle()
	h.want("Unable to open the thread on local: the thread no longer exists")
	if h.panels.resume.filter.text() != "par" || !slices.Contains(h.items(), "Parser @ local") {
		t.Fatal("failure lost the filter or results")
	}
}

func offlineResumeHarness(t *testing.T, phase client.Phase) *harness {
	t.Helper()
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected), endpointOf(box, "box", phase))
	h.snap.Lanes[box] = state.LaneView{Loaded: true, Rows: []state.ThreadSummary{{ID: "t1", Name: "Deploy"}, {ID: "t2", Name: "Infra"}}}
	h.open(shell.Route{Panel: "resume"})
	return h
}

func (h *harness) wantRecoverable(label string) {
	h.t.Helper()
	if h.closed != 0 {
		h.t.Fatal("the panel closed although no thread opened")
	}
	h.reject(openingText)
	if n, ok := h.button(label); !ok || n.Desc.Disabled {
		h.t.Fatalf("choice %q is missing or disabled after the open ended", label)
	}
}

func TestRetainedRowOfAnOfflineEndpointFailsInsideThePanel(t *testing.T) {
	h := offlineResumeHarness(t, client.PhaseOffline)
	h.want("box · Offline")
	h.click("Deploy")
	h.snap.Threads = []*state.ThreadView{{Key: state.ThreadKey{Endpoint: box, Thread: "t1"}, Phase: client.PhaseOffline}}
	h.settle()
	h.want("Unable to open the thread on box: box is offline. Connect it in Endpoints, then open the thread again.")
	h.wantRecoverable("Infra")
}

func TestRetainedRowOfAConnectingEndpointWaitsForTheConnection(t *testing.T) {
	h := offlineResumeHarness(t, client.PhaseIdle)
	h.want("box · Idle")
	key := state.ThreadKey{Endpoint: box, Thread: "t1"}
	h.click("Deploy")
	h.snap.Threads = []*state.ThreadView{{Key: key, Phase: client.PhaseIdle}}
	h.settle()
	h.want("box · Opening thread")
	if h.closed != 0 {
		t.Fatal("the panel closed before the endpoint connected")
	}
	h.snap.Endpoints[1] = endpointOf(box, "box", client.PhaseConnected)
	h.snap.Threads = []*state.ThreadView{idleThread(key, "Deploy")}
	h.settle()
	if h.closed != 1 {
		t.Fatal("the panel stayed open after the thread opened")
	}
}

func TestOpenLimitsAppearInsideThePanelAndLeaveTheNoticeStack(t *testing.T) {
	key := state.ThreadKey{Endpoint: local, Thread: "t1"}
	cases := map[string]struct {
		threads []*state.ThreadView
		text    string
	}{
		"history slot": {threads: []*state.ThreadView{{Key: key, Phase: client.PhaseConnected}}, text: "/home/test/.dalgona has no free history slot; close another thread view and try again"},
		"subscription": {text: "local already shows 64 threads; close one before opening another"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := resumeHarness(t)
			h.snap.Notices = []state.Notice{{ID: 3, Endpoint: local, Thread: "t1", Text: "an older refusal"}}
			h.click("Parser")
			h.want("local · Opening thread")
			h.snap.Threads = c.threads
			h.snap.Notices = append(h.snap.Notices, state.Notice{ID: 4, Endpoint: local, Thread: "t1", Text: c.text})
			h.take()
			h.settle()
			h.want("Unable to open the thread on local: " + c.text)
			h.reject("an older refusal")
			h.wantRecoverable("fix the lexer")
			if got := submitted[state.DismissNotice](h.intents); !slices.Equal(got, []state.DismissNotice{{ID: 4}}) {
				t.Fatalf("dismissed %v, want only the refusal of this open", got)
			}
		})
	}
}

func TestCancelledDiscardPromptReleasesTheChoices(t *testing.T) {
	h := resumeHarness(t)
	h.thread = threadA
	h.asking = true
	h.click("Parser")
	h.settle()
	h.wantRecoverable("fix the lexer")
	h.thread = state.ThreadKey{Endpoint: local, Thread: "t1"}
	h.settle()
	h.want("local · Opening thread")
	h.snap.Threads = []*state.ThreadView{idleThread(h.thread, "Parser")}
	h.settle()
	if h.closed != 1 {
		t.Fatal("the panel stayed open after the confirmed switch opened the thread")
	}
}

func TestLanesPageWithLoadMore(t *testing.T) {
	h := resumeHarness(t)
	h.take()
	h.click("Load more threads")
	loads := submitted[state.LoadThreads](h.intents)
	if len(loads) != 1 || loads[0].Endpoint != box {
		t.Fatalf("Load more loaded %v, want the box lane", loads)
	}
	lane := h.snap.Lanes[box]
	lane.Err = errors.New("page unavailable")
	h.snap.Lanes[box] = lane
	h.settle()
	h.want("Unable to list threads: page unavailable", "Deploy", "Parser")
	h.take()
	h.click("Try again")
	if retry := submitted[state.LoadThreads](h.intents); !slices.Equal(retry, []state.LoadThreads{{Endpoint: box}}) {
		t.Fatalf("retry loaded %v, want only the failed box lane", retry)
	}
}
