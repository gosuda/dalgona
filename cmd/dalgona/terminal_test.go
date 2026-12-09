//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/vtstate"
)

const terminalWait = 20 * time.Second

type allowingClient struct{}

func (allowingClient) Notification(string, jsontext.Value) {}

func (allowingClient) Request(context.Context, string, jsontext.Value) (any, error) {
	return map[string]string{"decision": "allowOnce"}, nil
}

type wireCheckpoint struct {
	CheckpointID  string `json:"checkpointId"`
	NextOffset    string `json:"nextOffset"`
	ResizeOrdinal string `json:"resizeOrdinal"`
	Columns       int    `json:"columns"`
	Rows          int    `json:"rows"`
	Total         string `json:"total"`
	Digest        string `json:"digest"`
}

type wireTerminalStatus struct {
	State              string `json:"state"`
	ExitCode           *int   `json:"exitCode"`
	FinalOffset        string `json:"finalOffset"`
	FinalResizeOrdinal string `json:"finalResizeOrdinal"`
}

type wireResize struct {
	Ordinal string `json:"ordinal"`
	Offset  string `json:"offset"`
	Columns int    `json:"columns"`
	Rows    int    `json:"rows"`
}

type wireAttached struct {
	Identity struct {
		TerminalID string `json:"terminalId"`
	} `json:"identity"`
	Attachment struct {
		AttachmentID string `json:"attachmentId"`
		WriterLease  string `json:"writerLease"`
	} `json:"attachment"`
	Checkpoint wireCheckpoint `json:"checkpoint"`
}

type daemonTerminal struct {
	t           *testing.T
	peer        *rpc.Conn
	workspaceID string
	id          string
	lease       string
	opened      wireAttached
}

type terminalStream struct {
	term            *daemonTerminal
	attachmentID    string
	offset, ordinal string
	data            []byte
	resizes         []wireResize
}

func openDaemonTerminal(t *testing.T, script string) *daemonTerminal {
	t.Helper()
	shell := filepath.Join(t.TempDir(), "shell.sh")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\n"+script), 0o700); err != nil { //nolint:gosec // the test shell must be executable by its owner
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	peer := serveTerminalRig(t, allowingClient{}, rpcserver.ServeOptions{Terminals: newTerminalHost()})
	t.Setenv("SHELL", shell)
	term := &daemonTerminal{t: t, peer: peer}
	capability := &rpc.InitializeCapabilities{DalgonaNative: &rpc.NativeCapability{Version: rpc.NativeVersion, Delivery: rpc.NativeDelivery}}
	var initialized rpc.InitializeResult
	if err := peer.Initialize(t.Context(), rpc.InitializeParams{ClientInfo: rpc.ClientInfo{Name: "terminal-test"}, Capabilities: capability}, &initialized); err != nil {
		t.Fatal(err)
	}
	var started rpc.ThreadStartResponse
	term.call("thread/start", map[string]any{"cwd": t.TempDir()}, &started)
	var workspace struct {
		WorkspaceID string `json:"workspaceId"`
	}
	term.call("dalgona/workspace/open", map[string]any{"threadId": started.Thread.ID, "root": "cwd", "rights": []string{"terminal"}, "operationId": rpc.NewOperationID()}, &workspace)
	term.workspaceID = workspace.WorkspaceID
	term.call("dalgona/terminal/open", map[string]any{"workspaceId": term.workspaceID, "columns": 80, "rows": 24, "operationId": rpc.NewOperationID()}, &term.opened)
	term.id, term.lease = term.opened.Identity.TerminalID, term.opened.Attachment.WriterLease
	if term.id == "" || term.lease == "" {
		t.Fatalf("terminal/open = %+v, want a terminal with a writer lease", term.opened)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), terminalWait)
		defer cancel()
		_ = peer.Call(ctx, "dalgona/terminal/close", map[string]any{"terminalId": term.id, "operationId": rpc.NewOperationID()}, nil)
	})
	return term
}

func serveTerminalRig(t *testing.T, handler rpc.ClientHandler, options rpcserver.ServeOptions) *rpc.Conn {
	t.Helper()
	host, closeHost, err := app.NewHost(t.Context(), app.Options{Product: config.ProductDalgona})
	if err != nil {
		t.Fatalf("app host: %v", err)
	}
	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rpcserver.ServeWith(t.Context(), serverConn, host, options)
		_ = closeHost()
	}()
	peer := rpc.Dial(t.Context(), clientConn, handler)
	t.Cleanup(func() {
		_ = peer.Close()
		_ = clientConn.Close()
		<-done
	})
	return peer
}

func (d *daemonTerminal) call(method string, params map[string]any, out any) {
	d.t.Helper()
	if err := d.peer.Call(d.t.Context(), method, params, out); err != nil {
		d.t.Fatalf("%s: %v", method, err)
	}
}

func (d *daemonTerminal) stream(attachmentID string, checkpoint wireCheckpoint) *terminalStream {
	return &terminalStream{term: d, attachmentID: attachmentID, offset: checkpoint.NextOffset, ordinal: checkpoint.ResizeOrdinal}
}

func (d *daemonTerminal) fromStart() *terminalStream {
	return d.stream(d.opened.Attachment.AttachmentID, wireCheckpoint{NextOffset: "0", ResizeOrdinal: "0"})
}

func (s *terminalStream) until(what string, done func() bool) {
	s.term.t.Helper()
	deadline := time.Now().Add(terminalWait)
	for !done() {
		if time.Now().After(deadline) {
			s.term.t.Fatalf("terminal stream never reached %s; read %q up to byte %s, resize %s", what, s.data, s.offset, s.ordinal)
		}
		var page struct {
			Next          string       `json:"next"`
			DataBase64    string       `json:"dataBase64"`
			Resizes       []wireResize `json:"resizes"`
			ResizeOrdinal string       `json:"resizeOrdinal"`
		}
		s.term.call("dalgona/terminal/read", map[string]any{
			"terminalId": s.term.id, "attachmentId": s.attachmentID, "offset": s.offset, "afterResizeOrdinal": s.ordinal, "waitMs": 200,
		}, &page)
		data, err := base64.StdEncoding.DecodeString(page.DataBase64)
		if err != nil {
			s.term.t.Fatal(err)
		}
		s.data, s.resizes = append(s.data, data...), append(s.resizes, page.Resizes...)
		s.offset, s.ordinal = page.Next, page.ResizeOrdinal
	}
}

func (s *terminalStream) untilText(want string) {
	s.term.t.Helper()
	s.until(strconv.Quote(want), func() bool { return bytes.Contains(s.data, []byte(want)) })
}

func (d *daemonTerminal) write(seq int, data string) {
	d.t.Helper()
	d.call("dalgona/terminal/write", map[string]any{
		"terminalId": d.id, "writerLease": d.lease, "inputSeq": strconv.Itoa(seq), "dataBase64": base64.StdEncoding.EncodeToString([]byte(data)),
	}, nil)
}

func (d *daemonTerminal) checkpoint(attachmentID string) (wireCheckpoint, *vtstate.Terminal) {
	d.t.Helper()
	var refreshed struct {
		Checkpoint wireCheckpoint `json:"checkpoint"`
	}
	d.call("dalgona/terminal/checkpoint/open", map[string]any{"terminalId": d.id, "attachmentId": attachmentID}, &refreshed)
	cp := refreshed.Checkpoint
	var body []byte
	for offset := "0"; ; {
		var chunk rpc.ContentChunk
		d.call("dalgona/terminal/checkpoint/read", map[string]any{
			"terminalId": d.id, "attachmentId": attachmentID, "checkpointId": cp.CheckpointID, "offset": offset, "limit": 512,
		}, &chunk)
		data, err := base64.StdEncoding.DecodeString(chunk.DataBase64)
		if err != nil {
			d.t.Fatal(err)
		}
		body = append(body, data...)
		if chunk.Next == chunk.Total {
			break
		}
		offset = chunk.Next
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != cp.Digest || strconv.Itoa(len(body)) != cp.Total {
		d.t.Fatalf("checkpoint %s reassembled %d bytes; it declared %s bytes with digest %s", cp.CheckpointID, len(body), cp.Total, cp.Digest)
	}
	replica, err := vtstate.Restore(body)
	if err != nil {
		d.t.Fatalf("the daemon checkpoint is not a production parser state: %v", err)
	}
	return cp, replica
}

func screenRow(term *vtstate.Terminal, y int) string {
	var b strings.Builder
	for _, cell := range term.AppendRow(nil, y) {
		b.WriteString(cell.Text)
	}
	return strings.TrimRight(b.String(), " ")
}

func TestDaemonTerminalCheckpointHoldsTheParsedScreenAfterOrderedResizes(t *testing.T) {
	term := openDaemonTerminal(t, "printf ready\nread line\nprintf 'after:%s' \"$line\"\nread line\n")
	writer := term.fromStart()
	writer.untilText("ready")
	want := []wireResize{{Ordinal: "1", Offset: "5", Columns: 40, Rows: 10}, {Ordinal: "2", Offset: "5", Columns: 30, Rows: 8}}
	for _, resize := range want {
		var acked wireResize
		term.call("dalgona/terminal/resize", map[string]any{
			"terminalId": term.id, "writerLease": term.lease, "resizeSeq": resize.Ordinal, "columns": resize.Columns, "rows": resize.Rows,
		}, &acked)
		if acked.Ordinal != resize.Ordinal || acked.Offset != "5" {
			t.Fatalf("resize acknowledged ordinal %s at byte %s, want ordinal %s at byte 5", acked.Ordinal, acked.Offset, resize.Ordinal)
		}
	}
	term.write(1, "go\r")
	writer.untilText("after:go")
	if !slices.Equal(writer.resizes, want) {
		t.Fatalf("replayed resizes = %+v, want %+v", writer.resizes, want)
	}
	cp, replica := term.checkpoint(term.opened.Attachment.AttachmentID)
	columns, rows := replica.Size()
	if got := [5]any{columns, rows, cp.Columns, cp.Rows, cp.ResizeOrdinal}; got != [5]any{30, 8, 30, 8, "2"} {
		t.Fatalf("checkpoint %+v restores a %dx%d screen, want 30x8 after resize 2", cp, columns, rows)
	}
	if first, second := screenRow(replica, 0), screenRow(replica, 1); first != "readygo" || second != "after:go" {
		t.Fatalf("restored screen rows = %q, %q; want %q, %q", first, second, "readygo", "after:go")
	}
}

func TestDaemonTerminalCheckpointAtSplitUTF8CompletesTheCharacter(t *testing.T) {
	term := openDaemonTerminal(t, "stty -echo\nprintf '\\344\\270'\nread line\nprintf '\\255 done'\nread line\n")
	full := term.fromStart()
	full.until("byte 2", func() bool { return full.offset == "2" })
	cp, replica := term.checkpoint(term.opened.Attachment.AttachmentID)
	if cp.NextOffset != "2" || screenRow(replica, 0) != "" {
		t.Fatalf("checkpoint at byte %s shows %q, want byte 2 with no completed character", cp.NextOffset, screenRow(replica, 0))
	}
	term.write(1, "x\r")
	rest := term.stream(term.opened.Attachment.AttachmentID, cp)
	rest.untilText("done")
	if !bytes.Equal(rest.data, []byte("\xad done")) {
		t.Fatalf("bytes after the checkpoint = %q, want the last UTF-8 byte and the word", rest.data)
	}
	replica.Feed(rest.data)
	row := replica.AppendRow(nil, 0)
	if row[0].Text != "中" || row[0].Width != 2 || screenRow(replica, 0) != "中 done" {
		t.Fatalf("restored screen row = %q with first cell %+v, want the completed wide character and the word", screenRow(replica, 0), row[0])
	}
	if replies := replica.TakeReplies(); replies != nil {
		t.Fatalf("a restored replica produced replies %q", replies)
	}
}

func TestDaemonTerminalAnswersOneQueryOnceForEveryReader(t *testing.T) {
	script := "printf ready\nread line\nstty -echo -icanon min 1 time 0\nprintf '\\033[c'\n" +
		"reply=$(dd bs=1 count=13 2>/dev/null | od -An -tx1 | tr -d ' \\n')\nprintf 'reply:%s;' \"$reply\"\n" +
		"stty min 0 time 10\nextra=$(dd bs=1 count=1 2>/dev/null | od -An -tx1 | tr -d ' \\n')\nprintf 'extra:%s;' \"$extra\"\nstty icanon\nread line\n"
	term := openDaemonTerminal(t, script)
	writer := term.fromStart()
	writer.untilText("ready")
	var viewer wireAttached
	term.call("dalgona/terminal/attach", map[string]any{"workspaceId": term.workspaceID, "terminalId": term.id, "access": "read"}, &viewer)
	reader := term.stream(viewer.Attachment.AttachmentID, viewer.Checkpoint)
	term.write(1, "go\r")
	const want = "reply:1b5b3f36323b313b363b323263;extra:;"
	for _, stream := range []*terminalStream{writer, reader} {
		stream.untilText("extra:")
		stream.until("the end of the extra report", func() bool { return bytes.Count(stream.data, []byte(";")) >= 2 })
		if !bytes.Contains(stream.data, []byte(want)) {
			t.Fatalf("stream %q does not hold %q: the shell must read exactly one device-attributes reply", stream.data, want)
		}
	}
	_, replica := term.checkpoint(viewer.Attachment.AttachmentID)
	if replies := replica.TakeReplies(); replies != nil {
		t.Fatalf("a reader checkpoint carries replies %q", replies)
	}
}

func TestDaemonTerminalFinalCheckpointHoldsTheShutdownTail(t *testing.T) {
	term := openDaemonTerminal(t, "trap 'printf final-words; exit 7' HUP\nprintf ready\nwhile :; do sleep 1; done\n")
	stream := term.fromStart()
	stream.untilText("ready")
	var viewer wireAttached
	term.call("dalgona/terminal/attach", map[string]any{"workspaceId": term.workspaceID, "terminalId": term.id, "access": "read"}, &viewer)
	var closed struct {
		Status wireTerminalStatus `json:"status"`
	}
	term.call("dalgona/terminal/close", map[string]any{"terminalId": term.id, "operationId": rpc.NewOperationID()}, &closed)
	final := closed.Status
	if final.State != "closed" || final.ExitCode == nil || *final.ExitCode != 7 {
		t.Fatalf("close status = %+v, want a closed terminal with exit code 7", final)
	}
	stream.until("the final offset", func() bool { return stream.offset == final.FinalOffset })
	text := string(stream.data)
	if !strings.HasPrefix(text, "ready") || !strings.HasSuffix(text, "final-words") || strconv.Itoa(len(text)) != final.FinalOffset {
		t.Fatalf("final stream = %q, want %s bytes from ready to final-words", text, final.FinalOffset)
	}
	cp, replica := term.checkpoint(viewer.Attachment.AttachmentID)
	last := screenRow(replica, replica.Cursor().Row)
	if cp.NextOffset != final.FinalOffset || !strings.HasSuffix(last, "final-words") {
		t.Fatalf("final checkpoint at byte %s shows cursor row %q, want byte %s and a row that ends with final-words", cp.NextOffset, last, final.FinalOffset)
	}
}
