package state

import (
	"encoding/json/jsontext"
	"errors"
	"slices"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

type reply struct {
	result jsontext.Value
	err    error
}

type responder struct {
	thread    string
	arrival   uint64
	ordinal   uint64
	at        time.Time
	wait      *awaitMsg
	held      *reply
	parked    *request
	answered  bool
	detached  bool
	unclaimed bool
}

func (ep *endpointState) connectedOn(link client.Link) bool {
	return ep.live && ep.link == link
}

func (ep *endpointState) delivery(thread, id string) *responder {
	to := ep.responders[id]
	if to == nil || to.thread != thread {
		return nil
	}
	return to
}

func (ep *endpointState) recipient(thread string, r *request) *responder {
	to := ep.delivery(thread, r.id)
	if to == nil || to.arrival != r.arrival {
		return nil
	}
	return to
}

func (to *responder) recordReceipt(r *request) {
	if r.receivedAt.Before(to.at) {
		to.at = r.receivedAt
	} else {
		r.receivedAt = to.at
	}
}

func (m *machine) trackRequest(ep *endpointState, ts *threadState, e envelope) *responder {
	id := e.request.id
	to := ep.responders[id]
	if to != nil {
		if to.thread != e.thread {
			return nil
		}
		m.touchEndpoint(ep)
		return to
	}
	if !ep.acceptsDelivery(ts, e.thread, e.at) {
		return nil
	}
	to = m.newResponder(ep, ts, e)
	if to == nil {
		return nil
	}
	ep.responders[id] = to
	to.unclaimed = ts == nil
	m.touchEndpoint(ep)
	return to
}

func (m *machine) newResponder(ep *endpointState, ts *threadState, e envelope) *responder {
	id := e.request.id
	key := RequestKey{Thread: ThreadKey{Endpoint: ep.id, Thread: e.thread}, Request: id}
	to := &responder{thread: e.thread, arrival: m.arrivals[key], ordinal: e.first, at: e.at}
	if ts != nil && ts.proj != nil && ts.proj.stream == ep.stream {
		if r := ts.proj.deliveredRequest(key, to.arrival); r != nil {
			to.recordReceipt(r)
		} else if ts.key.Thread == e.thread && e.last <= ts.proj.cut {
			return nil
		}
	}
	if to.arrival == 0 {
		to.arrival = m.next()
	}
	return to
}

func (msg awaitMsg) canceled() bool {
	select {
	case <-msg.done:
		return true
	default:
		return false
	}
}

func (m *machine) correctDelivery(ep *endpointState, e envelope) bool {
	note, err := decode[rpc.WarningNotification](e.params)
	if err != nil || note.RequestID == "" {
		return false
	}
	to := ep.delivery(e.thread, note.RequestID)
	if to == nil {
		return true
	}
	if to.parked != nil {
		to.parked.correct(note)
		return true
	}
	key := RequestKey{
		Thread:  ThreadKey{Endpoint: ep.id, Thread: e.thread},
		Request: note.RequestID,
	}
	if _, holder, r := m.pendingRequest(key); r != nil && r.arrival == to.arrival {
		r.correct(note)
		m.touch(holder)
	}
	return true
}

func (m *machine) answer(to *responder, r reply) {
	to.answered = true
	if to.wait == nil || to.wait.canceled() {
		to.held = &r
		return
	}
	m.emit(replyEffect{to: to.wait.waiter, reply: r})
	to.wait, to.held = nil, nil
}

func (m *machine) bind(to *responder, msg awaitMsg) {
	if to == nil || to.answered && to.held == nil || to.wait != nil && !to.wait.canceled() {
		m.emit(replyEffect{to: msg.waiter, reply: reply{err: rpc.ErrResponded}})
		return
	}
	if to.wait != nil {
		m.emit(replyEffect{to: to.wait.waiter, reply: reply{err: rpc.ErrResponded}})
	}
	to.wait, to.detached = &msg, msg.canceled()
	if to.held != nil {
		m.answer(to, *to.held)
	}
}

func (msg waiterCanceled) apply(m *machine) {
	ep := m.endpoints[msg.link.Endpoint]
	if ep == nil || !ep.connectedOn(msg.link) {
		return
	}
	to := ep.responders[msg.request]
	if to == nil || to.wait == nil || to.wait.waiter != msg.waiter {
		return
	}
	m.emit(replyEffect{to: msg.waiter, reply: reply{err: msg.err}})
	to.wait = nil
	if errors.Is(msg.err, rpc.ErrResponded) {
		to.detached = true
		m.touchEndpoint(ep)
		return
	}
	m.dropResponder(ep, msg.request)
	delete(m.arrivals, RequestKey{Thread: ThreadKey{Endpoint: ep.id, Thread: to.thread}, Request: msg.request})
	for _, ts := range ep.threads {
		m.withdraw(ts, to.thread, msg.request)
	}
}

func (m *machine) dropResponder(ep *endpointState, id string) {
	to := ep.responders[id]
	delete(ep.responders, id)
	if to.wait != nil {
		m.emit(replyEffect{to: to.wait.waiter, reply: reply{err: rpc.ErrResponded}})
	}
	m.touchEndpoint(ep)
}

func (m *machine) abandonResponders(ep *endpointState) {
	for id := range ep.responders {
		m.dropResponder(ep, id)
	}
	m.releaseArrivals(ep, "")
}

func (m *machine) releaseUnclaimed(ep *endpointState) {
	for id, to := range ep.responders {
		if !to.unclaimed {
			continue
		}
		target := ep.requestThread(to.thread)
		if !ep.acceptsDelivery(target, to.thread, to.at) {
			m.dropResponder(ep, id)
			continue
		}
		to.unclaimed = target == nil
	}
}

func (m *machine) releaseRequests(ep *endpointState, closed *threadState) {
	for id, to := range ep.responders {
		if to.thread == closed.key.Thread {
			m.dropResponder(ep, id)
		}
	}
	for _, ts := range ep.threads {
		ts.closeRoute(closed)
		m.withdraw(ts, closed.key.Thread, "")
	}
	m.releaseUnclaimed(ep)
	m.releaseArrivals(ep, closed.key.Thread)
	if closed.proj != nil {
		for _, rq := range closed.proj.requests {
			m.transferRequest(ep, closed, rq)
		}
	}
}

func (ts *threadState) closeRoute(closed *threadState) {
	if closed.watchesChild(ts.key.Thread) {
		if since := closed.since(ts.key.Thread); since.Before(ts.subscribedAt) {
			ts.subscribedAt = since
		}
	}
	if ts.watchesChild(closed.key.Thread) {
		if ts.childSince == nil {
			ts.childSince = map[string]time.Time{}
		}
		ts.childSince[closed.key.Thread] = time.Now()
	}
}

func (m *machine) releaseArrivals(ep *endpointState, closed string) {
	for key := range m.arrivals {
		if key.Thread.Endpoint != ep.id {
			continue
		}
		thread := key.Thread.Thread
		if thread == closed || ep.delivery(thread, key.Request) == nil && ep.threads[thread] == nil {
			delete(m.arrivals, key)
		}
	}
}

func (m *machine) withdraw(ts *threadState, thread, id string) {
	matches := func(owner, request string) bool { return owner == thread && (id == "" || id == request) }
	withdrawn := func(e envelope) bool { return e.request != nil && matches(e.thread, e.request.id) }
	ts.queue = slices.DeleteFunc(ts.queue, withdrawn)
	ts.cut.held = slices.DeleteFunc(ts.cut.held, func(e envelope) bool {
		if !withdrawn(e) {
			return false
		}
		ts.cut.bytes -= e.size()
		return true
	})
	if ts.proj == nil {
		return
	}
	before := len(ts.proj.requests)
	ts.proj.requests = slices.DeleteFunc(ts.proj.requests, func(r *request) bool {
		if !matches(r.owner(ts.key.Thread), r.id) {
			return false
		}
		m.cancelCall(r.read)
		return true
	})
	if len(ts.proj.requests) != before {
		m.touch(ts)
	}
}

func (m *machine) takePresentation(ep *endpointState, source *threadState, r *request) *request {
	for _, ts := range ep.threads {
		if ts == source || ts.proj == nil || ts.proj.stream != ep.stream {
			continue
		}
		old := ts.proj.request(r.id)
		if old == nil || old.owner(ts.key.Thread) != source.key.Thread {
			continue
		}
		m.withdraw(ts, source.key.Thread, r.id)
		old.read = 0
		return old
	}
	to := ep.delivery(source.key.Thread, r.id)
	if to == nil {
		return nil
	}
	old := to.parked
	to.parked = nil
	return old
}

func (m *machine) reconcileRequests(ep *endpointState, ts *threadState, previous *projection) {
	if previous != nil && previous.stream == ep.stream {
		ts.proj.retainQuestions(previous, ts.key, m.arrivals)
		for _, r := range previous.requests {
			thread := r.owner(ts.key.Thread)
			if thread != ts.key.Thread && ep.recipient(thread, r) != nil {
				ts.proj.requests = append(ts.proj.requests, r)
				continue
			}
			if ts.proj.request(r.id) != r {
				m.cancelCall(r.read)
			}
		}
	}
	m.pruneSenders(ep, ts)
	m.pruneReceipts(ep, ts)
}

func (m *machine) pruneSenders(ep *endpointState, ts *threadState) {
	for id, to := range ep.responders {
		if to.thread != ts.key.Thread || to.ordinal > ts.proj.cut || ts.proj.request(id) != nil {
			continue
		}
		if _, holder, _ := m.pendingRequest(RequestKey{Thread: ts.key, Request: id}); holder == nil {
			m.dropResponder(ep, id)
		}
	}
}

func (m *machine) pruneReceipts(ep *endpointState, ts *threadState) {
	for key := range m.arrivals {
		if key.Thread == ts.key && ep.delivery(ts.key.Thread, key.Request) == nil && ts.proj.request(key.Request) == nil {
			delete(m.arrivals, key)
		}
	}
	for child := range ts.childSince {
		if !ts.watchesChild(child) {
			delete(ts.childSince, child)
		}
	}
}

func (m *machine) transferRequest(ep *endpointState, closed *threadState, rq *request) {
	m.cancelCall(rq.read)
	thread := rq.owner(closed.key.Thread)
	to := ep.recipient(thread, rq)
	if to == nil {
		return
	}
	rq.read = 0
	ts := ep.requestThread(thread)
	if ts == nil || ts.proj == nil {
		to.parked = rq
		return
	}
	if ts.proj.request(rq.id) != nil {
		return
	}
	ts.proj.requests = append(ts.proj.requests, rq)
	m.loadDetails(ep, ts)
}
