package event

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/rules"
)

func foldToolEvent(s *State, seq uint64, e Event) error {
	switch value := e.(type) {
	case AssistantMessage:
		return foldAssistantMessage(s, seq, value)
	case ToolStarted:
		return foldToolStarted(s, value)
	case ToolProcessBound:
		return foldToolProcessBound(s, value)
	case ToolCompleted:
		return foldToolCompleted(s, value)
	case ToolJudged:
		return foldToolJudged(s, value)
	case ModelRetry:
		return requireTurn(s, value.TurnID)
	case ApprovalRequested, ApprovalResolved:
		return foldApprovalEvent(s, e)
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func foldApprovalEvent(s *State, e Event) error {
	switch value := e.(type) {
	case ApprovalRequested:
		return foldApprovalRequested(s, value)
	case ApprovalResolved:
		return foldApprovalResolved(s, value)
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func foldAssistantMessage(s *State, seq uint64, e AssistantMessage) error {
	if err := requireTurn(s, e.TurnID); err != nil {
		return err
	}
	if e.ContextSeq >= seq {
		return fmt.Errorf("event: fold: context_seq %d is not before assistant.message seq %d", e.ContextSeq, seq)
	}
	if err := checkDuplicateCalls(s, e.ToolCalls); err != nil {
		return err
	}
	if s.PendingCalls == nil && len(e.ToolCalls) > 0 {
		s.PendingCalls = make(map[string]ToolCall)
	}
	for _, call := range e.ToolCalls {
		s.PendingCalls[call.ID] = call
	}
	return nil
}

func checkDuplicateCalls(s *State, calls []ToolCall) error {
	seen := make(map[string]struct{}, len(calls))
	for _, call := range calls {
		_, pending := s.PendingCalls[call.ID]
		_, inflight := s.InFlight[call.ID]
		if _, dup := seen[call.ID]; dup || pending || inflight {
			return fmt.Errorf("event: fold: duplicate assistant call %s", call.ID)
		}
		seen[call.ID] = struct{}{}
	}
	return nil
}

func foldToolStarted(s *State, e ToolStarted) error {
	if err := requireTurn(s, e.TurnID); err != nil {
		return err
	}
	if _, exists := s.InFlight[e.CallID]; exists {
		return fmt.Errorf("event: fold: duplicate tool.started %s", e.CallID)
	}
	source := grantSource{callID: e.CallID, tool: e.Tool, class: e.Class, args: e.Args, argsBlob: e.ArgsBlob}
	key := ""
	if prefix, accepted := s.SessionAccepted[e.CallID]; accepted {
		source.grantPrefix = prefix
		var err error
		key, err = grantKey(source)
		if err != nil {
			return err
		}
	}
	if s.InFlight == nil {
		s.InFlight = make(map[string]ToolState)
	}
	s.InFlight[e.CallID] = ToolState{CallID: e.CallID, Tool: e.Tool, Class: e.Class, Args: e.Args, ArgsBlob: e.ArgsBlob}
	delete(s.PendingCalls, e.CallID)
	delete(s.SessionAccepted, e.CallID)
	if key != "" {
		storeGrant(s, key, source.tool)
	}
	return nil
}

func foldToolProcessBound(s *State, e ToolProcessBound) error {
	started, exists := s.InFlight[e.CallID]
	if !exists {
		return fmt.Errorf("event: fold: tool.process_bound without in-flight call %s", e.CallID)
	}
	if started.Class != "exec" {
		return fmt.Errorf("event: fold: tool.process_bound %s requires class exec, got %s", e.CallID, started.Class)
	}
	started.ExecID = e.ProcessID
	s.InFlight[e.CallID] = started
	return nil
}

func foldToolCompleted(s *State, e ToolCompleted) error {
	started, err := findCompletedCall(s, e)
	if err != nil {
		return err
	}
	snapshots, err := decodeSnapshots(e.Meta)
	if err != nil {
		return err
	}
	todos, err := decodeCompletedTodos(started, e)
	if err != nil {
		return err
	}
	forgetCompletedCall(s, e)
	recordSnapshots(s, snapshots)
	foldCompletedTodos(s, started, e, todos)
	return nil
}

func decodeCompletedTodos(started ToolState, e ToolCompleted) ([]TodoItem, error) {
	if started.Tool != "todo" || !e.OK || started.ArgsBlob != nil {
		return nil, nil
	}
	return decodeTodoItems(started.Args)
}

func foldCompletedTodos(s *State, started ToolState, e ToolCompleted, todos []TodoItem) {
	if started.Tool != "todo" || !e.OK {
		return
	}
	if started.ArgsBlob != nil {
		s.Todos = nil
		s.TodoBlob = cloneBlob(started.ArgsBlob)
		return
	}
	s.TodoBlob = nil
	s.Todos = todos
}

func findCompletedCall(s *State, e ToolCompleted) (ToolState, error) {
	if started, exists := s.InFlight[e.CallID]; exists {
		return started, nil
	}
	pending, exists := s.PendingCalls[e.CallID]
	if !exists && !scriptCall(s, e.CallID) {
		return ToolState{}, fmt.Errorf("event: fold: tool.completed without tool.started: %s", e.CallID)
	}
	started := ToolState{CallID: e.CallID, Tool: pending.Name, Args: pending.Args, ArgsBlob: pending.ArgsBlob}
	_, declined := s.DeclinedCalls[e.CallID]
	if e.OK || (e.Recovered != "skipped" && !declined) {
		return ToolState{}, fmt.Errorf("event: fold: unstarted call %s is neither skipped nor declined", e.CallID)
	}
	return started, nil
}

func forgetCompletedCall(s *State, e ToolCompleted) {
	if _, exists := s.InFlight[e.CallID]; exists {
		delete(s.InFlight, e.CallID)
		delete(s.DeclinedCalls, e.CallID)
		return
	}
	delete(s.PendingCalls, e.CallID)
	delete(s.DeclinedCalls, e.CallID)
}

func scriptCall(s *State, callID string) bool {
	run, _, found := strings.CutLast(callID, "/")
	_, open := s.Scripts[run]
	return found && open
}

func foldApprovalRequested(s *State, e ApprovalRequested) error {
	if s.TurnID == "" {
		return errors.New("event: fold: approval outside a turn")
	}
	_, pending := s.PendingCalls[e.CallID]
	_, running := s.InFlight[e.CallID]
	if !pending && !running && !scriptCall(s, e.CallID) {
		return fmt.Errorf("event: fold: approval for unknown call %s", e.CallID)
	}
	if _, exists := s.Approvals[e.RequestID]; exists {
		return fmt.Errorf("event: fold: duplicate approval %s", e.RequestID)
	}
	if s.Approvals == nil {
		s.Approvals = make(map[string]ApprovalState)
	}
	s.Approvals[e.RequestID] = ApprovalState{CallID: e.CallID, Summary: e.Summary, Class: e.Class, GrantPrefix: e.GrantPrefix}
	return nil
}

type resolvedGrant struct {
	key      string
	tool     string
	deferred bool
}

func foldApprovalResolved(s *State, e ApprovalResolved) error {
	request, exists := s.Approvals[e.RequestID]
	if !exists {
		return fmt.Errorf("event: fold: approval.resolved without request: %s", e.RequestID)
	}
	grant, err := resolveGrant(s, request, e)
	if err != nil {
		return err
	}
	delete(s.Approvals, e.RequestID)
	recordDecline(s, request.CallID, e)
	if grant.key != "" {
		storeGrant(s, grant.key, grant.tool)
		return nil
	}
	if !grant.deferred {
		return nil
	}
	if s.SessionAccepted == nil {
		s.SessionAccepted = make(map[string]string)
	}
	s.SessionAccepted[request.CallID] = request.GrantPrefix
	return nil
}

func resolveGrant(s *State, request ApprovalState, e ApprovalResolved) (resolvedGrant, error) {
	if e.Decision != "accept_session" || e.By != "user" {
		return resolvedGrant{}, nil
	}
	source, known := grantSourceFor(s, request)
	if !known {
		return resolvedGrant{deferred: true}, nil
	}
	key, err := grantKey(source)
	if err != nil {
		return resolvedGrant{}, err
	}
	return resolvedGrant{key: key, tool: source.tool}, nil
}

func recordDecline(s *State, callID string, e ApprovalResolved) {
	if e.Decision != "decline" && e.Decision != "cancel" {
		return
	}
	if s.DeclinedCalls == nil {
		s.DeclinedCalls = make(map[string]string)
	}
	s.DeclinedCalls[callID] = e.Reason
}

type grantSource struct {
	callID      string
	tool        string
	class       string
	args        jsontext.Value
	argsBlob    *BlobRef
	grantPrefix string
}

func grantSourceFor(s *State, request ApprovalState) (grantSource, bool) {
	call, pending := s.PendingCalls[request.CallID]
	if request.Class == "" || !pending {
		return grantSource{}, false
	}
	return grantSource{callID: call.ID, tool: call.Name, class: request.Class, args: call.Args, argsBlob: call.ArgsBlob, grantPrefix: request.GrantPrefix}, true
}

func grantKey(source grantSource) (string, error) {
	if source.class == "exec" {
		return execGrantKey(source)
	}
	if source.class != "edit" && source.class != "remote" {
		return "", nil
	}
	return "tool:" + source.tool, nil
}

func execGrantKey(source grantSource) (string, error) {
	prefix := source.grantPrefix
	if prefix == "" {
		if source.argsBlob != nil {
			return "", nil
		}
		fields, err := decodeObject(source.args)
		if err != nil {
			return "", fmt.Errorf("event: fold: exec grant arguments: %w", err)
		}
		command, err := decodeString(fields["command"])
		if err != nil {
			return "", fmt.Errorf("event: fold: exec grant command: %w", err)
		}
		var ok bool
		prefix, ok = rules.GrantPrefix(command)
		if !ok {
			return "", nil
		}
	}
	return prefix, nil
}

func storeGrant(s *State, key string, tool string) {
	if s.Grants == nil {
		s.Grants = make(map[string]string)
	}
	s.Grants[key] = tool
}
