package daemon

import (
	"bufio"
	json "encoding/json/v2"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func writeLSPTestMessage(w io.Writer, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(raw), raw)
	return err
}

func startPipeLSPSession(t *testing.T, handler func(lspMessage, io.Writer)) (*lspSession, <-chan struct{}) {
	t.Helper()
	srvR, cliW := io.Pipe()
	cliR, srvW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = srvW.Close() }()
		reader := bufio.NewReader(srvR)
		for {
			frame, err := readLSPFrame(reader)
			if err != nil {
				return
			}
			var msg lspMessage
			if err = json.Unmarshal(frame, &msg); err != nil {
				continue
			}
			handler(msg, srvW)
		}
	}()
	sess := newLSPSession(nil, cliW, cliR)
	sess.diagWait = 120 * time.Millisecond
	t.Cleanup(func() {
		sess.close()
		_ = srvR.Close()
		<-done
	})
	return sess, done
}

func TestLSPQueryDiagnosticsWaitsForPushAfterMethodNotFound(t *testing.T) {
	t.Parallel()
	targetURI := "file:///workspace/main.go"
	otherURI := "file:///workspace/other.go"
	sess, _ := startPipeLSPSession(t, func(msg lspMessage, w io.Writer) {
		if msg.Method != "textDocument/diagnostic" {
			return
		}
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": lspMethodNotFoundErr, "message": "method not found"},
		})
		time.Sleep(25 * time.Millisecond)
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri": otherURI,
				"diagnostics": []map[string]any{
					{"range": map[string]any{"start": map[string]int{"line": 0, "character": 0}}, "message": "other error"},
				},
			},
		})
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri": targetURI,
				"diagnostics": []map[string]any{
					{"range": map[string]any{"start": map[string]int{"line": 4, "character": 1}}, "message": "undefined: foo"},
				},
			},
		})
	})

	res, err := sess.queryDiagnostics(t.Context(), targetURI)
	if err != nil {
		t.Fatalf("queryDiagnostics: %v", err)
	}
	if !res.Available {
		t.Fatalf("Available = false, want true")
	}
	if want := []string{"5:2 undefined: foo"}; !slices.Equal(res.Diagnostics, want) {
		t.Fatalf("Diagnostics = %v, want %v", res.Diagnostics, want)
	}
}

func TestLSPQueryDiagnosticsEmptyPushRemainsAvailable(t *testing.T) {
	t.Parallel()
	targetURI := "file:///workspace/clean.go"
	var pushed atomic.Bool
	sess, _ := startPipeLSPSession(t, func(msg lspMessage, w io.Writer) {
		if msg.Method != "textDocument/diagnostic" {
			return
		}
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": lspMethodNotFoundErr, "message": "method not found"},
		})
		time.Sleep(20 * time.Millisecond)
		pushed.Store(true)
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri":         targetURI,
				"diagnostics": []map[string]any{},
			},
		})
	})

	res, err := sess.queryDiagnostics(t.Context(), targetURI)
	if err != nil {
		t.Fatalf("queryDiagnostics: %v", err)
	}
	if !pushed.Load() {
		t.Fatal("queryDiagnostics returned before publishDiagnostics arrived")
	}
	if !res.Available || len(res.Diagnostics) != 0 {
		t.Fatalf("result = %+v, want Available=true and empty Diagnostics", res)
	}
}

func TestLSPQueryDiagnosticsReturnsUnavailableOnPushTimeout(t *testing.T) {
	t.Parallel()
	targetURI := "file:///workspace/silent.go"
	otherURI := "file:///workspace/other.go"
	sess, _ := startPipeLSPSession(t, func(msg lspMessage, w io.Writer) {
		if msg.Method != "textDocument/diagnostic" {
			return
		}
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": lspMethodNotFoundErr, "message": "method not found"},
		})
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri": otherURI,
				"diagnostics": []map[string]any{
					{"range": map[string]any{"start": map[string]int{"line": 0, "character": 0}}, "message": "unrelated"},
				},
			},
		})
	})

	res, err := sess.queryDiagnostics(t.Context(), targetURI)
	if err != nil {
		t.Fatalf("queryDiagnostics: %v", err)
	}
	if res.Available {
		t.Fatalf("Available = true on timeout, want false (result=%+v)", res)
	}
}
