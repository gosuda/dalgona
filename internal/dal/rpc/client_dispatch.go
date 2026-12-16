package rpc

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"
)

func (c *Conn) clientDispatchLoop() {
	defer close(c.dispatched)
	for {
		select {
		case msg, open := <-c.clientMessages:
			if !open {
				return
			}
			if !c.awaitBarriers(msg.wait) {
				return
			}
			c.dispatchClientMessage(msg)
		case <-c.closed:
			return
		}
	}
}

func (c *Conn) awaitBarriers(wait []*pendingCall) bool {
	for _, pc := range wait {
		select {
		case <-pc.done:
		case <-pc.abandoned:
		case <-c.closed:
			return false
		}
	}
	return true
}

func (c *Conn) dispatchClientMessage(msg clientMessage) {
	e := msg.env
	if len(e.ID) > 0 {
		c.dispatchClientRequest(e, msg.receivedAt)
		return
	}
	c.cancelClientRequest(e)
	c.handleClientMessage(e)
}

type clientReq struct {
	cancel context.CancelFunc
}

func (c *Conn) dispatchClientRequest(e envelope, receivedAt time.Time) {
	ctx, cancel := context.WithCancel(c.ctx)
	ctx = context.WithValue(ctx, requestIDKey{}, e.ID)
	ctx = context.WithValue(ctx, receivedAtKey{}, receivedAt)
	ctx = context.WithValue(ctx, responderKey{}, func(result any) error { return c.respond(e.ID, result) })
	delivered := make(chan struct{})
	deliver := sync.OnceFunc(func() { close(delivered) })
	ctx = context.WithValue(ctx, deliveredKey{}, deliver)
	key := string(e.ID)
	entry := &clientReq{cancel: cancel}
	if !c.registerClientReq(key, entry) {
		cancel()
		c.replyError(e.ID, errorCodes[ErrorBusy], "too many concurrent requests")
		return
	}
	c.handlers.Go(func() {
		defer func() {
			deliver()
			cancel()
			c.finishClientReq(key, entry)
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

func (c *Conn) registerClientReq(key string, entry *clientReq) bool {
	c.clientReqMu.Lock()
	defer c.clientReqMu.Unlock()
	if c.activeClient >= MaxConcurrentHandlers {
		return false
	}
	c.activeClient++
	if c.clientReqs == nil {
		c.clientReqs = make(map[string]*clientReq)
	}
	if old, ok := c.clientReqs[key]; ok {
		old.cancel()
	}
	c.clientReqs[key] = entry
	return true
}

func (c *Conn) finishClientReq(key string, entry *clientReq) {
	c.clientReqMu.Lock()
	c.activeClient--
	if c.clientReqs[key] == entry {
		delete(c.clientReqs, key)
	}
	c.clientReqMu.Unlock()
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
