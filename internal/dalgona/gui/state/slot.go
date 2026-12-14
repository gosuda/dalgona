package state

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

const finishedSlotLimit = 64

type (
	CallID    string
	CallState uint8
)

const (
	CallRunning CallState = iota
	CallSucceeded
	CallFailed
	CallUnknown
)

type (
	SelectorWrite struct {
		Draft   DraftKey
		Setting string
		Done    chan error
	}
	Call struct {
		ID        CallID
		Endpoint  client.EndpointID
		Method    string
		Params    any
		Operation bool
		Selector  *SelectorWrite
	}
	CancelCall struct{ ID CallID }
	CallView   struct {
		ID            CallID
		Endpoint      client.EndpointID
		Generation    client.Generation
		State         CallState
		SelectorWrite bool
		Result        jsontext.Value
		Err           error
	}
	callSlot struct {
		view         CallView
		method       string
		params       any
		startSandbox string
		operation    string
		receipt      bool
		ticket       uint64
		dispatched   bool
		finished     uint64
		selector     *SelectorWrite
		setting      string
		queued       []*callSlot
		committed    *threadRole
	}
	threadRole struct {
		key           ThreadKey
		model, effort string
	}
	slotCall        struct{ id CallID }
	slotReceiptCall struct{ id CallID }
)

func (i Call) settingKey() string {
	switch p := i.Params.(type) {
	case rpc.PresetSetParams:
		if p.Scope == rpc.PresetScopeThread {
			return "role:" + p.ThreadID
		}
	case rpc.RoleSetParams:
		if p.Scope == rpc.PresetScopeThread && p.Role == rpc.PresetRoleDefault {
			return "role:" + p.ThreadID
		}
	}
	if i.Selector != nil {
		return i.Selector.Setting
	}
	if b, ok := i.Params.(interface{ SelectorSetting() string }); ok {
		return b.SelectorSetting()
	}
	return ""
}

func (s *callSlot) scope() string {
	if s.setting == "model_reasoning_effort" {
		return "model"
	}
	return s.setting
}

func (m *machine) queueSelector(next *callSlot) bool {
	for _, s := range m.slots {
		if s.view.Endpoint != next.view.Endpoint || s.scope() != next.scope() || s.finished != 0 {
			continue
		}
		s.queued = slices.DeleteFunc(s.queued, func(old *callSlot) bool {
			if old.setting != next.setting || old.method != next.method {
				return false
			}
			if old.selector != nil {
				close(old.selector.Done)
			} else {
				m.completeSlot(old, CallFailed, nil, fmt.Errorf("replaced by a newer choice"))
			}
			return true
		})
		s.queued = append(s.queued, next)
		return true
	}
	return false
}

func (i Call) apply(m *machine) {
	if s, ok := m.slots[i.ID]; ok && s.view.State == CallRunning {
		return
	}
	ep := m.endpoint(i.Endpoint)
	s := &callSlot{view: CallView{ID: i.ID, Endpoint: ep.id, State: CallRunning}, method: i.Method, params: i.Params, selector: i.Selector, setting: i.settingKey()}
	if source, ok := s.threadStartSource(); ok {
		s.startSandbox = m.meta[source].requestedSandbox
	}
	if i.Operation {
		s.operation = rpc.NewOperationID()
	}
	if s.setting != "" && m.queueSelector(s) {
		return
	}
	m.startSlot(ep, s)
}

func (m *machine) startSlot(ep *endpointState, s *callSlot) {
	m.slots[s.view.ID] = s
	if refusesSend(ep.phase) {
		m.finishSlot(s, CallFailed, nil, fmt.Errorf("%s is %s; reconnect first", m.label(ep.id), ep.phase))
		return
	}
	m.use(ep)
	if ep.live {
		m.dispatchSlot(ep, s)
	}
}

func (i CancelCall) apply(m *machine) {
	s, ok := m.slots[i.ID]
	if !ok || s.setting != "" && s.view.State == CallRunning {
		return
	}
	if s.operation == "" && s.ticket != 0 {
		m.emit(cancelEffect{ticket: s.ticket})
	}
	delete(m.slots, i.ID)
}

func (m *machine) dispatchSlot(ep *endpointState, s *callSlot) {
	s.view.Generation, s.dispatched = ep.link.Generation, true
	if s.operation == "" {
		s.ticket = m.call(ep, slotCall{id: s.view.ID}, s.method, s.params)
		return
	}
	s.receipt = slices.Contains(ep.caps.ReceiptMethods, s.method)
	link, params, receipt := ep.link, s.params, s.receipt
	op := rpc.Operation{Method: s.method, OperationID: s.operation, Endpoint: string(ep.id), Generation: uint64(link.Generation)}
	s.ticket = m.spawn(ep, slotCall{id: s.view.ID}, func(ticket uint64) effect {
		if receipt {
			return operationEffect{ticket: ticket, link: link, op: op, params: params, deadline: pageDeadline}
		}
		return callEffect{ticket: ticket, link: link, method: op.Method, params: params, deadline: pageDeadline}
	})
}

func (m *machine) dispatchSlots(ep *endpointState) {
	for _, id := range slices.Sorted(maps.Keys(m.slots)) {
		s := m.slots[id]
		switch {
		case s.view.Endpoint != ep.id:
		case s.view.State == CallRunning && !s.dispatched:
			m.dispatchSlot(ep, s)
		case s.view.State == CallUnknown && s.receipt:
			s.ticket = m.call(ep, slotReceiptCall{id: id}, methodOperationRead, operationParams{OperationID: s.operation})
		}
	}
}

func (m *machine) abandonSlots(ep *endpointState, cause error) {
	for _, s := range m.slots {
		if s.view.Endpoint == ep.id && s.view.State == CallRunning && !s.dispatched {
			m.finishSlot(s, CallFailed, nil, cause)
		}
	}
}

func (c slotCall) resume(m *machine, r resultMsg) {
	s, ok := m.slots[c.id]
	if !ok || s.ticket != r.ticket {
		return
	}
	s.ticket = 0
	switch outcome(s.operation, r.err) {
	case outcomeSucceeded:
		m.finishSlot(s, CallSucceeded, r.raw, nil)
	case outcomeUndispatched:
		s.dispatched = false
	case outcomeFailed:
		m.finishSlot(s, CallFailed, nil, r.err)
	case outcomeRunning, outcomeUnknown:
		m.uncertainSlot(s, r.err)
	}
}

func (m *machine) uncertainSlot(s *callSlot, err error) {
	if s.operation == "" {
		m.finishSlot(s, CallFailed, nil, err)
		return
	}
	m.finishSlot(s, CallUnknown, nil, err)
	if ep := m.endpoints[s.view.Endpoint]; s.receipt && ep.live {
		s.ticket = m.call(ep, slotReceiptCall{id: s.view.ID}, methodOperationRead, operationParams{OperationID: s.operation})
	}
}

func (c slotReceiptCall) resume(m *machine, r resultMsg) {
	s, ok := m.slots[c.id]
	if !ok || s.ticket != r.ticket {
		return
	}
	s.ticket = 0
	if data, coded := rpc.ErrorDataOf(r.err); coded && data.Kind == rpc.ErrorNotFound {
		m.finishSlot(s, CallFailed, nil, errNeverStarted)
		return
	}
	record, err := decode[rpc.OperationRecord](r.raw)
	switch {
	case r.err != nil:
		s.view.Err = r.err
	case err != nil:
		s.view.Err = err
	case record.State == "succeeded":
		m.finishSlot(s, CallSucceeded, record.Result, nil)
	case record.State == "failed":
		m.finishSlot(s, CallFailed, nil, recordError(record))
	}
}

func (s *callSlot) threadStartSource() (ThreadKey, bool) {
	switch s.method {
	case methodThreadStart:
		return ThreadKey{Endpoint: s.view.Endpoint}, true
	case "thread/fork":
		params, ok := s.params.(rpc.ThreadForkParams)
		return ThreadKey{Endpoint: s.view.Endpoint, Thread: params.ThreadID}, ok && params.ThreadID != ""
	}
	return ThreadKey{}, false
}

func (s *callSlot) committedRole(result jsontext.Value) *threadRole {
	switch params := s.params.(type) {
	case rpc.RoleSetParams:
		role, err := DecodeRoleSetResult(result)
		if err == nil && role.ThreadID == params.ThreadID {
			return &threadRole{key: ThreadKey{Endpoint: s.view.Endpoint, Thread: params.ThreadID}, model: role.Model, effort: role.Effort}
		}
	case rpc.PresetSetParams:
		preset, err := DecodePresetSetResult(result)
		if role, found := preset.Roles[rpc.PresetRoleDefault]; err == nil && found {
			return &threadRole{key: ThreadKey{Endpoint: s.view.Endpoint, Thread: params.ThreadID}, model: role.Model, effort: role.Effort}
		}
	}
	return nil
}

func (m *machine) setThreadRole(key ThreadKey, model, effort string) {
	meta := m.meta[key]
	meta.model, meta.effort, meta.turnEffort = model, effort, nil
	m.meta[key] = meta
	if _, ts := m.thread(key); ts != nil {
		if pending, ok := m.calls[ts.opening].(openCall); ok {
			pending.roleWritten = true
			m.calls[ts.opening] = pending
		}
		if ts.proj != nil && ts.proj.activeTurn == "" {
			ts.proj.turnEffort = nil
		}
		m.touch(ts)
	}
}

func (m *machine) recordResumedEffort(s *callSlot, result jsontext.Value) {
	params, ok := s.params.(rpc.ThreadResumeParams)
	if !ok || params.ThreadID == "" {
		return
	}
	response, err := decode[rpc.ThreadResumeResponse](result)
	if err != nil || response.Thread.ID != params.ThreadID {
		return
	}
	key := ThreadKey{Endpoint: s.view.Endpoint, Thread: params.ThreadID}
	_, ts := m.thread(key)
	if ts != nil && ts.proj != nil {
		return
	}
	meta := m.meta[key]
	meta.effort, meta.turnEffort = response.ReasoningEffort, nil
	if response.TurnEffort != nil {
		meta.turnEffort = &TurnEffort{Level: *response.TurnEffort, Auto: response.TurnEffortAuto}
	}
	m.meta[key] = meta
	if ts != nil {
		m.touch(ts)
	}
}

func (m *machine) abandonSelectors(ep *endpointState) {
	cause := fmt.Errorf("%s disconnected; reconnect to save", m.label(ep.id))
	for _, s := range m.slots {
		if s.view.Endpoint != ep.id || s.setting == "" || s.finished != 0 {
			continue
		}
		s.ticket = 0
		for _, next := range s.queued {
			m.completeSlot(next, CallFailed, nil, cause)
		}
		s.queued = nil
		m.finishSlot(s, CallFailed, nil, cause)
	}
}

func (m *machine) finishSelector(s *callSlot, state CallState, result jsontext.Value, err error) {
	s.view.SelectorWrite = true
	ep := m.endpoints[s.view.Endpoint]
	if state == CallSucceeded {
		s.committed = s.committedRole(result)
	}
	m.completeSlot(s, state, result, err)
	if len(s.queued) > 0 {
		next := s.queued[0]
		next.queued = s.queued[1:]
		next.committed = s.committed
		s.queued = nil
		m.startSlot(ep, next)
		return
	}
	if role := s.committed; role != nil {
		m.setThreadRole(role.key, role.model, role.effort)
	}
	if ep.live {
		m.loadShared(ep)
	}
}

func (m *machine) finishSlot(s *callSlot, state CallState, result jsontext.Value, err error) {
	if s.setting != "" {
		m.finishSelector(s, state, result, err)
		return
	}
	if state == CallSucceeded {
		if source, ok := s.threadStartSource(); ok {
			m.recordStartedThread(source, s.startSandbox, result)
		} else if s.method == "thread/resume" {
			m.recordResumedEffort(s, result)
		}
	}
	m.completeSlot(s, state, result, err)
}

func (m *machine) completeSlot(s *callSlot, state CallState, result jsontext.Value, err error) {
	if s.selector != nil {
		delete(m.slots, s.view.ID)
		if err != nil {
			s.selector.Done <- err
		}
		close(s.selector.Done)
		return
	}
	m.slots[s.view.ID] = s
	s.view.State, s.view.Result, s.view.Err, s.finished = state, result, err, m.next()
	var finished []*callSlot
	for _, other := range m.slots {
		if other.view.Endpoint == s.view.Endpoint && other.finished != 0 {
			finished = append(finished, other)
		}
	}
	slices.SortFunc(finished, func(a, b *callSlot) int { return cmp.Compare(a.finished, b.finished) })
	for _, old := range finished[:max(0, len(finished)-finishedSlotLimit)] {
		delete(m.slots, old.view.ID)
	}
}
