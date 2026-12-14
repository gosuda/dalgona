package state

import (
	"encoding/json/jsontext"
	"slices"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	methodRetryWait = "dalgona/retry/wait"
	methodQuestion  = "item/tool/requestUserInput"
	methodPatch     = "item/fileChange/patchUpdated"
	resolvedLimit   = 32
)

type (
	AdvisorNote struct {
		Advisor  string
		Severity string
		Note     string
		Delivery string
	}
	Child struct {
		Thread ThreadKey
		Cwd    string
	}
	Review struct {
		Verdict string
		Summary string
	}
	AnswerWarning struct {
		Message string
		Reason  string
		Field   string
	}
	warningNote struct {
		Message   string `json:"message"`
		RequestID string `json:"requestId,omitzero"`
		Reason    string `json:"reason,omitzero"`
		Field     string `json:"field,omitzero"`
	}
	patchNote struct {
		TurnID  string           `json:"turnId"`
		ItemID  string           `json:"itemId"`
		Changes []rpc.FileChange `json:"changes"`
	}
	childNote struct {
		ID  string
		Cwd string
	}
	ResolvedRequest struct {
		Key          RequestKey
		Method       string
		Item         string
		Resolution   string
		AnsweredHere bool
	}
	resolvedNote struct {
		id           string
		thread       string
		method       string
		item         string
		resolution   string
		answeredHere bool
		read         uint64
	}
	itemParams struct {
		ItemID string `json:"itemId"`
	}
)

func (p *projection) applyPlan(raw jsontext.Value) error {
	note, err := decode[rpc.TurnPlanUpdatedNotification](raw)
	if err != nil {
		return err
	}
	p.turn(note.TurnID).plan = note.Plan
	return nil
}

func (p *projection) applyEffort(raw jsontext.Value) error {
	note, err := decode[rpc.TurnEffortNotification](raw)
	if err != nil {
		return err
	}
	if note.ThreadID == p.thread.ID && note.TurnID != "" && note.TurnID == p.activeTurn {
		p.setEffort(TurnEffort{Level: note.Effort, Auto: note.Auto})
	}
	return nil
}

func (p *projection) setEffort(e TurnEffort) {
	p.turnEffort = &e
	p.turn(p.activeTurn).effort = e.Level
}

func (p *projection) applyNote(raw jsontext.Value) error {
	note, err := decode[rpc.AdvisorNoteNotification](raw)
	p.notes = append(p.notes, AdvisorNote{Advisor: note.Advisor, Severity: note.Severity, Note: note.Note, Delivery: note.Delivery})
	return err
}

func (p *projection) applyChild(raw jsontext.Value) error {
	note, err := decode[rpc.ChildSpawnedNotification](raw)
	p.children = append(p.children, childNote{ID: note.ChildID, Cwd: note.Cwd})
	return err
}

func (p *projection) applyPatch(raw jsontext.Value, spilled []rpc.ContentReference) error {
	note, err := decode[patchNote](raw)
	if err != nil {
		return err
	}
	it := p.turn(note.TurnID).item(note.ItemID)
	it.changes, it.spilled = note.Changes, spilled
	return nil
}

func (p *projection) applySandbox(raw jsontext.Value) error {
	_, err := decode[rpc.SandboxChosenNotification](raw)
	return err
}

func normalizeSandboxChoice(choice string) string {
	switch choice {
	case "read-only", "readOnly":
		return "read-only"
	case "workspace-write", "workspaceWrite", "workspace":
		return "workspace-write"
	case "off", "danger-full-access", "dangerFullAccess", "accept", "dangerously_accept", "dangerouslyAccept":
		return "off"
	default:
		return ""
	}
}

func (p *projection) applyWarning(raw jsontext.Value) error {
	note, err := decode[warningNote](raw)
	if err != nil {
		return err
	}
	if note.RequestID == "" {
		p.warning = note.Message
		return nil
	}
	if rq := p.request(note.RequestID); rq != nil {
		rq.warning = &AnswerWarning{Message: note.Message, Reason: note.Reason, Field: note.Field}
	}
	return nil
}

func (p *projection) applyRetryWait(raw jsontext.Value, at time.Time) error {
	note, err := decode[rpc.RetryWaitNotification](raw)
	if err != nil {
		return err
	}
	t := p.turn(note.TurnID)
	t.waitFor, t.waitAt = time.Duration(note.RemainingMS)*time.Millisecond, at
	if note.RemainingMS <= 0 {
		t.waitFor, t.waitAt = 0, time.Time{}
	}
	return nil
}

func (p *projection) resolve(r *request, resolution string) {
	note := resolvedNote{id: r.id, thread: r.owner(p.thread.ID), method: r.method, item: requestItem(r.params), resolution: resolution, answeredHere: r.answered, read: r.read}
	p.resolved = append(p.resolved, note)
	if over := len(p.resolved) - resolvedLimit; over > 0 {
		p.resolved = slices.Delete(p.resolved, 0, over)
	}
	p.lastResolved = &note
}

func requestItem(params jsontext.Value) string {
	if params == nil {
		return ""
	}
	item, err := decode[itemParams](params)
	if err != nil {
		return ""
	}
	return item.ItemID
}

func (p *projection) applyToolReview(raw jsontext.Value) error {
	note, err := decode[rpc.ToolJudgedNotification](raw)
	if err != nil {
		return err
	}
	p.turn(note.TurnID).item(note.ItemID).review = &Review{Verdict: note.Verdict, Summary: note.Summary}
	return nil
}

func (p *projection) applyTurnReview(raw jsontext.Value) error {
	note, err := decode[rpc.TurnJudgedNotification](raw)
	if err != nil {
		return err
	}
	p.turn(note.TurnID).review = &Review{Verdict: note.Verdict, Summary: note.Summary}
	return nil
}

func (p *projection) applyTopology(raw jsontext.Value) error {
	note, err := decode[rpc.TopologyUpdatedNotification](raw)
	if err != nil {
		return err
	}
	p.topology = topologyFromNotification(note)
	return nil
}

func topologyFromNotification(note rpc.TopologyUpdatedNotification) *rpc.TopologyReadResult {
	return &rpc.TopologyReadResult{
		Recipe:      note.Recipe,
		ActiveCount: note.ActiveCount,
		DoneCount:   note.DoneCount,
		FailedCount: note.FailedCount,
		D2Source:    note.D2Source,
		Nodes:       cloneTopologyNodes(note.Nodes),
		Edges:       slices.Clone(note.Edges),
	}
}

func cloneTopology(src *rpc.TopologyReadResult) *rpc.TopologyReadResult {
	if src == nil {
		return nil
	}
	return &rpc.TopologyReadResult{
		Recipe:      src.Recipe,
		ActiveCount: src.ActiveCount,
		DoneCount:   src.DoneCount,
		FailedCount: src.FailedCount,
		D2Source:    src.D2Source,
		Nodes:       cloneTopologyNodes(src.Nodes),
		Edges:       slices.Clone(src.Edges),
	}
}

func cloneTopologyNodes(src []rpc.TopologyNode) []rpc.TopologyNode {
	if src == nil {
		return nil
	}
	nodes := make([]rpc.TopologyNode, len(src))
	for i, n := range src {
		n.Needs = slices.Clone(n.Needs)
		n.Writes = slices.Clone(n.Writes)
		nodes[i] = n
	}
	return nodes
}
