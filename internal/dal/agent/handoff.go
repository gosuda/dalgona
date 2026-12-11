package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

type HandoffResult struct {
	Thread      *Thread
	NewThreadID string
	Brief       string
}

func (t *Thread) Handoff(ctx context.Context, goal string) (HandoffResult, error) {
	v, err := t.view(ctx)
	if err != nil {
		return HandoffResult{}, err
	}
	if v.state.Status == event.StatusTurnRunning || v.state.Status == event.StatusAwaitingApproval {
		return HandoffResult{}, runningError(t.id)
	}
	path := event.ActivePath(v.records)
	ledger := BuildBlockLedger(path, v.state.Todos)
	brief := buildHandoffBrief(t, path, ledger, strings.TrimSpace(goal))
	maskedBrief, err := t.host.mask(brief)
	if err != nil {
		return HandoffResult{}, err
	}
	if len(maskedBrief) > event.MaxInlineBytes {
		maskedBrief = truncate(maskedBrief, event.MaxInlineBytes)
	}
	active := pathSettings(t.created, v.records)
	created := t.created
	created.ID = t.host.newThreadID()
	created.ForkOf = t.id
	created.Parent = ""
	created.Advisor = ""
	created.Model = active.Model
	created.Approval = string(active.Approval)
	created.Sandbox = string(active.Sandbox)
	created.Effort = string(active.Effort)
	created.CreatedAt = t.host.clock().UTC()
	created.Operation = operationOf(ctx)
	child, err := t.host.openThread(ctx, loadedSession{created: created}, Overrides{})
	if err != nil {
		return HandoffResult{}, err
	}
	batch := []event.Event{created}
	if v.state.Runner != nil {
		batch = append(batch, *v.state.Runner)
	}
	tokensBefore := usedTokens(t.compactionView(v))
	seed := event.Compaction{
		FirstKeptSeq: uint64(len(batch) + 1),
		Summary:      maskedBrief,
		Method:       compactManual,
		TokensBefore: max(tokensBefore, len(maskedBrief)/4),
		TokensAfter:  len(maskedBrief) / 4,
		Operation:    operationOf(ctx),
	}
	batch = append(batch, seed)
	if _, err := child.appendEvents(ctx, batch...); err != nil {
		return HandoffResult{}, errors.Join(err, child.Close())
	}
	return HandoffResult{Thread: child, NewThreadID: child.ID(), Brief: maskedBrief}, nil
}

func buildHandoffBrief(t *Thread, path []event.Seqd, ledger BlockLedger, goal string) string {
	var out strings.Builder
	fmt.Fprintf(&out, "<handoff from=%q>\n", t.id)
	if goal != "" {
		out.WriteString("<goal>\n" + goal + "\n</goal>\n")
	}
	if last := lastAssistantExcerpt(t.host, path); last != "" {
		out.WriteString("<last-state>\n" + last + "\n</last-state>\n")
	}
	if rendered := ledger.Render(); rendered != "" {
		out.WriteString(rendered + "\n")
	}
	out.WriteString("</handoff>")
	return out.String()
}

func lastAssistantExcerpt(host *Host, path []event.Seqd) string {
	for _, item := range slices.Backward(path) {
		msg, ok := item.Event.(event.AssistantMessage)
		if !ok {
			continue
		}
		text, err := host.loadText(msg.Text, msg.TextBlob)
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(text)
		if trimmed != "" {
			return truncate(trimmed, renderedOutputLimit)
		}
	}
	return ""
}
