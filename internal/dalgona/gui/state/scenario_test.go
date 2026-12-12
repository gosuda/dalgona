package state

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (w *modelWorld) serveCalls() {
	for len(w.calls) > 0 {
		call := w.calls[0]
		w.calls = w.calls[1:]
		w.results = append(w.results, w.serve(call))
	}
}

func (w *modelWorld) deliverResults() {
	for len(w.results) > 0 {
		r := w.results[0]
		w.results = w.results[1:]
		w.deliverResult(r)
	}
}

func (w *modelWorld) deliverOutbox(d *fakeDaemon) {
	for w.deliverNext(d) {
	}
	for len(d.inflight) > 0 {
		w.deliverRequest(d, 0)
	}
}

func (w *modelWorld) deliverInOrder(d *fakeDaemon, responseFirst bool) {
	if responseFirst {
		w.deliverResults()
		w.deliverOutbox(d)
		return
	}
	w.deliverOutbox(d)
	w.deliverResults()
}

func (w *modelWorld) deltas(d *fakeDaemon, th *truthThread, texts ...string) {
	for _, text := range texts {
		w.appendDelta(d, th, []byte(text))
	}
}

func openedSubscribed(t *testing.T, seed uint64) (*modelWorld, *fakeDaemon, ThreadKey) {
	w := newModelWorld(t, seed, &modelCoverage{})
	d := w.daemon("local")
	key := ThreadKey{Endpoint: d.id, Thread: "t1"}
	w.handle(OpenView{Window: "w1", Thread: key})
	if !d.want {
		t.Fatal("opening a view on an idle endpoint did not request a connection")
	}
	w.connect(d)
	d.subs[key.Thread] = true
	return w, d, key
}

func TestSnapshotCutsSplitPendingSameItemDeltasExactlyOnce(t *testing.T) {
	for _, responseFirst := range []bool{true, false} {
		w, d, key := openedSubscribed(t, 7)
		th := d.threads[key.Thread]
		w.startTurn(d, th)
		w.startItem(d, th)
		w.deltas(d, th, "a", "가", "😀")
		w.serveCalls()
		w.deltas(d, th, "é", "\n")
		w.deliverInOrder(d, responseFirst)
		w.settle()
		w.verify()

		w.deltas(d, th, "b", "日本")
		w.handle(Refresh{Thread: key})
		w.deltas(d, th, "z")
		w.serveCalls()
		w.deltas(d, th, " ", "끝")
		w.deliverInOrder(d, responseFirst)
		w.settle()
		w.verify()
		if w.seen.replacements != 1 {
			t.Fatalf("the refresh used %d in-slot replacements, want 1", w.seen.replacements)
		}
		if w.seen.coalesced == 0 {
			t.Fatal("no coalesced same-item envelope reached the client")
		}
	}
}

func TestDelayedSnapshotsForTwoThreadsKeepTheirOwnCuts(t *testing.T) {
	w, d, first := openedSubscribed(t, 11)
	second := ThreadKey{Endpoint: d.id, Thread: "t2"}
	w.handle(OpenView{Window: "w2", Thread: second})
	d.subs[second.Thread] = true
	one, two := d.threads[first.Thread], d.threads[second.Thread]
	w.startTurn(d, one)
	w.startTurn(d, two)
	w.startItem(d, one)
	w.startItem(d, two)
	w.deltas(d, one, "one-a")
	w.deltas(d, two, "two-a")
	opens := w.takeCalls(methodOpen)
	firstOpen, secondOpen := opens[0], opens[1]
	w.results = append(w.results, w.serve(firstOpen))
	w.deltas(d, two, "two-b")
	w.deltas(d, one, "one-b")
	w.results = append(w.results, w.serve(secondOpen))
	w.deltas(d, one, "one-c")
	w.deltas(d, two, "two-c")
	w.deliverOutbox(d)
	w.results[0], w.results[1] = w.results[1], w.results[0]
	w.deliverResults()
	w.settle()
	w.verify()
}

func (w *modelWorld) takeCalls(method string) []effect {
	var taken []effect
	w.calls = slices.DeleteFunc(w.calls, func(e effect) bool {
		call, ok := e.(callEffect)
		if ok && call.method == method {
			taken = append(taken, e)
		}
		return ok && call.method == method
	})
	return taken
}

func TestStraddlingEnvelopeForcesResyncWithoutGuessingASuffix(t *testing.T) {
	for _, responseFirst := range []bool{true, false} {
		w, d, key := openedSubscribed(t, 13)
		th := d.threads[key.Thread]
		w.startTurn(d, th)
		w.startItem(d, th)
		w.deltas(d, th, "a", "b")
		w.serveCalls()
		d.outbox[len(d.outbox)-1].sealed = false
		w.deltas(d, th, "suffix")
		w.deliverInOrder(d, responseFirst)
		if w.resyncs != 1 {
			t.Fatalf("a straddling envelope caused %d resyncs, want 1", w.resyncs)
		}
		tv, ok := w.m.view().Thread(key)
		if !ok || tv.Live || !tv.Offline {
			t.Fatalf("after a broken stream the view is %+v, want frozen and offline", tv)
		}
		expectNoTail(t, tv)
	}
}

func expectNoTail(t *testing.T, tv *ThreadView) {
	t.Helper()
	for _, turn := range tv.Turns {
		for _, item := range turn.Items {
			if len(item.Tail) != 0 {
				t.Fatalf("item %s applied %q from the straddling envelope", item.Key.Item, item.Tail)
			}
		}
	}
}

func TestSameThreadIDOnTwoEndpointsStaysDistinct(t *testing.T) {
	w, local, key := openedSubscribed(t, 17)
	box := w.daemon("box")
	other := ThreadKey{Endpoint: box.id, Thread: key.Thread}
	w.handle(OpenView{Window: "w1", Thread: other})
	w.connect(box)
	box.subs[other.Thread] = true
	w.settle()
	for _, d := range []*fakeDaemon{local, box} {
		th := d.threads[key.Thread]
		w.startTurn(d, th)
		w.startItem(d, th)
		w.deltas(d, th, string(d.id))
	}
	w.settle()
	w.verify()
	v := w.m.view()
	a, _ := v.Thread(key)
	b, _ := v.Thread(other)
	if w.resolveText(a.Turns[0].Items[0]) != "local" || w.resolveText(b.Turns[0].Items[0]) != "box" {
		t.Fatalf("thread %s mixed endpoints: local reads %q, box reads %q", key.Thread, w.resolveText(a.Turns[0].Items[0]), w.resolveText(b.Turns[0].Items[0]))
	}
}

func TestPlanAdvisorChildPatchAndWarningEventsReachTheView(t *testing.T) {
	w, d, key := openedSubscribed(t, 19)
	w.settle()
	th := d.threads[key.Thread]
	th.pending = append(th.pending, w.request(d, th))
	w.startTurn(d, th)
	w.startItem(d, th)
	turn, item := th.active.id, th.active.open.id
	plan := []rpc.TurnPlanStep{{Step: "read", Status: "completed"}, {Step: "write", Status: turnInProgress}}
	events := []struct {
		method string
		params any
	}{
		{"turn/plan/updated", rpc.TurnPlanUpdatedNotification{ThreadID: key.Thread, TurnID: turn, Plan: plan}},
		{"dalgona/turn/effort", rpc.TurnEffortNotification{ThreadID: key.Thread, TurnID: turn, Effort: "high"}},
		{"item/fileChange/patchUpdated", patchNote{TurnID: turn, ItemID: item, Changes: []rpc.FileChange{{Path: "a.go", Kind: "update", Diff: "+x", Additions: 1}}}},
		{"dalgona/advisor/note", rpc.AdvisorNoteNotification{ThreadID: key.Thread, Advisor: "critic", Severity: "warn", Note: "check the loop", Delivery: "inline"}},
		{"dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: key.Thread, ChildID: "child-1", Cwd: "/work"}},
		{"dalgona/sandbox/chosen", rpc.SandboxChosenNotification{ThreadID: key.Thread, Cause: "missing", Choice: "dangerously_accept"}},
		{"warning", warningNote{Message: "invalid text: answer: too long", RequestID: th.pending[0], Reason: "too long", Field: "answer"}},
		{"warning", warningNote{Message: "disk almost full"}},
	}
	for _, e := range events {
		w.emit(d, key.Thread, e.method, e.params)
	}
	w.settle()
	w.verify()
	tv, _ := w.m.view().Thread(key)
	expectTurnAnnotations(t, tv.Turns[0], plan)
	expectThreadAnnotations(t, tv, Child{Thread: ThreadKey{Endpoint: key.Endpoint, Thread: "child-1"}, Cwd: "/work"})
}

func expectTurnAnnotations(t *testing.T, got TurnView, plan []rpc.TurnPlanStep) {
	t.Helper()
	if !slices.Equal(got.Plan, plan) || got.Effort != "high" || len(got.Items[0].Changes) != 1 || got.Items[0].Changes[0].Path != "a.go" {
		t.Fatalf("turn annotations %+v", got)
	}
}

func expectThreadAnnotations(t *testing.T, tv *ThreadView, child Child) {
	t.Helper()
	if len(tv.Notes) != 1 || tv.Notes[0].Note != "check the loop" || !slices.Equal(tv.Children, []Child{child}) || tv.Sandbox != "off" || tv.Warning != "disk almost full" {
		t.Fatalf("thread annotations notes=%+v children=%+v sandbox=%q warning=%q", tv.Notes, tv.Children, tv.Sandbox, tv.Warning)
	}
	if warning := tv.Requests[0].Warning; warning == nil || warning.Field != "answer" || warning.Reason != "too long" {
		t.Fatalf("the answer warning is %+v", warning)
	}
}

func TestContentPagesAndReviewsFollowTheItemHeader(t *testing.T) {
	w, d, key := openedSubscribed(t, 23)
	w.settle()
	th := d.threads[key.Thread]
	w.startTurn(d, th)
	w.startItem(d, th)
	w.deltas(d, th, "가나다 body")
	turn, item := th.active.id, th.active.open.id
	w.completeItem(d, th)
	w.emit(d, key.Thread, "dalgona/tool/judged", rpc.ToolJudgedNotification{ThreadID: key.Thread, TurnID: turn, ItemID: item, Verdict: "pass", Summary: "fine"})
	w.settle()
	tv, _ := w.m.view().Thread(key)
	got := tv.Turns[0].Items[0]
	page := ContentKey{Item: got.Key, ContentID: got.Header.Contents[0].ContentID}
	w.handle(ReadContent{Thread: key, Item: page.Item, ContentID: page.ContentID})
	w.handle(ReadContent{Thread: key, Item: page.Item, ContentID: "foreign"})
	w.settle()
	tv, _ = w.m.view().Thread(key)
	loaded, ok := tv.Content(page)
	if !ok || string(loaded.Data) != "가나다 body" || loaded.Next != loaded.Total || loaded.Err != nil {
		t.Fatalf("content page %+v (%v)", loaded, ok)
	}
	if foreign, _ := tv.Content(ContentKey{Item: page.Item, ContentID: "foreign"}); !errors.Is(foreign.Err, errUnknownContent) {
		t.Fatalf("a content id outside the header read %+v", foreign)
	}
	if review := tv.Turns[0].Items[0].Review; review == nil || review.Verdict != "pass" {
		t.Fatalf("item review %+v", review)
	}
	checkExactPageRelease(t, w, key, page)
}

func checkExactPageRelease(t *testing.T, w *modelWorld, key ThreadKey, page ContentKey) {
	t.Helper()
	outstanding := ContentKey{Item: page.Item, ContentID: page.ContentID, Offset: 3}
	w.handle(ReadContent{Thread: key, Item: outstanding.Item, ContentID: outstanding.ContentID, Offset: outstanding.Offset})
	w.handle(ReleaseContentPage{Thread: key, Key: page})
	tv, _ := w.m.view().Thread(key)
	if _, exists := tv.Content(page); exists {
		t.Fatal("the released page is still present")
	}
	if pending, exists := tv.Content(outstanding); !exists || !pending.Loading {
		t.Fatalf("releasing a page dropped a different in-flight read: %+v", pending)
	}
	w.settle()
	tv, _ = w.m.view().Thread(key)
	if other, exists := tv.Content(outstanding); !exists || string(other.Data) != "나다 body" {
		t.Fatalf("the other read did not complete: %+v", other)
	}
}

func fieldRef(item ItemView, field string) (rpc.ContentReference, bool) {
	at := slices.IndexFunc(item.Header.Contents, func(ref rpc.ContentReference) bool { return ref.Field == field })
	if at < 0 {
		return rpc.ContentReference{}, false
	}
	return item.Header.Contents[at], true
}

func onlyItem(t *testing.T, w *modelWorld, key ThreadKey) ItemView {
	t.Helper()
	tv, _ := w.m.view().Thread(key)
	if len(tv.Turns) != 1 || len(tv.Turns[0].Items) != 1 {
		t.Fatalf("%v shows turns %+v, want one turn with one item", key, tv.Turns)
	}
	return tv.Turns[0].Items[0]
}

func (w *modelWorld) spillPatch(d *fakeDaemon, key ThreadKey, turn, item string, changes []byte) rpc.ContentReference {
	ref := w.contentRef(rpc.ContentSource{Kind: "live", StreamID: d.stream}, "changes", "json", changes)
	body := fmt.Sprintf(`{"metadata":{"threadId":%q,"turnId":%q,"itemId":%q},"contents":[%s]}`, key.Thread, turn, item, mustJSON(w.t, ref))
	w.emitSpilled(d, key.Thread, "item/fileChange/patchUpdated", jsontext.Value(body))
	w.settle()
	return ref
}

func expectPagedDiff(t *testing.T, w *modelWorld, key ThreadKey, page ContentKey, changes []byte) {
	t.Helper()
	w.handle(ReadContent{Thread: key, Item: page.Item, ContentID: page.ContentID})
	w.settle()
	tv, _ := w.m.view().Thread(key)
	if loaded, ok := tv.Content(page); !ok || loaded.Err != nil || string(loaded.Data) != string(changes) {
		t.Fatalf("the spilled diff read %d bytes (%v, %v), want %d", len(loaded.Data), ok, loaded.Err, len(changes))
	}
}

func expectInlinePatch(t *testing.T, got ItemView) {
	t.Helper()
	if _, stale := fieldRef(got, "changes"); stale || len(got.Changes) != 1 || got.Changes[0].Path != "a.go" {
		t.Fatalf("a later inline patch left reference=%v and changes %+v", stale, got.Changes)
	}
}

func TestSpilledPatchKeepsItsDiffAsAPageableReferenceOnItsItem(t *testing.T) {
	w, d, key := openedSubscribed(t, 29)
	w.settle()
	th := d.threads[key.Thread]
	w.startTurn(d, th)
	w.startItem(d, th)
	turn, open := th.active.id, th.active.open
	changes := []byte(`[{"path":"big.go","kind":"update","diff":"` + strings.Repeat("+x", 150<<10) + `","additions":1,"deletions":0}]`)
	ref := w.spillPatch(d, key, turn, open.id, changes)
	w.verify()
	got := onlyItem(t, w, key)
	if paged, ok := fieldRef(got, "changes"); !ok || paged != ref || len(got.Changes) != 0 {
		t.Fatalf("the item carries changes reference %+v (%v) and %d inline changes, want %+v and none", paged, ok, len(got.Changes), ref)
	}
	expectPagedDiff(t, w, key, ContentKey{Item: got.Key, ContentID: ref.ContentID}, changes)

	inline := patchNote{TurnID: turn, ItemID: open.id, Changes: []rpc.FileChange{{Path: "a.go", Kind: "update", Diff: "+y", Additions: 1}}}
	w.emit(d, key.Thread, "item/fileChange/patchUpdated", inline)
	w.settle()
	expectInlinePatch(t, onlyItem(t, w, key))

	again := w.spillPatch(d, key, turn, open.id, append(changes, ' '))
	if paged, _ := fieldRef(onlyItem(t, w, key), "changes"); paged != again || len(onlyItem(t, w, key).Changes) != 0 {
		t.Fatalf("a later spilled patch shows %+v, want %+v and no inline changes", paged, again)
	}

	open.done, th.active.open = true, nil
	final := w.header(rpc.ContentSource{Kind: "live", StreamID: d.stream}, open)
	authoritative := w.contentRef(rpc.ContentSource{Kind: "live", StreamID: d.stream}, "changes", "json", []byte(`[]`))
	final.Contents = append(final.Contents, authoritative)
	w.emit(d, key.Thread, "item/completed", itemNote{TurnID: turn, Item: final})
	w.settle()
	if paged, _ := fieldRef(onlyItem(t, w, key), "changes"); paged != authoritative {
		t.Fatalf("after completion the item pages %+v, want the authoritative %+v", paged, authoritative)
	}
}

func TestSpilledParamsWithoutMetadataBreakTheStreamInsteadOfApplying(t *testing.T) {
	w, d, key := openedSubscribed(t, 31)
	w.settle()
	th := d.threads[key.Thread]
	w.startTurn(d, th)
	w.startItem(d, th)
	w.deliverOutbox(d)
	raw := mustJSON(t, patchNote{TurnID: th.active.id, ItemID: th.active.open.id, Changes: []rpc.FileChange{{Path: "a.go"}}})
	w.emitSpilled(d, key.Thread, "item/fileChange/patchUpdated", raw)
	w.deliverOutbox(d)
	w.pumpCalls()
	tv, _ := w.m.view().Thread(key)
	if w.resyncs != 1 || len(tv.Turns) != 1 || len(tv.Turns[0].Items) != 1 || len(tv.Turns[0].Items[0].Changes) != 0 {
		t.Fatalf("a body that is not {metadata, contents} caused %d resyncs and turns %+v", w.resyncs, tv.Turns)
	}
}

func TestRetryWaitShowsItsRemainingTimeUntilAZeroWaitClearsIt(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		openStreaming(p, localThread, "busy")
		link := p.link("local")
		wait := func(remaining string) TurnView {
			t.Helper()
			p.event(link, "t1", methodRetryWait, jsontext.Value(`{"threadId":"t1","turnId":"turn-1","remainingMs":`+remaining+`}`))
			tv := threadView(t, p, localThread)
			if len(tv.Turns) != 1 || tv.Turns[0].ID != "turn-1" {
				t.Fatalf("after remainingMs %s the thread shows turns %+v, want only turn-1", remaining, tv.Turns)
			}
			return tv.Turns[0]
		}
		time.Sleep(3 * time.Second)
		sent := time.Now()
		if turn := wait("90500"); turn.RetryWait != 90*time.Second+500*time.Millisecond || !turn.RetryWaitAt.Equal(sent) {
			t.Fatalf("a 90500 ms wait reads %v from %v, want 1m30.5s from %v", turn.RetryWait, turn.RetryWaitAt, sent)
		}
		if turn := wait("0"); turn.RetryWait != 0 || !turn.RetryWaitAt.IsZero() {
			t.Fatalf("a zero wait left %v from %v, want no wait", turn.RetryWait, turn.RetryWaitAt)
		}
		expectResyncs(t, p, "well-formed waits", 0, 0)
		p.event(link, "t1", methodRetryWait, jsontext.Value(`{"threadId":"t1","turnId":"turn-1","remainingMs":"soon"}`))
		expectResyncs(t, p, "a wait that is not a number", 1, 0)
	})
}
