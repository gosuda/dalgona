package state

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func untilLost(ctx context.Context, call portCall) (any, error) {
	<-ctx.Done()
	return nil, &rpc.UnknownOutcomeError{Method: call.method, OperationID: call.op.OperationID, Cause: ctx.Err()}
}

func rename(p *fakePort, link client.Link, name string) {
	p.event(link, "t1", "thread/name/updated", rpc.ThreadNameUpdatedNotification{ThreadID: "t1", ThreadName: name})
}

func holdFirstSnapshot(p *fakePort) {
	p.handle(methodOpen, func(ctx context.Context, call portCall) (any, error) {
		if call.link.Endpoint == "local" && call.link.Generation == 1 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return p.standard(ctx, call)
	})
}

func expectResyncs(t *testing.T, p *fakePort, step string, local, box int) {
	t.Helper()
	synctest.Wait()
	if got := [2]int{p.tally(p.disconnects, "local"), p.tally(p.disconnects, "box")}; got != [2]int{local, box} {
		t.Fatalf("%s: local and box were resynchronized %v times, want %v", step, got, [2]int{local, box})
	}
}

func expectFreshAfterOverflow(t *testing.T, p *fakePort) *View {
	t.Helper()
	v := settled(p)
	tv, _ := v.Thread(localThread)
	if tv == nil || !tv.Live || tv.Thread.Name != "" || tv.Applied != 0 || len(p.calls(methodOpen)) != 3 {
		t.Fatalf("after the overflow the view is %+v after %d snapshot opens, want a fresh empty snapshot from the third open", tv, len(p.calls(methodOpen)))
	}
	notices := v.Notices()
	if len(notices) != 1 || notices[0].Endpoint != "local" || !strings.Contains(notices[0].Text, "mailbox is full") {
		t.Fatalf("the overflow showed %+v, want one notice on local that names the full mailbox", notices)
	}
	return v
}

func TestMailboxOverflowResyncsOnlyItsEndpointAndKeepsMutationOutcomes(t *testing.T) {
	half := strings.Repeat("n", 4<<20)
	cases := []struct {
		name  string
		fits  []string
		over  string
		count int
	}{
		{"257 events", nil, "one too many", 256},
		{"8 MiB", []string{half}, half, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				box := ThreadKey{Endpoint: "box", Thread: "t1"}
				holdFirstSnapshot(p)
				p.handle(methodTurnStart, untilLost)
				p.handle(methodOperationRead, func(context.Context, portCall) (any, error) {
					return rpc.OperationRecord{State: "running", Method: methodTurnStart}, nil
				})
				openStreaming(p, box, "other")
				p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
				p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "ship it", Revision: 1}})
				expectMutation(t, settled(p), MutationDispatched)
				link := p.link("local")
				for i := range c.count {
					rename(p, link, fmt.Sprintf("held %d", i))
				}
				for _, name := range c.fits {
					rename(p, link, name)
				}
				expectResyncs(t, p, "at the bound", 0, 0)
				rename(p, link, c.over)
				expectResyncs(t, p, "past the bound", 1, 0)
				v := expectFreshAfterOverflow(t, p)
				if mu := expectMutation(t, v, MutationUnknown); mu.Payload.Text != "ship it" || len(p.calls(methodTurnStart)) != 1 {
					t.Fatalf("the pending send became %+v after %d turn/start calls", mu, len(p.calls(methodTurnStart)))
				}
				p.event(p.link("box"), "t1", "item/agentMessage/delta", deltaNote{TurnID: "turn-1", ItemID: "item-1", Delta: " more"})
				expectTail(t, threadView(t, p, box), "other more")
				expectResyncs(t, p, "after the other endpoint streamed", 1, 0)
			})
		})
	}
}

func TestLiveQueueBehindASpilledEventHoldsAtMostEightMiB(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodContent, func(ctx context.Context, _ portCall) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		spilled := rpc.EventParams{
			StreamID: streamOf(link), FirstOrdinal: "1", LastOrdinal: "1", ThreadID: "t1", Method: "item/completed",
			ParamsContent: &rpc.ContentReference{Source: rpc.ContentSource{Kind: "live", StreamID: streamOf(link)}, ContentID: "c1", Field: "params", Encoding: "json", Total: "2", Digest: strings.Repeat("0", 64)},
		}
		p.next(link)
		p.owner.Notified(link, rpc.MethodEvent, mustJSON(t, spilled))
		third := strings.Repeat("n", 3<<20)
		rename(p, link, third)
		rename(p, link, third)
		expectResyncs(t, p, "six of eight MiB queued", 0, 0)
		rename(p, link, third)
		expectResyncs(t, p, "nine of eight MiB queued", 1, 0)
	})
}

func expectEveryThreadLive(t *testing.T, v *View) {
	t.Helper()
	for _, key := range v.Threads() {
		if tv, _ := v.Thread(key); !tv.Live {
			t.Fatalf("%v stopped being live when the ninth thread was refused", key)
		}
	}
}

func TestNinthThreadIsRefusedAtTheDefaultLimitAndEightViewsStayAttached(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		windows := map[WindowID][]ThreadKey{}
		for i := range 8 {
			window := WindowID([]string{"w1", "w2"}[i%2])
			key := ThreadKey{Endpoint: "local", Thread: fmt.Sprintf("t%d", i+1)}
			windows[window] = append(windows[window], key)
			p.owner.Submit(OpenView{Window: window, Thread: key})
			synctest.Wait()
		}
		ninth := ThreadKey{Endpoint: "local", Thread: "t9"}
		p.owner.Submit(OpenView{Window: "w1", Thread: ninth})
		v := settled(p)
		want := []WindowView{{ID: "w1", Threads: windows["w1"]}, {ID: "w2", Threads: windows["w2"]}}
		if _, shown := v.Thread(ninth); shown || !sameWindows(v.Windows(), want) || len(v.Threads()) != 8 {
			t.Fatalf("the ninth thread is shown=%v beside windows %+v, want only %+v", shown, v.Windows(), want)
		}
		expectEveryThreadLive(t, v)
		text := []string{"local already shows 8 threads; close one before opening another"}
		if got := noticeTexts(v); !slices.Equal(got, text) || v.Notices()[0].Thread != "t9" {
			t.Fatalf("the refusal showed %+v, want %q for t9", v.Notices(), text)
		}
		if opens, closes := len(p.calls(methodOpen)), len(p.calls(methodUnsubscribe))+len(p.calls(methodClose)); opens != 8 || closes != 0 {
			t.Fatalf("the ninth open made %d snapshot opens and %d releases, want 8 and 0", opens, closes)
		}
	})
}
