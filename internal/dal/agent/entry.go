package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/keywords"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type preparedInput struct {
	kind            InputKind
	text            string
	textBlob        *event.BlobRef
	notices         []event.Notice
	mentions        []event.Mention
	mentionWarnings []string
	images          []event.Image
	effort          string
	settings        Settings
	verbatim        bool
	expectedTurnID  string
	mailHop         uint8
}

func (t *Thread) Submit(ctx context.Context, in Input) error {
	return t.submitAt(ctx, in, 0)
}

func (t *Thread) submitAt(ctx context.Context, in Input, mailHop uint8) error {
	if err := (textinput.Field{Name: "input"}).Check(in.Text); err != nil {
		return err
	}
	if err := t.rejectStaleSteer(ctx, in); err != nil {
		return err
	}
	if err := t.ensureTools(ctx); err != nil {
		return err
	}
	prepared, err := t.prepareInput(ctx, in)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	prepared.mailHop = mailHop
	return askErr(ctx, t, func(a *actor) error {
		if submitErr := a.submit(ctx, prepared); submitErr != nil {
			return submitErr
		}
		if len(prepared.mentionWarnings) > 0 {
			a.publish(Update{Kind: UpdateWarning, Thread: t.id, Warning: strings.Join(prepared.mentionWarnings, " ")})
		}
		return nil
	})
}

func (t *Thread) rejectStaleSteer(ctx context.Context, in Input) error {
	if t.isClosing() {
		return ErrClosed
	}
	kind := cmp.Or(in.Kind, InputPrompt)
	if kind != InputSteer {
		return nil
	}
	turnID, err := ask(ctx, t, func(a *actor) string { return a.state.TurnID })
	if err != nil {
		return err
	}
	return checkSteerTarget(turnID, preparedInput{kind: kind, expectedTurnID: in.ExpectedTurnID})
}

func (t *Thread) prepareInput(ctx context.Context, in Input) (preparedInput, error) {
	kind := in.Kind
	if kind == "" {
		kind = InputPrompt
	}
	masked, err := t.host.mask(in.Text)
	if err != nil {
		return preparedInput{}, err
	}
	text, blob, err := t.host.textPayload(masked)
	if err != nil {
		return preparedInput{}, err
	}
	out := preparedInput{
		kind: kind, text: text, textBlob: blob, effort: in.Effort, verbatim: in.Verbatim,
		settings:       Settings{Model: in.Model, Approval: in.Approval, Sandbox: in.Sandbox},
		expectedTurnID: in.ExpectedTurnID,
	}
	images, err := t.prepareImages(in.Images)
	if err != nil {
		return preparedInput{}, err
	}
	out.images = images
	if in.Verbatim {
		return out, nil
	}
	return out, t.annotate(ctx, &out, masked)
}

func (t *Thread) annotate(ctx context.Context, out *preparedInput, text string) error {
	for _, word := range keywords.Match(text, t.host.keywords, t.toolNames()) {
		maskedNotice, err := t.host.mask(word.Notice)
		if err != nil {
			return err
		}
		noticeText, noticeBlob, err := t.host.textPayload(maskedNotice)
		if err != nil {
			return err
		}
		out.notices = append(out.notices, event.Notice{Word: word.Word, Text: noticeText, TextBlob: noticeBlob})
	}
	catalog := func(token string) (string, bool) {
		id, reason := t.host.mentionedModel(ctx, t.id, token)
		if reason != "" {
			warning := t.host.maskedText("@" + token + " " + reason + ". Sent as text.")
			if !slices.Contains(out.mentionWarnings, warning) {
				out.mentionWarnings = append(out.mentionWarnings, warning)
			}
		}
		return id, reason == ""
	}
	for _, mention := range prompt.Mentions(text, t.created.Cwd, catalog) {
		if err := t.appendMention(out, mention); err != nil {
			return err
		}
	}
	return nil
}

func (t *Thread) appendMention(out *preparedInput, mention prompt.Mention) error {
	if mention.Model != "" {
		masked, err := t.host.mask(mention.Model)
		if err != nil {
			return err
		}
		if masked == mention.Model {
			out.mentions = append(out.mentions, event.Mention{Model: mention.Model})
		}
		return nil
	}
	maskedMention, err := t.host.mask(mention.Text)
	if err != nil {
		return err
	}
	mentionText, mentionBlob, err := t.host.textPayload(maskedMention)
	if err != nil {
		return err
	}
	out.mentions = append(out.mentions, event.Mention{Path: mention.Path, Text: mentionText, TextBlob: mentionBlob})
	return nil
}

func checkSteerTarget(turnID string, in preparedInput) error {
	if in.kind != InputSteer {
		return nil
	}
	if turnID == "" || (in.expectedTurnID != "" && turnID != in.expectedTurnID) {
		return turnNotRunningError(in.expectedTurnID)
	}
	return nil
}

func (a *actor) submit(ctx context.Context, in preparedInput) error {
	if a.closing {
		return ErrClosed
	}
	if a.state.Archived {
		return archivedError(a.t.id)
	}
	if err := checkSteerTarget(a.state.TurnID, in); err != nil {
		return err
	}
	message := event.UserMessage{
		ItemID: newID("item-"), Text: in.text, TextBlob: in.textBlob, Kind: string(in.kind),
		Notices: in.notices, Mentions: in.mentions, Images: in.images, Effort: in.effort, Verbatim: in.verbatim,
		Model: in.settings.Model, Approval: string(in.settings.Approval), Sandbox: string(in.settings.Sandbox), Operation: operationOf(ctx),
	}
	if a.undoing {
		return runningError(a.t.id)
	}
	if a.busy {
		if in.kind == InputPrompt || a.state.TurnID == "" {
			return runningError(a.t.id)
		}
		message.TurnID = a.state.TurnID
		_, err := a.append(ctx, message)
		a.autoContinue = a.autoContinue || err == nil
		return err
	}
	return a.submitTurn(ctx, message, in.mailHop)
}

func (a *actor) submitTurn(ctx context.Context, message event.UserMessage, inherited uint8) error {
	turnID := newID("turn-")
	message.TurnID, message.Kind = turnID, string(InputPrompt)
	pending := pendingMail(a.state.Mail)
	batch := []event.Event{event.TurnStarted{TurnID: turnID, MailHop: max(inherited, pendingMailHop(pending))}, message}
	if a.state.Mail != nil && (a.state.Mail.AutoTurns > 0 || a.state.Mail.Held) {
		batch = append(batch, event.MailHumanReset{TurnID: turnID})
	}
	if len(pending) > 0 {
		batch = append(batch, event.MailConsumed{IDs: pendingMailIDs(pending), TurnID: turnID, Hop: pendingMailHop(pending)})
	}
	if _, err := a.append(ctx, batch...); err != nil {
		return err
	}
	a.settleMailSenders(ctx, pending, turnID)
	a.autoContinue = true
	a.spawnTurn(turnID)
	return nil
}

func (t *Thread) Interrupt() {
	if err := t.do(context.Background(), func(a *actor) { a.interrupt() }); err != nil {
		t.host.log.Debug("agent: interrupt after close", "thread", t.id)
	}
}

func (a *actor) interrupt() {
	a.autoContinue = false
	if a.cancel != nil {
		a.cancel(errInterrupted)
	}
}

func (t *Thread) InterruptTurn(ctx context.Context, turnID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return askErr(ctx, t, func(a *actor) error {
		if a.state.TurnID == "" || a.state.TurnID != turnID {
			return turnNotRunningError(turnID)
		}
		a.interruptOperation = cmp.Or(a.interruptOperation, operationOf(ctx))
		a.interrupt()
		return nil
	})
}

func (t *Thread) Answer(requestID string, reply Reply) error {
	err := askErr(context.Background(), t, func(a *actor) error {
		if _, ok := a.approvals[requestID]; !ok {
			return fmt.Errorf("%w: %s", ErrUnknownRequest, requestID)
		}
		a.resolveApproval(requestID, reply)
		return nil
	})
	if !errors.Is(err, ErrUnknownRequest) {
		return err
	}
	for _, child := range t.host.loadedChildren(t.id) {
		if child.Answer(requestID, reply) == nil {
			return nil
		}
	}
	return err
}

func (t *Thread) Revert(ctx context.Context, beforeTurn string) error {
	return askErr(ctx, t, func(a *actor) error {
		if a.closing {
			return ErrClosed
		}
		if a.busy || a.undoing {
			return runningError(a.t.id)
		}
		parent, err := revertParent(event.ActivePath(a.records), beforeTurn)
		if err != nil {
			return err
		}
		_, err = a.append(ctx, event.Branch{ParentSeq: parent, Operation: operationOf(ctx)})
		return err
	})
}

func revertParent(path []event.Seqd, beforeTurn string) (uint64, error) {
	var parent uint64
	for _, item := range path {
		switch value := item.Event.(type) {
		case event.TurnStarted:
			if value.TurnID == beforeTurn {
				return parent, nil
			}
		case event.TurnCompleted:
			parent = item.Seq
		}
	}
	return 0, notOnPathError(beforeTurn)
}

func (t *Thread) SetLeaf(ctx context.Context, turn string) error {
	return askErr(ctx, t, func(a *actor) error {
		if a.closing {
			return ErrClosed
		}
		if a.busy || a.undoing {
			return runningError(a.t.id)
		}
		seq, ok := a.state.CompletedTurns[turn]
		if !ok {
			return unknownTurnError(turn)
		}
		_, err := a.append(ctx, event.Branch{ParentSeq: seq, Operation: operationOf(ctx)})
		return err
	})
}

type forkSource struct {
	created event.SessionCreated
	bound   *event.RunnerBound
	events  []event.Seqd
	err     error
}

func (t *Thread) Fork(ctx context.Context, lastTurn string) (*Thread, error) {
	source, err := ask(ctx, t, func(a *actor) forkSource { return a.forkSource(lastTurn) })
	if err != nil {
		return nil, err
	}
	if source.err != nil {
		return nil, source.err
	}
	created := source.created
	created.ID, created.ForkOf, created.Parent, created.Advisor, created.Operation = t.host.newThreadID(), t.id, "", "", operationOf(ctx)
	created.CreatedAt = t.host.clock().UTC()
	child, err := t.host.openThread(ctx, loadedSession{created: created}, Overrides{})
	if err != nil {
		return nil, err
	}
	batch := forkBatch(created, source)
	if _, err := child.appendEvents(ctx, batch...); err != nil {
		return nil, errors.Join(err, child.Close())
	}
	return child, nil
}

func (a *actor) forkSource(lastTurn string) forkSource {
	if a.closing {
		return forkSource{err: ErrClosed}
	}
	if a.busy || a.undoing {
		return forkSource{err: runningError(a.t.id)}
	}
	path := a.forkPath()
	end := len(path)
	if lastTurn != "" {
		end = forkEnd(path, a.state.CompletedTurns[lastTurn])
		if end < 0 {
			return forkSource{err: notOnPathError(lastTurn)}
		}
	}
	events := forkEvents(a.records, path[:end], a.forkMailPrompts(path[:end]))
	return forkSource{created: a.t.created, bound: a.state.Runner, events: events}
}

func (a *actor) forkPath() []event.Seqd {
	path := event.ActivePath(a.records)
	if a.state.ClearedAt == 0 {
		return path
	}
	index, found := slices.BinarySearchFunc(path, a.state.ClearedAt, func(item event.Seqd, seq uint64) int {
		return cmp.Compare(item.Seq, seq)
	})
	if !found {
		path = slices.Insert(path, index, a.records[a.state.ClearedAt-1])
	}
	return path
}

func forkEvents(records, path []event.Seqd, mailPrompts map[string]string) []event.Seqd {
	events := make([]event.Seqd, 0, len(path))
	for _, item := range records {
		if len(path) == 0 {
			break
		}
		if item.Seq == path[0].Seq {
			if message, ok := item.Event.(event.UserMessage); ok {
				message.Text = cmp.Or(mailPrompts[message.ItemID], message.Text)
				item.Event = message
			}
			events, path = append(events, item), path[1:]
			continue
		}
		switch item.Event.(type) {
		case event.PromptBase, event.MemoryUpdated:
			events = append(events, item)
		}
	}
	return events
}

func forkEnd(path []event.Seqd, completedSeq uint64) int {
	for i, item := range path {
		if completedSeq != 0 && item.Seq == completedSeq {
			return i + 1
		}
	}
	return -1
}

func forkBatch(created event.SessionCreated, source forkSource) []event.Event {
	batch := make([]event.Event, 0, len(source.events)+2)
	batch = append(batch, created)
	if source.bound != nil {
		batch = append(batch, *source.bound)
	}
	renumbered := make(map[uint64]uint64, len(source.events))
	for _, item := range source.events {
		switch value := item.Event.(type) {
		case event.SessionCreated, event.RunnerBound,
			event.MailOutgoing, event.MailReceived, event.MailConsumed, event.MailSettled, event.MailRunSet,
			event.MailAutoStarted, event.MailHumanReset, event.MailHopAdvanced, event.MailHeld:
			continue
		case event.TurnStarted:
			value.MailHop = 0
			batch = append(batch, value)
		case event.ChildSpawned:
			value.MailHop = 0
			batch = append(batch, value)
		case event.Compaction:
			value.FirstKeptSeq = firstKeptAfter(renumbered, value.FirstKeptSeq, uint64(len(batch))+1)
			batch = append(batch, value)
		case event.AssistantMessage:
			value.ContextSeq = lastAtOrBefore(renumbered, value.ContextSeq)
			batch = append(batch, value)
		default:
			batch = append(batch, item.Event)
		}
		renumbered[item.Seq] = uint64(len(batch))
	}
	return batch
}

func firstKeptAfter(renumbered map[uint64]uint64, old, fallback uint64) uint64 {
	best := fallback
	for from, to := range renumbered {
		if from >= old && to < best {
			best = to
		}
	}
	return best
}

func lastAtOrBefore(renumbered map[uint64]uint64, old uint64) uint64 {
	var best uint64
	for from, to := range renumbered {
		if from <= old && to > best {
			best = to
		}
	}
	return best
}

func (t *Thread) ClearContext(ctx context.Context) error {
	return askErr(ctx, t, func(a *actor) error {
		if err := a.requireIdle(); err != nil {
			return err
		}
		if a.state.Archived {
			return archivedError(t.id)
		}
		_, err := a.append(ctx, event.Compaction{
			Method: event.CompactionClear, FirstKeptSeq: a.head() + 1,
			TokensBefore: usedTokens(t.compactionView(a.view())), Operation: operationOf(ctx),
		})
		return err
	})
}

func (t *Thread) Compact(ctx context.Context) error {
	done, err := ask(ctx, t, func(a *actor) chan error { return a.spawnCompaction(operationOf(ctx)) })
	if err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *actor) spawnCompaction(operation string) chan error {
	done := make(chan error, 1)
	if a.closing {
		done <- ErrClosed
		return done
	}
	if a.busy || a.undoing {
		done <- runningError(a.t.id)
		return done
	}
	a.spawn(func(ctx context.Context) {
		w := &worker{t: a.t}
		err := w.prime(ctx)
		if err == nil {
			err = w.compact(WithOperation(ctx, operation), compactManual)
		}
		w.release()
		done <- err
	})
	return done
}
