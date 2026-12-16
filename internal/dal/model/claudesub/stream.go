package claudesub

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"

	model "github.com/gosuda/dalgona/llm"
)

const maxStreamLineBytes = 8 << 20

var bridgeToolName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

type Config struct {
	Binary         string
	ConfigDir      string
	ParentEnv      []string
	WorkDir        string
	Retry          model.RetryOptions
	ContextWindows map[string]int
}

type InBandFunc func(context.Context, model.ToolCall) (model.ToolResult, error)

type inBandContextKey struct{}

func WithInBand(ctx context.Context, fn InBandFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, inBandContextKey{}, fn)
}

func inBandFromContext(ctx context.Context) InBandFunc {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(inBandContextKey{}).(InBandFunc)
	return fn
}

type StreamOptions struct {
	InBand    InBandFunc
	ConfigDir string
	WorkDir   string
}

type Provider struct {
	cfg Config
}

func New(cfg Config) *Provider {
	return &Provider{cfg: cfg}
}

func (p *Provider) SendsImages() bool { return true }

func (p *Provider) Models(_ context.Context) ([]model.Model, error) {
	return listModels(p.cfg.ContextWindows), nil
}

func (p *Provider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	return p.StreamWith(ctx, req, StreamOptions{InBand: inBandFromContext(ctx)})
}

func (p *Provider) StreamWith(ctx context.Context, req model.Request, opts StreamOptions) (model.Stream, error) {
	if opts.InBand == nil {
		opts.InBand = inBandFromContext(ctx)
	}
	configDir := cmp.Or(opts.ConfigDir, p.cfg.ConfigDir)
	if err := EnsureConfigDir(configDir); err != nil {
		return nil, err
	}
	return model.LaunchStream(ctx, p.cfg.Retry, func(attemptCtx context.Context, stream *model.EventStream) model.AttemptResult {
		return p.attempt(attemptCtx, stream, req, opts, configDir)
	})
}

func (p *Provider) attempt(ctx context.Context, stream *model.EventStream, req model.Request, opts StreamOptions, configDir string) model.AttemptResult {
	state := &streamDecoder{stream: stream}
	var bridge *mcpBridge
	if len(req.Tools) > 0 {
		var err error
		bridge, err = startMCPBridge(
			ctx,
			req.Tools,
			opts.InBand,
			func(call model.ToolCall) {
				state.sawTool.Store(true)
				stream.Emit(call)
			},
		)
		if err != nil {
			return model.AttemptResult{Err: err}
		}
		defer bridge.Close()
	}

	inv, err := buildCLIInvocation(req, bridge)
	if err != nil {
		return model.AttemptResult{Err: err}
	}
	bin := cmp.Or(p.cfg.Binary, defaultBinary)
	gateCtx, gate := model.NewStartGate(ctx, p.cfg.Retry.StartTimeout)
	defer gate.Close()

	cmd := exec.CommandContext(gateCtx, bin, inv.args...)
	cmd.Dir = cmp.Or(opts.WorkDir, p.cfg.WorkDir, configDir)
	cmd.Env = BuildEnv(p.cfg.ParentEnv, configDir, loopbackNoProxyEnv(p.cfg.ParentEnv, bridge != nil))
	if inv.streamJSON {
		cmd.Args = append(cmd.Args, "--input-format", "stream-json")
	}
	return p.runCLICommand(gateCtx, cliExecParams{
		gate:      gate,
		cmd:       cmd,
		stdinData: inv.stdin,
		bridge:    bridge,
		state:     state,
	})
}

type cliExecParams struct {
	gate      *model.StartGate
	cmd       *exec.Cmd
	stdinData []byte
	bridge    *mcpBridge
	state     *streamDecoder
}

type cliOutcome struct {
	consumeErr error
	waitErr    error
	stderr     string
	stopSent   bool
}

func (p *Provider) runCLICommand(ctx context.Context, in cliExecParams) model.AttemptResult {
	stdout, err := in.cmd.StdoutPipe()
	if err != nil {
		return model.AttemptResult{Err: fmt.Errorf("claudesub: stdout pipe: %w", err)}
	}
	var stderr diagnosticPrefix
	in.cmd.Stderr = &stderr
	in.cmd.WaitDelay = killGraceTimeout
	in.cmd.Stdin = bytes.NewReader(in.stdinData)
	var stopSent atomic.Bool
	if cancel := in.cmd.Cancel; cancel != nil {
		in.cmd.Cancel = func() error {
			stopErr := cancel()
			stopSent.Store(stopErr == nil)
			return stopErr
		}
	}
	if err := in.cmd.Start(); err != nil {
		return model.AttemptResult{Err: in.gate.Error(ctx, fmt.Errorf("claudesub: start claude: %w", err))}
	}

	idleBody := model.WatchIdle(stdout, p.cfg.Retry.IdleTimeout)
	defer idleBody.Stop()
	if in.bridge != nil {
		in.bridge.setIdleControl(idleBody.Pause, idleBody.Resume)
	}
	consumeErr := consumeStreamLines(ctx, in.gate, idleBody, in.state)
	if consumeErr != nil {
		if killErr := in.cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			consumeErr = errors.Join(consumeErr, killErr)
		}
	}
	waitErr := in.cmd.Wait()

	return finishCLIResult(ctx, in.gate, in.state, cliOutcome{
		consumeErr: consumeErr,
		waitErr:    waitErr,
		stderr:     strings.TrimSpace(stderr.text.String()),
		stopSent:   stopSent.Load(),
	})
}

func (out cliOutcome) streamError(ctx context.Context, gate *model.StartGate, state *streamDecoder) error {
	if err := gate.Error(ctx, out.consumeErr); err != nil {
		return err
	}
	if state.resultErr != nil {
		return state.resultErr
	}
	if state.done && successfulCLIExit(out.waitErr) {
		return nil
	}
	if out.waitErr != nil {
		return out.exitError(ctx)
	}
	return formatMissingResultError(out.stderr)
}

func (out cliOutcome) exitError(ctx context.Context) error {
	if !out.stopSent {
		return formatWaitError(out.waitErr, out.stderr)
	}
	cause := context.Cause(ctx)
	if errors.Is(out.waitErr, ctx.Err()) {
		return cause
	}
	exit, ok := errors.AsType[*exec.ExitError](out.waitErr)
	if !ok {
		return formatWaitError(out.waitErr, out.stderr)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signal() == os.Kill {
		return cause
	}
	failure := formatWaitError(out.waitErr, out.stderr)
	if runtime.GOOS == "windows" && exit.ExitCode() == 1 {
		return errors.Join(cause, failure)
	}
	return failure
}

func finishCLIResult(ctx context.Context, gate *model.StartGate, state *streamDecoder, out cliOutcome) model.AttemptResult {
	err := out.streamError(ctx, gate, state)
	status := state.failureStatus
	if err != nil && status == 0 {
		status = classifyErrorStatus(err.Error())
	}
	return model.AttemptResult{
		Status:     status,
		SawTool:    state.sawTool.Load(),
		SawContent: state.sawContent,
		Body:       state.errorBody,
		Err:        err,
	}
}

func formatWaitError(waitErr error, stderr string) error {
	if stderr != "" {
		return fmt.Errorf("claudesub: %w: %s", waitErr, stderr)
	}
	return fmt.Errorf("claudesub: %w", waitErr)
}

func formatMissingResultError(stderr string) error {
	if stderr != "" {
		return fmt.Errorf("claudesub: stream ended without result: %s", stderr)
	}
	return errors.New("claudesub: stream ended without result")
}

func loopbackNoProxyEnv(parent []string, needLoopback bool) map[string]string {
	if !needLoopback {
		return nil
	}
	if parent == nil {
		parent = os.Environ()
	}
	existing := lookupEnv(parent, "NO_PROXY")
	if existing == "" {
		existing = lookupEnv(parent, "no_proxy")
	}
	merged := mergeNoProxy(existing)
	return map[string]string{"NO_PROXY": merged, "no_proxy": merged}
}

func lookupEnv(env []string, name string) string {
	prefix := name + "="
	for _, entry := range env {
		if val, ok := strings.CutPrefix(entry, prefix); ok {
			return val
		}
	}
	return ""
}

func mergeNoProxy(existing string) string {
	parts := []string{"127.0.0.1", "localhost", "::1"}
	if existing == "" {
		return strings.Join(parts, ",")
	}
	for _, item := range parts {
		if !strings.Contains(existing, item) {
			existing += "," + item
		}
	}
	return existing
}

type cliInvocation struct {
	args       []string
	stdin      []byte
	streamJSON bool
}

func buildCLIInvocation(req model.Request, bridge *mcpBridge) (cliInvocation, error) {
	args := []string{
		"--print",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--permission-mode", "dontAsk",
		"--tools", "",
		"--strict-mcp-config",
		"--no-session-persistence",
		"--setting-sources", "",
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.System != "" {
		args = append(args, "--system-prompt", req.System)
	}
	if effort := mapEffort(req.Reasoning); effort != "" {
		args = append(args, "--effort", effort)
	}
	if bridge != nil {
		var allowed strings.Builder
		for i, tool := range bridge.tools {
			if !bridgeToolName.MatchString(tool.Name) {
				return cliInvocation{}, fmt.Errorf("claudesub: invalid MCP tool name %q", tool.Name)
			}
			if i != 0 {
				allowed.WriteByte(',')
			}
			allowed.WriteString(mcpToolPrefix)
			allowed.WriteString(tool.Name)
		}
		args = append(args, "--allowedTools", allowed.String(), "--mcp-config", bridge.configPath)
	} else {
		args = append(args, "--max-turns", "1")
	}

	if requestHasImages(req.Messages) {
		payload, err := buildStreamJSONPrompt(req.Messages)
		return cliInvocation{args: args, stdin: payload, streamJSON: true}, err
	}
	return cliInvocation{args: args, stdin: []byte(buildTextPrompt(req.Messages))}, nil
}

func mapEffort(reasoning string) string {
	switch reasoning {
	case "", "default":
		return ""
	case "minimal", "low":
		return "low"
	case "medium", "high", "xhigh", "max":
		return reasoning
	default:
		return ""
	}
}

func requestHasImages(messages []model.Message) bool {
	for _, msg := range messages {
		if len(msg.Images) > 0 {
			return true
		}
	}
	return false
}

func buildTextPrompt(messages []model.Message) string {
	last, history := splitPromptMessages(messages)
	var b strings.Builder
	if len(history) > 0 {
		b.WriteString("<conversation_history>\n")
		for i, msg := range history {
			if i > 0 {
				b.WriteString("\n\n")
			}
			writeHistoryMessage(&b, msg)
		}
		b.WriteString("\n</conversation_history>\n")
		if len(last.ToolResults) > 0 || (len(messages) > 0 && messages[len(messages)-1].Role != "user") {
			b.WriteString("Continue the turn using the history and tool results above.\n")
		} else {
			b.WriteString("Respond as the assistant to the user message below only.\n")
		}
	}
	for _, res := range last.ToolResults {
		fmt.Fprintf(&b, "\nTOOL RESULT (%s, id=%s): %s\n", res.Name, res.ID, model.ToolResultText(res.Output))
	}
	if last.Text != "" {
		b.WriteString(last.Text)
	}
	return b.String()
}

func buildStreamJSONPrompt(messages []model.Message) ([]byte, error) {
	last, history := splitPromptMessages(messages)
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.StringKey("type", "user")
	enc.Key("message")
	enc.BeginObject()
	enc.StringKey("role", "user")
	enc.Key("content")
	enc.BeginArray()
	encodeHistoryTextBlock(enc, history)
	encodeImageBlocks(enc, last.Images)
	encodeTailTextBlock(enc, last)
	enc.EndArray()
	enc.EndObject()
	enc.EndObject()
	if err := enc.Err(); err != nil {
		return nil, fmt.Errorf("claudesub: encode stream-json prompt: %w", err)
	}
	return buf.Bytes(), nil
}

func encodeHistoryTextBlock(enc *model.JSONEncoder, history []model.Message) {
	if len(history) == 0 {
		return
	}
	var hist strings.Builder
	hist.WriteString("<conversation_history>\n")
	for i, msg := range history {
		if i > 0 {
			hist.WriteString("\n\n")
		}
		writeHistoryMessage(&hist, msg)
	}
	hist.WriteString("\n</conversation_history>\n")
	enc.BeginObject()
	enc.StringKey("type", "text")
	enc.StringKey("text", hist.String())
	enc.EndObject()
}

func encodeImageBlocks(enc *model.JSONEncoder, images []model.Image) {
	for _, img := range images {
		enc.BeginObject()
		enc.StringKey("type", "image")
		enc.Key("source")
		enc.BeginObject()
		enc.StringKey("type", "base64")
		enc.StringKey("media_type", img.Mime)
		enc.StringKey("data", base64.StdEncoding.EncodeToString(img.Data))
		enc.EndObject()
		enc.EndObject()
	}
}

func encodeTailTextBlock(enc *model.JSONEncoder, last model.Message) {
	if last.Text == "" && len(last.ToolResults) == 0 {
		return
	}
	var tail strings.Builder
	for _, res := range last.ToolResults {
		fmt.Fprintf(&tail, "TOOL RESULT (%s, id=%s): %s\n", res.Name, res.ID, model.ToolResultText(res.Output))
	}
	tail.WriteString(last.Text)
	enc.BeginObject()
	enc.StringKey("type", "text")
	enc.StringKey("text", tail.String())
	enc.EndObject()
}

func splitPromptMessages(messages []model.Message) (model.Message, []model.Message) {
	if len(messages) == 0 {
		return model.Message{}, nil
	}
	last := messages[len(messages)-1]
	if last.Role == "user" {
		return last, messages[:len(messages)-1]
	}
	return model.Message{}, messages
}

func writeHistoryMessage(b *strings.Builder, msg model.Message) {
	switch msg.Role {
	case "assistant":
		b.WriteString("ASSISTANT:\n")
		if msg.Reasoning != "" {
			b.WriteString(msg.Reasoning)
			b.WriteByte('\n')
		}
		if msg.Text != "" {
			b.WriteString(msg.Text)
		}
		for _, call := range msg.ToolCalls {
			fmt.Fprintf(b, "\nHistorical tool call: %s args=%s", call.Name, string(call.Args))
		}
	default:
		for _, res := range msg.ToolResults {
			fmt.Fprintf(b, "TOOL RESULT (%s, id=%s):\n%s\n", res.Name, res.ID, model.ToolResultText(res.Output))
		}
		if msg.Text != "" {
			b.WriteString("USER:\n")
			b.WriteString(msg.Text)
		}
	}
}

type streamDecoder struct {
	stream        *model.EventStream
	sawTool       atomic.Bool
	sawContent    bool
	sawStreamEv   bool
	done          bool
	stopReason    string
	usage         model.Usage
	failureStatus int
	errorBody     []byte
	resultErr     error
}

func consumeStreamLines(ctx context.Context, gate *model.StartGate, r io.Reader, decoder *streamDecoder) error {
	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := readLine(reader)
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if handleErr := decoder.handleLine(gate, trimmed); handleErr != nil {
				return handleErr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
	}
}

func readLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > maxStreamLineBytes {
			return nil, errors.New("claudesub: stream line exceeds limit")
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

func (d *streamDecoder) handleLine(gate *model.StartGate, line []byte) error {
	var msg ndjsonLine
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil
	}
	switch msg.Type {
	case "system":
		gate.FirstEvent()
	case "stream_event":
		d.handleStreamEvent(gate, msg.Event)
	case "assistant":
		gate.FirstEvent()
		return d.handleAssistant(line, msg)
	case "result":
		gate.FirstEvent()
		d.handleResult(line, msg)
	}
	return nil
}

type assistantContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
}

type ndjsonLine struct {
	Type           string         `json:"type"`
	Subtype        string         `json:"subtype"`
	IsError        bool           `json:"is_error"`
	Result         string         `json:"result"`
	Errors         []string       `json:"errors"`
	Error          string         `json:"error"`
	APIErrorStatus int            `json:"api_error_status"`
	TerminalReason string         `json:"terminal_reason"`
	Event          jsontext.Value `json:"event"`
	Message        struct {
		Content []assistantContentBlock `json:"content"`
		Usage   *ndjsonUsage            `json:"usage"`
	} `json:"message"`
	Usage *ndjsonUsage `json:"usage"`
}

type ndjsonUsage struct {
	InputTokens              *int `json:"input_tokens"`
	OutputTokens             *int `json:"output_tokens"`
	CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
}

func (d *streamDecoder) handleStreamEvent(gate *model.StartGate, raw jsontext.Value) {
	var ev struct {
		Type    string `json:"type"`
		Message struct {
			Usage *ndjsonUsage `json:"usage"`
		} `json:"message"`
		Delta struct {
			Type       string `json:"type"`
			Text       string `json:"text"`
			Thinking   string `json:"thinking"`
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
		Usage *ndjsonUsage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil || ev.Type == "" {
		return
	}
	gate.FirstEvent()
	d.sawStreamEv = true
	switch ev.Type {
	case "message_start":
		d.mergeUsage(ev.Message.Usage, true)
	case "content_block_delta":
		d.emitDelta(ev.Delta.Type, ev.Delta.Text, ev.Delta.Thinking)
	case "message_delta":
		d.stopReason = mapStopReason(ev.Delta.StopReason)
		d.mergeUsage(ev.Usage, false)
	}
}

func (d *streamDecoder) emitDelta(kind, text, thinking string) {
	switch kind {
	case "text_delta":
		if text != "" {
			d.sawContent = true
			d.stream.Emit(model.TextDelta{Text: text})
		}
	case "thinking_delta":
		if thinking != "" {
			d.sawContent = true
			d.stream.Emit(model.ReasoningDelta{Text: thinking})
		}
	}
}

func (d *streamDecoder) handleAssistant(raw []byte, msg ndjsonLine) error {
	if msg.Error != "" {
		d.errorBody = bytes.Clone(raw)
		d.failureStatus = cmp.Or(msg.APIErrorStatus, classifyErrorStatus(msg.Error))
		return fmt.Errorf("claudesub: %s", msg.Error)
	}
	if !d.sawStreamEv {
		d.emitAssistantBlocks(msg.Message.Content)
	}
	d.mergeUsage(msg.Message.Usage, false)
	return nil
}

func (d *streamDecoder) emitAssistantBlocks(blocks []assistantContentBlock) {
	for _, block := range blocks {
		switch block.Type {
		case "thinking":
			if block.Thinking != "" {
				d.sawContent = true
				d.stream.Emit(model.ReasoningDelta{Text: block.Thinking})
			}
		case "text":
			if block.Text != "" {
				d.sawContent = true
				d.stream.Emit(model.TextDelta{Text: block.Text})
			}
		}
	}
}

func (d *streamDecoder) handleResult(raw []byte, msg ndjsonLine) {
	d.mergeUsage(msg.Usage, false)
	if msg.Subtype == "success" && !msg.IsError {
		d.done = true
		d.stream.Emit(d.usage)
		reason := cmp.Or(d.stopReason, "stop")
		if d.sawTool.Load() && reason == "stop" {
			reason = "toolUse"
		}
		d.stream.Emit(model.Done{StopReason: reason})
		return
	}
	d.errorBody = bytes.Clone(raw)
	detail := resultErrorDetail(msg)
	d.failureStatus = cmp.Or(msg.APIErrorStatus, classifyErrorStatus(detail))
	d.resultErr = errors.New("claudesub: " + detail)
}

func resultErrorDetail(msg ndjsonLine) string {
	for _, item := range msg.Errors {
		if strings.TrimSpace(item) != "" {
			return strings.TrimSpace(item)
		}
	}
	if msg.IsError && strings.TrimSpace(msg.Result) != "" {
		return strings.TrimSpace(msg.Result)
	}
	if msg.TerminalReason != "" {
		return fmt.Sprintf("Claude Code %s (%s)", cmp.Or(msg.Subtype, "error"), msg.TerminalReason)
	}
	return "Claude Code " + cmp.Or(msg.Subtype, "error")
}

func (d *streamDecoder) mergeUsage(u *ndjsonUsage, reset bool) {
	if reset {
		d.usage = model.Usage{}
	}
	if u == nil {
		return
	}
	if u.InputTokens != nil {
		d.usage.Input = *u.InputTokens
	}
	if u.OutputTokens != nil {
		d.usage.Output = *u.OutputTokens
	}
	if u.CacheReadInputTokens != nil {
		d.usage.CacheRead = *u.CacheReadInputTokens
	}
	if u.CacheCreationInputTokens != nil {
		d.usage.CacheWrite = *u.CacheCreationInputTokens
	}
}

func mapStopReason(reason string) string {
	switch reason {
	case "max_tokens":
		return "length"
	case "tool_use":
		return "toolUse"
	case "":
		return ""
	default:
		return "stop"
	}
}

func classifyErrorStatus(text string) int {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "not logged in"),
		strings.Contains(lower, "authentication_failed"),
		strings.Contains(lower, "oauth session expired"),
		strings.Contains(lower, "invalid_grant"),
		strings.Contains(lower, "unauthorized"),
		strings.Contains(lower, "401"):
		return http.StatusUnauthorized
	case strings.Contains(lower, "oauth_org_not_allowed"):
		return http.StatusForbidden
	case strings.Contains(lower, "rate_limit"),
		strings.Contains(lower, "429"),
		strings.Contains(lower, "blocking_limit"),
		strings.Contains(lower, "weekly limit"):
		return http.StatusTooManyRequests
	case strings.Contains(lower, "529"), strings.Contains(lower, "overloaded"):
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadGateway
	}
}
