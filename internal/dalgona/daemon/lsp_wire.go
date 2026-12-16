package daemon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type lspRPCError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

func (e *lspRPCError) Error() string {
	return fmt.Sprintf("lsp error %d: %s", e.Code, e.Message)
}

func isLSPMethodNotFound(err error) bool {
	rpcErr, ok := errors.AsType[*lspRPCError](err)
	return ok && rpcErr.Code == lspMethodNotFoundErr
}

type lspMessage struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id,omitzero"`
	Method  string         `json:"method,omitzero"`
	Params  jsontext.Value `json:"params,omitzero"`
	Result  jsontext.Value `json:"result,omitzero"`
	Error   *lspRPCError   `json:"error,omitzero"`
}

func (s *lspSession) notify(ctx context.Context, method string, params any) error {
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	return s.writeFrame(ctx, raw)
}

func (s *lspSession) call(ctx context.Context, method string, params any) (jsontext.Value, error) {
	ch := make(chan lspMessage, 1)
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err = s.writeFrame(ctx, raw); err != nil {
		return nil, err
	}
	select {
	case msg := <-ch:
		return unwrapLSPResponse(msg)
	case <-s.readerDone:
		return s.finishCallAfterEOF(ch)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *lspSession) finishCallAfterEOF(ch <-chan lspMessage) (jsontext.Value, error) {
	select {
	case msg := <-ch:
		return unwrapLSPResponse(msg)
	default:
		s.mu.Lock()
		readErr := s.readErr
		s.mu.Unlock()
		return nil, cmp.Or(readErr, io.EOF)
	}
}

func unwrapLSPResponse(msg lspMessage) (jsontext.Value, error) {
	if msg.Error != nil {
		return nil, msg.Error
	}
	return msg.Result, nil
}

func (s *lspSession) writeFrame(ctx context.Context, payload []byte) error {
	if err := s.writePrecheck(ctx); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, s.abortWrite)
	defer stop()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.writePrecheck(ctx); err != nil {
		return err
	}
	return s.writeFrameLocked(ctx, payload)
}

func (s *lspSession) writePrecheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.writeAborted.Load() || s.stdin == nil {
		return io.ErrClosedPipe
	}
	return nil
}

func (s *lspSession) writeFrameLocked(ctx context.Context, payload []byte) error {
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	if _, err := io.WriteString(s.stdin, header); err != nil {
		return cmp.Or(ctx.Err(), err)
	}
	if _, err := s.stdin.Write(payload); err != nil {
		return cmp.Or(ctx.Err(), err)
	}
	return nil
}

func (s *lspSession) replyLoop() {
	defer close(s.replyDone)
	ctx := s.replyCtx
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		select {
		case payload := <-s.replyCh:
			if err := s.writeFrame(ctx, payload); err != nil {
				return
			}
		case <-s.replyStop:
			return
		case <-s.readerDone:
			return
		}
	}
}

func (s *lspSession) readLoop() {
	defer func() {
		if s.replyCancel != nil {
			s.replyCancel()
		}
		close(s.readerDone)
	}()
	for {
		frame, err := readLSPFrame(s.reader)
		if err != nil {
			s.mu.Lock()
			s.readErr = err
			s.mu.Unlock()
			return
		}
		s.handleIncomingFrame(frame)
	}
}

func (s *lspSession) handleIncomingFrame(frame []byte) {
	var msg lspMessage
	if err := json.Unmarshal(frame, &msg); err != nil {
		return
	}
	if msg.Method == "" {
		s.deliverResponse(msg)
		return
	}
	if msg.Method == "textDocument/publishDiagnostics" {
		s.recordPublishedDiagnostics(msg.Params)
		return
	}
	if hasLSPID(msg.ID) {
		s.enqueueServerReply(msg)
	}
}

func (s *lspSession) enqueueServerReply(msg lspMessage) {
	raw, err := marshalLSPServerReply(msg)
	if err != nil {
		return
	}
	select {
	case s.replyCh <- raw:
	default:
	}
}

func marshalLSPServerReply(msg lspMessage) ([]byte, error) {
	switch msg.Method {
	case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability":
		return json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
	case "workspace/configuration":
		return json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": workspaceConfigurationReply(msg.Params)})
	default:
		return json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   lspRPCError{Code: lspMethodNotFoundErr, Message: "method not found"},
		})
	}
}

func workspaceConfigurationReply(params jsontext.Value) []any {
	var payload struct {
		Items []jsontext.Value `json:"items"`
	}
	if err := json.Unmarshal(params, &payload); err != nil || len(payload.Items) == 0 {
		return []any{}
	}
	return make([]any, len(payload.Items))
}

func hasLSPID(raw jsontext.Value) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func (s *lspSession) deliverResponse(msg lspMessage) {
	id, ok := parseLSPID(msg.ID)
	if !ok {
		return
	}
	s.mu.Lock()
	ch := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if ch != nil {
		ch <- msg
	}
}

func readLSPFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}
		if value, ok := strings.CutPrefix(strings.ToLower(trimmed), "content-length:"); ok {
			parsed, parseErr := strconv.Atoi(strings.TrimSpace(value))
			if parseErr == nil {
				length = parsed
			}
		}
	}
	if length < 0 || length > maxLSPFrameBytes {
		return nil, fmt.Errorf("invalid lsp content-length %d", length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func parseLSPID(raw jsontext.Value) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err == nil {
		return id, true
	}
	return 0, false
}

type lspRange struct {
	Start struct {
		Line      int `json:"line"`
		Character int `json:"character"`
	} `json:"start"`
}

type lspDiagnosticItem struct {
	Range   lspRange `json:"range"`
	Message string   `json:"message"`
}

func (s *lspSession) recordPublishedDiagnostics(params jsontext.Value) {
	var payload struct {
		URI         string              `json:"uri"`
		Diagnostics []lspDiagnosticItem `json:"diagnostics"`
	}
	if err := json.Unmarshal(params, &payload); err != nil || payload.URI == "" {
		return
	}
	diags := formatLSPDiagnostics(payload.Diagnostics)
	s.mu.Lock()
	s.diagnostics[payload.URI] = diags
	if ch, ok := s.diagSignals[payload.URI]; ok {
		delete(s.diagSignals, payload.URI)
		close(ch)
	}
	s.mu.Unlock()
}

func parsePullDiagnostics(raw jsontext.Value) []string {
	var payload struct {
		Items []lspDiagnosticItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	return formatLSPDiagnostics(payload.Items)
}

func formatLSPDiagnostics(items []lspDiagnosticItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		msg := strings.TrimSpace(item.Message)
		if msg == "" {
			continue
		}
		out = append(out, fmt.Sprintf("%d:%d %s", item.Range.Start.Line+1, item.Range.Start.Character+1, msg))
	}
	return out
}

func extractHoverText(raw jsontext.Value) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var hover struct {
		Contents jsontext.Value `json:"contents"`
	}
	if err := json.Unmarshal(trimmed, &hover); err != nil {
		return ""
	}
	return hoverContentsText(hover.Contents)
}

func hoverContentsText(raw jsontext.Value) string {
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return strings.TrimSpace(plain)
	}
	var markup struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &markup); err == nil && markup.Value != "" {
		return strings.TrimSpace(markup.Value)
	}
	var items []jsontext.Value
	if err := json.Unmarshal(raw, &items); err != nil {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		if text := hoverContentsText(item); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

type lspWireLocation struct {
	URI         string   `json:"uri"`
	TargetURI   string   `json:"targetUri"`
	Range       lspRange `json:"range"`
	TargetRange lspRange `json:"targetSelectionRange"`
}

func parseLSPLocations(root string, raw jsontext.Value) []rpc.LSPLocation {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var many []lspWireLocation
	if err := json.Unmarshal(trimmed, &many); err == nil {
		return convertLSPLocations(root, many)
	}
	var single lspWireLocation
	if err := json.Unmarshal(trimmed, &single); err == nil {
		return convertLSPLocations(root, []lspWireLocation{single})
	}
	return nil
}

func convertLSPLocations(root string, items []lspWireLocation) []rpc.LSPLocation {
	out := make([]rpc.LSPLocation, 0, len(items))
	for _, item := range items {
		uri := cmp.Or(item.URI, item.TargetURI)
		if uri == "" {
			continue
		}
		line, col := item.Range.Start.Line+1, item.Range.Start.Character+1
		if item.TargetURI != "" && item.URI == "" {
			line, col = item.TargetRange.Start.Line+1, item.TargetRange.Start.Character+1
		}
		out = append(out, rpc.LSPLocation{
			Path: fileURIToPath(root, uri),
			Line: line,
			Col:  col,
		})
	}
	return out
}

func lspPosition(line, col int) map[string]int {
	return map[string]int{
		"line":      max(line-1, 0),
		"character": max(col-1, 0),
	}
}

func pathToFileURI(absPath string) string {
	slashed := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func fileURIToPath(root, rawURI string) string {
	parsed, err := url.Parse(rawURI)
	if err != nil || parsed.Scheme != "file" {
		return rawURI
	}
	path := filepath.FromSlash(parsed.Path)
	if rel, relErr := filepath.Rel(root, path); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return path
}
