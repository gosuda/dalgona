package runner

import (
	"bufio"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func serveStallingTerminal(conn net.Conn, failing func() bool) {
	delivered := false
	serveFakeTerminal(conn, func(writer rpcWriter, msg rpcMessage) { serveStallMessage(writer, msg, failing, &delivered) })
}

func serveFakeTerminal(conn net.Conn, handle func(writer rpcWriter, msg rpcMessage)) {
	reader := bufio.NewReader(conn)
	writer := rpcWriter{w: conn, mu: &sync.Mutex{}}
	for {
		line, err := readLimitedLine(reader, maxRPCLine)
		if err != nil {
			return
		}
		msg, err := parseRPC(line)
		if err != nil || !msg.hasID {
			continue
		}
		handle(writer, msg)
	}
}

func serveStallMessage(writer rpcWriter, msg rpcMessage, failing func() bool, delivered *bool) {
	switch {
	case msg.method == "initialize":
		result, _ := encodeInitialize()
		_ = writeRPCResult(writer, msg.id, result)
	case msg.method == "terminal/open":
		result, _ := encodeTerminalOpened("stalling", TerminalLaunch{Shell: "/bin/sh", Sandbox: SandboxOff})
		_ = writeRPCResult(writer, msg.id, result)
	case msg.method == "terminal/read" && failing():
		_ = writeRPCError(writer, msg.id, rpcInternal, "exec server stalled")
	case msg.method == "terminal/read" && !*delivered:
		*delivered = true
		result, _ := encodeOutput(Output{Data: []byte("back"), Next: 4, Alive: true})
		_ = writeRPCResult(writer, msg.id, result)
	case msg.method == "terminal/read":
		result, _ := encodeOutput(Output{Next: 4, Alive: true})
		_ = writeRPCResult(writer, msg.id, result)
	default:
		_ = writeRPCResult(writer, msg.id, emptyObject())
	}
}

type stallRead struct {
	data    string
	elapsed time.Duration
	err     error
	term    Terminal
}

func readThroughStall(t *testing.T, stall time.Duration) stallRead {
	t.Helper()
	client, server := net.Pipe()
	recovers := time.Now().Add(stall)
	go serveStallingTerminal(server, func() bool { return time.Now().Before(recovers) })
	t.Cleanup(func() { _ = server.Close() })
	remote, err := NewRemote(t.Context(), "stall-test", client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	term, err := remote.OpenTerminal(t.Context(), TerminalSpec{Dir: "/work", Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	chunk := make([]byte, 16)
	n, readErr := term.Read(chunk)
	return stallRead{data: string(chunk[:n]), elapsed: time.Since(started), err: readErr, term: term}
}

func TestRemoteTerminalReadSurvivesAStallShorterThanTheLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := readThroughStall(t, 29*time.Second)
		data, elapsed, err, term := got.data, got.elapsed, got.err, got.term
		if err != nil || data != "back" || elapsed < 29*time.Second {
			t.Fatalf("read after a 29s stall = %q after %v, %v; want the retained bytes", data, elapsed, err)
		}
		select {
		case <-term.Done():
			t.Fatal("a recovered terminal reported an exit")
		default:
		}
	})
}

func TestRemoteTerminalReadMarksTheTerminalLostAfterTheLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := readThroughStall(t, 31*time.Second)
		data, elapsed, err, term := got.data, got.elapsed, got.err, got.term
		if !errors.Is(err, ErrTerminalLost) || data != "" || elapsed < remoteTerminalStall || elapsed >= 31*time.Second {
			t.Fatalf("read after a 31s stall = %q after %v, %v; want ErrTerminalLost at the 30s lease", data, elapsed, err)
		}
		select {
		case <-term.Done():
		default:
			t.Fatal("a lost terminal did not report its end")
		}
	})
}

func readLostTerminal(t *testing.T, lose func(conn net.Conn, writer rpcWriter, msg rpcMessage)) (stallRead, int) {
	t.Helper()
	client, server := net.Pipe()
	var reads atomic.Int32
	go serveFakeTerminal(server, func(writer rpcWriter, msg rpcMessage) {
		if msg.method != "terminal/read" {
			serveStallMessage(writer, msg, func() bool { return false }, new(bool))
			return
		}
		reads.Add(1)
		lose(server, writer, msg)
	})
	t.Cleanup(func() { _ = server.Close() })
	remote, err := NewRemote(t.Context(), "lost-test", client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	term, err := remote.OpenTerminal(t.Context(), TerminalSpec{Dir: "/work", Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	chunk := make([]byte, 16)
	n, readErr := term.Read(chunk)
	got := stallRead{data: string(chunk[:n]), elapsed: time.Since(started), err: readErr, term: term}
	synctest.Wait()
	return got, int(reads.Load())
}

func TestRemoteTerminalReadMarksTheTerminalLostAtOnce(t *testing.T) {
	rows := []struct {
		name  string
		lose  func(conn net.Conn, writer rpcWriter, msg rpcMessage)
		cause error
	}{
		{"the exec server forgot the terminal", func(_ net.Conn, writer rpcWriter, msg rpcMessage) {
			_ = writeRPCError(writer, msg.id, -32001, "runner: process not found")
		}, ErrProcessNotFound},
		{"the exec connection closed", func(conn net.Conn, _ rpcWriter, _ rpcMessage) { _ = conn.Close() }, errRemoteClosed},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkTerminalLostAtOnce(t, row.lose, row.cause) })
		})
	}
}

func checkTerminalLostAtOnce(t *testing.T, lose func(conn net.Conn, writer rpcWriter, msg rpcMessage), cause error) {
	t.Helper()
	got, reads := readLostTerminal(t, lose)
	if !errors.Is(got.err, ErrTerminalLost) || !errors.Is(got.err, cause) || got.data != "" {
		t.Fatalf("read = %q, %v; want ErrTerminalLost caused by %v", got.data, got.err, cause)
	}
	if got.elapsed != 0 || reads != 1 {
		t.Fatalf("terminal lost after %v and %d terminal/read calls, want the first failure with no wait", got.elapsed, reads)
	}
	select {
	case <-got.term.Done():
	default:
		t.Fatal("a lost terminal did not report its end")
	}
}

func TestRemoteTerminalRefusesAnOpenWithoutTheAppliedSandbox(t *testing.T) {
	client, server := net.Pipe()
	closed := make(chan string, 1)
	go serveFakeTerminal(server, func(writer rpcWriter, msg rpcMessage) {
		switch msg.method {
		case "initialize":
			result, _ := encodeInitialize()
			_ = writeRPCResult(writer, msg.id, result)
		case "terminal/open":
			result, _ := encodeTerminalID("unreported")
			_ = writeRPCResult(writer, msg.id, result)
		case "terminal/close":
			closed <- msg.method
			_ = writeRPCResult(writer, msg.id, emptyObject())
		default:
			_ = writeRPCResult(writer, msg.id, emptyObject())
		}
	})
	t.Cleanup(func() { _ = server.Close() })
	remote, err := NewRemote(t.Context(), "unreported-test", client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	if term, err := remote.OpenTerminal(t.Context(), TerminalSpec{Dir: "/work", Columns: 80, Rows: 24}); err == nil {
		t.Fatalf("open without shell and sandbox returned %v, want an error", term)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the refused remote terminal was not closed on the exec server")
	}
}
