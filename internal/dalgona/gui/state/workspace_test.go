package state

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func workspaceHandlers(p *fakePort) {
	p.handle(methodWorkspaceOpen, func(_ context.Context, call portCall) (any, error) {
		params := call.params.(workspaceOpenParams)
		return map[string]any{"workspaceId": "ws-" + params.Rights[0], "root": "/work/repo"}, nil
	})
	p.handle(methodWorkspaceSearch, func(_ context.Context, call portCall) (any, error) {
		params := call.params.(searchParams)
		return map[string]any{"entries": []map[string]any{{"path": params.Query + ".go", "score": 1, "matches": []any{}}}, "incomplete": false}, nil
	})
	p.handle(methodWorkspaceExec, func(context.Context, portCall) (any, error) {
		return map[string]any{"exitCode": 0, "durationMs": 3, "outputBase64": base64.StdEncoding.EncodeToString([]byte("ok\n")), "outputTruncated": false, "termination": "exited"}, nil
	})
}

func TestComposerSearchAndShellReuseOneHandlePerRight(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		workspaceHandlers(p)
		p.owner.Submit(SearchFiles{Key: localDraft, Query: "main", Ticket: 1})
		p.owner.Submit(SearchFiles{Key: localDraft, Query: "mai", Ticket: 2})
		p.owner.Submit(RunShell{Key: localDraft, Command: "ls", Ticket: 1})
		p.owner.Submit(RunShell{Key: localDraft, Command: "pwd", Ticket: 2})
		v := settled(p)
		search := v.FileSearch(localDraft)
		if got := [4]any{search.Ticket, search.Query, search.Root, search.Phase}; got != [4]any{uint64(2), "mai", "/work/repo", SearchDone} || !slices.Equal(search.Paths, []string{"mai.go"}) {
			t.Fatalf("search %+v, want ticket 2 for mai under /work/repo with mai.go", search)
		}
		runs := v.ShellRuns(localDraft)
		last := runs[len(runs)-1]
		if got := [5]any{len(runs), last.N, last.Phase, last.Output, last.OperationID != ""}; got != [5]any{2, 2, ShellExited, "ok\n", true} || last.ExitCode == nil {
			t.Fatalf("shell runs %+v", runs)
		}
		if opens := p.calls(methodWorkspaceOpen); len(opens) != 2 {
			t.Fatalf("opened %d workspace handles, want one read and one terminal", len(opens))
		}
	})
}

func execResult(termination, output string, exit string, truncated bool) jsontext.Value {
	flag := map[bool]string{true: "true", false: "false"}[truncated]
	return jsontext.Value(`{"exitCode":` + exit + `,"durationMs":7,"outputBase64":"` + base64.StdEncoding.EncodeToString([]byte(output)) + `","outputTruncated":` + flag + `,"termination":"` + termination + `"}`)
}

func shellAfter(t *testing.T, p *fakePort, exec func(context.Context, portCall) (any, error)) ShellRun {
	t.Helper()
	workspaceHandlers(p)
	p.handle(methodWorkspaceExec, exec)
	p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "!make", Revision: 1}})
	p.owner.Submit(RunShell{Key: localDraft, Command: "make", Ticket: 1})
	v := settled(p)
	runs := v.ShellRuns(localDraft)
	if len(runs) != 1 || v.Draft(localDraft).Text != "!make" {
		t.Fatalf("one command left runs %+v and draft %q", runs, v.Draft(localDraft).Text)
	}
	return runs[0]
}

func TestShellResultsOtherThanACleanExitKeepTheirTerminationAndOutput(t *testing.T) {
	type want struct {
		phase     ShellPhase
		output    string
		truncated bool
		exit      bool
		failed    bool
	}
	over := strings.Repeat("o", 64<<10) + "!"
	cases := []struct {
		name   string
		result jsontext.Value
		err    error
		want   want
	}{
		{"timed out", execResult("timedOut", "partial\n", "null", false), nil, want{phase: ShellTimedOut, output: "partial\n"}},
		{"cancelled", execResult("cancelled", "half", "null", false), nil, want{phase: ShellCancelled, output: "half"}},
		{"unknown termination word", execResult("signalled", "lost", "9", false), nil, want{phase: ShellFailed, failed: true}},
		{"bad base64", jsontext.Value(`{"exitCode":0,"outputBase64":"!!!","outputTruncated":false,"termination":"exited"}`), nil, want{phase: ShellFailed, failed: true}},
		{"output over 64 KiB", execResult("exited", over, "0", false), nil, want{phase: ShellExited, output: over[:64<<10], truncated: true, exit: true}},
		{"output truncated by the runner", execResult("exited", "head", "3", true), nil, want{phase: ShellExited, output: "head", truncated: true, exit: true}},
		{"failed call", nil, &rpc.RPCError{Code: -32603, Message: "the runner is gone"}, want{phase: ShellFailed, failed: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				run := shellAfter(t, p, func(context.Context, portCall) (any, error) { return c.result, c.err })
				got := want{phase: run.Phase, output: run.Output, truncated: run.Truncated, exit: run.ExitCode != nil, failed: run.Err != nil}
				if got != c.want {
					t.Fatalf("the run ended as %+v, want %+v", got, c.want)
				}
			})
		})
	}
}

func unknownShell(t *testing.T, p *fakePort) ShellRun {
	t.Helper()
	run := shellAfter(t, p, func(_ context.Context, call portCall) (any, error) {
		return nil, &rpc.UnknownOutcomeError{Method: methodWorkspaceExec, OperationID: call.params.(execParams).OperationID, Cause: context.DeadlineExceeded}
	})
	if run.Phase != ShellUnknown || run.Err == nil || run.OperationID == "" || len(p.calls(methodOperationRead)) != 0 {
		t.Fatalf("an unknown outcome left %+v after %d receipt reads", run, len(p.calls(methodOperationRead)))
	}
	return run
}

func TestShellUnknownOutcomeReadsItsReceiptAndNeverRunsAgain(t *testing.T) {
	type want struct {
		phase   ShellPhase
		output  string
		never   bool
		refused bool
	}
	failed := &rpc.RPCError{Code: -32603, Message: "exit status unknown to the runner"}
	cases := []struct {
		name    string
		receipt func() (any, error)
		want    want
	}{
		{"succeeded", func() (any, error) {
			return rpc.OperationRecord{State: "succeeded", Method: methodWorkspaceExec, Result: execResult("exited", "done\n", "0", false)}, nil
		}, want{phase: ShellExited, output: "done\n"}},
		{"failed", func() (any, error) {
			return rpc.OperationRecord{State: "failed", Method: methodWorkspaceExec, Error: failed}, nil
		}, want{phase: ShellFailed, refused: true}},
		{"not found", func() (any, error) { return nil, rpc.NativeKind(rpc.ErrorNotFound) }, want{phase: ShellFailed, never: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.handle(methodOperationRead, func(context.Context, portCall) (any, error) { return c.receipt() })
				p.owner.Submit(Check{OperationID: unknownShell(t, p).OperationID})
				run := settled(p).ShellRuns(localDraft)[0]
				var rpcErr *rpc.RPCError
				got := want{phase: run.Phase, output: run.Output, never: errors.Is(run.Err, errNeverStarted), refused: errors.As(run.Err, &rpcErr)}
				reads := p.calls(methodOperationRead)
				if got != c.want || len(p.calls(methodWorkspaceExec)) != 1 || len(reads) != 1 || reads[0].params.(operationParams).OperationID != run.OperationID {
					t.Fatalf("after the receipt the run is %+v, want %+v; %d execs and receipt reads %+v", got, c.want, len(p.calls(methodWorkspaceExec)), reads)
				}
			})
		})
	}
}

func TestDeclinedShellGrantKeepsTheDraftAndRunsNothing(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodWorkspaceOpen, func(context.Context, portCall) (any, error) { return nil, rpc.NativeKind(rpc.ErrorPermissionDenied) })
		p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "!make", Revision: 1}})
		p.owner.Submit(RunShell{Key: localDraft, Command: "make", Ticket: 1})
		v := settled(p)
		runs := v.ShellRuns(localDraft)
		if len(runs) != 1 || runs[0].Phase != ShellDeclined || !errors.Is(runs[0].Err, errWorkspaceRefused) || runs[0].Output != "" {
			t.Fatalf("a declined grant left runs %+v", runs)
		}
		if v.Draft(localDraft).Text != "!make" || len(p.calls(methodWorkspaceExec)) != 0 {
			t.Fatalf("a declined grant left draft %q and ran %d commands", v.Draft(localDraft).Text, len(p.calls(methodWorkspaceExec)))
		}
	})
}

func closedWorkspaces(p *fakePort) []string {
	var ids []string
	for _, call := range p.calls(methodWorkspaceClose) {
		ids = append(ids, call.params.(workspaceParams).WorkspaceID)
	}
	return ids
}

func TestLastViewCloseWaitsForTheRunningCommandBeforeItClosesTheWorkspace(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		workspaceHandlers(p)
		done := make(chan struct{})
		finish := sync.OnceFunc(func() { close(done) })
		defer finish()
		p.handle(methodWorkspaceExec, func(context.Context, portCall) (any, error) {
			<-done
			return execResult("exited", "built\n", "0", false), nil
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(RunShell{Key: localDraft, Command: "make", Ticket: 1})
		if run := settled(p).ShellRuns(localDraft)[0]; run.Phase != ShellRunning {
			t.Fatalf("the command is in phase %d, want running", run.Phase)
		}
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		v := settled(p)
		if closed := closedWorkspaces(p); len(closed) != 0 || v.ShellRuns(localDraft)[0].Phase != ShellRunning {
			t.Fatalf("closing the last view closed %q under a command in phase %d", closed, v.ShellRuns(localDraft)[0].Phase)
		}
		finish()
		run := settled(p).ShellRuns(localDraft)[0]
		if closed := closedWorkspaces(p); !slices.Equal(closed, []string{"ws-terminal"}) || run.Phase != ShellExited || run.Output != "built\n" {
			t.Fatalf("after the command ended: closed %q, run %+v", closed, run)
		}
	})
}

func TestBusyWorkspaceCloseKeepsTheHandleForReuseAndALaterClose(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		workspaceHandlers(p)
		busy := true
		p.handle(methodWorkspaceClose, func(context.Context, portCall) (any, error) {
			if busy {
				return nil, rpc.NativeKind(rpc.ErrorBusy)
			}
			return map[string]string{}, nil
		})
		search := func(query string, ticket uint64) FileSearch {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(SearchFiles{Key: localDraft, Query: query, Ticket: ticket})
			return settled(p).FileSearch(localDraft)
		}
		search("first", 1)
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		synctest.Wait()
		if closed := closedWorkspaces(p); !slices.Equal(closed, []string{"ws-read"}) {
			t.Fatalf("the last view close sent closes %q", closed)
		}
		again := search("second", 2)
		searches := p.calls(methodWorkspaceSearch)
		if again.Phase != SearchDone || len(p.calls(methodWorkspaceOpen)) != 1 || searches[len(searches)-1].params.(searchParams).WorkspaceID != "ws-read" {
			t.Fatalf("after a busy close the search ended as %+v over %d opened handles", again, len(p.calls(methodWorkspaceOpen)))
		}
		busy = false
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		synctest.Wait()
		if closed := closedWorkspaces(p); !slices.Equal(closed, []string{"ws-read", "ws-read"}) {
			t.Fatalf("the second last-view close sent closes %q", closed)
		}
		if third := search("third", 3); third.Phase != SearchDone || len(p.calls(methodWorkspaceOpen)) != 2 {
			t.Fatalf("after a completed close the search ended as %+v over %d opened handles, want a second handle", third, len(p.calls(methodWorkspaceOpen)))
		}
	})
}

func TestAnUncertainCommandHoldsItsWorkspaceUntilItsReceiptSettles(t *testing.T) {
	execs := map[string]func(context.Context, portCall) (any, error){
		"unknown": func(_ context.Context, call portCall) (any, error) {
			return nil, &rpc.UnknownOutcomeError{Method: methodWorkspaceExec, OperationID: call.params.(execParams).OperationID, Cause: context.DeadlineExceeded}
		},
		"running": func(_ context.Context, call portCall) (any, error) {
			return nil, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorBusy, OperationID: call.params.(execParams).OperationID})
		},
	}
	for name, exec := range execs {
		t.Run(name, func(t *testing.T) { withOwner(t, func(t *testing.T, p *fakePort) { holdsUntilReceipt(t, p, exec) }) })
	}
}

func holdsUntilReceipt(t *testing.T, p *fakePort, exec func(context.Context, portCall) (any, error)) {
	t.Helper()
	receipt := rpc.OperationRecord{State: "running", Method: methodWorkspaceExec}
	p.handle(methodOperationRead, func(context.Context, portCall) (any, error) { return receipt, nil })
	p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
	run := shellAfter(t, p, exec)
	p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
	synctest.Wait()
	if closed := closedWorkspaces(p); len(closed) != 0 || run.Phase != ShellUnknown {
		t.Fatalf("the last view close under an uncertain command in phase %d sent closes %q", run.Phase, closed)
	}
	p.owner.Submit(Check{OperationID: run.OperationID})
	if run = settled(p).ShellRuns(localDraft)[0]; len(closedWorkspaces(p)) != 0 || run.Phase != ShellUnknown {
		t.Fatalf("a receipt that is still running left run %+v and sent closes %q", run, closedWorkspaces(p))
	}
	receipt = rpc.OperationRecord{State: "succeeded", Method: methodWorkspaceExec, Result: execResult("exited", "late\n", "0", false)}
	p.owner.Submit(Check{OperationID: run.OperationID})
	run = settled(p).ShellRuns(localDraft)[0]
	if closed := closedWorkspaces(p); !slices.Equal(closed, []string{"ws-terminal"}) || run.Phase != ShellExited || run.Output != "late\n" {
		t.Fatalf("after the settled receipt: closes %q, run %+v", closed, run)
	}
}

func TestWorkspaceOpenErrorsBecomeTheirSearchStateAndRunNoSearch(t *testing.T) {
	cases := []struct {
		kind    rpc.ErrorKind
		phase   SearchPhase
		refused bool
	}{
		{rpc.ErrorPermissionDenied, SearchDeclined, true},
		{rpc.ErrorCancelled, SearchDeclined, true},
		{rpc.ErrorNotFound, SearchNoDirectory, false},
		{rpc.ErrorIncompatible, SearchNoDirectory, false},
		{rpc.ErrorUnavailable, SearchFailed, false},
	}
	for _, c := range cases {
		t.Run(string(c.kind), func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				workspaceHandlers(p)
				p.handle(methodWorkspaceOpen, func(context.Context, portCall) (any, error) { return nil, rpc.NativeKind(c.kind) })
				p.owner.Submit(SearchFiles{Key: localDraft, Query: "main", Ticket: 1})
				search := settled(p).FileSearch(localDraft)
				data, _ := rpc.ErrorDataOf(search.Err)
				if search.Phase != c.phase || data.Kind != c.kind || errors.Is(search.Err, errWorkspaceRefused) != c.refused || len(search.Paths) != 0 {
					t.Fatalf("an open that fails with %s left search %+v, want phase %d", c.kind, search, c.phase)
				}
				if opens, searches := len(p.calls(methodWorkspaceOpen)), len(p.calls(methodWorkspaceSearch)); opens != 1 || searches != 0 {
					t.Fatalf("an open that fails with %s made %d opens and %d searches, want 1 and 0", c.kind, opens, searches)
				}
			})
		})
	}
}

func expiringSearch(left int) func(context.Context, portCall) (any, error) {
	var mu sync.Mutex
	return func(context.Context, portCall) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if left > 0 {
			left--
			return nil, rpc.NativeKind(rpc.ErrorExpired)
		}
		return map[string]any{"entries": []map[string]any{{"path": "main.go", "score": 1, "matches": []any{}}}, "incomplete": false}, nil
	}
}

func TestExpiredSearchHandleIsReopenedOnceAndThenFails(t *testing.T) {
	cases := []struct {
		name    string
		expired int
		phase   SearchPhase
		paths   []string
	}{
		{"expired once", 1, SearchDone, []string{"main.go"}},
		{"expired again", 2, SearchFailed, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				workspaceHandlers(p)
				p.handle(methodWorkspaceSearch, expiringSearch(c.expired))
				p.owner.Submit(SearchFiles{Key: localDraft, Query: "main", Ticket: 1})
				search := settled(p).FileSearch(localDraft)
				if search.Phase != c.phase || !slices.Equal(search.Paths, c.paths) || (search.Err != nil) != (c.phase == SearchFailed) {
					t.Fatalf("%s: search %+v, want phase %d with paths %q", c.name, search, c.phase, c.paths)
				}
				if opens, searches := len(p.calls(methodWorkspaceOpen)), len(p.calls(methodWorkspaceSearch)); opens != 2 || searches != 2 {
					t.Fatalf("%s: %d opens and %d searches, want 2 and 2", c.name, opens, searches)
				}
			})
		})
	}
}
