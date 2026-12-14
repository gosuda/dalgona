package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

const methodRequestUserInput = "item/tool/requestUserInput"

type questionAsk struct {
	thread     *agent.Thread
	watch      *watch
	requestID  string
	questions  []asktool.Question
	structured bool
	params     rpc.ToolRequestUserInputParams
}

func (s *server) refusesQuestion(prompt agent.QuestionPrompt, structured bool) bool {
	return s.requestRefused(prompt.RequestID) || (!structured && needsStructuredAsk(prompt.Questions))
}

func (s *server) question(ctx context.Context, w *watch, ch <-chan agent.Update, update agent.Update) {
	prompt := update.Question
	if prompt.Resolved {
		s.questionResolved(w, prompt)
		return
	}
	w.tracker.setStatus("active", "waitingOnUserInput")
	structured := s.supportsDecision(prompt)
	if s.refusesQuestion(prompt, structured) {
		if err := w.thread.CannotAnswerQuestion(prompt.RequestID, ch); err != nil && !errors.Is(err, agent.ErrUnknownRequest) {
			s.log.Warn("rpc: report refused replayed question", "request", prompt.RequestID, "error", err)
		}
		return
	}
	q := questionAsk{
		thread:    w.thread,
		watch:     w,
		requestID: prompt.RequestID,
		questions: prompt.Questions,
		params:    userInputParams(update.Thread, w.tracker.currentTurn(), prompt),
	}
	if structured {
		q.structured = true
		q.addDecisionFields(prompt)
	}
	askCtx, cancel := context.WithCancel(ctx)
	sent := make(chan struct{})
	withdraw := func() {
		cancel()
		<-sent
	}
	started, dup := s.spawnRequest(prompt.RequestID, update.Thread, withdraw, func() {
		defer close(sent)
		defer cancel()
		defer s.forgetRequest(prompt.RequestID)
		s.requestInput(ctx, askCtx, q)
	})
	if dup || !started {
		cancel()
	}
}

func (s *server) forgetRequest(requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takeRequestLocked(requestID)
}

func (s *server) questionResolved(w *watch, prompt agent.QuestionPrompt) {
	s.settle(prompt.RequestID)
	s.unrefuseRequest(prompt.RequestID)
	if w.tracker.turn != "" {
		w.tracker.setStatus("active")
	}
	s.send("serverRequest/resolved", rpc.ServerRequestResolvedNotification{
		ThreadID: w.thread.ID(), RequestID: prompt.RequestID, Resolution: resolutionName(prompt.Resolution),
	})
}

func (s *server) requestInput(serveCtx, askCtx context.Context, q questionAsk) {
	if askCtx.Err() != nil {
		return
	}
	if q.structured {
		q.params.ServerTime = time.Now().UnixMilli()
	}
	params, err := rpc.Marshal(q.params)
	if err != nil {
		s.log.Warn("rpc: encode question", "request", q.requestID, "error", err)
		s.answerQuestion(q, asktool.Reply{Outcome: asktool.OutcomeFailed, Detail: "the question could not be encoded: " + err.Error()})
		return
	}
	var reply asktool.Reply
	var response jsontext.Value
	err = s.conn.CallIDChecked(askCtx, q.requestID, rpc.CheckedCall{Method: methodRequestUserInput, Params: params, Check: s.answerCheck(q, &reply)}, &response)
	switch {
	case err == nil:
		s.answerQuestion(q, reply)
	case askCtx.Err() != nil, serveCtx.Err() != nil, errors.Is(err, io.ErrClosedPipe):
	default:
		s.cannotAnswer(q, err)
	}
}

func (s *server) answerCheck(q questionAsk, reply *asktool.Reply) rpc.ResponseCheck {
	return func(result jsontext.Value) error {
		var problem *correction
		if q.structured {
			*reply, problem = readDecisions(q.questions, result)
		} else {
			*reply, problem = inputReply(q.questions, result)
		}
		if problem == nil {
			return nil
		}
		s.send("warning", rpc.WarningNotification{ThreadID: q.thread.ID(), RequestID: q.requestID, Field: problem.field, Reason: problem.reason, Message: problem.Error()})
		return problem
	}
}

func (s *server) cannotAnswer(q questionAsk, cause error) {
	s.log.Info("rpc: question request failed; this window cannot answer", "request", q.requestID, "error", cause)
	s.refuseRequest(q.requestID)
	if err := q.thread.CannotAnswerQuestion(q.requestID, q.watch.channel()); err != nil && !errors.Is(err, agent.ErrUnknownRequest) {
		s.log.Warn("rpc: report unanswerable question", "request", q.requestID, "error", err)
	}
}

func (s *server) answerQuestion(q questionAsk, reply asktool.Reply) {
	err := q.thread.AnswerQuestion(q.requestID, reply)
	if err != nil && !errors.Is(err, agent.ErrUnknownRequest) {
		s.log.Warn("rpc: answer question", "request", q.requestID, "error", err)
	}
}

func inputReply(questions []asktool.Question, response jsontext.Value) (asktool.Reply, *correction) {
	byID, err := answersByID(response)
	if err != nil {
		return asktool.Reply{Outcome: asktool.OutcomeFailed, Detail: "the client sent an unreadable answer"}, nil
	}
	if e := asktool.CheckAnswers(byID); e != nil {
		return asktool.Reply{}, &correction{e.Field, string(e.Reason), e.Error()}
	}
	if len(byID) == 0 {
		return asktool.Reply{Outcome: asktool.OutcomeCancelled}, nil
	}
	return asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: asktool.Answers(questions, byID)}, nil
}

func answersByID(response jsontext.Value) (map[string][]string, error) {
	byID := map[string][]string{}
	found := false
	err := decodeParams(response, func(name string, d *jsontext.Decoder) error {
		if name != "answers" {
			return d.SkipValue()
		}
		found = true
		return rpc.ReadMembers(d, func(id string, d *jsontext.Decoder) error {
			return readAnswerList(d, id, byID)
		})
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("answers is missing")
	}
	return byID, nil
}

func readAnswerList(d *jsontext.Decoder, id string, byID map[string][]string) error {
	var picks []string
	err := rpc.ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		if name != "answers" {
			return d.SkipValue()
		}
		return rpc.ReadArray(d, func() error {
			text, err := rpc.ReadString(d)
			if err != nil {
				return fmt.Errorf("answer %s: %w", id, err)
			}
			picks = append(picks, text)
			return nil
		})
	})
	byID[id] = picks
	return err
}

func resolutionName(outcome asktool.Outcome) string {
	switch outcome {
	case asktool.OutcomeAnswered:
		return "answered"
	case asktool.OutcomeCancelled:
		return "cancelled"
	case asktool.OutcomeInterrupted:
		return "interrupted"
	case asktool.OutcomeTimedOut:
		return "timedOut"
	case asktool.OutcomeNoClient, asktool.OutcomeFailed:
	}
	return "declined"
}

func userInputParams(threadID, turnID string, prompt agent.QuestionPrompt) rpc.ToolRequestUserInputParams {
	typed := prompt.TypedQuestions
	if len(typed) == 0 {
		typed = make([]agent.Question, len(prompt.Questions))
		for i, question := range prompt.Questions {
			opts := make([]agent.QuestionOption, len(question.Options))
			for j, option := range question.Options {
				opts[j] = agent.QuestionOption{Label: option.Label, Description: option.Description, Preview: option.Preview}
			}
			typed[i] = agent.Question{
				Header: question.Header, Text: question.Text, Options: opts,
				MultiSelect: question.MultiSelect, NoOther: question.NoOther,
			}
		}
	}
	questions := make([]rpc.ToolRequestUserInputQuestion, len(typed))
	for i, question := range typed {
		item := rpc.ToolRequestUserInputQuestion{
			ID: asktool.QuestionID(i), Kind: question.Kind, Header: question.Header, Question: question.Text,
			IsOther: len(question.Options) > 0 && !question.NoOther, MultiSelect: question.MultiSelect,
		}
		for _, option := range question.Options {
			item.Options = append(item.Options, rpc.ToolRequestUserInputOption{
				ID: option.ID, Label: option.Label, Description: option.Description, Preview: option.Preview,
			})
		}
		questions[i] = item
	}
	return rpc.ToolRequestUserInputParams{
		ThreadID: threadID, TurnID: turnID, ItemID: prompt.CallID, IsBlocking: true, Questions: questions,
	}
}
