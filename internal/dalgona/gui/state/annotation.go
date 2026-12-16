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
		Key           RequestKey
		Method        string
		Turn          string
		Item          string
		QuestionCount int
		Resolution    string
		AnsweredHere  bool
	}
	resolvedNote struct {
		id           string
		thread       string
		method       string
		target       ItemKey
		questions    int
		resolution   string
		answeredHere bool
		unattributed bool
		read         uint64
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
	note, err := decode[rpc.WarningNotification](raw)
	if err != nil {
		return err
	}
	if note.RequestID == "" {
		p.warning = note.Message
		return nil
	}
	if rq := p.request(note.RequestID); rq != nil {
		rq.correct(note)
	}
	return nil
}

func (r *request) mayBeModelAsk() bool {
	return r.method == methodQuestion && (r.params == nil || r.structured)
}

func (r *request) acceptsWarning(note rpc.WarningNotification) bool {
	if !r.mayBeModelAsk() {
		return true
	}
	return r.answered && r.warning == nil && note.ThreadID == r.thread && note.Field != "" && note.Reason != "" && note.Message != ""
}

func (r *request) correct(note rpc.WarningNotification) {
	if r.acceptsWarning(note) {
		r.warning = &AnswerWarning{Message: note.Message, Reason: note.Reason, Field: note.Field}
	}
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
	unattributed := r.mayBeModelAsk()
	note := resolvedNote{
		id: r.id, thread: r.owner(p.thread.ID), method: r.method, target: r.target, questions: r.questions,
		resolution: resolution, answeredHere: r.answered && !unattributed, unattributed: unattributed, read: r.read,
	}
	p.resolved = append(p.resolved, note)
	if over := len(p.resolved) - resolvedLimit; over > 0 {
		p.resolved = slices.Delete(p.resolved, 0, over)
	}
	p.lastResolved = &note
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
	topo := rpc.TopologyReadResult(note.TopologyPayload)
	p.topology = cloneTopology(&topo)
	return nil
}

func cloneTopology(src *rpc.TopologyReadResult) *rpc.TopologyReadResult {
	if src == nil {
		return nil
	}
	dst := *src
	dst.Nodes = slices.Clone(src.Nodes)
	dst.Edges = slices.Clone(src.Edges)
	for i := range dst.Nodes {
		node := &dst.Nodes[i]
		node.Needs = slices.Clone(node.Needs)
		node.Writes = slices.Clone(node.Writes)
	}
	return &dst
}
