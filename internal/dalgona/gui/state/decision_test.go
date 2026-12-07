package state

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	badAnswer  = `{"answers":{"q1":{"answers":["bad"]}}}`
	goodAnswer = `{"answers":{"q1":{"answers":["Postgres"]}}}`
)

func onlyRequest(t *testing.T, tv *ThreadView) RequestView {
	t.Helper()
	if len(tv.Requests) != 1 {
		t.Fatalf("%v lists requests %+v, want one", tv.Key, tv.Requests)
	}
	return tv.Requests[0]
}

func noticeTexts(v *View) []string {
	var out []string
	for _, n := range v.Notices() {
		out = append(out, n.Text)
	}
	return out
}

func warnAnswer(p *fakePort, request string) {
	link := p.link("local")
	p.event(link, "t1", "warning", map[string]string{
		"threadId": "t1", "requestId": request, "message": "invalid text: answers.q1.answers[0]: disallowed_control",
		"reason": "disallowed_control", "field": "answers.q1.answers[0]",
	})
}

func expectCorrections(t *testing.T, p *fakePort, want ...string) {
	t.Helper()
	var got []string
	for _, call := range p.calls(methodRespond) {
		c := call.params.(correction)
		got = append(got, c.request+" "+string(c.result.(jsontext.Value)))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("corrections %q, want %q", got, want)
	}
}

func TestCorrectionWarningReopensTheAnswerUntilTheRequestResolves(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		replies := p.request(link, p.next(link), "t1", "req-1")
		key := RequestKey{Thread: localThread, Request: "req-1"}
		synctest.Wait()
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(badAnswer)})
		expectAnswer(t, replies, badAnswer)
		warnAnswer(p, "req-1")
		warnAnswer(p, "req-resolved-earlier")
		tv := threadView(t, p, localThread)
		if rq := onlyRequest(t, tv); !correctable(rq) || tv.Warning != "" {
			t.Fatalf("after the warning the request is %+v and the thread warning %q", rq, tv.Warning)
		}
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(goodAnswer)})
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(badAnswer)})
		tv = threadView(t, p, localThread)
		expectCorrections(t, p, "req-1 "+goodAnswer)
		if rq := onlyRequest(t, tv); !rq.Answered || rq.Actionable || rq.Warning != nil {
			t.Fatalf("after the correction the request is %+v", rq)
		}
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: "req-1", Resolution: resolutionAnswered})
		tv = threadView(t, p, localThread)
		want := []ResolvedRequest{{Key: key, Method: "item/commandExecution/requestApproval", Resolution: resolutionAnswered, AnsweredHere: true}}
		if !slices.Equal(tv.Resolved, want) || len(tv.Requests) != 0 || len(settled(p).Notices()) != 1 {
			t.Fatalf("after resolution: requests %+v, resolved %+v, notices %q", tv.Requests, tv.Resolved, noticeTexts(settled(p)))
		}
	})
}

func correctable(rq RequestView) bool {
	return !rq.Answered && rq.Actionable && rq.Warning != nil && rq.Warning.Field == "answers.q1.answers[0]"
}

func expectRefusedReplies(t *testing.T, all ...<-chan answer) {
	t.Helper()
	for _, replies := range all {
		if got := <-replies; got.err == nil {
			t.Fatalf("a request resolved elsewhere was answered with %v, %v", got.result, got.err)
		}
	}
}

func TestResolutionsFromElsewhereAnnounceThemselvesAndCancelTheWait(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		other := p.request(link, p.next(link), "t1", "req-other")
		late := p.request(link, p.next(link), "t1", "req-late")
		declined := p.request(link, p.next(link), "t1", "req-declined")
		cancelled := p.request(link, p.next(link), "t1", "req-cancelled")
		interrupted := p.request(link, p.next(link), "t1", "req-interrupted")
		synctest.Wait()
		for _, r := range [][2]string{{"req-other", "answered"}, {"req-late", "timedOut"}, {"req-declined", "declined"}, {"req-cancelled", "cancelled"}, {"req-interrupted", "interrupted"}} {
			p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: r[0], Resolution: r[1]})
		}
		v := settled(p)
		want := []string{
			"Another client answered a request on local", "Request timed out", "Another client declined a request on local",
			"Another client cancelled a request on local", "An interrupt closed a request on local",
		}
		got := noticeTexts(v)
		if !slices.Equal(got, want) {
			t.Fatalf("notices %q, want %q", got, want)
		}
		for _, n := range v.Notices() {
			if n.Tone != NoticeStatus || n.Endpoint != "local" || n.Thread != "t1" {
				t.Fatalf("notice %+v, want a status notice for t1 on local", n)
			}
		}
		expectRefusedReplies(t, other, late, declined, cancelled, interrupted)
	})
}

func TestChildRequestsShowInTheOpenParentAndAnswerThroughIt(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		p.event(link, "t1", "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: "t1", ChildID: "child-1"})
		replies := p.request(link, p.next(link), "child-1", "req-child")
		tv := threadView(t, p, localThread)
		rq := onlyRequest(t, tv)
		child := RequestKey{Thread: ThreadKey{Endpoint: "local", Thread: "child-1"}, Request: "req-child"}
		if rq.Key != child || !rq.Actionable {
			t.Fatalf("the parent lists %+v, want the actionable child request %v", rq, child)
		}
		p.owner.Submit(Answer{Request: child, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, replies, `{"decision":"accept"}`)
	})
}

func TestRequestAnsweredBeforeTheTransportWaitsStillReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, t.TempDir(), func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			synctest.Wait()
			link := p.link("local")
			header := requestHeader(p, link, p.next(link), "t1", "req-early")
			out := make(chan answer, 1)
			go func() {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				result, err := p.owner.Requested(ctx, link, rpc.MethodRequest, header)
				out <- answer{result: result, err: err}
			}()
			synctest.Wait()
			p.owner.Submit(Answer{Request: RequestKey{Thread: localThread, Request: "req-early"}, Result: jsontext.Value(`{"decision":"accept"}`)})
			expectAnswer(t, out, `{"decision":"accept"}`)
		})
	})
}

func expectCancelledAt(t *testing.T, stopped <-chan error, began time.Time) {
	t.Helper()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) || time.Since(began) != 0 {
			t.Fatalf("the details read ended with %v after %v, want a cancel at the resolution", err, time.Since(began))
		}
	default:
		t.Fatal("the details read of a resolved request is still running")
	}
}

func TestResolutionWhileTheDetailsLoadCancelsTheirRead(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		stopped := make(chan error, 1)
		p.handle(methodDetails, func(ctx context.Context, _ portCall) (any, error) {
			<-ctx.Done()
			stopped <- ctx.Err()
			return nil, ctx.Err()
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		began := time.Now()
		replies := p.request(link, p.next(link), "t1", "req-1")
		if rq := onlyRequest(t, threadView(t, p, localThread)); !rq.Loading || rq.Actionable {
			t.Fatalf("while its details load the request is %+v, want loading and not actionable", rq)
		}
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: "req-1", Resolution: resolutionTimedOut})
		synctest.Wait()
		expectCancelledAt(t, stopped, began)
		if got := <-replies; got.err == nil {
			t.Fatalf("the resolved request was answered with %v", got.result)
		}
		if tv := threadView(t, p, localThread); len(tv.Requests) != 0 || len(p.calls(methodDetails)) != 1 {
			t.Fatalf("after the resolution: requests %+v and %d details reads, want none and one", tv.Requests, len(p.calls(methodDetails)))
		}
	})
}

func TestLateAnswersNeitherReplyAgainNorBringTheRequestBack(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		replies := p.request(link, p.next(link), "t1", "req-1")
		key := RequestKey{Thread: localThread, Request: "req-1"}
		synctest.Wait()
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, replies, `{"decision":"accept"}`)
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(`{"decision":"decline"}`)})
		tv := threadView(t, p, localThread)
		if rq := onlyRequest(t, tv); !rq.Answered || rq.Actionable {
			t.Fatalf("after a second answer the request is %+v, want answered and not actionable", rq)
		}
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: "req-1", Resolution: resolutionAnswered})
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(`{"decision":"decline"}`)})
		tv = threadView(t, p, localThread)
		want := []string{"This request is no longer waiting for an answer", "This request can no longer be answered from here"}
		if got := noticeTexts(settled(p)); !slices.Equal(got, want) || len(tv.Requests) != 0 {
			t.Fatalf("late answers left requests %+v and notices %q, want no request and %q", tv.Requests, got, want)
		}
		resolved := []ResolvedRequest{{Key: key, Method: "item/commandExecution/requestApproval", Resolution: resolutionAnswered, AnsweredHere: true}}
		if !slices.Equal(tv.Resolved, resolved) {
			t.Fatalf("late answers left resolutions %+v, want %+v", tv.Resolved, resolved)
		}
		expectUnanswered(t, replies)
		expectCorrections(t, p)
	})
}

func expectFirstDeliveryAnswered(t *testing.T, first, again <-chan answer) {
	t.Helper()
	select {
	case got := <-again:
		if got.result != nil {
			t.Fatalf("the repeated delivery was answered a second time with %v", got.result)
		}
	default:
	}
	select {
	case got := <-first:
		if raw, ok := got.result.(jsontext.Value); got.err != nil || !ok || string(raw) != `{"decision":"accept"}` {
			t.Fatalf("the first delivery was answered with %v, %v; want the accept", got.result, got.err)
		}
	default:
		t.Fatal("the first delivery lost its answer to the repeated one")
	}
}

func TestRepeatedRequestIdentifierIsOneCardOnItsConnectionAndAnotherOnASecondEndpoint(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		boxThread := ThreadKey{Endpoint: "box", Thread: "t1"}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w1", Thread: boxThread})
		synctest.Wait()
		local, box := p.link("local"), p.link("box")
		first := p.request(local, p.next(local), "t1", "req-1")
		again := p.request(local, p.next(local), "t1", "req-1")
		other := p.request(box, p.next(box), "t1", "req-1")
		expectResyncs(t, p, "a repeated request identifier", 0, 0)
		mine := onlyRequest(t, threadView(t, p, localThread))
		theirs := onlyRequest(t, threadView(t, p, boxThread))
		localKey, boxKey := RequestKey{Thread: localThread, Request: "req-1"}, RequestKey{Thread: boxThread, Request: "req-1"}
		if mine.Key != localKey || theirs.Key != boxKey || !mine.Actionable || !theirs.Actionable {
			t.Fatalf("cards %+v and %+v, want one actionable req-1 on each endpoint", mine, theirs)
		}
		if got := len(p.calls(methodDetails)); got != 2 {
			t.Fatalf("%d details reads, want one for each endpoint", got)
		}
		p.owner.Submit(Answer{Request: localKey, Result: jsontext.Value(`{"decision":"accept"}`)})
		synctest.Wait()
		expectFirstDeliveryAnswered(t, first, again)
		theirs = onlyRequest(t, threadView(t, p, boxThread))
		if theirs.Answered || !theirs.Actionable {
			t.Fatalf("the answer on local changed the box card to %+v", theirs)
		}
		expectUnanswered(t, other)
		p.owner.Submit(Answer{Request: boxKey, Result: jsontext.Value(`{"decision":"decline"}`)})
		expectAnswer(t, other, `{"decision":"decline"}`)
	})
}

func actionable(views ...*ThreadView) []RequestKey {
	var out []RequestKey
	for _, tv := range views {
		for _, rq := range tv.Requests {
			if rq.Actionable {
				out = append(out, rq.Key)
			}
		}
	}
	return out
}

func TestChildRequestWithParentAndChildOpenInTwoWindowsIsOneCardAndOneUpdate(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		childThread := ThreadKey{Endpoint: "local", Thread: "child-1"}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		p.event(link, "t1", "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: "t1", ChildID: "child-1"})
		p.owner.Submit(OpenView{Window: "w2", Thread: childThread})
		synctest.Wait()
		parent, child := threadView(t, p, localThread), threadView(t, p, childThread)
		at := p.next(link)
		replies := p.request(link, at, "child-1", "req-child")
		parentAfter, childAfter := threadView(t, p, localThread), threadView(t, p, childThread)
		key := RequestKey{Thread: childThread, Request: "req-child"}
		if got := actionable(parentAfter, childAfter); !slices.Equal(got, []RequestKey{key}) {
			t.Fatalf("parent and child list actionable requests %v, want only %v", got, key)
		}
		updated := 0
		for _, pair := range [][2]*ThreadView{{parent, parentAfter}, {child, childAfter}} {
			if pair[1].Applied != pair[0].Applied {
				updated++
				if pair[1].Applied != at {
					t.Fatalf("%v applied up to %d, want the request ordinal %d", pair[1].Key, pair[1].Applied, at)
				}
			}
		}
		if updated != 1 || len(p.calls(methodDetails)) != 1 {
			t.Fatalf("the child request updated %d projections and made %d details reads, want one of each", updated, len(p.calls(methodDetails)))
		}
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, replies, `{"decision":"accept"}`)
	})
}

func TestEqualParentIdsOnTwoEndpointsKeepTheirOwnChildLinks(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		boxThread := ThreadKey{Endpoint: "box", Thread: "t1"}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w1", Thread: boxThread})
		synctest.Wait()
		local, box := p.link("local"), p.link("box")
		p.event(local, "t1", "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: "t1", ChildID: "child-local", Cwd: "/local"})
		p.event(box, "t1", "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: "t1", ChildID: "child-box", Cwd: "/box"})
		mine, theirs := threadView(t, p, localThread), threadView(t, p, boxThread)
		if want := []Child{{Thread: ThreadKey{Endpoint: "local", Thread: "child-local"}, Cwd: "/local"}}; !slices.Equal(mine.Children, want) {
			t.Fatalf("local t1 children %+v, want %+v", mine.Children, want)
		}
		if want := []Child{{Thread: ThreadKey{Endpoint: "box", Thread: "child-box"}, Cwd: "/box"}}; !slices.Equal(theirs.Children, want) {
			t.Fatalf("box t1 children %+v, want %+v", theirs.Children, want)
		}
		stray := p.request(box, p.next(box), "child-local", "req-stray")
		owned := p.request(local, p.next(local), "child-local", "req-owned")
		mine, theirs = threadView(t, p, localThread), threadView(t, p, boxThread)
		key := RequestKey{Thread: ThreadKey{Endpoint: "local", Thread: "child-local"}, Request: "req-owned"}
		if got := actionable(mine); !slices.Equal(got, []RequestKey{key}) || len(theirs.Requests) != 0 {
			t.Fatalf("local t1 lists %v and box t1 lists %+v; want only %v on local", got, theirs.Requests, key)
		}
		p.owner.Submit(Answer{Request: key, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, owned, `{"decision":"accept"}`)
		expectUnanswered(t, stray)
	})
}
