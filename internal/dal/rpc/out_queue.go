package rpc

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"
)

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
		itemID     string
		text       []byte
		params     jsontext.Value
		hasItemID  bool
		hasText    bool
		baseBytes  int
		textBytes  int
		queuedSize int
	}
	outQueue struct {
		mu        sync.Mutex
		items     []queued
		buf       []queued
		last      map[string]*queuedDelta
		wake      chan struct{}
		bytes     int
		byteLimit int
		closed    bool
	}
)

func newOutQueue() *outQueue {
	return &outQueue{last: make(map[string]*queuedDelta), wake: make(chan struct{}, 1)}
}

func (q *outQueue) close() {
	q.mu.Lock()
	q.closed = true
	clear(q.items)
	q.items = nil
	q.buf = nil
	clear(q.last)
	q.bytes = 0
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *outQueue) push(b []byte, method string, params jsontext.Value, delta bool, closeFn func() error) error {
	return q.finish(newQueued(b, method, params, delta), closeFn)
}

func (q *outQueue) pushStreamed(method string, stream queuedDelta, closeFn func() error) error {
	if len(stream.params) > 0 && stream.baseBytes == 0 {
		base, err := deltaEnvelopeBaseBytes(method, &stream)
		if err != nil {
			return err
		}
		stream.baseBytes = base
	}
	stream.textBytes = escapedTextBytes(stream.text)
	if stream.baseBytes > 0 && stream.baseBytes+stream.textBytes > FrameLimit {
		return NativeKind(ErrorLimitExceeded)
	}
	item := queued{method: method, delta: true, stream: &stream, size: len(stream.text)}
	return q.finish(item, closeFn)
}

func (q *outQueue) finish(item queued, closeFn func() error) error {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return io.ErrClosedPipe
	}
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
		return rejectFullQueue(closeFn)
	}
	return nil
}

func rejectFullQueue(closeFn func() error) error {
	if closeFn == nil {
		return io.ErrShortBuffer
	}
	return errors.Join(io.ErrShortBuffer, closeFn())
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
	if prev.baseBytes > 0 && prev.baseBytes+prev.textBytes+item.stream.textBytes > FrameLimit {
		return false
	}
	prev.text = append(prev.text, item.stream.text...)
	prev.textBytes += item.stream.textBytes
	prev.queuedSize += growth
	q.bytes += growth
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
	if q.closed {
		return false
	}
	if item.size == 0 {
		item.size = len(item.b)
	}
	if len(q.items) >= 4096 || q.byteLimit > 0 && q.bytes+item.size > q.byteLimit {
		return false
	}
	if item.stream != nil {
		item.stream.queuedSize = item.size
	}
	q.bytes += item.size
	q.growAppend(item)
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

func (q *outQueue) growAppend(item queued) {
	if len(q.items) == cap(q.items) && cap(q.items) < cap(q.buf) {
		n := copy(q.buf, q.items)
		clear(q.buf[n:cap(q.buf)])
		q.items = q.buf[:n]
	}
	q.items = append(q.items, item)
	if cap(q.items) > cap(q.buf) {
		q.buf = q.items[:cap(q.items)]
	}
}

func (q *outQueue) pop(closed <-chan struct{}) (queued, bool) {
	for {
		if item, ok, done := q.tryPop(closed); done || ok {
			return item, ok
		}
		select {
		case <-closed:
			return queued{}, false
		case <-q.wake:
		}
	}
}

func (q *outQueue) tryPop(closed <-chan struct{}) (queued, bool, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed && closed != nil {
		return queued{}, false, true
	}
	if len(q.items) == 0 {
		return queued{}, false, false
	}
	item := q.items[0]
	q.items[0] = queued{}
	q.items = q.items[1:]
	if len(q.items) == 0 && cap(q.buf) > 0 {
		q.items = q.buf[:0]
	}
	size := item.size
	if item.stream != nil {
		size = item.stream.queuedSize
	}
	q.bytes -= size
	q.forget(item)
	return item, true, false
}

type byteCounter int

func (c *byteCounter) Write(p []byte) (int, error) {
	*c += byteCounter(len(p))
	return len(p), nil
}

func deltaEnvelopeBaseBytes(method string, delta *queuedDelta) (int, error) {
	var count byteCounter
	empty := *delta
	empty.text = nil
	encoder := jsontext.NewEncoder(&count)
	if err := writeDeltaEnvelope(encoder, method, &empty); err != nil {
		return 0, fmt.Errorf("measure delta notification: %w", err)
	}
	return int(count), nil
}

func escapedTextBytes(text []byte) int {
	total := 0
	for i := 0; i < len(text); {
		_, size := utf8.DecodeRune(text[i:])
		total += escapedWidth(text[i : i+size])
		i += size
	}
	return total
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
