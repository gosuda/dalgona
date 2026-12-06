package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type historyServer struct {
	mu     sync.Mutex
	live   map[string]bool
	serial int
	asked  []string
}

func (s *historyServer) open(_ context.Context, call portCall) (any, error) {
	params := call.params.(openParams)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, params.ReplaceHistoryID)
	if params.ReplaceHistoryID != "" && !s.live[params.ReplaceHistoryID] {
		return nil, rpc.NativeKind(rpc.ErrorExpired)
	}
	delete(s.live, params.ReplaceHistoryID)
	s.serial++
	id := fmt.Sprintf("h%d", s.serial)
	s.live[id] = true
	return rpc.HistorySnapshot{
		HistoryID: id, Thread: rpc.Thread{ID: params.ThreadID}, PathRevision: "path", StreamID: streamOf(call.link),
		CutOrdinal: "0", PendingRequests: []rpc.PendingRequest{},
	}, nil
}

func (s *historyServer) page(_ context.Context, call portCall) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live[call.params.(pageParams).HistoryID] {
		return nil, rpc.NativeKind(rpc.ErrorExpired)
	}
	return rpc.HistoryPage{Turns: []rpc.HistoryTurn{}, PathRevision: "path"}, nil
}

func (s *historyServer) expire() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.live)
	return slices.Clone(s.asked)
}

func TestExpiredSnapshotHandleIsReplacedByAFreshOpen(t *testing.T) {
	triggers := map[string]func(p *fakePort){
		"lease read": func(*fakePort) { time.Sleep(leaseInterval + time.Second) },
		"refresh":    func(p *fakePort) { p.owner.Submit(Refresh{Thread: localThread}) },
	}
	for name, trigger := range triggers {
		t.Run(name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				s := &historyServer{live: map[string]bool{}}
				p.handle(methodOpen, s.open)
				p.handle(methodPage, s.page)
				p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
				synctest.Wait()
				s.expire()
				trigger(p)
				tv := threadView(t, p, localThread)
				s.mu.Lock()
				asked := slices.Clone(s.asked)
				s.mu.Unlock()
				if !slices.Equal(asked, []string{"", "h1", ""}) || tv.HistoryID != "h2" || tv.Err != nil || !tv.Live {
					t.Fatalf("opens replaced %q and left history %q err %v live %v, want a fresh open after the expired replacement", asked, tv.HistoryID, tv.Err, tv.Live)
				}
				p.owner.Submit(Refresh{Thread: localThread})
				tv = threadView(t, p, localThread)
				s.mu.Lock()
				asked = slices.Clone(s.asked)
				s.mu.Unlock()
				if !slices.Equal(asked, []string{"", "h1", "", "h2"}) || tv.HistoryID != "h3" || tv.Err != nil {
					t.Fatalf("a refresh of the fresh snapshot replaced %q and left history %q err %v", asked, tv.HistoryID, tv.Err)
				}
			})
		})
	}
}

func TestExpiredLiveReferenceIsReadAgainThroughAFreshSnapshot(t *testing.T) {
	w, d, key := openedSubscribed(t, 37)
	w.settle()
	th := d.threads[key.Thread]
	w.startTurn(d, th)
	w.startItem(d, th)
	w.deltas(d, th, "kept body")
	w.completeItem(d, th)
	w.settle()
	item := onlyItem(t, w, key)
	live, _ := fieldRef(item, "text")
	if live.Source.Kind != "live" {
		t.Fatalf("the completed live item references %+v, want a live source", live)
	}
	w.expired[live.ContentID] = true
	replacements := w.seen.replacements
	w.handle(ReadContent{Thread: key, Item: item.Key, ContentID: live.ContentID})
	w.settle()
	frozen, _ := fieldRef(onlyItem(t, w, key), "text")
	if w.resyncs != 0 || w.seen.replacements != replacements+1 || frozen.Source.Kind != "snapshot" {
		t.Fatalf("after the expired read: %d resyncs, %d replacement snapshots, reference %+v", w.resyncs, w.seen.replacements-replacements, frozen)
	}
	page := ContentKey{Item: item.Key, ContentID: frozen.ContentID}
	w.handle(ReadContent{Thread: key, Item: page.Item, ContentID: page.ContentID})
	w.settle()
	tv, _ := w.m.view().Thread(key)
	if loaded, ok := tv.Content(page); !ok || loaded.Err != nil || string(loaded.Data) != "kept body" {
		t.Fatalf("the frozen source read %q (%v, %v)", loaded.Data, ok, loaded.Err)
	}
}

func TestAFailedOlderPageLeavesTheOpenThreadOpen(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		s := &historyServer{live: map[string]bool{}}
		p.handle(methodOpen, s.open)
		p.handle(methodPage, func(context.Context, portCall) (any, error) { return nil, errors.New("history read timed out") })
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		tv := threadView(t, p, localThread)
		if tv.Err != nil || tv.HistoryID != "h1" {
			t.Fatalf("a failed older page set the open error %v on history %q, want the thread open with no open error", tv.Err, tv.HistoryID)
		}
		if tv.OlderErr == nil || tv.LoadingOlder || tv.HistoryComplete {
			t.Fatalf("older error %v loading %v complete %v, want the page failure kept apart from the open", tv.OlderErr, tv.LoadingOlder, tv.HistoryComplete)
		}
		p.handle(methodPage, s.page)
		p.owner.Submit(LoadOlder{Thread: localThread})
		if tv = threadView(t, p, localThread); tv.OlderErr != nil || tv.Err != nil || !tv.HistoryComplete {
			t.Fatalf("a later page left older error %v open error %v complete %v", tv.OlderErr, tv.Err, tv.HistoryComplete)
		}
	})
}
