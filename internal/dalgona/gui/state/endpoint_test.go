package state

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func row(id string, updated int64) rpc.Thread {
	return rpc.Thread{ID: id, UpdatedAt: updated, Turns: []rpc.Turn{}}
}

func rowIDs(rows []ThreadSummary) []string {
	ids := make([]string, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID+"/"+rows[i].Name)
	}
	return ids
}

func listCursors(p *fakePort) []string {
	var out []string
	for _, call := range p.calls(methodThreadList) {
		params := call.params.(rpc.ThreadListParams)
		if params.Limit != lanePageLimit {
			return []string{"a limit other than 100"}
		}
		out = append(out, params.Cursor)
	}
	return out
}

type laneServer struct {
	firsts, seconds atomic.Int32
}

func (s *laneServer) list(_ context.Context, call portCall) (any, error) {
	params := call.params.(rpc.ThreadListParams)
	switch {
	case params.Cursor == "c2" && s.seconds.Add(1) == 1:
		return nil, &rpc.RPCError{Code: -32603, Message: "the list is busy"}
	case params.Cursor == "c2":
		return rpc.ThreadListResponse{Data: []rpc.Thread{row("b", 20), row("c", 10)}}, nil
	case s.firsts.Add(1) == 1:
		return rpc.ThreadListResponse{Data: []rpc.Thread{row("a", 30), row("b", 20)}, NextCursor: "c2"}, nil
	}
	return rpc.ThreadListResponse{Data: []rpc.Thread{row("d", 40), row("a", 30)}, NextCursor: "c2"}, nil
}

func expectLane(t *testing.T, lane LaneView, ids []string, failed bool) {
	t.Helper()
	if !slices.Equal(rowIDs(lane.Rows), ids) || (lane.Err != nil) != failed || lane.Loading || !lane.Loaded {
		t.Fatalf("lane rows %q err %v loading %v loaded %v, want %q failed=%v", rowIDs(lane.Rows), lane.Err, lane.Loading, lane.Loaded, ids, failed)
	}
}

func TestLanePagesRetryTheFailedCursorAndReconcileOverlap(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		server := &laneServer{}
		p.handle(methodThreadList, server.list)
		p.owner.Submit(LoadThreads{Endpoint: "local"})
		expectLane(t, settled(p).Lane("local"), []string{"a/", "b/"}, false)
		p.owner.Submit(LoadThreads{Endpoint: "local"})
		expectLane(t, settled(p).Lane("local"), []string{"a/", "b/"}, true)
		p.owner.Submit(LoadThreads{Endpoint: "local"})
		lane := settled(p).Lane("local")
		expectLane(t, lane, []string{"d/", "a/", "b/", "c/"}, false)
		if got := listCursors(p); !slices.Equal(got, []string{"", "c2", "c2", ""}) || lane.More {
			t.Fatalf("thread/list cursors %q, more %v", got, lane.More)
		}
		link := p.link("local")
		p.event(link, "c", "thread/name/updated", rpc.ThreadNameUpdatedNotification{ThreadID: "c", ThreadName: "renamed"})
		p.event(link, "a", "thread/archived", rpc.ThreadArchivedNotification{ThreadID: "a"})
		expectLane(t, settled(p).Lane("local"), []string{"d/", "b/", "c/renamed"}, false)
		p.event(link, "a", "thread/unarchived", rpc.ThreadUnarchivedNotification{ThreadID: "a"})
		expectLane(t, settled(p).Lane("local"), []string{"d/", "a/", "b/", "c/renamed"}, false)
		expectLane(t, lane, []string{"d/", "a/", "b/", "c/"}, false)
		if summary, ok := settled(p).Summary(ThreadKey{Endpoint: "local", Thread: "c"}); !ok || summary.Name != "renamed" {
			t.Fatalf("summary of c is %+v, %v", summary, ok)
		}
	})
}

func TestLaneKeepsPublishedWaitsAcrossStatusAndArchive(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		server := &laneServer{}
		p.handle(methodThreadList, server.list)
		p.owner.Submit(LoadThreads{Endpoint: "local"})
		listed := settled(p).Lane("local")
		link := p.link("local")
		thread := row("c", 40)
		thread.Status = rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
		p.event(link, "c", "thread/started", rpc.ThreadStartedNotification{Thread: thread})
		started := settled(p).Lane("local")
		p.event(link, "c", methodStatus, rpc.ThreadStatusChangedNotification{
			ThreadID: "c", Seq: 1, Status: rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnUserInput"}},
		})
		waiting := settled(p).Lane("local")
		p.event(link, "c", "thread/archived", rpc.ThreadArchivedNotification{ThreadID: "c"})
		archived := settled(p).Lane("local")
		p.event(link, "c", "thread/unarchived", rpc.ThreadUnarchivedNotification{ThreadID: "c"})
		restored := settled(p).Lane("local")

		expectLane(t, listed, []string{"a/", "b/"}, false)
		expectLane(t, archived, []string{"a/", "b/"}, false)
		for _, step := range []struct {
			lane LaneView
			wait WaitReason
		}{{started, ApprovalWait}, {waiting, AnswerWait}, {restored, AnswerWait}} {
			expectLane(t, step.lane, []string{"c/", "a/", "b/"}, false)
			if got := step.lane.Rows[0].Status; got != (ThreadStatus{Type: "active", Wait: step.wait}) {
				t.Fatalf("c status %+v, want active with wait %v", got, step.wait)
			}
		}
	})
}

func statusBandHandlers(p *fakePort) {
	p.handle(methodModelList, func(context.Context, portCall) (any, error) {
		return rpc.ModelListResponse{Data: []rpc.Model{{ID: "m1", Model: "m1", InputModalities: []string{"text", "image"}}, {ID: "m2", Model: "m2", InputModalities: []string{"text"}}}}, nil
	})
	p.handle(methodConfigRead, func(context.Context, portCall) (any, error) {
		return rpc.ConfigReadResponse{Config: rpc.ConfigValues{Model: "m2", ApprovalPolicy: "on-request", SandboxMode: "workspace-write", ModelReasoningEffort: "low"}}, nil
	})
	p.handle(methodSettingsRead, func(context.Context, portCall) (any, error) {
		return jsontext.Value(`{"settings":[{"key":"approval","value":"ask","defaultValue":"auto","options":["auto","yolo","ask"]},{"key":"verbosity","value":"high","defaultValue":"medium","options":["low","medium","high"]},{"key":"statusHide","value":["cost"],"defaultValue":[],"options":["cost","context"]}]}`), nil
	})
	p.handle(methodThreadStart, func(context.Context, portCall) (any, error) {
		return rpc.ThreadStartResponse{Thread: row("t-new", 99), Model: "m1", ApprovalPolicy: "never", ReasoningEffort: "high"}, nil
	})
	p.handle(methodTurnStart, turnStarted)
}

func oneReceipted(calls []portCall) bool { return len(calls) == 1 && calls[0].op.OperationID != "" }

func expectStartedThread(t *testing.T, p *fakePort, v *View, key ThreadKey) {
	t.Helper()
	starts, turns := p.calls(methodThreadStart), p.calls(methodTurnStart)
	if !oneReceipted(starts) || !oneReceipted(turns) {
		t.Fatalf("new thread sent thread/start %+v and turn/start %+v, want one each with receipts", starts, turns)
	}
	if params := turns[0].params.(rpc.TurnStartParams); params.ThreadID != key.Thread || params.Input[0].Text != "hello there" {
		t.Fatalf("turn/start params %+v", params)
	}
	if started, ok := v.Started("w1"); !ok || started != key || !sameWindows(v.Windows(), []WindowView{{ID: "w1", Threads: []ThreadKey{key}}}) {
		t.Fatalf("started %v (%v) with windows %+v", started, ok, v.Windows())
	}
}

func TestNewThreadStartsThenSendsAndTheStatusBandReadsItsFacts(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.caps.ReceiptMethods = append(p.caps.ReceiptMethods, methodThreadStart)
		statusBandHandlers(p)
		p.handle(methodOpen, func(_ context.Context, c portCall) (any, error) {
			return rpc.HistorySnapshot{
				HistoryID: "h", PathRevision: "path", StreamID: streamOf(c.link), CutOrdinal: "0",
				Thread: row("t-new", 99), ReasoningEffort: "high",
			}, nil
		})
		p.owner.Submit(NewThread{Window: "w1", Endpoint: "local", Draft: Draft{Text: "hello there", Revision: 1}})
		v := settled(p)
		key := ThreadKey{Endpoint: "local", Thread: "t-new"}
		expectStartedThread(t, p, v, key)
		ep := v.Endpoints()[slices.IndexFunc(v.Endpoints(), func(e EndpointView) bool { return e.ID == "local" })]
		type band struct{ models, sandbox, approval, verbosity, hide, label string }
		got := band{fmt.Sprint(len(ep.Models)), ep.Config.SandboxMode, ep.Approval, ep.Verbosity, strings.Join(ep.StatusHide, ","), ep.Label}
		if want := (band{"2", "workspace-write", "ask", "high", "cost", "local"}); got != want {
			t.Fatalf("endpoint status band %+v, want %+v", got, want)
		}
		tv, _ := v.Thread(key)
		accepts, known := v.AcceptsImages(key)
		if facts := [5]any{tv.Model, tv.Approval, tv.Effort, accepts, known}; facts != [5]any{"m1", "never", "high", true, true} {
			t.Fatalf("thread facts model, approval, effort, images, known: %v", facts)
		}
	})
}

func TestEffortStartAndResumeSeedThePickBeforeHistoryOpens(t *testing.T) {
	for _, request := range []Call{
		{ID: "start", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}},
		{ID: "resume", Endpoint: "local", Method: "thread/resume", Params: rpc.ThreadResumeParams{ThreadID: localThread.Thread, ExcludeTurns: true}},
	} {
		t.Run(request.Method, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.handle(request.Method, func(context.Context, portCall) (any, error) {
					return rpc.ThreadStartResponse{
						Thread: row(localThread.Thread, 1), ReasoningEffort: "auto", TurnEffort: new("medium"), TurnEffortAuto: true,
					}, nil
				})
				open := holdSandboxReply(p, methodOpen)
				p.owner.Submit(request)
				settled(p)
				p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
				tv := threadView(t, p, localThread)
				if label, _ := tv.TurnEffort.Display(tv.Effort); label != "auto · medium" || tv.Effort != "auto" {
					t.Fatalf("bootstrap label %q, setting %q", label, tv.Effort)
				}
				open <- answer{result: rpc.HistorySnapshot{
					HistoryID: "h", PathRevision: "path", StreamID: streamOf(p.link("local")), CutOrdinal: "0",
					Thread: row(localThread.Thread, 1), ActiveTurnID: "next", ReasoningEffort: "auto",
				}}
				tv = threadView(t, p, localThread)
				if label, _ := tv.TurnEffort.Display(tv.Effort); label != "auto" {
					t.Fatalf("new snapshot inherited an older pick: %q", label)
				}
			})
		})
	}
}

func TestEmptyHistoryEffortClearsResumedOverride(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		statusBandHandlers(p)
		p.handle("thread/resume", func(context.Context, portCall) (any, error) {
			return rpc.ThreadStartResponse{Thread: row(localThread.Thread, 1), ReasoningEffort: "auto"}, nil
		})
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Call{ID: "resume", Endpoint: "local", Method: "thread/resume", Params: rpc.ThreadResumeParams{ThreadID: localThread.Thread, ExcludeTurns: true}})
		settled(p)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		if got := threadView(t, p, localThread).Effort; got != "auto" {
			t.Fatalf("resume effort %q, want auto", got)
		}
		open <- answer{result: rpc.HistorySnapshot{
			HistoryID: "h", PathRevision: "path", StreamID: streamOf(p.link("local")), CutOrdinal: "0",
			Thread: row(localThread.Thread, 1),
		}}
		if got := threadView(t, p, localThread).Effort; got != "low" {
			t.Fatalf("empty snapshot retained %q, want endpoint effort low", got)
		}
	})
}

func TestEffortResumeAndLivePicksStayOnTheirOwnTurn(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodOpen, func(_ context.Context, c portCall) (any, error) {
			return rpc.HistorySnapshot{
				HistoryID: "h", PathRevision: "path", StreamID: streamOf(c.link), CutOrdinal: "0",
				Thread: row(localThread.Thread, 1), ActiveTurnID: "first", ReasoningEffort: "auto",
				TurnEffort: new("high"), TurnEffortAuto: true,
			}, nil
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		check := func(want string) {
			t.Helper()
			tv := threadView(t, p, localThread)
			if got, _ := tv.TurnEffort.Display(tv.Effort); got != want || tv.Effort != "auto" {
				t.Fatalf("turn %q displayed %q, setting %q, want %q with setting auto", tv.ActiveTurn, got, tv.Effort, want)
			}
		}
		check("auto · high")
		link, id := p.link("local"), localThread.Thread
		p.event(link, id, "turn/completed", turnNote{Turn: liveTurn{ID: "first", Status: "completed"}})
		check("auto")
		p.event(link, id, "turn/started", turnNote{Turn: liveTurn{ID: "second", Status: turnInProgress}})
		check("auto")
		p.event(link, id, "dalgona/turn/effort", rpc.TurnEffortNotification{ThreadID: id, TurnID: "second", Effort: "low", Auto: true})
		check("auto · low")
		p.event(link, id, "dalgona/turn/effort", rpc.TurnEffortNotification{ThreadID: id, TurnID: "first", Effort: "xhigh", Auto: true})
		p.event(link, id, "dalgona/turn/effort", rpc.TurnEffortNotification{ThreadID: "other", TurnID: "second", Effort: "medium"})
		check("auto · low")
		p.event(link, id, "turn/completed", turnNote{Turn: liveTurn{ID: "second", Status: "completed"}})
		p.event(link, id, "turn/started", turnNote{Turn: liveTurn{ID: "third", Status: turnInProgress}})
		p.event(link, id, "dalgona/turn/effort", rpc.TurnEffortNotification{ThreadID: id, TurnID: "third", Effort: "medium"})
		check("medium")
	})
}

func TestEffortRoleSaveUpdatesOnlyTheTargetThread(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		statusBandHandlers(p)
		p.handle(rpc.MethodRoleSet, func(context.Context, portCall) (any, error) {
			return rpc.RoleSetResult{Scope: rpc.PresetScopeThread, ThreadID: localThread.Thread, Role: rpc.PresetRoleDefault, Effort: "auto"}, nil
		})
		other := ThreadKey{Endpoint: "box", Thread: localThread.Thread}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w2", Thread: other})
		settled(p)
		p.owner.Submit(RoleSetCall("set", "local", rpc.RoleSetParams{ThreadID: localThread.Thread, Scope: rpc.PresetScopeThread, Role: rpc.PresetRoleDefault, Effort: "auto"}))
		if got := threadView(t, p, localThread).Effort; got != "auto" {
			t.Fatalf("saved effort remained %q", got)
		}
		if got := threadView(t, p, other).Effort; got != "low" {
			t.Fatalf("thread on another endpoint changed to %q", got)
		}
	})
}

func TestPanelCallsConnectOnFirstUseAndKeepTheirOutcomeInTheSlot(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.caps.ReceiptMethods = append(p.caps.ReceiptMethods, "thread/fork")
		p.handle("dalgona/thread/tree", func(context.Context, portCall) (any, error) {
			return rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{{TurnID: "turn-1"}}}, nil
		})
		p.handle("thread/fork", func(context.Context, portCall) (any, error) {
			return nil, &rpc.RPCError{Code: -32602, Message: "unknown thread"}
		})
		p.owner.Submit(Call{ID: "tree", Endpoint: "local", Method: "dalgona/thread/tree", Params: map[string]string{"threadId": "t1"}})
		p.owner.Submit(Call{ID: "fork", Endpoint: "local", Method: "thread/fork", Params: map[string]string{"threadId": "t1"}, Operation: true})
		v := settled(p)
		tree, _ := v.Call("tree")
		fork, _ := v.Call("fork")
		var rpcErr *rpc.RPCError
		outcomes := [4]any{tree.State, tree.Generation, p.tally(p.connects, "local"), fork.State}
		if outcomes != [4]any{CallSucceeded, client.Generation(1), 1, CallFailed} || !errors.As(fork.Err, &rpcErr) {
			t.Fatalf("tree %+v fork %+v after %d connects", tree, fork, p.tally(p.connects, "local"))
		}
		if forks := p.calls("thread/fork"); !oneReceipted(forks) || len(v.Notices()) != 0 {
			t.Fatalf("fork calls %+v notices %+v", forks, v.Notices())
		}
		p.owner.Submit(CancelCall{ID: "tree"})
		if _, ok := settled(p).Call("tree"); ok {
			t.Fatal("a cancelled call kept its slot")
		}
	})
}

func TestOfflineEndpointFailsAPanelCallAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, t.TempDir(), func(t *testing.T, p *fakePort) {
			p.owner.PhaseChanged(client.PhaseChange{Link: client.Link{Endpoint: "box"}, Phase: client.PhaseOffline})
			p.owner.Submit(Call{ID: "list", Endpoint: "box", Method: "model/list"})
			if c, _ := settled(p).Call("list"); c.State != CallFailed || c.Err == nil || len(p.calls("model/list")) != 0 {
				t.Fatalf("an offline call ended as %+v", c)
			}
		})
	})
}

func TestThreadStatusWithALowerSeqIsDroppedPerConnectionAndThread(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodThreadList, func(context.Context, portCall) (any, error) {
			return rpc.ThreadListResponse{Data: []rpc.Thread{row("t1", 20), row("t2", 10)}}, nil
		})
		p.owner.Submit(LoadThreads{Endpoint: "local"})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		status := func(thread string, seq uint64, kind string) {
			note := rpc.ThreadStatusChangedNotification{ThreadID: thread, Status: rpc.ThreadStatus{Type: kind}, Seq: seq}
			p.event(p.link("local"), thread, "thread/status/changed", note)
		}
		expect := func(step, open, first, second string, applied uint64) {
			t.Helper()
			tv := threadView(t, p, localThread)
			rows := settled(p).Lane("local").Rows
			if got := [3]string{tv.Thread.Status.Type, rows[0].Status.Type, rows[1].Status.Type}; got != [3]string{open, first, second} || tv.Applied != applied {
				t.Fatalf("%s: view, t1 row, t2 row read %q at ordinal %d, want %q at %d", step, got, tv.Applied, [3]string{open, first, second}, applied)
			}
		}
		status("t1", 4, "active")
		status("t1", 3, "idle")
		expect("a lower seq", "active", "active", "", 2)
		status("t2", 1, "active")
		expect("another thread's seq", "active", "active", "active", 2)
		status("t1", 5, "idle")
		expect("a higher seq", "idle", "idle", "active", 4)
		p.lose("local", client.PhaseReconnecting)
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		status("t1", 1, "active")
		expect("a new connection", "active", "active", "", 1)
	})
}

func expectSwappedIn(t *testing.T, p *fakePort, closed, kept, opened ThreadKey) {
	t.Helper()
	v := settled(p)
	_, first := v.Thread(closed)
	second, other := v.Thread(kept)
	third, shown := v.Thread(opened)
	if first || !other || !shown || !second.Live || !third.Live || len(p.calls(methodUnsubscribe)) != 1 {
		t.Fatalf("after closing t1: t1=%v t2=%v t3=%v with %d unsubscribes", first, other, shown, len(p.calls(methodUnsubscribe)))
	}
}

func TestSubscriptionLimitRefusesANewViewAndLeavesOpenViewsAlone(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.caps.Limits.Subscriptions = 2
		t1, t2, t3 := localThread, ThreadKey{Endpoint: "local", Thread: "t2"}, ThreadKey{Endpoint: "local", Thread: "t3"}
		p.owner.Submit(OpenView{Window: "w1", Thread: t1})
		synctest.Wait()
		p.owner.Submit(OpenView{Window: "w2", Thread: t2})
		p.owner.Submit(OpenView{Window: "w1", Thread: t3})
		v := settled(p)
		_, shown := v.Thread(t3)
		kept := sameWindows(v.Windows(), []WindowView{{ID: "w1", Threads: []ThreadKey{t1}}, {ID: "w2", Threads: []ThreadKey{t2}}})
		if shown || !kept || len(p.calls(methodOpen)) != 2 || len(p.calls(methodUnsubscribe)) != 0 {
			t.Fatalf("at the limit: t3 shown=%v, windows %+v, %d opens, %d unsubscribes", shown, v.Windows(), len(p.calls(methodOpen)), len(p.calls(methodUnsubscribe)))
		}
		want := []string{"local already shows 2 threads; close one before opening another"}
		if got := noticeTexts(v); !slices.Equal(got, want) || v.Notices()[0].Thread != "t3" {
			t.Fatalf("the refusal showed %q for %+v, want %q for t3", got, v.Notices(), want)
		}
		p.owner.Submit(CloseView{Window: "w1", Thread: t1})
		p.owner.Submit(OpenView{Window: "w1", Thread: t3})
		expectSwappedIn(t, p, t1, t2, t3)
	})
}

func TestSetThreadSandboxSendsTurnStartPolicyWithoutWritingSettings(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		settled(p)

		cases := []struct {
			mode     string
			wantType string
		}{
			{"read-only", "readOnly"},
			{"workspace-write", "workspaceWrite"},
			{"off", "dangerFullAccess"},
		}
		for i, tc := range cases {
			assertThreadSandboxSwitch(t, p, uint64(i+1), tc.mode, tc.wantType)
		}
		if writes := p.calls("config/batchWrite"); len(writes) != 0 {
			t.Fatalf("thread-scoped sandbox switch must not write settings: %+v", writes)
		}
	})
}

func assertThreadSandboxSwitch(t *testing.T, p *fakePort, rev uint64, mode, wantType string) {
	t.Helper()
	p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: mode})
	v := settled(p)
	tv, ok := v.Thread(localThread)
	if !ok || tv.Sandbox != mode {
		t.Fatalf("after SetThreadSandbox(%q): sandbox=%q (ok=%v)", mode, tv.Sandbox, ok)
	}
	p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: mode, Revision: rev}})
	settled(p)
	turns := p.calls(methodTurnStart)
	if uint64(len(turns)) != rev {
		t.Fatalf("turn/start calls = %d, want %d", len(turns), rev)
	}
	params := turns[len(turns)-1].params.(rpc.TurnStartParams)
	if params.SandboxPolicy == nil || params.SandboxPolicy.Type != wantType {
		t.Fatalf("mode %q sent sandboxPolicy = %+v, want %q", mode, params.SandboxPolicy, wantType)
	}
}
