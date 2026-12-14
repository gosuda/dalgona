package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

type parsedAddress struct {
	raw    string
	main   bool
	target string
}

func parseAddress(raw string) (parsedAddress, error) {
	if raw == "" || len(raw) > 192 {
		return parsedAddress{}, errInvalidAddress(raw)
	}
	if !isPrintableAddress(raw) {
		return parsedAddress{}, errInvalidAddress(raw)
	}
	if raw == "main" {
		return parsedAddress{raw: raw, main: true}, nil
	}
	if strings.ContainsAny(raw, "/\\:*?\"<>|") {
		return parsedAddress{}, errInvalidAddress(raw)
	}
	return parsedAddress{raw: raw, target: raw}, nil
}

func isPrintableAddress(raw string) bool {
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c > 127 || c <= 32 || c == 127 {
			return false
		}
	}
	return true
}

func errInvalidAddress(raw string) error {
	return fmt.Errorf("post: invalid address %q", raw)
}

func isLowerHex(digits string) bool {
	for i := 0; i < len(digits); i++ {
		if isNotLowerHex(digits[i]) {
			return false
		}
	}
	return true
}

func isNotLowerHex(c byte) bool {
	return (c < '0' || c > '9') && (c < 'a' || c > 'f')
}

type resolvedRecipient struct {
	threadID string
	thread   *agent.Thread
	address  event.MailAddress
	state    string
}

func (s *Postbox) handle(pending routedPost) postResult {
	receipt, recipientID, err := s.deliver(pending)
	if err == nil {
		s.mu.Lock()
		wake := s.continueForMail
		s.mu.Unlock()
		if wake != nil {
			_ = wake(pending.ctx, recipientID)
		}
	}
	return postResult{receipt: receipt, err: err}
}

func (s *Postbox) deliver(pending routedPost) (PostboxReceipt, string, error) {
	to := pending.request.To
	parsed, err := parseAddress(to)
	if err != nil {
		return PostboxReceipt{}, "", err
	}
	recipient, err := s.resolve(pending.ctx, parsed, pending)
	if err != nil {
		return PostboxReceipt{}, "", err
	}
	return s.send(pending, recipient)
}

func checkRecipientState(to, state string) error {
	switch state {
	case StateFinished:
		return fmt.Errorf("post: recipient %q is finished", to)
	case StateFailed:
		return fmt.Errorf("post: recipient %q is failed", to)
	case StateCrashed:
		return fmt.Errorf("post: recipient %q crashed", to)
	case StateArchived:
		return fmt.Errorf("post: recipient %q is archived", to)
	case StateQueued, StateRunning, StateIdle:
		return nil
	default:
		return fmt.Errorf("post: recipient %q is archived", to)
	}
}

func (s *Postbox) send(pending routedPost, recipient resolvedRecipient) (PostboxReceipt, string, error) {
	defer s.releaseRecipient(recipient.threadID)
	if recipient.threadID == pending.senderID {
		return PostboxReceipt{}, "", errors.New("post: cannot send to self")
	}
	if err := checkRecipientState(pending.request.To, recipient.state); err != nil {
		return PostboxReceipt{}, "", err
	}
	message, err := pending.sender.MailOut(pending.ctx, agent.MailOutRequest{
		OriginTurnID: pending.senderTurn,
		OperationID:  pending.request.OperationID,
		Text:         pending.request.Text,
		ReplyTo:      pending.request.ReplyTo,
		To:           recipient.address,
	})
	if err != nil {
		return PostboxReceipt{}, "", err
	}
	if err := context.Cause(pending.ctx); err != nil {
		return PostboxReceipt{}, "", err
	}
	commitCtx := context.WithoutCancel(pending.ctx)
	if err := recipient.thread.MailReceive(commitCtx, message); err != nil {
		refused := event.MailSettled{ID: message.ID, Outcome: event.MailOutcomeRefused, Reason: err.Error()}
		if settleErr := pending.sender.MailSettle(commitCtx, refused); settleErr != nil {
			return PostboxReceipt{}, "", errors.Join(err, errors.New("post: receipt pending; retry the same message"))
		}
		return PostboxReceipt{}, "", err
	}
	settled := event.MailSettled{ID: message.ID, Outcome: event.MailOutcomeQueued}
	if err := pending.sender.MailSettle(commitCtx, settled); err != nil {
		return PostboxReceipt{}, "", errors.New("post: receipt pending; retry the same message")
	}
	return PostboxReceipt{
		MessageID: message.ID,
		PairSeq:   message.PairSeq,
		Kind:      ReceiptBuffered,
		Delivery:  "queued",
	}, recipient.threadID, nil
}

func (s *Postbox) resolve(ctx context.Context, parsed parsedAddress, pending routedPost) (resolvedRecipient, error) {
	if parsed.main {
		return s.resolveMainRecipient(ctx, pending.from.SessionID, "main")
	}
	if pending.from.AgentID != "main" {
		return s.resolvePeer(ctx, pending, parsed.target)
	}
	return s.resolveExternal(ctx, parsed.target)
}

func (s *Postbox) resolvePeer(ctx context.Context, pending routedPost, target string) (resolvedRecipient, error) {
	endpoint, ok := s.lookupPeer(pending.senderID, target)
	if !ok {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", target)
	}
	thread, threadState, err := s.threadStateContext(ctx, endpoint.ThreadID)
	if err != nil {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", target)
	}
	current, err := s.reservePeer(ctx, pending.senderID, target, endpoint.ThreadID)
	if err != nil {
		return resolvedRecipient{}, err
	}
	return resolvedRecipient{
		threadID: current.ThreadID,
		thread:   thread,
		address:  event.MailAddress{SessionID: current.SessionID, AgentID: mailAgentID(current.ThreadID, threadState)},
		state:    current.State,
	}, nil
}

func (s *Postbox) lookupPeer(senderID, target string) (PostboxEndpoint, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lookupPeerLocked(senderID, target)
}

func (s *Postbox) reservePeer(ctx context.Context, senderID, target, expectedThreadID string) (PostboxEndpoint, error) {
	if err := s.lockEndpoint(ctx, expectedThreadID); err != nil {
		return PostboxEndpoint{}, err
	}
	defer s.mu.Unlock()
	endpoint, ok := s.lookupPeerLocked(senderID, target)
	if !ok || endpoint.ThreadID != expectedThreadID {
		return PostboxEndpoint{}, fmt.Errorf("post: unknown recipient %q", target)
	}
	s.deliveryDone[expectedThreadID] = make(chan struct{})
	return endpoint, nil
}

func (s *Postbox) lookupPeerLocked(senderID, target string) (PostboxEndpoint, bool) {
	sender, ok := s.byThread[senderID]
	if !ok || sender.RunID == "" {
		return PostboxEndpoint{}, false
	}
	threadID, ok := s.byAddr[mailKey{session: sender.SessionID, run: sender.RunID, agent: target}]
	if !ok {
		return PostboxEndpoint{}, false
	}
	endpoint, ok := s.byThread[threadID]
	if !ok || endpoint.SessionID != sender.SessionID || endpoint.RunID != sender.RunID {
		return PostboxEndpoint{}, false
	}
	return endpoint, true
}

func (s *Postbox) resolveMainRecipient(ctx context.Context, threadID, label string) (resolvedRecipient, error) {
	thread, err := s.host.Resume(ctx, threadID)
	if err != nil {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", label)
	}
	state, err := s.endpointState(ctx, threadID, thread)
	if err != nil {
		return resolvedRecipient{}, err
	}
	return resolvedRecipient{
		threadID: threadID,
		thread:   thread,
		address:  event.MailAddress{SessionID: threadID, AgentID: "main"},
		state:    state,
	}, nil
}

func (s *Postbox) resolveExternal(ctx context.Context, threadID string) (resolvedRecipient, error) {
	if !s.sessions {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", threadID)
	}
	top := false
	for _, info := range s.host.AllThreads() {
		if info.ID != threadID {
			continue
		}
		top = info.Parent == "" && info.Advisor == ""
	}
	if !top {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", threadID)
	}
	return s.resolveMainRecipient(ctx, threadID, threadID)
}

func (s *Postbox) endpointState(ctx context.Context, threadID string, thread *agent.Thread) (string, error) {
	if err := s.lockEndpoint(ctx, threadID); err != nil {
		return "", err
	}
	endpoint, ok := s.byThread[threadID]
	s.deliveryDone[threadID] = make(chan struct{})
	s.mu.Unlock()
	if ok {
		return endpoint.State, nil
	}
	derived, err := s.deriveThreadState(threadID, thread)
	if err != nil {
		s.releaseRecipient(threadID)
		return "", fmt.Errorf("post: unknown recipient %q", threadID)
	}
	return derived, nil
}
