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
	"strings"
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
	drainLimit              = 30 * time.Second
)

type Conn struct {
	io.ReadWriteCloser
	ctx            context.Context
	cancel         context.CancelFunc
	handler        Handler
	admit          func() bool
	clientHandler  ClientHandler
	clientMessages chan envelope
	dispatched     chan struct{}
	ordered        bool
	received       chan struct{}
	pending        map[string]*pendingCall
	mu             sync.Mutex
	ids            uint64
	queue          *outQueue
	closed         chan struct{}
	once           sync.Once
	transportOnce  sync.Once
	closeErr       error
	handlers       sync.WaitGroup
	remote         string
	clientReqMu    sync.Mutex
	clientReqs     map[string]*clientReq
	stream         atomic.Pointer[orderedStream]
	cancelAccepted atomic.Bool
	cancelRemote   atomic.Bool
	serverReqMu    sync.Mutex
	serverReqs     map[string]*serverReq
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
	return &Conn{ReadWriteCloser: rwc, ctx: ctx, handler: handler, admit: admit, pending: make(map[string]*pendingCall), queue: newOutQueue(), closed: make(chan struct{}), received: make(chan struct{}), remote: peerName(rwc)}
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
	c.clientMessages = make(chan envelope, ClientDispatchQueueSize)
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
	key := string(idv)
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
	select {
	case <-ctx.Done():
		c.removePending(key)
		c.cancelRemotely(idv)
		return true, ctx.Err()
	case <-c.closed:
		c.removePending(key)
		return true, io.ErrClosedPipe
	case <-c.received:
		c.removePending(key)
		return true, io.ErrClosedPipe
	case r := <-pc.ch:
		defer close(pc.done)
		if r.err != nil {
			return true, fmt.Errorf("rpc error %d: %w", r.err.Code, &RPCError{Code: r.err.Code, Message: r.err.Message, Data: r.err.Data})
		}
		if result == nil {
			return true, nil
		}
		return true, json.Unmarshal(r.result, result)
	}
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
		c.closeTransport()
		c.mu.Lock()
		c.pending = make(map[string]*pendingCall)
		c.mu.Unlock()
	})
	return c.closeErr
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
	select {
	case c.clientMessages <- e:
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
	pc := c.claim(string(e.ID), e)
	if pc == nil {
		return
	}
	pc.ch <- response{result: e.Result, err: e.Error}
	select {
	case <-pc.done:
	case <-pc.abandoned:
	case <-c.closed:
	}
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
	c.handlers.Go(func() {
		defer tracked.finish()
		c.handleRequest(ctx, e)
	})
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
		failure := &wireError{Code: CodeInternal, Message: handlerErr.Error()}
		if coded, ok := errors.AsType[*RPCError](handlerErr); ok {
			failure = &wireError{Code: coded.Code, Message: coded.Message, Data: coded.Data}
		}
		response = envelope{JSONRPC: "2.0", ID: id, Error: failure}
	}
	if err := c.enqueue(response, false); err != nil {
		c.abort(err)
	}
}

func (c *Conn) clientDispatchLoop() {
	defer close(c.dispatched)
	for {
		select {
		case e, open := <-c.clientMessages:
			if !open {
				return
			}
			if len(e.ID) > 0 {
				c.dispatchClientRequest(e)
				continue
			}
			c.cancelClientRequest(e)
			c.handleClientMessage(e)
		case <-c.closed:
			return
		}
	}
}

type clientReq struct {
	cancel context.CancelFunc
}

func (c *Conn) dispatchClientRequest(e envelope) {
	ctx, cancel := context.WithCancel(c.ctx)
	ctx = context.WithValue(ctx, requestIDKey{}, e.ID)
	ctx = context.WithValue(ctx, responderKey{}, func(result any) error { return c.respond(e.ID, result) })
	delivered := make(chan struct{})
	deliver := sync.OnceFunc(func() { close(delivered) })
	ctx = context.WithValue(ctx, deliveredKey{}, deliver)
	key := string(e.ID)
	entry := &clientReq{cancel: cancel}
	c.clientReqMu.Lock()
	if c.clientReqs == nil {
		c.clientReqs = make(map[string]*clientReq)
	}
	if old, ok := c.clientReqs[key]; ok {
		old.cancel()
	}
	c.clientReqs[key] = entry
	c.clientReqMu.Unlock()
	c.handlers.Go(func() {
		defer func() {
			deliver()
			cancel()
			c.clientReqMu.Lock()
			if c.clientReqs[key] == entry {
				delete(c.clientReqs, key)
			}
			c.clientReqMu.Unlock()
		}()
		c.handleClientRequest(ctx, e)
	})
	if c.ordered {
		select {
		case <-delivered:
		case <-c.closed:
		}
	}
}

func (c *Conn) cancelClientRequest(e envelope) {
	method, params := e.Method, e.Params
	if method == MethodEvent {
		var event struct {
			Method string         `json:"method"`
			Params jsontext.Value `json:"params"`
		}
		if err := json.Unmarshal(params, &event); err != nil {
			return
		}
		method, params = event.Method, event.Params
	}
	if method != "serverRequest/resolved" {
		return
	}
	var n struct {
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal(params, &n); err != nil || n.RequestID == "" {
		return
	}
	idv, err := json.Marshal(n.RequestID)
	if err != nil {
		return
	}
	c.clientReqMu.Lock()
	entry := c.clientReqs[string(idv)]
	c.clientReqMu.Unlock()
	if entry != nil {
		entry.cancel()
	}
}

func (c *Conn) handleClientMessage(e envelope) {
	if len(e.ID) == 0 {
		if c.clientHandler != nil {
			c.clientHandler.Notification(e.Method, e.Params)
		}
		return
	}
	c.handleClientRequest(c.ctx, e)
}

func (c *Conn) handleClientRequest(ctx context.Context, e envelope) {
	if c.clientHandler == nil {
		c.replyError(e.ID, -32601, "Method not found")
		return
	}
	result, handlerErr := c.clientHandler.Request(ctx, e.Method, e.Params)
	if errors.Is(handlerErr, ErrResponded) {
		return
	}
	if handlerErr != nil {
		code, message := -32603, handlerErr.Error()
		if coded, ok := errors.AsType[*RPCError](handlerErr); ok {
			code, message = coded.Code, coded.Message
		}
		c.replyError(e.ID, code, message)
		return
	}
	if err := c.respond(e.ID, result); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		c.replyError(e.ID, -32603, err.Error())
	}
}

func (c *Conn) respond(id jsontext.Value, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if enqueueErr := c.enqueue(envelope{JSONRPC: "2.0", ID: id, Result: raw}, false); enqueueErr != nil {
		c.abort(enqueueErr)
		return io.ErrClosedPipe
	}
	return nil
}

func (c *Conn) replyError(id jsontext.Value, code int, msg string) {
	if err := c.enqueue(envelope{JSONRPC: "2.0", ID: id, Error: &wireError{Code: code, Message: msg}}, false); err != nil {
		c.abort(err)
	}
}

func (c *Conn) abort(enqueueErr error) {
	if err := c.Close(); err != nil {
		slog.Debug("rpc: close after enqueue failure", "error", err, "enqueueError", enqueueErr)
		return
	}
	slog.Debug("rpc: closed after enqueue failure", "error", enqueueErr)
}

func (c *Conn) enqueue(e envelope, delta bool) error {
	if delta && isDeltaMethod(e.Method) {
		if stream, err := parseDelta(e.Params); err == nil {
			return c.queue.pushStreamed(e.Method, stream, c.slowClose)
		}
	}
	b, err := marshalFrame(e)
	if err != nil {
		return err
	}
	return c.queue.push(b, e.Method, e.Params, delta, c.slowClose)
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
		if _, writeErr := c.Write(append(b, '\n')); writeErr != nil {
			c.writeFailed(writeErr)
			return
		}
	}
}

func (c *Conn) writeFailed(writeErr error) {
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

type (
	queued struct {
		b       []byte
		method  string
		delta   bool
		stream  *queuedDelta
		event   *queuedEvent
		size    int
		flushed chan struct{}
	}
	queuedDelta struct {
		itemID    string
		text      []byte
		params    jsontext.Value
		hasItemID bool
		hasText   bool
	}
	outQueue struct {
		mu        sync.Mutex
		items     []queued
		last      map[string]*queuedDelta
		wake      chan struct{}
		bytes     int
		byteLimit int
	}
)

func newOutQueue() *outQueue {
	return &outQueue{last: make(map[string]*queuedDelta), wake: make(chan struct{}, 1)}
}

func (q *outQueue) push(b []byte, method string, params jsontext.Value, delta bool, closeFn func() error) error {
	return q.finish(newQueued(b, method, params, delta), closeFn)
}

func (q *outQueue) pushStreamed(method string, stream queuedDelta, closeFn func() error) error {
	item := queued{method: method, delta: true, stream: &stream, size: len(stream.text)}
	return q.finish(item, closeFn)
}

func (q *outQueue) finish(item queued, closeFn func() error) error {
	q.mu.Lock()
	if q.merge(item) {
		q.mu.Unlock()
		return nil
	}
	if item.stream != nil {
		q.last[item.method+"\x00"+item.stream.itemID] = item.stream
	}
	accepted := q.append(item)
	q.mu.Unlock()
	if !accepted {
		return errors.Join(io.ErrShortBuffer, closeFn())
	}
	return nil
}

func newQueued(b []byte, method string, params jsontext.Value, delta bool) queued {
	delta = delta && isDeltaMethod(method)
	item := queued{b: b, method: method, delta: delta}
	if !delta {
		return item
	}
	stream, err := parseDelta(params)
	if err == nil {
		item.stream = &stream
	}
	return item
}

func (q *outQueue) merge(item queued) bool {
	if len(q.items) < 1024 || item.stream == nil {
		return false
	}
	prev, ok := q.last[item.method+"\x00"+item.stream.itemID]
	if !ok {
		return false
	}
	growth := len(item.stream.text)
	if q.byteLimit > 0 && q.bytes+growth > q.byteLimit {
		return false
	}
	prev.text = append(prev.text, item.stream.text...)
	q.bytes += growth
	for i := len(q.items) - 1; i >= 0; i-- {
		if q.items[i].stream == prev {
			q.items[i].size += growth
			break
		}
	}
	return true
}

func (q *outQueue) forget(item queued) {
	if item.stream == nil {
		return
	}
	key := item.method + "\x00" + item.stream.itemID
	if q.last[key] == item.stream {
		delete(q.last, key)
	}
}

func (q *outQueue) append(item queued) bool {
	if item.size == 0 {
		item.size = len(item.b)
	}
	if len(q.items) >= 4096 || q.byteLimit > 0 && q.bytes+item.size > q.byteLimit {
		return false
	}
	q.bytes += item.size
	q.items = append(q.items, item)
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

func (q *outQueue) pop(closed <-chan struct{}) (queued, bool) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			item := q.items[0]
			q.items[0] = queued{}
			q.items = q.items[1:]
			q.bytes -= item.size
			q.forget(item)
			q.mu.Unlock()
			return item, true
		}
		q.mu.Unlock()
		select {
		case <-closed:
			return queued{}, false
		case <-q.wake:
		}
	}
}

func isDeltaMethod(method string) bool {
	switch method {
	case "item/agentMessage/delta", "item/reasoning/textDelta", "item/commandExecution/outputDelta":
		return true
	default:
		return false
	}
}

func parseDelta(params jsontext.Value) (queuedDelta, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(params))
	opening, err := decoder.ReadToken()
	if err != nil {
		return queuedDelta{}, fmt.Errorf("read delta object: %w", err)
	}
	if opening.Kind() != '{' {
		return queuedDelta{}, fmt.Errorf("delta params must be an object")
	}
	result := queuedDelta{params: params}
	for decoder.PeekKind() != '}' {
		if err := result.readMember(decoder); err != nil {
			return queuedDelta{}, err
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return queuedDelta{}, fmt.Errorf("close delta object: %w", err)
	}
	if !result.hasItemID || !result.hasText {
		return queuedDelta{}, fmt.Errorf("delta params need string itemId and delta")
	}
	return result, nil
}

func (d *queuedDelta) readMember(decoder *jsontext.Decoder) error {
	name, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("read delta member: %w", err)
	}
	member := strings.Clone(name.String())
	switch member {
	case "itemId":
		d.itemID, err = readJSONString(decoder)
		d.hasItemID = err == nil
	case "delta":
		var text string
		text, err = readJSONString(decoder)
		d.text = []byte(text)
		d.hasText = err == nil
	default:
		err = decoder.SkipValue()
	}
	if err != nil {
		return fmt.Errorf("read delta member %q: %w", member, err)
	}
	return nil
}

func readJSONString(decoder *jsontext.Decoder) (string, error) {
	token, err := decoder.ReadToken()
	if err != nil {
		return "", fmt.Errorf("read string: %w", err)
	}
	if token.Kind() != '"' {
		return "", fmt.Errorf("expected a JSON string")
	}
	return strings.Clone(token.String()), nil
}

func (q *queued) line() ([]byte, error) {
	if q.event != nil {
		return q.event.line()
	}
	if q.stream == nil {
		return q.b, nil
	}
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out)
	if err := writeDeltaEnvelope(encoder, q.method, q.stream); err != nil {
		return nil, fmt.Errorf("write delta notification: %w", err)
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func writeDeltaEnvelope(encoder *jsontext.Encoder, method string, delta *queuedDelta) error {
	tokens := [...]jsontext.Token{
		jsontext.BeginObject,
		jsontext.String("jsonrpc"), jsontext.String("2.0"),
		jsontext.String("method"), jsontext.String(method),
		jsontext.String("params"),
	}
	for _, token := range tokens {
		if err := writeJSONToken(encoder, token); err != nil {
			return err
		}
	}
	if err := writeDeltaParams(encoder, delta); err != nil {
		return err
	}
	return writeJSONToken(encoder, jsontext.EndObject)
}

func writeDeltaParams(encoder *jsontext.Encoder, delta *queuedDelta) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(delta.params))
	opening, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("read params: %w", err)
	}
	if writeErr := writeJSONToken(encoder, opening); writeErr != nil {
		return writeErr
	}
	for decoder.PeekKind() != '}' {
		if writeErr := writeDeltaMember(encoder, decoder, delta.text); writeErr != nil {
			return writeErr
		}
	}
	closing, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("close params: %w", err)
	}
	return writeJSONToken(encoder, closing)
}

func writeDeltaMember(encoder *jsontext.Encoder, decoder *jsontext.Decoder, text []byte) error {
	name, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("read member name: %w", err)
	}
	if writeErr := writeJSONToken(encoder, name); writeErr != nil {
		return writeErr
	}
	if name.String() == "delta" {
		if skipErr := decoder.SkipValue(); skipErr != nil {
			return fmt.Errorf("skip original delta: %w", skipErr)
		}
		return writeJSONToken(encoder, jsontext.String(string(text)))
	}
	value, err := decoder.ReadValue()
	if err != nil {
		return fmt.Errorf("read member value: %w", err)
	}
	if err := encoder.WriteValue(value); err != nil {
		return fmt.Errorf("write member value: %w", err)
	}
	return nil
}

func writeJSONToken(encoder *jsontext.Encoder, token jsontext.Token) error {
	if err := encoder.WriteToken(token); err != nil {
		return fmt.Errorf("write JSON token: %w", err)
	}
	return nil
}

type requestIDKey struct{}

type responderKey struct{}

type (
	orderedRequestsKey struct{}
	deliveredKey       struct{}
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
