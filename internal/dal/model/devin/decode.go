package devin

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/connectwire"
	"github.com/gosuda/dalgona/internal/dal/model/devin/wire"
)

const (
	stopUnspecified  = 0
	stopPattern      = 2
	stopMaxTokens    = 3
	stopFunctionCall = 10
)

type openCall struct {
	id   string
	name string
	args []byte
}

type usageMax struct {
	input, output, cacheRead, cacheWrite int
}

type chatStateConfig struct {
	stream       *model.EventStream
	tools        []model.Tool
	sigCache     *signatureCache
	reqModel     string
	chatModelUID string
	historyBytes int
}

type chatState struct {
	stream        *model.EventStream
	freeform      map[string]bool
	sigCache      *signatureCache
	reqModel      string
	chatModelUID  string
	historyBytes  int
	inflate       inflater
	calls         []openCall
	active        int
	stop          int32
	usage         usageMax
	sawTool       bool
	sawContent    bool
	failed        []byte
	signature     strings.Builder
	signatureType string
	text          strings.Builder
	thinking      strings.Builder
}

func newChatState(cfg chatStateConfig) *chatState {
	return &chatState{
		stream:       cfg.stream,
		freeform:     model.FreeformToolNames(cfg.tools),
		sigCache:     cfg.sigCache,
		reqModel:     cfg.reqModel,
		chatModelUID: cfg.chatModelUID,
		historyBytes: cfg.historyBytes,
		active:       -1,
	}
}

func (s *chatState) consume(ctx context.Context, gate *model.StartGate, idle *model.IdleBody) model.AttemptResult {
	err := s.readFrames(gate, idle)
	idle.Stop()
	err = gate.Error(ctx, err)
	if err != nil {
		status := connectStatus(err, http.StatusOK)
		if !s.sawContent && !s.sawTool && isLargeHistoryInvalidArg(err, s.historyBytes) {
			status = http.StatusRequestEntityTooLarge
		}
		return model.AttemptResult{Status: status, SawTool: s.sawTool, SawContent: s.sawContent, Body: s.failed, Err: err}
	}
	return model.AttemptResult{Status: http.StatusOK, SawTool: s.sawTool, SawContent: s.sawContent}
}

func (s *chatState) readFrames(gate *model.StartGate, body io.Reader) error {
	buffer := make([]byte, 0, 32<<10)
	for {
		frame, err := connectwire.ReadFrame(body, buffer, maxFramePayload)
		if errors.Is(err, io.EOF) {
			return s.finishAtEOF()
		}
		if err != nil {
			return fmt.Errorf("devin: read stream: %w", err)
		}
		gate.FirstEvent()
		buffer = frame.Payload[:0]
		payload, err := s.inflate.payload(frame)
		if err != nil {
			return fmt.Errorf("devin: %w", err)
		}
		if frame.Flags&connectwire.EndStream != 0 {
			return s.finishTrailer(payload)
		}
		if err := s.apply(payload); err != nil {
			s.failed = bytes.Clone(payload)
			return err
		}
	}
}

func (s *chatState) apply(payload []byte) error {
	var message wire.GetChatMessageResponse
	if err := wire.ConsumeGetChatMessageResponse(payload, &message); err != nil {
		return fmt.Errorf("devin: decode chat message: %w", err)
	}
	s.applyTextAndThinking(&message)
	s.applySignature(&message)
	for index := range message.ToolCalls {
		s.toolDelta(&message.ToolCalls[index])
	}
	if message.StopReason != stopUnspecified {
		s.stop = message.StopReason
	}
	if message.Usage != nil {
		s.usage.merge(message.Usage)
	}
	return nil
}

func (s *chatState) applyTextAndThinking(message *wire.GetChatMessageResponse) {
	if len(message.DeltaThinkingView) != 0 {
		s.sawContent = true
		chunk := string(message.DeltaThinkingView)
		s.thinking.WriteString(chunk)
		s.stream.Emit(model.ReasoningDelta{Text: chunk})
	}
	if len(message.DeltaTextView) != 0 {
		s.sawContent = true
		chunk := string(message.DeltaTextView)
		s.text.WriteString(chunk)
		s.stream.Emit(model.TextDelta{Text: chunk})
	}
}

func (s *chatState) applySignature(message *wire.GetChatMessageResponse) {
	if len(message.DeltaSignatureView) != 0 {
		s.signature.Write(message.DeltaSignatureView)
	}
	if len(message.SignatureTypeView) != 0 {
		s.signatureType = string(message.SignatureTypeView)
	}
}

func (s *chatState) toolDelta(delta *wire.ChatToolCall) {
	index := s.active
	if len(delta.IDView) != 0 {
		index = s.callIndex(delta.IDView)
	}
	if index < 0 {
		return
	}
	s.active = index
	call := &s.calls[index]
	if len(delta.NameView) != 0 {
		call.name = string(delta.NameView)
	}
	if bytes.HasPrefix(delta.ArgumentsView, call.args) {
		call.args = append(call.args[:0], delta.ArgumentsView...)
		return
	}
	call.args = append(call.args, delta.ArgumentsView...)
}

func (s *chatState) callIndex(id []byte) int {
	for index := range s.calls {
		if s.calls[index].id == string(id) {
			return index
		}
	}
	s.calls = append(s.calls, openCall{id: string(id)})
	return len(s.calls) - 1
}

func (u *usageMax) merge(stats *wire.ModelUsageStats) {
	u.input = max(u.input, tokenCount(stats.Input))
	u.output = max(u.output, tokenCount(stats.Output))
	u.cacheRead = max(u.cacheRead, tokenCount(stats.CacheRead))
	u.cacheWrite = max(u.cacheWrite, tokenCount(stats.CacheWrite))
}

func tokenCount(value uint64) int {
	if value > math.MaxInt32 {
		return math.MaxInt32
	}
	return int(value)
}

func (s *chatState) finishAtEOF() error {
	if s.stop == stopUnspecified {
		return errors.New("devin: stream ended without a stop reason")
	}
	return s.finish()
}

func (s *chatState) finishTrailer(payload []byte) error {
	if err := connectwire.TrailerError(payload); err != nil {
		s.failed = bytes.Clone(payload)
		return fmt.Errorf("devin: stream: %w", err)
	}
	return s.finish()
}

func (s *chatState) finish() error {
	reason, err := s.stopReason()
	if err != nil {
		return err
	}
	envelope := s.signatureEnvelope()
	if envelope != "" && len(s.calls) == 0 && s.sigCache != nil {
		s.sigCache.put(s.reqModel, s.thinking.String(), s.text.String(), envelope)
	}
	for _, call := range s.calls {
		if err := s.emitCall(call, envelope); err != nil {
			return err
		}
	}
	s.stream.Emit(model.Usage{Input: s.usage.input, Output: s.usage.output, CacheRead: s.usage.cacheRead, CacheWrite: s.usage.cacheWrite})
	s.stream.Emit(model.Done{StopReason: reason})
	return nil
}

func (s *chatState) signatureEnvelope() string {
	if s.signature.Len() == 0 {
		return ""
	}
	return encodeThoughtSignature(s.signature.String(), s.signatureType, s.chatModelUID)
}

func (s *chatState) stopReason() (string, error) {
	switch {
	case s.stop == stopMaxTokens:
		return "length", nil
	case len(s.calls) != 0:
		return "toolUse", nil
	case s.stop == stopUnspecified || s.stop == stopPattern || s.stop == stopFunctionCall:
		return "stop", nil
	default:
		return "", errors.New("devin: provider stopped with reason " + strconv.Itoa(int(s.stop)))
	}
}

func (s *chatState) emitCall(call openCall, signature string) error {
	args := jsontext.Value(call.args)
	if len(args) == 0 {
		args = jsontext.Value(`{}`)
	}
	if !args.IsValid() {
		return fmt.Errorf("devin: tool %s arguments are not valid JSON", call.name)
	}
	tool := model.ToolCall{ID: call.id, Name: call.name, Args: args, Freeform: s.freeform[call.name], Signature: signature}
	if tool.Freeform {
		input, err := model.DecodeFreeformInput(args)
		if err != nil {
			return fmt.Errorf("devin: tool %s freeform input: %w", call.name, err)
		}
		tool.Args = input
	}
	s.sawTool = true
	s.stream.Emit(tool)
	return nil
}
