package state

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func queued(v *View, key DraftKey) []string {
	out := []string{}
	for _, f := range v.FollowUps(key) {
		out = append(out, f.Text)
	}
	return out
}

func followUpID(t *testing.T, v *View, key DraftKey, text string) uint64 {
	t.Helper()
	for _, f := range v.FollowUps(key) {
		if f.Text == text {
			return f.ID
		}
	}
	t.Fatalf("%v queues %q, want %q among them", key, queued(v, key), text)
	return 0
}

const queueFull = "The follow-up queue is full (32 messages or 256 KiB)"

func enqueueRepeated(p *fakePort, key DraftKey, n int) {
	for i := range n {
		p.owner.Submit(Enqueue{Key: key, Draft: Draft{Text: "m", Revision: uint64(i + 1)}})
	}
}

func TestFollowUpQueueHoldsThirtyTwoItemsAnd256KiBAndKeepsTheRefusedDraft(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		enqueueRepeated(p, localDraft, 32)
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "one too many", Revision: 33}})
		v := settled(p)
		if len(v.FollowUps(localDraft)) != 32 || v.Draft(localDraft).Text != "one too many" || !slices.Equal(noticeTexts(v), []string{queueFull}) {
			t.Fatalf("the 33rd item left %d queued, draft %q, notices %q", len(v.FollowUps(localDraft)), v.Draft(localDraft).Text, noticeTexts(v))
		}
		p.owner.Submit(DismissNotice{ID: v.Notices()[0].ID})
		wide := DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
		p.owner.Submit(Enqueue{Key: wide, Draft: Draft{Text: strings.Repeat("a", 200<<10), Revision: 1}})
		p.owner.Submit(Enqueue{Key: wide, Draft: Draft{Attachments: []Attachment{{ID: "p", Kind: AttachmentText, Text: strings.Repeat("b", 56<<10)}}, Revision: 2}})
		v = settled(p)
		if len(v.FollowUps(wide)) != 2 || len(v.Notices()) != 0 {
			t.Fatalf("exactly 256 KiB queued %d items with notices %q, want both accepted", len(v.FollowUps(wide)), noticeTexts(v))
		}
		p.owner.Submit(Enqueue{Key: wide, Draft: Draft{Text: "x", Revision: 3}})
		v = settled(p)
		if len(v.FollowUps(wide)) != 2 || v.Draft(wide).Text != "x" || !slices.Equal(noticeTexts(v), []string{queueFull}) {
			t.Fatalf("one byte over 256 KiB left %d queued, draft %q, notices %q", len(v.FollowUps(wide)), v.Draft(wide).Text, noticeTexts(v))
		}
	})
}

func TestFollowUpEditRemoveAndDiscardTouchOnlyTheirKey(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		other := DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		for i, text := range []string{"a1", "a2", "a3"} {
			p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: text, Revision: uint64(i + 1)}})
		}
		p.owner.Submit(Enqueue{Key: other, Draft: Draft{Text: "b1", Revision: 1}})
		p.owner.Submit(Enqueue{Key: box, Draft: Draft{Text: "c1", Revision: 1}})
		expect := func(step string, mine []string, draft string) *View {
			t.Helper()
			v := settled(p)
			if !slices.Equal(queued(v, localDraft), mine) || !slices.Equal(queued(v, other), []string{"b1"}) || !slices.Equal(queued(v, box), []string{"c1"}) || v.Draft(localDraft).Text != draft {
				t.Fatalf("%s: queues %q %q %q with draft %q, want %q [b1] [c1] with draft %q", step, queued(v, localDraft), queued(v, other), queued(v, box), v.Draft(localDraft).Text, mine, draft)
			}
			return v
		}
		v := expect("enqueue", []string{"a1", "a2", "a3"}, "")
		p.owner.Submit(RemoveFollowUp{Key: other, ID: followUpID(t, v, localDraft, "a1")})
		p.owner.Submit(EditFollowUp{Key: box, ID: followUpID(t, v, localDraft, "a1")})
		expect("an id under another key", []string{"a1", "a2", "a3"}, "")
		p.owner.Submit(RemoveFollowUp{Key: localDraft, ID: followUpID(t, v, localDraft, "a2")})
		expect("remove", []string{"a1", "a3"}, "")
		p.owner.Submit(EditFollowUp{Key: localDraft, ID: followUpID(t, v, localDraft, "a1")})
		expect("edit", []string{"a3"}, "a1")
		p.owner.Submit(EditFollowUp{Key: localDraft, ID: followUpID(t, v, localDraft, "a3")})
		v = expect("edit into a used field", []string{"a3"}, "a1")
		if want := []string{"Clear the composer before restoring a message into it"}; !slices.Equal(noticeTexts(v), want) {
			t.Fatalf("editing into a used field showed %q, want %q", noticeTexts(v), want)
		}
		p.owner.Submit(DiscardFollowUps{Key: localDraft})
		expect("discard", []string{}, "a1")
	})
}

func startTexts(p *fakePort, endpoint client.EndpointID) []string {
	out := []string{}
	for _, call := range p.calls(methodTurnStart) {
		if call.link.Endpoint == endpoint {
			out = append(out, call.params.(rpc.TurnStartParams).Input[0].Text)
		}
	}
	return out
}

func TestReconnectKeepsItsEndpointQueueSendsTheHeadOnceAndLeavesTheOtherEndpoint(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		boxThread := ThreadKey{Endpoint: "box", Thread: "t1"}
		boxDraft := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		openStreaming(p, localThread, "busy")
		openStreaming(p, boxThread, "busy")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "a1", Revision: 1}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "a2", Revision: 2}})
		p.owner.Submit(Enqueue{Key: boxDraft, Draft: Draft{Text: "b1", Revision: 1}})
		p.lose("local", client.PhaseReconnecting)
		v := settled(p)
		if !slices.Equal(queued(v, localDraft), []string{"a1", "a2"}) || !slices.Equal(queued(v, boxDraft), []string{"b1"}) || len(p.calls(methodTurnStart)) != 0 {
			t.Fatalf("after the loss: queues %q %q with %d sends", queued(v, localDraft), queued(v, boxDraft), len(p.calls(methodTurnStart)))
		}
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		v = settled(p)
		if !slices.Equal(startTexts(p, "local"), []string{"a1"}) || !slices.Equal(queued(v, localDraft), []string{"a2"}) {
			t.Fatalf("after the reconnect local sent %q and queues %q, want [a1] sent once and [a2] queued", startTexts(p, "local"), queued(v, localDraft))
		}
		if len(startTexts(p, "box")) != 0 || !slices.Equal(queued(v, boxDraft), []string{"b1"}) {
			t.Fatalf("the reconnect of local made box send %q and queue %q", startTexts(p, "box"), queued(v, boxDraft))
		}
	})
}
