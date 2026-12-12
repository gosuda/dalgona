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
	s.mu.Lock()
	receipt, recipientID, err := s.deliverLocked(pending)
	wake := s.continueForMail
	s.mu.Unlock()
	if err == nil && wake != nil {
		_ = wake(pending.ctx, recipientID)
	}
	return postResult{receipt: receipt, err: err}
}

func (s *Postbox) deliverLocked(pending routedPost) (PostboxReceipt, string, error) {
	to := pending.request.To
	parsed, err := parseAddress(to)
	if err != nil {
		return PostboxReceipt{}, "", err
	}
	recipient, err := s.resolveLocked(pending.ctx, parsed, pending)
	if err != nil {
		return PostboxReceipt{}, "", err
	}
	if recipient.threadID == pending.senderID {
		return PostboxReceipt{}, "", errors.New("post: cannot send to self")
	}
	if err := checkRecipientState(to, recipient.state); err != nil {
		return PostboxReceipt{}, "", err
	}
	return s.sendLocked(pending, recipient)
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

func (s *Postbox) sendLocked(pending routedPost, recipient resolvedRecipient) (PostboxReceipt, string, error) {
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
	if err := recipient.thread.MailReceive(pending.ctx, message); err != nil {
		refused := event.MailSettled{ID: message.ID, Outcome: event.MailOutcomeRefused, Reason: err.Error()}
		if settleErr := pending.sender.MailSettle(pending.ctx, refused); settleErr != nil {
			return PostboxReceipt{}, "", errors.Join(err, errors.New("post: receipt pending; retry the same message"))
		}
		return PostboxReceipt{}, "", err
	}
	settled := event.MailSettled{ID: message.ID, Outcome: event.MailOutcomeQueued}
	if err := pending.sender.MailSettle(pending.ctx, settled); err != nil {
		return PostboxReceipt{}, "", errors.New("post: receipt pending; retry the same message")
	}
	return PostboxReceipt{
		MessageID: message.ID,
		PairSeq:   message.PairSeq,
		Kind:      ReceiptBuffered,
		Delivery:  "queued",
	}, recipient.threadID, nil
}

func (s *Postbox) resolveLocked(ctx context.Context, parsed parsedAddress, pending routedPost) (resolvedRecipient, error) {
	if parsed.main {
		return s.resolveMainRecipient(ctx, pending.from.SessionID, "main")
	}
	if pending.from.AgentID != "main" {
		return s.resolvePeerLocked(ctx, pending, parsed.target)
	}
	return s.resolveExternal(ctx, parsed.target)
}

func (s *Postbox) resolvePeerLocked(ctx context.Context, pending routedPost, target string) (resolvedRecipient, error) {
	sender, ok := s.byThread[pending.senderID]
	if !ok || sender.RunID == "" {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", target)
	}
	threadID, ok := s.byAddr[mailKey{session: sender.SessionID, run: sender.RunID, agent: target}]
	if !ok {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", target)
	}
	endpoint, ok := s.byThread[threadID]
	if !ok || endpoint.SessionID != sender.SessionID || endpoint.RunID != sender.RunID {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", target)
	}
	return s.resolveEndpointLocked(ctx, endpoint, target)
}

func (s *Postbox) resolveEndpointLocked(ctx context.Context, target PostboxEndpoint, label string) (resolvedRecipient, error) {
	thread, threadState, err := s.threadStateContext(ctx, target.ThreadID)
	if err != nil {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", label)
	}
	state, err := s.endpointStateLocked(target.ThreadID)
	if err != nil {
		return resolvedRecipient{}, err
	}
	return resolvedRecipient{
		threadID: target.ThreadID,
		thread:   thread,
		address:  event.MailAddress{SessionID: target.SessionID, AgentID: mailAgentID(target.ThreadID, threadState)},
		state:    state,
	}, nil
}

func (s *Postbox) resolveMainRecipient(ctx context.Context, threadID, label string) (resolvedRecipient, error) {
	thread, err := s.host.Resume(ctx, threadID)
	if err != nil {
		return resolvedRecipient{}, fmt.Errorf("post: unknown recipient %q", label)
	}
	state, err := s.endpointStateLocked(threadID)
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

func (s *Postbox) endpointStateLocked(threadID string) (string, error) {
	if endpoint, ok := s.byThread[threadID]; ok {
		return endpoint.State, nil
	}
	state, err := s.deriveState(threadID)
	if err != nil {
		return "", fmt.Errorf("post: unknown recipient %q", threadID)
	}
	return state, nil
}
