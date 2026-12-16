package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

const (
	StateQueued   = "queued"
	StateRunning  = "running"
	StateIdle     = "idle"
	StateFinished = "finished"
	StateFailed   = "failed"
	StateCrashed  = "crashed"
	StateArchived = "archived"
)

type PostboxOptions struct {
	Host            *agent.Host
	Sessions        bool
	UserID          string
	ContinueForMail func(ctx context.Context, threadID string) error
}

type PostboxEndpoint struct {
	ThreadID  string
	SessionID string
	RunID     string
	AgentID   string
	State     string
}

type PostboxRequest struct {
	OperationID string
	To          string
	Text        string
	ReplyTo     string
}

type ReceiptKind string

const (
	ReceiptBuffered  ReceiptKind = "buffered"
	ReceiptDelivered ReceiptKind = "delivered"
	ReceiptFull      ReceiptKind = "full"
	ReceiptGone      ReceiptKind = "gone"
)

type PostboxReceipt struct {
	MessageID string
	PairSeq   uint64
	Kind      ReceiptKind
	Delivery  string
}

type Postbox struct {
	host            *agent.Host
	sessions        bool
	userID          string
	continueForMail func(ctx context.Context, threadID string) error

	mu           sync.Mutex
	deliveryDone map[string]chan struct{}
	byThread     map[string]PostboxEndpoint
	byAddr       map[mailKey]string

	queue   chan routedPost
	cancel  context.CancelFunc
	closing chan struct{}
	stopped chan struct{}
	closed  atomic.Bool
}

type mailKey struct {
	session string
	run     string
	agent   string
}

type routedPost struct {
	ctx        context.Context
	sender     *agent.Thread
	senderID   string
	senderTurn string
	from       event.MailAddress
	request    PostboxRequest
	reply      chan postResult
}

type postResult struct {
	receipt PostboxReceipt
	err     error
}

func NewPostbox(ctx context.Context, options PostboxOptions) (*Postbox, error) {
	if options.Host == nil {
		return nil, errors.New("postbox: host is required")
	}
	owned, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &Postbox{
		host:            options.Host,
		sessions:        options.Sessions,
		userID:          options.UserID,
		continueForMail: options.ContinueForMail,
		byThread:        make(map[string]PostboxEndpoint),
		byAddr:          make(map[mailKey]string),
		queue:           make(chan routedPost, 32),
		cancel:          cancel,
		closing:         make(chan struct{}),
		stopped:         make(chan struct{}),
	}
	s.deliveryDone = make(map[string]chan struct{})
	go s.route(owned)
	return s, nil
}

func (s *Postbox) route(ctx context.Context) {
	defer close(s.stopped)
	for {
		select {
		case <-ctx.Done():
			s.drainQueue()
			return
		default:
		}
		select {
		case <-ctx.Done():
			s.drainQueue()
			return
		case pending := <-s.queue:
			pending.ctx = ctx
			pending.reply <- s.handle(pending)
		}
	}
}

func (s *Postbox) drainQueue() {
	for {
		select {
		case pending := <-s.queue:
			pending.reply <- postResult{err: errors.New("post: service closed")}
		default:
			return
		}
	}
}

func (s *Postbox) Close(ctx context.Context) error {
	if !s.closed.Swap(true) {
		close(s.closing)
		s.cancel()
	}
	select {
	case <-s.stopped:
		return nil
	default:
	}
	select {
	case <-s.stopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Postbox) lockEndpoint(ctx context.Context, threadID string) error {
	for {
		s.mu.Lock()
		done := s.deliveryDone[threadID]
		if done == nil {
			return nil
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
}

func (s *Postbox) releaseRecipient(threadID string) {
	s.mu.Lock()
	close(s.deliveryDone[threadID])
	delete(s.deliveryDone, threadID)
	s.mu.Unlock()
}

func (s *Postbox) Register(ctx context.Context, endpoint PostboxEndpoint) error {
	derived, err := s.resolveRegisterEndpoint(ctx, endpoint)
	if err != nil {
		return err
	}
	if err := s.lockEndpoint(ctx, derived.ThreadID); err != nil {
		return err
	}
	defer s.mu.Unlock()
	return s.storeRegisterEndpoint(derived)
}

func (s *Postbox) Unregister(threadID string) {
	if threadID == "" {
		return
	}
	_ = s.lockEndpoint(context.Background(), threadID)
	defer s.mu.Unlock()
	existing, ok := s.byThread[threadID]
	if !ok {
		return
	}
	delete(s.byThread, threadID)
	if existing.RunID != "" {
		key := mailKey{session: existing.SessionID, run: existing.RunID, agent: existing.AgentID}
		if s.byAddr[key] == threadID {
			delete(s.byAddr, key)
		}
	}
}

func (s *Postbox) resolveRegisterEndpoint(ctx context.Context, endpoint PostboxEndpoint) (PostboxEndpoint, error) {
	if endpoint.ThreadID == "" {
		return PostboxEndpoint{}, fmt.Errorf("post: unknown endpoint %q", endpoint.ThreadID)
	}
	thread, state, err := s.threadStateContext(ctx, endpoint.ThreadID)
	if err != nil {
		return PostboxEndpoint{}, err
	}
	derived := deriveIdentity(s.host, endpoint, state)
	if derived.AgentID == "" {
		return PostboxEndpoint{}, errors.New("post: endpoint identity conflict")
	}
	endpointState, err := s.deriveThreadState(endpoint.ThreadID, thread)
	if err != nil {
		return PostboxEndpoint{}, err
	}
	derived.State = endpointState
	return derived, nil
}

func (s *Postbox) storeRegisterEndpoint(derived PostboxEndpoint) error {
	key := mailKey{session: derived.SessionID, run: derived.RunID, agent: derived.AgentID}
	if existing, ok := s.byThread[derived.ThreadID]; ok {
		if err := checkRegisterUpgrade(existing, derived); err != nil {
			return err
		}
		if existing.RunID == derived.RunID && existing.AgentID == derived.AgentID {
			existing.State = derived.State
			s.byThread[derived.ThreadID] = existing
			return nil
		}
	}
	if owner, ok := s.byAddr[key]; ok && owner != derived.ThreadID {
		return errors.New("post: endpoint identity conflict")
	}
	s.byThread[derived.ThreadID] = derived
	if derived.RunID != "" {
		s.byAddr[key] = derived.ThreadID
	}
	return nil
}

func checkRegisterUpgrade(existing, derived PostboxEndpoint) error {
	if existing.SessionID != derived.SessionID {
		return errors.New("post: endpoint identity conflict")
	}
	if existing.RunID == "" && derived.RunID != "" {
		return nil
	}
	if existing.RunID != derived.RunID || existing.AgentID != derived.AgentID {
		return errors.New("post: endpoint identity conflict")
	}
	return nil
}

func deriveIdentity(host *agent.Host, endpoint PostboxEndpoint, state event.State) PostboxEndpoint {
	root := host.SessionRoot(endpoint.ThreadID)
	agentID := endpoint.AgentID
	derived := "main"
	if state.Parent != "" || state.Advisor != "" {
		if agentID == "" {
			agentID = endpoint.ThreadID
		}
		derived = agentID
	} else if agentID != "" && agentID != "main" {
		return PostboxEndpoint{}
	}
	return PostboxEndpoint{ThreadID: endpoint.ThreadID, SessionID: root, RunID: endpoint.RunID, AgentID: derived}
}

func mailAgentID(threadID string, state event.State) string {
	if state.Parent == "" && state.Advisor == "" {
		return "main"
	}
	return threadID
}

func (s *Postbox) deriveThreadState(threadID string, thread *agent.Thread) (string, error) {
	if s.isArchivedThread(threadID) {
		return StateArchived, nil
	}
	status, err := thread.Status()
	if err != nil {
		return "", fmt.Errorf("post: unknown endpoint %q", threadID)
	}
	return stateForStatus(status.State), nil
}

func (s *Postbox) isArchivedThread(threadID string) bool {
	for _, info := range s.host.AllThreads() {
		if info.ID != threadID {
			continue
		}
		return info.Archived
	}
	return false
}

func stateForStatus(state event.Status) string {
	switch state {
	case event.StatusIdle:
		return StateIdle
	case event.StatusTurnRunning, event.StatusAwaitingApproval:
		return StateRunning
	case event.StatusDamaged:
		return StateCrashed
	default:
		return StateIdle
	}
}

func (s *Postbox) Transition(ctx context.Context, threadID, state string) error {
	switch state {
	case StateQueued, StateRunning, StateIdle, StateFinished, StateFailed, StateCrashed, StateArchived:
	default:
		return fmt.Errorf("post: invalid endpoint state %q", state)
	}
	if err := s.lockEndpoint(ctx, threadID); err != nil {
		return err
	}
	if endpoint, ok := s.byThread[threadID]; ok {
		endpoint.State = state
		s.byThread[threadID] = endpoint
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	_, record, err := s.threadStateContext(ctx, threadID)
	if err != nil {
		return err
	}
	derived := deriveIdentity(s.host, PostboxEndpoint{ThreadID: threadID}, record)
	if derived.AgentID == "" {
		return errors.New("post: endpoint identity conflict")
	}
	derived.State = state
	if err := s.lockEndpoint(ctx, threadID); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if endpoint, ok := s.byThread[threadID]; ok {
		endpoint.State = state
		s.byThread[threadID] = endpoint
		return nil
	}
	s.byThread[threadID] = derived
	return nil
}

var ErrNoMailbox = errors.New("post: no mailbox")

type PostboxStatus struct {
	RunOnMail  bool
	Pending    int
	AutoTurns  int
	HeldReason string
}

func (s *Postbox) SetRunOnMail(ctx context.Context, threadID string, enabled bool) error {
	thread, err := s.mailbox(ctx, threadID)
	if err != nil {
		return err
	}
	if err := thread.SetRunOnMail(ctx, enabled); err != nil {
		return err
	}
	if !enabled || s.continueForMail == nil {
		return nil
	}
	if err := s.continueForMail(ctx, threadID); err != nil {
		return fmt.Errorf("post: run-on-mail is on, but the held mail turn did not start: %w", err)
	}
	return nil
}

func (s *Postbox) Status(ctx context.Context, threadID string) (PostboxStatus, error) {
	thread, err := s.mailbox(ctx, threadID)
	if err != nil {
		return PostboxStatus{}, err
	}
	snapshot, err := thread.MailSnapshot(ctx)
	if err != nil {
		return PostboxStatus{}, err
	}
	return PostboxStatus{
		RunOnMail: snapshot.RunOnMail, Pending: len(snapshot.Pending),
		AutoTurns: int(snapshot.AutoTurns), HeldReason: snapshot.HeldReason,
	}, nil
}

func (s *Postbox) mailbox(ctx context.Context, threadID string) (*agent.Thread, error) {
	thread, state, err := s.threadStateContext(ctx, threadID)
	if err != nil || state.Advisor != "" {
		return nil, fmt.Errorf("%w for thread %q", ErrNoMailbox, threadID)
	}
	return thread, nil
}

type PostboxSender struct {
	service  *Postbox
	thread   *agent.Thread
	threadID string
	turnID   string
	from     event.MailAddress
}

func (s *Postbox) Bind(ctx context.Context, threadID, turnID string) (*PostboxSender, error) {
	thread, state, err := s.threadStateContext(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if state.Advisor != "" {
		return nil, fmt.Errorf("post: thread %q cannot send mail", threadID)
	}
	if turnID == "" {
		return nil, errors.New("post: invalid originating operation")
	}
	if state.TurnID != turnID {
		if _, ok := state.CompletedTurns[turnID]; !ok {
			return nil, errors.New("post: invalid originating operation")
		}
	}
	root := s.host.SessionRoot(threadID)
	from := event.MailAddress{SessionID: root, AgentID: mailAgentID(threadID, state)}
	return &PostboxSender{service: s, thread: thread, threadID: threadID, turnID: turnID, from: from}, nil
}

func (s *Postbox) threadStateContext(ctx context.Context, threadID string) (*agent.Thread, event.State, error) {
	thread, err := s.host.Resume(ctx, threadID)
	if err != nil {
		return nil, event.State{}, fmt.Errorf("post: unknown endpoint %q", threadID)
	}
	_, state, err := thread.Records()
	if err != nil {
		return nil, event.State{}, fmt.Errorf("post: unknown endpoint %q", threadID)
	}
	return thread, state, nil
}

func (snd *PostboxSender) Post(ctx context.Context, request PostboxRequest) (PostboxReceipt, error) {
	if snd.service.closed.Load() {
		return PostboxReceipt{}, errors.New("post: service closed")
	}
	if err := ctx.Err(); err != nil {
		return PostboxReceipt{}, err
	}
	reply := make(chan postResult, 1)
	pending := routedPost{
		sender:     snd.thread,
		senderID:   snd.threadID,
		senderTurn: snd.turnID,
		from:       snd.from,
		request:    request,
		reply:      reply,
	}
	select {
	case snd.service.queue <- pending:
		return snd.awaitReceipt(ctx, reply)
	case <-snd.service.closing:
		return PostboxReceipt{}, errors.New("post: service closed")
	case <-ctx.Done():
		return PostboxReceipt{}, ctx.Err()
	}
}

func (snd *PostboxSender) awaitReceipt(ctx context.Context, reply <-chan postResult) (PostboxReceipt, error) {
	select {
	case result := <-reply:
		return result.receipt, result.err
	case <-snd.service.stopped:
		select {
		case result := <-reply:
			return result.receipt, result.err
		default:
			return PostboxReceipt{}, errors.New("post: service closed")
		}
	case <-ctx.Done():
		return PostboxReceipt{}, ctx.Err()
	}
}
