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
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type boundedServerProbe struct {
	active    atomic.Int64
	maxActive atomic.Int64
	ran       atomic.Int64
	entered   chan struct{}
	release   chan struct{}
}

func (p *boundedServerProbe) recordEnter() {
	cur := p.active.Add(1)
	for {
		prev := p.maxActive.Load()
		if cur <= prev || p.maxActive.CompareAndSwap(prev, cur) {
			return
		}
	}
}

func (p *boundedServerProbe) handle(ctx context.Context, method string, _ jsontext.Value) (jsontext.Value, error) {
	p.recordEnter()
	defer p.active.Add(-1)
	scoped, release := RequestScope(ctx)
	defer release()
	if method == "work/hold" {
		p.entered <- struct{}{}
		select {
		case <-p.release:
		case <-scoped.Done():
			return nil, NativeKind(ErrorCancelled)
		}
	}
	if errors.Is(context.Cause(scoped), ErrRequestCancelled) {
		return nil, NativeKind(ErrorCancelled)
	}
	p.ran.Add(1)
	return jsontext.Value(`"ok"`), nil
}

func waitSignalCount(t *testing.T, ch <-chan struct{}, count int, desc string) {
	t.Helper()
	timer := time.NewTimer(waitLimit)
	defer timer.Stop()
	for range count {
		select {
		case <-ch:
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

func waitServerCancelFlag(t *testing.T, server *Conn, key string) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		if hasServerCancelFlag(server, key) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("cancel flag never observed for request %s", key)
}

func hasServerCancelFlag(server *Conn, key string) bool {
	server.serverReqMu.Lock()
	req := server.serverReqs[key]
	server.serverReqMu.Unlock()
	if req == nil {
		return false
	}
	req.mu.Lock()
	defer req.mu.Unlock()
	return req.requested
}

func readReplyMap(t *testing.T, reader *bufio.Reader, total int) map[string]envelope {
	t.Helper()
	replies := make(map[string]envelope, total)
	for range total {
		env, err := readEnvelope(reader)
		if err != nil {
			t.Fatalf("read reply: %v", err)
		}
		replies[requestKey(env.ID)] = env
	}
	return replies
}

func verifyBoundedReplies(t *testing.T, replies map[string]envelope, total, cancelID int) {
	t.Helper()
	cancelledKey := strconv.Itoa(cancelID)
	for id := range total {
		key := strconv.Itoa(id)
		env, ok := replies[key]
		if !ok {
			t.Fatalf("missing reply for id %s", key)
		}
		if key == cancelledKey {
			if env.Error == nil || env.Error.Code != -32019 {
				t.Fatalf("cancelled queued reply %s = %+v, want -32019", key, env.Error)
			}
			continue
		}
		if env.Error != nil || string(env.Result) != `"ok"` {
			t.Fatalf("reply %s = (%s, %+v), want ok", key, env.Result, env.Error)
		}
	}
}

func sendIDBatch(t *testing.T, conn net.Conn, start, end int, method string) {
	t.Helper()
	lines := make([]string, 0, end-start)
	for id := start; id < end; id++ {
		lines = append(lines, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q}`, id, method))
	}
	writeLines(t, conn, lines...)
}

func TestServerBoundsConcurrentHandlersAndQueuesOverflow(t *testing.T) {
	left, right := net.Pipe()
	probe := &boundedServerProbe{entered: make(chan struct{}, MaxConcurrentHandlers), release: make(chan struct{})}
	server := NewConn(t.Context(), left, probe.handle)
	server.OpenStream("s1", nil)
	closeRPCPair(t, server, right)

	reader := bufio.NewReader(right)
	const queuedCount = 20
	sendIDBatch(t, right, 0, MaxConcurrentHandlers, "work/hold")
	waitSignalCount(t, probe.entered, MaxConcurrentHandlers, "active server handlers")

	sendIDBatch(t, right, MaxConcurrentHandlers, MaxConcurrentHandlers+queuedCount, "work/fast")
	cancelID := MaxConcurrentHandlers + 5
	writeLines(t, right, fmt.Sprintf(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":%d}}`, cancelID))
	waitServerCancelFlag(t, server, strconv.Itoa(cancelID))

	if got := probe.maxActive.Load(); got != MaxConcurrentHandlers {
		t.Fatalf("maxActive = %d, want %d", got, MaxConcurrentHandlers)
	}
	if ran := probe.ran.Load(); ran != 0 {
		t.Fatalf("queued requests ran while %d handlers blocked: %d", MaxConcurrentHandlers, ran)
	}

	close(probe.release)
	total := MaxConcurrentHandlers + queuedCount
	replies := readReplyMap(t, reader, total)
	if got := probe.maxActive.Load(); got != MaxConcurrentHandlers {
		t.Fatalf("maxActive after drain = %d, want %d", got, MaxConcurrentHandlers)
	}
	verifyBoundedReplies(t, replies, total, cancelID)
}

type clientBusyProbe struct {
	entered chan string
	release chan struct{}
}

func (p *clientBusyProbe) Notification(string, jsontext.Value) {}

func (p *clientBusyProbe) Request(ctx context.Context, _ string, _ jsontext.Value) (any, error) {
	id, _ := ctx.Value(requestIDKey{}).(jsontext.Value)
	p.entered <- strings.Trim(string(id), `"`)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
		return map[string]string{"decision": "accept"}, nil
	}
}

func waitEnteredIDs(t *testing.T, entered <-chan string, count int) {
	t.Helper()
	timer := time.NewTimer(waitLimit)
	defer timer.Stop()
	for range count {
		select {
		case <-entered:
		case <-timer.C:
			t.Fatalf("timed out waiting for %d client requests", count)
		}
	}
}

func readUntilEnvelope(t *testing.T, reader *bufio.Reader, id string) envelope {
	t.Helper()
	want := `"` + id + `"`
	for {
		env, err := readEnvelope(reader)
		if err != nil {
			t.Fatalf("read client reply: %v", err)
		}
		if string(env.ID) == want {
			return env
		}
	}
}

func waitClientSlotsAvailable(t *testing.T, client *Conn) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		client.clientReqMu.Lock()
		active := client.activeClient
		client.clientReqMu.Unlock()
		if active < MaxConcurrentHandlers {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("activeClient did not drop below MaxConcurrentHandlers after serverRequest/resolved")
}

func TestDialBusyClientsNeverStallServerRequestResolved(t *testing.T) {
	left, right := net.Pipe()
	h := &clientBusyProbe{entered: make(chan string, MaxConcurrentHandlers+2), release: make(chan struct{})}
	client := Dial(t.Context(), right, h)
	closeRPCPair(t, client, left)
	reader := bufio.NewReader(left)

	for i := range MaxConcurrentHandlers {
		writeLine(t, left, envelope{
			JSONRPC: "2.0",
			ID:      jsontext.Value(fmt.Sprintf(`"busy-%d"`, i)),
			Method:  "item/commandExecution/requestApproval",
			Params:  jsontext.Value(`{"threadId":"t"}`),
		})
	}
	waitEnteredIDs(t, h.entered, MaxConcurrentHandlers)

	writeLine(t, left, envelope{
		JSONRPC: "2.0",
		ID:      jsontext.Value(`"busy-overflow"`),
		Method:  "item/commandExecution/requestApproval",
		Params:  jsontext.Value(`{"threadId":"t"}`),
	})
	busyReply := readUntilEnvelope(t, reader, "busy-overflow")
	if busyReply.Error == nil || busyReply.Error.Code != errorCodes[ErrorBusy] || busyReply.Error.Message != "too many concurrent requests" {
		t.Fatalf("busy reply = %+v, want ErrorBusy", busyReply.Error)
	}

	writeLine(t, left, envelope{
		JSONRPC: "2.0",
		Method:  "serverRequest/resolved",
		Params:  jsontext.Value(`{"threadId":"t","requestId":"busy-0"}`),
	})
	if resolvedReply := readUntilEnvelope(t, reader, "busy-0"); resolvedReply.Error == nil {
		t.Fatal("resolved request did not return error reply")
	}

	waitClientSlotsAvailable(t, client)
	writeLine(t, left, envelope{
		JSONRPC: "2.0",
		ID:      jsontext.Value(`"busy-replacement"`),
		Method:  "item/commandExecution/requestApproval",
		Params:  jsontext.Value(`{"threadId":"t"}`),
	})
	waitEnteredIDs(t, h.entered, 1)
	close(h.release)
	readReplyMap(t, reader, MaxConcurrentHandlers)
}

type blockingDecodeProbe struct {
	entered chan struct{}
	release chan struct{}
	applied *atomic.Bool
}

func (p *blockingDecodeProbe) UnmarshalJSON([]byte) error {
	close(p.entered)
	<-p.release
	p.applied.Store(true)
	return nil
}

type decodeOrderHandler struct {
	applied  *atomic.Bool
	observed chan bool
}

func (h *decodeOrderHandler) Notification(method string, _ jsontext.Value) {
	if method == "test/after" {
		h.observed <- h.applied.Load()
	}
}

func (h *decodeOrderHandler) Request(context.Context, string, jsontext.Value) (any, error) {
	return nil, errors.New("unexpected request")
}

func waitCallError(t *testing.T, ch <-chan error, desc string) {
	t.Helper()
	select {
	case err := <-ch:
		if err != nil {
			t.Fatalf("%s error = %v", desc, err)
		}
	case <-time.After(waitLimit):
		t.Fatalf("%s timed out", desc)
	}
}

func waitFlagChannel(t *testing.T, ch <-chan bool, desc string) {
	t.Helper()
	select {
	case ok := <-ch:
		if !ok {
			t.Fatalf("%s observed false", desc)
		}
	case <-time.After(waitLimit):
		t.Fatalf("%s timed out", desc)
	}
}

func testConcurrentCallUnblockedByDecode(t *testing.T) {
	t.Helper()
	var applied atomic.Bool
	h := &decodeOrderHandler{applied: &applied, observed: make(chan bool, 1)}
	left, right := net.Pipe()
	client := Dial(t.Context(), left, h)
	closeRPCPair(t, client, right)
	reader := bufio.NewReader(right)

	probe := &blockingDecodeProbe{entered: make(chan struct{}), release: make(chan struct{}), applied: &applied}
	call1Done := make(chan error, 1)
	go func() { call1Done <- client.Call(t.Context(), "probe/slow", nil, probe) }()

	req1, err := readEnvelope(reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, writeErr := fmt.Fprintf(right, "{\"id\":%s,\"result\":\"one\"}\n{\"method\":\"test/after\",\"params\":{}}\n", req1.ID); writeErr != nil {
		t.Fatal(writeErr)
	}
	waitSignalCount(t, probe.entered, 1, "first UnmarshalJSON")
	select {
	case got := <-h.observed:
		t.Fatalf("notification delivered before response decode completed: applied=%v", got)
	default:
	}

	call2Done := make(chan error, 1)
	var got2 string
	go func() { call2Done <- client.Call(t.Context(), "probe/fast", nil, &got2) }()
	req2, err := readEnvelope(reader)
	if err != nil {
		t.Fatal(err)
	}
	writeLine(t, right, envelope{ID: req2.ID, Result: jsontext.Value(`"two"`)})
	waitCallError(t, call2Done, "second concurrent call")
	if got2 != "two" {
		t.Fatalf("second call = %q, want two", got2)
	}

	close(probe.release)
	waitCallError(t, call1Done, "first call")
	waitFlagChannel(t, h.observed, "follow-up notification barrier")
	client.barrierMu.Lock()
	leaked := len(client.barriers)
	client.barrierMu.Unlock()
	if leaked != 0 {
		t.Fatalf("client barriers leaked %d entries", leaked)
	}
}

func testResponseBeforeImmediateEOF(t *testing.T) {
	t.Helper()
	for i := range 50 {
		left, right := net.Pipe()
		client := NewConn(t.Context(), left, nil)
		reader := bufio.NewReader(right)
		done := make(chan error, 1)
		var got string
		go func() { done <- client.Call(t.Context(), "ping", nil, &got) }()
		req, err := readEnvelope(reader)
		if err != nil {
			t.Fatalf("iter %d read request: %v", i, err)
		}
		writeLine(t, right, envelope{ID: req.ID, Result: jsontext.Value(`"ok"`)})
		_ = right.Close()
		if callErr := <-done; callErr != nil || got != "ok" {
			t.Fatalf("iter %d call = (%q, %v), want (ok, nil)", i, got, callErr)
		}
		_ = client.Close()
	}
}

func testAwaitRoundTripDeliversBufferedResponseAfterClose(t *testing.T) {
	t.Helper()
	for i := range 100 {
		c := &Conn{
			pending:  make(map[string]*pendingCall),
			closed:   make(chan struct{}),
			received: make(chan struct{}),
		}
		pc := &pendingCall{ch: make(chan response, 1), done: make(chan struct{})}
		pc.ch <- response{result: jsontext.Value(`"ok"`)}
		close(c.received)
		close(c.closed)
		var got string
		_, err := c.awaitRoundTrip(t.Context(), jsontext.Value("1"), "1", pc, &got)
		if err != nil || got != "ok" {
			t.Fatalf("iter %d awaitRoundTrip = (%q, %v), want (ok, nil)", i, got, err)
		}
	}
}

func TestNonBlockingResponseDecodingAndPeerEOF(t *testing.T) {
	t.Run("concurrent call finishes while earlier decode blocks", testConcurrentCallUnblockedByDecode)
	t.Run("response immediately before peer EOF is delivered", testResponseBeforeImmediateEOF)
	t.Run("buffered response delivered when closed and received are ready", testAwaitRoundTripDeliversBufferedResponseAfterClose)
}

func makeDeltaQueued(t *testing.T, itemID, text string) queuedDelta {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"threadId": "t1", "itemId": itemID, "delta": text})
	if err != nil {
		t.Fatal(err)
	}
	delta, err := parseDelta(raw)
	if err != nil {
		t.Fatal(err)
	}
	base, err := deltaEnvelopeBaseBytes("item/agentMessage/delta", &delta)
	if err != nil {
		t.Fatal(err)
	}
	delta.baseBytes = base
	return delta
}

func testOutQueuePushStreamedFrameLimit(t *testing.T) {
	t.Helper()
	q := newOutQueue()
	sample := makeDeltaQueued(t, "i1", "")
	maxOK := FrameLimit - sample.baseBytes
	okDelta := makeDeltaQueued(t, "i1", strings.Repeat("a", maxOK))
	if err := q.pushStreamed("item/agentMessage/delta", okDelta, nil); err != nil {
		t.Fatalf("exact FrameLimit-1 delta failed: %v", err)
	}
	item, ok := q.pop(nil)
	if !ok {
		t.Fatal("pop failed")
	}
	line, err := item.line()
	if err != nil || len(line) != FrameLimit-1 {
		t.Fatalf("line = (len=%d, %v), want len=%d", len(line), err, FrameLimit-1)
	}

	overDelta := makeDeltaQueued(t, "i1", strings.Repeat("b", maxOK+1))
	err = q.pushStreamed("item/agentMessage/delta", overDelta, nil)
	if data, ok := ErrorDataOf(err); !ok || data.Kind != ErrorLimitExceeded {
		t.Fatalf("FrameLimit delta err = %v (%+v), want ErrorLimitExceeded", err, data)
	}
	if len(q.items) != 0 {
		t.Fatalf("oversized delta queued %d items", len(q.items))
	}
}

func popQueuedLine(t *testing.T, q *outQueue) []byte {
	t.Helper()
	item, ok := q.pop(nil)
	if !ok {
		t.Fatal("expected queued item")
	}
	line, err := item.line()
	if err != nil {
		t.Fatalf("encode queued item: %v", err)
	}
	return line
}

func testOutQueueMergeStopsAtFrameLimit(t *testing.T) {
	t.Helper()
	q := newOutQueue()
	for range 1024 {
		if err := q.push([]byte("{}"), "turn/started", nil, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	sample := makeDeltaQueued(t, "m1", "")
	firstLen := FrameLimit - sample.baseBytes - 10
	if err := q.pushStreamed("item/agentMessage/delta", makeDeltaQueued(t, "m1", strings.Repeat("x", firstLen)), nil); err != nil {
		t.Fatal(err)
	}
	if err := q.pushStreamed("item/agentMessage/delta", makeDeltaQueued(t, "m1", strings.Repeat("y", 20)), nil); err != nil {
		t.Fatal(err)
	}
	if len(q.items) != 1026 {
		t.Fatalf("queue length = %d, want 1026 (unmerged over FrameLimit)", len(q.items))
	}
	for range 1024 {
		_, _ = q.pop(nil)
	}
	line1 := popQueuedLine(t, q)
	line2 := popQueuedLine(t, q)
	if len(line1) >= FrameLimit || len(line2) >= FrameLimit {
		t.Fatalf("popped delta line lengths = (%d, %d), want < %d", len(line1), len(line2), FrameLimit)
	}
}

func testOutQueueNotifyAfterClose(t *testing.T) {
	t.Helper()
	var log bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	left, right := net.Pipe()
	c := NewConn(t.Context(), left, nil)
	c.OpenStream("s1", nil)
	_ = c.Close()
	_ = right.Close()

	if err := c.Notify("turn/started", map[string]string{"turnId": "t"}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Notify after close = %v, want io.ErrClosedPipe", err)
	}
	if _, err := c.Publish("t1", "turn/started", jsontext.Value(`{}`)); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Publish after close = %v, want io.ErrClosedPipe", err)
	}
	if strings.Contains(log.String(), "closing slow client") {
		t.Fatalf("unexpected slow client log after Close: %s", log.String())
	}
}

func testOutQueueBackingReuse(t *testing.T) {
	t.Helper()
	q := newOutQueue()
	for range 20 {
		for range 500 {
			if err := q.push([]byte(`{"m":1}`), "turn/started", nil, false, nil); err != nil {
				t.Fatal(err)
			}
		}
		for range 500 {
			item, ok := q.pop(nil)
			if !ok || !slices.Equal(item.b, []byte(`{"m":1}`)) {
				t.Fatalf("unexpected item popped: (%v, %q)", ok, item.b)
			}
		}
	}
	if len(q.items) != 0 || cap(q.buf) > 2048 {
		t.Fatalf("len=%d cap(buf)=%d, backing array drifted under churn", len(q.items), cap(q.buf))
	}
}

func TestOutQueueHardeningAndReuse(t *testing.T) {
	t.Run("pushStreamed enforces FrameLimit including terminating newline", testOutQueuePushStreamedFrameLimit)
	t.Run("merge stops before FrameLimit and preserves distinct frames", testOutQueueMergeStopsAtFrameLimit)
	t.Run("notify and publish after close return closed pipe without slow client log", testOutQueueNotifyAfterClose)
	t.Run("sustained push and pop reuses queue backing storage", testOutQueueBackingReuse)
}

func checkReplyLimitError(t *testing.T, err error) {
	t.Helper()
	var coded *RPCError
	if !errors.As(err, &coded) || coded.Code != -32014 || coded.Message != "limit_exceeded" {
		t.Fatalf("error = %v, want -32014 limit_exceeded", err)
	}
}

func TestServerReplyFrameLimitKeepsConnectionAlive(t *testing.T) {
	left, right := net.Pipe()
	server := NewConn(t.Context(), left, func(_ context.Context, _ string, params jsontext.Value) (jsontext.Value, error) {
		var p struct {
			Size int `json:"size"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return json.Marshal(strings.Repeat("a", p.Size))
	})
	client := NewConn(t.Context(), right, nil)
	closeRPCPair(t, server, right)
	closeRPCPair(t, client, left)

	envelopePrefix := `{"jsonrpc":"2.0","id":1,"result":""}`
	exactMax := FrameLimit - 1 - len(envelopePrefix)
	var got string
	if err := client.Call(t.Context(), "echo", map[string]int{"size": exactMax}, &got); err != nil {
		t.Fatalf("N-1 reply failed: %v", err)
	}
	if len(got) != exactMax {
		t.Fatalf("N-1 reply length = %d, want %d", len(got), exactMax)
	}

	err := client.Call(t.Context(), "echo", map[string]int{"size": exactMax + 1}, &got)
	checkReplyLimitError(t, err)

	longID := strings.Repeat("k", 256)
	err = client.CallID(t.Context(), longID, "echo", map[string]int{"size": FrameLimit - 200}, &got)
	checkReplyLimitError(t, err)

	if err := client.Call(t.Context(), "echo", map[string]int{"size": 4}, &got); err != nil || got != "aaaa" {
		t.Fatalf("follow-up after reply limit = (%q, %v), want (aaaa, nil)", got, err)
	}
}

func pushMockServerTasks(c *Conn, count int) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	for range count {
		c.pushServerTaskLocked(serverTask{tracked: &serverReq{conn: c}})
	}
}

func popMockServerTasks(t *testing.T, c *Conn, count, round int) {
	t.Helper()
	for range count {
		if _, ok := c.nextServerTask(); !ok {
			t.Fatalf("round %d early empty before popping %d tasks", round, count)
		}
	}
}

func TestServerTaskQueueReusesBackingBuffer(t *testing.T) {
	left, right := net.Pipe()
	c := NewConn(t.Context(), left, nil)
	closeRPCPair(t, c, right)

	for round := range 20 {
		pushMockServerTasks(c, 200)
		popMockServerTasks(t, c, 100, round)
		pushMockServerTasks(c, 150)
		popMockServerTasks(t, c, 250, round)
		c.reqMu.Lock()
		qLen, qCap, bCap := len(c.reqQueue), cap(c.reqQueue), cap(c.reqBuf)
		c.reqMu.Unlock()
		if qLen != 0 || bCap == 0 || bCap > 2*ServerDispatchQueueSize || qCap != bCap {
			t.Fatalf("round %d queue state len=%d cap=%d bufCap=%d", round, qLen, qCap, bCap)
		}
	}

	_ = c.Close()
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	if c.reqQueue != nil || c.reqBuf != nil {
		t.Fatalf("close did not clear server queue: queue=%v buf=%v", c.reqQueue, c.reqBuf)
	}
}
