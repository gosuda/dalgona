package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type Handler func(context.Context, string, jsontext.Value) (jsontext.Value, error)

type ClientHandler interface {
	Notification(method string, params jsontext.Value)
	Request(ctx context.Context, method string, params jsontext.Value) (result any, err error)
}

const (
	ClientDispatchQueueSize = 256
	ServerDispatchQueueSize = 256
	MaxConcurrentHandlers   = 64
	drainLimit              = 30 * time.Second
)

type Conn struct {
	io.ReadWriteCloser
	ctx            context.Context
	cancel         context.CancelFunc
	handler        Handler
	admit          func() bool
	clientHandler  ClientHandler
	clientMessages chan clientMessage
	dispatched     chan struct{}
	ordered        bool
	received       chan struct{}
	pending        map[string]*pendingCall
	mu             sync.Mutex
	ids            uint64
	enqueueMu      sync.Mutex
	queue          *outQueue
	closed         chan struct{}
	once           sync.Once
	transportOnce  sync.Once
	closeErr       error
	handlers       sync.WaitGroup
	remote         string
	clientReqMu    sync.Mutex
	clientReqs     map[string]*clientReq
	activeClient   int
	reqMu          sync.Mutex
	reqQueue       []serverTask
	reqBuf         []serverTask
	reqRoom        chan struct{}
	activeHandlers int
	barrierMu      sync.Mutex
	barriers       map[*pendingCall]struct{}
	stream         atomic.Pointer[orderedStream]
	cancelAccepted atomic.Bool
	cancelRemote   atomic.Bool
	serverReqMu    sync.Mutex
	serverReqs     map[string]*serverReq
}

type clientMessage struct {
	env        envelope
	receivedAt time.Time
	wait       []*pendingCall
}

type serverTask struct {
	ctx     context.Context
	tracked *serverReq
	env     envelope
}

type pendingCall struct {
	ch        chan response
	abandoned <-chan struct{}
	done      chan struct{}
	check     ResponseCheck
}

type ResponseCheck func(jsontext.Value) error

type CheckedCall struct {
	Method string
	Params any
	Check  ResponseCheck
}

type (
	response struct {
		result jsontext.Value
		err    *wireError
	}
	wireError struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    jsontext.Value `json:"data,omitzero"`
	}
	envelope struct {
		JSONRPC string         `json:"jsonrpc,omitzero"`
		ID      jsontext.Value `json:"id,omitzero"`
		Method  string         `json:"method,omitzero"`
		Params  jsontext.Value `json:"params,omitzero"`
		Result  jsontext.Value `json:"result,omitzero"`
		Error   *wireError     `json:"error,omitzero"`
	}
)

func NewConn(ctx context.Context, rwc io.ReadWriteCloser, handler Handler) *Conn {
	c := newConnection(ctx, rwc, handler)
	c.start()
	return c
}

func NewServerConn(ctx context.Context, rwc io.ReadWriteCloser, handler Handler) *Conn {
	return newConnection(ctx, rwc, handler)
}

func (c *Conn) Start() { c.start() }

func newConnection(ctx context.Context, rwc io.ReadWriteCloser, handler Handler) *Conn {
	if ctx == nil {
		ctx = context.Background()
	}
	admit, _ := ctx.Value(deviceAdmissionKey{}).(func() bool)
	return &Conn{
		ReadWriteCloser: rwc, ctx: ctx, handler: handler, admit: admit,
		pending: make(map[string]*pendingCall), queue: newOutQueue(),
		closed: make(chan struct{}), received: make(chan struct{}),
		reqRoom: make(chan struct{}, 1), remote: peerName(rwc),
	}
}

func (c *Conn) start() {
	go c.writeLoop()
	go c.readLoop()
}

func (c *Conn) Done() <-chan struct{} { return c.closed }

func Dial(ctx context.Context, rwc io.ReadWriteCloser, h ClientHandler) *Conn {
	ctx, cancel := context.WithCancel(ctx)
	c := newConnection(ctx, rwc, nil)
	c.cancel = cancel
	c.clientHandler = h
	c.clientMessages = make(chan clientMessage, ClientDispatchQueueSize)
	c.dispatched = make(chan struct{})
	c.ordered, _ = ctx.Value(orderedRequestsKey{}).(bool)
	go c.clientDispatchLoop()
	c.start()
	return c
}

func (c *Conn) Call(ctx context.Context, method string, params any, result any) error {
	idv := jsontext.Value(strconv.AppendUint(nil, c.nextID(), 10))
	return c.call(ctx, idv, CheckedCall{Method: method, Params: params}, result)
}

const FrameLimit = 16 << 20

func ValidateCallFrame(method string, params any) error {
	pv, err := marshalParams(params)
	if err != nil {
		return err
	}
	_, err = marshalFrame(requestEnvelope(jsontext.Value("18446744073709551615"), method, pv))
	return err
}

func requestEnvelope(id jsontext.Value, method string, params jsontext.Value) envelope {
	return envelope{JSONRPC: "2.0", ID: id, Method: method, Params: params}
}

func (c *Conn) CallID(ctx context.Context, id string, method string, params any, result any) error {
	return c.CallIDChecked(ctx, id, CheckedCall{Method: method, Params: params}, result)
}

func (c *Conn) CallIDChecked(ctx context.Context, id string, req CheckedCall, result any) error {
	idv, err := json.Marshal(id)
	if err != nil {
		return fmt.Errorf("encode request id: %w", err)
	}
	return c.call(ctx, idv, req, result)
}

func (c *Conn) call(ctx context.Context, idv jsontext.Value, req CheckedCall, result any) error {
	_, err := c.roundTrip(ctx, outgoing{id: idv, method: req.Method, params: req.Params, check: req.Check}, result)
	return err
}

type outgoing struct {
	id     jsontext.Value
	method string
	params any
	check  ResponseCheck
}

func (c *Conn) roundTrip(ctx context.Context, out outgoing, result any) (bool, error) {
	idv, method, params := out.id, out.method, out.params
	pc := &pendingCall{ch: make(chan response, 1), abandoned: ctx.Done(), done: make(chan struct{}), check: out.check}
	defer func() {
		close(pc.done)
		c.clearBarrier(pc)
	}()
	key := requestKey(idv)
	c.mu.Lock()
	c.pending[key] = pc
	c.mu.Unlock()
	pv, err := marshalParams(params)
	if err != nil {
		c.removePending(key)
		return false, err
	}
	release, err := c.dispatchCall(idv, method, pv)
	if err != nil {
		c.removePending(key)
		return false, err
	}
	defer release()
	return c.awaitRoundTrip(ctx, idv, key, pc, result)
}

func (c *Conn) awaitRoundTrip(ctx context.Context, idv jsontext.Value, key string, pc *pendingCall, result any) (bool, error) {
	select {
	case <-ctx.Done():
		c.removePending(key)
		c.cancelRemotely(idv)
		return true, ctx.Err()
	case <-c.closed:
		return c.finishClosedRoundTrip(key, pc, result)
	case <-c.received:
		return c.finishClosedRoundTrip(key, pc, result)
	case r := <-pc.ch:
		return decodeResponse(r, result)
	}
}

func (c *Conn) finishClosedRoundTrip(key string, pc *pendingCall, result any) (bool, error) {
	c.removePending(key)
	select {
	case r := <-pc.ch:
		return decodeResponse(r, result)
	default:
		return true, io.ErrClosedPipe
	}
}

func decodeResponse(r response, result any) (bool, error) {
	if r.err != nil {
		return true, fmt.Errorf("rpc error %d: %w", r.err.Code, &RPCError{Code: r.err.Code, Message: r.err.Message, Data: r.err.Data})
	}
	if result == nil {
		return true, nil
	}
	return true, json.Unmarshal(r.result, result)
}

func (c *Conn) dispatchCall(idv jsontext.Value, method string, pv jsontext.Value) (func(), error) {
	if stream := c.stream.Load(); stream != nil {
		if threadID := threadOf(method, pv); threadID != "" {
			return stream.request(c, idv, threadID, method, pv)
		}
	}
	return func() {}, c.enqueue(requestEnvelope(idv, method, pv), false)
}

func (c *Conn) cancelRemotely(idv jsontext.Value) {
	if !c.cancelRemote.Load() {
		return
	}
	if err := c.Notify(MethodCancelRequest, cancelRequestParams{ID: idv}); err != nil {
		slog.Debug("rpc: send request cancellation", "error", err)
	}
}

func (c *Conn) Notify(method string, params any) error {
	pv, err := marshalParams(params)
	if err != nil {
		return err
	}
	if stream := c.stream.Load(); stream != nil {
		if threadID := threadOf(method, pv); threadID != "" {
			_, err := stream.publish(c, threadID, method, pv)
			return err
		}
	}
	return c.enqueue(envelope{JSONRPC: "2.0", Method: method, Params: pv}, true)
}

func (c *Conn) Close() error {
	c.once.Do(func() {
		if c.cancel != nil {
			c.cancel()
		}
		close(c.closed)
		c.queue.close()
		c.drainServerQueue()
		c.closeTransport()
		c.mu.Lock()
		c.pending = make(map[string]*pendingCall)
		c.mu.Unlock()
	})
	return c.closeErr
}

func (c *Conn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *Conn) closeTransport() {
	c.transportOnce.Do(func() {
		if err := c.ReadWriteCloser.Close(); err != nil {
			c.closeErr = fmt.Errorf("close rpc connection: %w", err)
		}
	})
}

func (c *Conn) nextID() uint64 { c.mu.Lock(); defer c.mu.Unlock(); c.ids++; return c.ids }

func (c *Conn) removePending(k string) { c.mu.Lock(); delete(c.pending, k); c.mu.Unlock() }

func marshalParams(v any) (jsontext.Value, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func (c *Conn) readLoop() {
	s := bufio.NewScanner(c)
	s.Buffer(make([]byte, 4096), FrameLimit)
	for s.Scan() {
		raw := s.Bytes()
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var e envelope
		if err := json.Unmarshal(raw, &e); err != nil {
			var v any
			if json.Unmarshal(raw, &v) == nil {
				c.replyInvalidRequest(raw)
			} else {
				c.replyParseError(raw)
			}
			continue
		}
		c.dispatch(e)
	}
	c.logReadFailure(s.Err())
	c.finishRead()
}

func (c *Conn) finishRead() {
	close(c.received)
	if c.handler != nil {
		c.drainAfterRead()
	}
	if c.clientMessages != nil {
		close(c.clientMessages)
		select {
		case <-c.dispatched:
		case <-c.closed:
		}
	}
	if err := c.Close(); err != nil {
		slog.Debug("rpc: close after read failure", "error", err)
	}
}

func (c *Conn) logReadFailure(err error) {
	closedLocally := errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) || errors.Is(err, fs.ErrClosed)
	if err != nil && !closedLocally {
		slog.Error("rpc: read failure", "error", err, "remote", c.remote)
	}
}

func (c *Conn) replyParseError(raw []byte) {
	var probe struct {
		ID jsontext.Value `json:"id"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || len(probe.ID) == 0 {
		c.replyError(jsontext.Value("null"), codeParseError, "Parse error")
		return
	}
	c.replyError(probe.ID, codeParseError, "Parse error")
}

func (c *Conn) replyInvalidRequest(raw []byte) {
	var probe struct {
		ID jsontext.Value `json:"id"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || len(probe.ID) == 0 {
		return
	}
	c.replyError(probe.ID, CodeInvalidRequest, "Invalid request")
}

func (c *Conn) dispatch(e envelope) {
	if !c.admitted() {
		return
	}
	if e.Method == "" {
		c.dispatchResponse(e)
		return
	}
	if c.forwardClientEnvelope(e) {
		return
	}
	if c.absorbCancelNotification(e) {
		return
	}
	c.dispatchRequest(e)
}

func (c *Conn) forwardClientEnvelope(e envelope) bool {
	if c.clientMessages == nil {
		return false
	}
	msg := clientMessage{env: e}
	if len(e.ID) > 0 {
		msg.receivedAt = time.Now()
	}
	msg.wait = c.takeBarriers()
	select {
	case c.clientMessages <- msg:
	case <-c.closed:
	}
	return true
}

func (c *Conn) absorbCancelNotification(e envelope) bool {
	if e.Method != MethodCancelRequest || len(e.ID) != 0 || !c.cancelAccepted.Load() {
		return false
	}
	c.cancelServerRequest(e.Params)
	return true
}

func (c *Conn) dispatchResponse(e envelope) {
	if len(e.ID) == 0 {
		return
	}
	pc := c.claim(requestKey(e.ID), e)
	if pc == nil {
		return
	}
	c.addBarrier(pc)
	pc.ch <- response{result: e.Result, err: e.Error}
}

func (c *Conn) addBarrier(pc *pendingCall) {
	if c.clientMessages == nil {
		return
	}
	c.barrierMu.Lock()
	defer c.barrierMu.Unlock()
	select {
	case <-pc.done:
		return
	default:
	}
	if c.barriers == nil {
		c.barriers = make(map[*pendingCall]struct{})
	}
	c.barriers[pc] = struct{}{}
}

func (c *Conn) clearBarrier(pc *pendingCall) {
	if c.clientMessages == nil {
		return
	}
	c.barrierMu.Lock()
	delete(c.barriers, pc)
	c.barrierMu.Unlock()
}

func (c *Conn) takeBarriers() []*pendingCall {
	c.barrierMu.Lock()
	defer c.barrierMu.Unlock()
	if len(c.barriers) == 0 {
		return nil
	}
	wait := make([]*pendingCall, 0, len(c.barriers))
	for pc := range c.barriers {
		wait = append(wait, pc)
	}
	clear(c.barriers)
	return wait
}

func (c *Conn) claim(key string, e envelope) *pendingCall {
	c.mu.Lock()
	pc := c.pending[key]
	c.mu.Unlock()
	if pc == nil || pc.check != nil && e.Error == nil && pc.check(e.Result) != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[key] != pc {
		return nil
	}
	delete(c.pending, key)
	return pc
}

func (c *Conn) dispatchRequest(e envelope) {
	if c.handler == nil {
		if len(e.ID) > 0 {
			c.replyError(e.ID, -32601, "Method not found")
		}
		return
	}
	ctx, tracked := c.trackServerRequest(e.ID)
	c.enqueueServerTask(serverTask{ctx: ctx, tracked: tracked, env: e})
}

func (c *Conn) enqueueServerTask(task serverTask) {
	for {
		if c.tryAcceptServerTask(task) {
			return
		}
		select {
		case <-c.reqRoom:
		case <-c.closed:
			task.tracked.finish()
			return
		}
	}
}

func (c *Conn) tryAcceptServerTask(task serverTask) bool {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	if c.isClosed() {
		task.tracked.finish()
		return true
	}
	if c.activeHandlers < MaxConcurrentHandlers {
		c.activeHandlers++
		c.handlers.Go(func() { c.runServerTasks(task) })
		return true
	}
	if len(c.reqQueue) < ServerDispatchQueueSize {
		c.pushServerTaskLocked(task)
		return true
	}
	return false
}

func (c *Conn) pushServerTaskLocked(task serverTask) {
	if len(c.reqQueue) == cap(c.reqQueue) && cap(c.reqQueue) < cap(c.reqBuf) {
		n := copy(c.reqBuf, c.reqQueue)
		clear(c.reqBuf[n:cap(c.reqBuf)])
		c.reqQueue = c.reqBuf[:n]
	}
	c.reqQueue = append(c.reqQueue, task)
	if cap(c.reqQueue) > cap(c.reqBuf) {
		c.reqBuf = c.reqQueue[:cap(c.reqQueue)]
	}
}

func (c *Conn) runServerTasks(task serverTask) {
	for {
		c.executeServerTask(task)
		next, ok := c.nextServerTask()
		if !ok {
			return
		}
		task = next
	}
}

func (c *Conn) executeServerTask(task serverTask) {
	defer task.tracked.finish()
	c.handleRequest(task.ctx, task.env)
}

func (c *Conn) nextServerTask() (serverTask, bool) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	if c.isClosed() || len(c.reqQueue) == 0 {
		c.activeHandlers--
		return serverTask{}, false
	}
	next := c.reqQueue[0]
	c.reqQueue[0] = serverTask{}
	c.reqQueue = c.reqQueue[1:]
	if len(c.reqQueue) == 0 {
		c.reqQueue = c.reqBuf[:0]
	}
	select {
	case c.reqRoom <- struct{}{}:
	default:
	}
	return next, true
}

func (c *Conn) drainServerQueue() {
	c.reqMu.Lock()
	queued := slices.Clone(c.reqQueue)
	clear(c.reqQueue)
	clear(c.reqBuf)
	c.reqQueue = nil
	c.reqBuf = nil
	c.reqMu.Unlock()
	for _, task := range queued {
		task.tracked.finish()
	}
}

func (c *Conn) admitted() bool {
	return c.admit == nil || c.admit()
}

func (c *Conn) handleRequest(ctx context.Context, e envelope) {
	if !c.admitted() {
		return
	}
	result, handlerErr := c.handler(ctx, e.Method, e.Params)
	if len(e.ID) > 0 && c.mayReply() {
		c.reply(e.ID, result, handlerErr)
	}
}

func (c *Conn) mayReply() bool {
	if !c.admitted() {
		_ = c.Close()
		return false
	}
	select {
	case <-c.closed:
		return false
	default:
		return true
	}
}

func (c *Conn) reply(id, result jsontext.Value, handlerErr error) {
	response := envelope{JSONRPC: "2.0", ID: id, Result: result}
	if handlerErr != nil {
		response = errorEnvelope(id, handlerErr)
	}
	err := c.enqueue(response, false)
	if handlerErr == nil && isLimitExceeded(err) {
		err = c.enqueue(errorEnvelope(id, NativeKind(ErrorLimitExceeded)), false)
	}
	if err != nil {
		c.abort(err)
	}
}

func errorEnvelope(id jsontext.Value, handlerErr error) envelope {
	failure := &wireError{Code: CodeInternal, Message: handlerErr.Error()}
	if coded, ok := errors.AsType[*RPCError](handlerErr); ok {
		failure = &wireError{Code: coded.Code, Message: coded.Message, Data: coded.Data}
	}
	return envelope{JSONRPC: "2.0", ID: id, Error: failure}
}

func isLimitExceeded(err error) bool {
	data, ok := ErrorDataOf(err)
	return ok && data.Kind == ErrorLimitExceeded
}

func (c *Conn) enqueue(e envelope, delta bool) error {
	if c.isClosed() {
		return io.ErrClosedPipe
	}
	c.enqueueMu.Lock()
	err := c.enqueueLocked(e, delta)
	c.enqueueMu.Unlock()
	return c.finishEnqueue(err)
}

func (c *Conn) enqueueLocked(e envelope, delta bool) error {
	if delta && isDeltaMethod(e.Method) {
		if stream, err := parseDelta(e.Params); err == nil {
			return c.queue.pushStreamed(e.Method, stream, nil)
		}
	}
	b, err := marshalFrame(e)
	if err != nil {
		return err
	}
	return c.queue.push(b, e.Method, e.Params, delta, nil)
}

func (c *Conn) finishEnqueue(err error) error {
	if errors.Is(err, io.ErrShortBuffer) {
		return errors.Join(io.ErrShortBuffer, c.slowClose())
	}
	return err
}

func marshalFrame(e envelope) ([]byte, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	if len(b) >= FrameLimit {
		return nil, NativeKind(ErrorLimitExceeded)
	}
	return b, nil
}

func (c *Conn) slowClose() error {
	slog.Error("rpc: closing slow client " + c.remote)
	if err := c.Close(); err != nil {
		return fmt.Errorf("close slow client: %w", err)
	}
	return nil
}

func peerName(rwc io.ReadWriteCloser) string {
	type adder interface{ RemoteAddr() net.Addr }
	if addr, ok := rwc.(adder); ok {
		if remote := addr.RemoteAddr(); remote != nil {
			return remote.String()
		}
	}
	return "unknown"
}

func (c *Conn) writeLoop() {
	for {
		item, ok := c.queue.pop(c.closed)
		if !ok {
			return
		}
		if item.flushed != nil {
			close(item.flushed)
			continue
		}
		b, err := item.line()
		if err != nil {
			c.abort(fmt.Errorf("encode queued response: %w", err))
			return
		}
		if len(b) >= FrameLimit {
			c.abort(NativeKind(ErrorLimitExceeded))
			return
		}
		if _, writeErr := c.Write(append(b, '\n')); writeErr != nil {
			c.writeFailed(writeErr)
			return
		}
	}
}

func (c *Conn) writeFailed(writeErr error) {
	c.queue.close()
	if c.clientMessages != nil {
		c.closeTransport()
		return
	}
	if closeErr := c.Close(); closeErr != nil {
		slog.Debug("rpc: close after write failure", "error", closeErr, "writeError", writeErr)
	}
}

func (c *Conn) drainAfterRead() {
	handled := make(chan struct{})
	go func() {
		c.handlers.Wait()
		close(handled)
	}()
	timer := time.NewTimer(drainLimit)
	defer timer.Stop()
	select {
	case <-handled:
	case <-timer.C:
		slog.Warn("rpc: closing with unanswered requests after the peer stopped sending", "limit", drainLimit)
		return
	case <-c.closed:
		return
	}
	flushed := make(chan struct{})
	c.queue.mu.Lock()
	accepted := c.queue.append(queued{flushed: flushed})
	c.queue.mu.Unlock()
	if !accepted {
		return
	}
	select {
	case <-flushed:
	case <-timer.C:
	case <-c.closed:
	}
}

type requestIDKey struct{}

type responderKey struct{}

type (
	orderedRequestsKey struct{}
	deliveredKey       struct{}
	receivedAtKey      struct{}
)

func WithOrderedRequests(ctx context.Context) context.Context {
	return context.WithValue(ctx, orderedRequestsKey{}, true)
}

func Delivered(ctx context.Context) {
	if deliver, ok := ctx.Value(deliveredKey{}).(func()); ok {
		deliver()
	}
}

var ErrResponded = errors.New("rpc: the request handler sent its own responses")

func ClientResponder(ctx context.Context) func(result any) error {
	if respond, ok := ctx.Value(responderKey{}).(func(any) error); ok {
		return respond
	}
	return func(any) error { return errors.New("rpc: no server request to answer") }
}

func ClientRequestTime(ctx context.Context) time.Time {
	if received, ok := ctx.Value(receivedAtKey{}).(time.Time); ok {
		return received
	}
	return time.Now()
}

func ClientRequestID(ctx context.Context) (string, error) {
	raw, _ := ctx.Value(requestIDKey{}).(jsontext.Value)
	var id string
	err := json.Unmarshal(raw, &id)
	return id, err
}

func mergeDelta(items []queued, method string, next *queuedDelta) bool {
	for _, item := range slices.Backward(items) {
		current := item.stream
		if item.method != method || current == nil || current.itemID != next.itemID {
			continue
		}
		current.text = append(current.text, next.text...)
		return true
	}
	return false
}
