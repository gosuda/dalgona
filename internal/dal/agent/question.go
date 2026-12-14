package agent

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"time"

	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

type pendingQuestion struct {
	prompt  QuestionPrompt
	replies chan asktool.Reply
	opened  uint64
	refused map[<-chan Update]struct{}
	timer   *time.Timer
}

func (t *Thread) Ask(ctx context.Context, callID string, questions []asktool.Question) (asktool.Reply, error) {
	return t.AskTyped(ctx, callID, typedFromAskQuestions(questions))
}

func (t *Thread) AskTyped(ctx context.Context, callID string, questions []Question) (asktool.Reply, error) {
	_, reply, err := t.askTypedWithID(ctx, callID, questions)
	return reply, err
}

func (t *Thread) askTypedWithID(ctx context.Context, callID string, questions []Question) (string, asktool.Reply, error) {
	if raw, err := url.PathUnescape(callID); err == nil {
		callID = raw
	}
	select {
	case <-ctx.Done():
		return "", asktool.Reply{Outcome: asktool.OutcomeInterrupted}, nil
	default:
	}
	maskedTyped, maskedAsk, err := t.host.maskTypedQuestions(questions)
	if err != nil {
		return "", asktool.Reply{}, err
	}
	prompt := QuestionPrompt{
		RequestID:      newID("req-"),
		CallID:         callID,
		Questions:      maskedAsk,
		TypedQuestions: maskedTyped,
	}
	replies := make(chan asktool.Reply, 1)
	offered, err := ask(context.WithoutCancel(ctx), t, func(a *actor) bool { return a.offerQuestion(prompt, replies) })
	if err != nil {
		return "", asktool.Reply{}, err
	}
	if !offered {
		return prompt.RequestID, asktool.Reply{Outcome: asktool.OutcomeNoClient}, nil
	}
	reply := t.awaitQuestion(ctx, prompt.RequestID, replies)
	reply.Offered = maskedAsk
	return prompt.RequestID, reply, nil
}

func (t *Thread) AnswerQuestion(requestID string, reply asktool.Reply) error {
	return askErr(context.Background(), t, func(a *actor) error {
		if !a.resolveQuestion(requestID, reply) {
			return fmt.Errorf("%w: %s", ErrUnknownRequest, requestID)
		}
		return nil
	})
}

func (t *Thread) CannotAnswerQuestion(requestID string, window <-chan Update) error {
	return askErr(context.Background(), t, func(a *actor) error {
		pending, ok := a.questions[requestID]
		if !ok {
			return fmt.Errorf("%w: %s", ErrUnknownRequest, requestID)
		}
		if !a.attached(window) {
			return nil
		}
		pending.refused[window] = struct{}{}
		a.settleQuestions()
		return nil
	})
}

func typedFromAskQuestions(questions []asktool.Question) []Question {
	out := make([]Question, len(questions))
	for i, question := range questions {
		item := Question{
			Header:      question.Header,
			Text:        question.Text,
			MultiSelect: question.MultiSelect,
			NoOther:     question.NoOther,
			ModelAsk:    question.ModelAsk, Editor: question.Editor,
			Options: make([]QuestionOption, len(question.Options)),
		}
		for j, option := range question.Options {
			item.Options[j] = QuestionOption{
				Label:       option.Label,
				Description: option.Description,
				Preview:     option.Preview,
				Recommended: option.Recommended,
			}
		}
		out[i] = item
	}
	return out
}

func (h *Host) maskTypedQuestions(questions []Question) ([]Question, []asktool.Question, error) {
	var firstErr error
	mask := func(text string) string {
		masked, err := h.mask(text)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		return masked
	}
	typedOut := make([]Question, len(questions))
	askOut := make([]asktool.Question, len(questions))
	for i, question := range questions {
		header, text := mask(question.Header), mask(question.Text)
		typed := Question{Kind: question.Kind, Header: header, Text: text, MultiSelect: question.MultiSelect, NoOther: question.NoOther}
		asked := asktool.Question{Header: header, Text: text, MultiSelect: question.MultiSelect, NoOther: question.NoOther}
		editor := question.Editor
		editor.Context, editor.Placeholder, editor.Value = mask(editor.Context), mask(editor.Placeholder), mask(editor.Value)
		typed.Editor, asked.Editor = editor, editor
		typed.ModelAsk, asked.ModelAsk = question.ModelAsk, question.ModelAsk
		for _, option := range question.Options {
			label, desc, preview := mask(option.Label), mask(option.Description), mask(option.Preview)
			typed.Options = append(typed.Options, QuestionOption{ID: option.ID, Label: label, Description: desc, Preview: preview, Recommended: option.Recommended})
			asked.Options = append(asked.Options, asktool.Option{Label: label, Description: desc, Preview: preview, Recommended: option.Recommended})
		}
		if question.ModelAsk {
			if err := asked.CheckOffer(); err != nil {
				return nil, nil, err
			}
		}
		typedOut[i], askOut[i] = typed, asked
	}
	return typedOut, askOut, firstErr
}

func (a *actor) offerQuestion(prompt QuestionPrompt, replies chan asktool.Reply) bool {
	if a.closing || len(a.subs) == 0 {
		return false
	}
	a.questionSeq++
	prompt.ExpiresAt = time.Now().Add(asktool.Timeout)
	pending := &pendingQuestion{prompt: prompt, replies: replies, opened: a.questionSeq, refused: map[<-chan Update]struct{}{}}
	a.questions[prompt.RequestID] = pending
	a.publish(Update{Kind: UpdateQuestion, Thread: a.t.id, Question: prompt})
	pending.timer = time.AfterFunc(time.Until(prompt.ExpiresAt), func() { a.t.expireQuestion(prompt.RequestID) })
	return true
}

func (t *Thread) awaitQuestion(ctx context.Context, requestID string, replies chan asktool.Reply) asktool.Reply {
	select {
	case reply := <-replies:
		return reply
	case <-ctx.Done():
	}
	_, _ = ask(context.WithoutCancel(ctx), t, func(a *actor) bool {
		return a.resolveQuestion(requestID, asktool.Reply{Outcome: asktool.OutcomeInterrupted})
	})
	select {
	case reply := <-replies:
		return reply
	default:
		return asktool.Reply{Outcome: asktool.OutcomeInterrupted}
	}
}

func (t *Thread) expireQuestion(requestID string) {
	_ = t.do(context.Background(), func(a *actor) { a.resolveQuestion(requestID, asktool.Reply{Outcome: asktool.OutcomeTimedOut}) })
}

func (a *actor) resolveQuestion(requestID string, reply asktool.Reply) bool {
	pending, ok := a.questions[requestID]
	if !ok {
		return false
	}
	expired := reply.Outcome != asktool.OutcomeTimedOut && !time.Now().Before(pending.prompt.ExpiresAt)
	if expired {
		reply = asktool.Reply{Outcome: asktool.OutcomeTimedOut}
	}
	if pending.timer != nil {
		pending.timer.Stop()
	}
	delete(a.questions, requestID)
	pending.replies <- reply
	prompt := pending.prompt
	prompt.Resolved = true
	prompt.Resolution = reply.Outcome
	a.publish(Update{Kind: UpdateQuestion, Thread: a.t.id, Question: prompt})
	return !expired
}

func (a *actor) settleQuestions() {
	for requestID, pending := range a.questions {
		if a.allRefused(pending.refused) {
			a.resolveQuestion(requestID, asktool.Reply{Outcome: asktool.OutcomeNoClient})
		}
	}
}

func (a *actor) allRefused(refused map[<-chan Update]struct{}) bool {
	for ch := range a.subs {
		if _, ok := refused[ch]; !ok {
			return false
		}
	}
	return true
}

func (a *actor) attached(window <-chan Update) bool {
	for ch := range a.subs {
		if ch == window {
			return true
		}
	}
	return false
}

func (a *actor) subscribe(ch chan Update) {
	if a.closing {
		close(ch)
		return
	}
	a.subs[ch] = struct{}{}
	open := slices.SortedFunc(maps.Values(a.questions), func(x, y *pendingQuestion) int {
		return cmp.Compare(x.opened, y.opened)
	})
	for _, pending := range open {
		a.sendUpdate(ch, Update{Kind: UpdateQuestion, Thread: a.t.id, Question: pending.prompt})
	}
}

func (a *actor) sendUpdate(ch chan Update, update Update) {
	select {
	case ch <- update:
	default:
		if overflowed := a.seededSubs[ch]; overflowed != nil {
			overflowed.Store(true)
		}
		a.drop(ch)
		a.t.host.log.Warn("agent: closing slow subscriber", "thread", a.t.id)
	}
}

func (a *actor) drop(ch chan Update) {
	close(ch)
	delete(a.subs, ch)
	delete(a.seededSubs, ch)
	for _, pending := range a.questions {
		delete(pending.refused, ch)
	}
	for _, pending := range a.approvals {
		delete(pending.refused, ch)
	}
}
