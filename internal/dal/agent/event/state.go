package event

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"
)

type Status string

const (
	StatusIdle             Status = "idle"
	StatusTurnRunning      Status = "turn_running"
	StatusAwaitingApproval Status = "awaiting_approval"
	StatusDamaged          Status = "damaged"
)

type ToolState struct {
	CallID     string
	Tool       string
	Class      string
	Args       jsontext.Value
	ArgsBlob   *BlobRef
	Invocation string
	ExecID     string
}
type ApprovalState struct {
	CallID      string
	Summary     string
	Class       string
	GrantPrefix string
}

type scriptEffectSeen struct {
	Op      string
	ArgsSHA string
}

type ScriptState struct {
	NextEffect uint64
	Seen       map[uint64]scriptEffectSeen
}

type ChildState struct {
	CallID  string
	Runner  string
	MailHop uint8
}

type InvocationState struct {
	CallID      string
	TurnID      string
	Fingerprint string
	StartedSeq  uint64
	SettledSeq  uint64
}

func (i InvocationState) Settled() bool { return i.SettledSeq != 0 }

type State struct {
	Status          Status
	SessionID       string
	Parent          string
	ForkOf          string
	Advisor         string
	Cwd             string
	SessionModel    string
	Model           string
	modelMarks      []modelMark
	Preview         string
	PreviewBlob     *BlobRef
	CreatedAt       time.Time
	TurnID          string
	InFlight        map[string]ToolState
	PendingCalls    map[string]ToolCall
	Approvals       map[string]ApprovalState
	SessionAccepted map[string]string
	DeclinedCalls   map[string]string
	Scripts         map[string]ScriptState
	Children        map[string]ChildState
	Runner          *RunnerBound
	LastCompaction  *Compaction
	ClearedAt       uint64
	Todos           []TodoItem
	TodoBlob        *BlobRef
	Grants          map[string]string
	Snapshots       map[string]Snapshot
	CompletedTurns  map[string]uint64
	JudgedCalls     map[string]struct{}
	JudgedTurns     map[string]struct{}
	Notes           map[string]uint64
	Name            string
	Archived        bool
	ThreadPreset    string
	ThreadRoles     map[string]ThreadRoleOverride
	overrideMarks   []overrideMark
	SandboxChoice   SandboxChosen
	SandboxRoots    []string
	Invocations     map[string]InvocationState
	Mail            *MailState
	recovery        recoveryCount

	PromptBases             map[uint64]string
	MemoryVersions          map[uint64]string
	PromptBindings          map[string]PromptBound
	CurrentBaseGeneration   uint64
	CurrentMemoryGeneration uint64
}

type recoveryCount struct {
	turn     string
	attempts int
}

type modelMark struct {
	seq    uint64
	model  string
	branch bool
	parent uint64
}

func Fold(s State, seq uint64, e Event) (State, error) {
	next := s.Clone()
	if err := next.Apply(seq, e); err != nil {
		return next, err
	}
	return next, nil
}

func (s State) Clone() State {
	s.InFlight = maps.Clone(s.InFlight)
	s.PendingCalls = maps.Clone(s.PendingCalls)
	s.Approvals = maps.Clone(s.Approvals)
	s.SessionAccepted = maps.Clone(s.SessionAccepted)
	s.DeclinedCalls = maps.Clone(s.DeclinedCalls)
	s.Scripts = maps.Clone(s.Scripts)
	for id, run := range s.Scripts {
		run.Seen = maps.Clone(run.Seen)
		s.Scripts[id] = run
	}
	s.Children = maps.Clone(s.Children)
	s.Grants = maps.Clone(s.Grants)
	s.Snapshots = maps.Clone(s.Snapshots)
	s.CompletedTurns = maps.Clone(s.CompletedTurns)
	s.JudgedCalls = maps.Clone(s.JudgedCalls)
	s.JudgedTurns = maps.Clone(s.JudgedTurns)
	s.Notes = maps.Clone(s.Notes)
	s.Invocations = maps.Clone(s.Invocations)
	s.Mail = cloneMailState(s.Mail)
	s.PromptBases = maps.Clone(s.PromptBases)
	s.MemoryVersions = maps.Clone(s.MemoryVersions)
	s.PromptBindings = maps.Clone(s.PromptBindings)
	s.Todos = slices.Clone(s.Todos)
	s.SandboxRoots = slices.Clone(s.SandboxRoots)
	s.TodoBlob = cloneBlob(s.TodoBlob)
	s.modelMarks = slices.Clone(s.modelMarks)
	s.ThreadRoles = maps.Clone(s.ThreadRoles)
	s.overrideMarks = cloneOverrideMarks(s.overrideMarks)
	if s.Runner != nil {
		value := *s.Runner
		s.Runner = &value
	}
	if s.LastCompaction != nil {
		value := *s.LastCompaction
		s.LastCompaction = &value
	}
	return s
}

func (s *State) Apply(seq uint64, e Event) error {
	if s.Status == "" {
		s.Status = StatusIdle
	}
	if s.Status == StatusDamaged {
		return errors.New("event: fold: session is damaged")
	}
	if seq == 0 || e == nil {
		return s.damage(errors.New("event: fold needs a positive sequence and an event"))
	}
	if err := e.Validate(); err != nil {
		return s.damage(fmt.Errorf("event: fold validation: %w", err))
	}
	if err := foldEvent(s, seq, e); err != nil {
		return s.damage(err)
	}
	s.Status = s.deriveStatus()
	return nil
}

func cloneBlob(blob *BlobRef) *BlobRef {
	if blob == nil {
		return nil
	}
	value := *blob
	return &value
}

func (s *State) damage(err error) error {
	s.Status = StatusDamaged
	return err
}

func (s State) deriveStatus() Status {
	if s.TurnID == "" {
		return StatusIdle
	}
	if len(s.Approvals) > 0 {
		return StatusAwaitingApproval
	}
	return StatusTurnRunning
}

func foldEvent(s *State, seq uint64, e Event) error {
	if err, handled := foldEventCore(s, seq, e); handled {
		return err
	}
	return foldEventRest(s, seq, e)
}

func foldEventCore(s *State, seq uint64, e Event) (error, bool) {
	switch e.Type() {
	case TypeSessionCreated, TypeRunnerBound, TypeTurnStarted, TypeTurnEffort, TypeTurnCompleted, TypeTurnRecovery, TypeTurnJudged, TypeUserMessage:
		return foldSessionEvent(s, seq, e), true
	case TypeAssistantMessage, TypeToolStarted, TypeToolProcessBound, TypeToolCompleted, TypeToolJudged, TypeModelRetry, TypeApprovalRequested, TypeApprovalResolved:
		return foldToolEvent(s, seq, e), true
	case TypeCompaction, TypeContextPruned, TypeChildSpawned, TypeBranch:
		return foldStateEvent(s, seq, e), true
	case TypeScriptStarted, TypeScriptEffect, TypeScriptCompleted:
		return foldScriptEvent(s, e), true
	}
	return nil, false
}

func foldEventRest(s *State, seq uint64, e Event) error {
	switch e.Type() {
	case TypeAdvisorNote, TypeThreadNamed, TypeThreadArchived, TypeSandboxChosen, TypeSandboxRootGranted:
		return foldMetadata(s, seq, e)
	case TypeHashlineInvocationStarted, TypeHashlineInvocationSettled:
		return foldInvocationEvent(s, seq, e)
	case TypePromptBase, TypeMemoryUpdated, TypePromptBound:
		return foldPromptEvent(s, e)
	case TypeMailOutgoing, TypeMailReceived, TypeMailConsumed, TypeMailSettled, TypeMailRunSet, TypeMailAutoStarted, TypeMailHumanReset, TypeMailHopAdvanced, TypeMailHeld:
		return foldMailEvent(s, e)
	case TypeGuardAction, TypeThreadPresetSet, TypeThreadRoleSet:
		return foldGuardPresetEvent(s, seq, e)
	default:
		return fmt.Errorf("event: fold: unknown type %q", e.Type())
	}
}

func foldSessionEvent(s *State, seq uint64, e Event) error {
	switch value := e.(type) {
	case SessionCreated:
		return foldSessionCreated(s, value)
	case RunnerBound:
		copy := value
		s.Runner = &copy
		return nil
	default:
		return foldTurnEvent(s, seq, e)
	}
}

func foldTurnEvent(s *State, seq uint64, e Event) error {
	if err, handled := foldTurnLifecycle(s, seq, e); handled {
		return err
	}
	return foldTurnMessage(s, seq, e)
}

func foldTurnLifecycle(s *State, seq uint64, e Event) (error, bool) {
	switch value := e.(type) {
	case TurnStarted:
		return startTurnChecked(s, value), true
	case TurnEffort:
		return requireTurn(s, value.TurnID), true
	case TurnCompleted:
		return completeTurn(s, seq, value), true
	}
	return nil, false
}

func startTurnChecked(s *State, value TurnStarted) error {
	if err := startTurn(s, value.TurnID); err != nil {
		return err
	}
	noteTurnMailHop(s, value)
	return nil
}

func noteTurnMailHop(s *State, value TurnStarted) {
	mail := s.ensureMail()
	if _, ok := mail.TurnHops[value.TurnID]; !ok || mail.TurnHops[value.TurnID] < value.MailHop {
		mail.TurnHops[value.TurnID] = value.MailHop
	}
}

func foldTurnMessage(s *State, seq uint64, e Event) error {
	switch value := e.(type) {
	case TurnRecovery:
		return foldTurnRecovery(s, value)
	case TurnJudged:
		return foldTurnJudged(s, value)
	case UserMessage:
		return noteSessionMessage(s, seq, value)
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func foldSessionCreated(s *State, value SessionCreated) error {
	if s.SessionID != "" || s.TurnID != "" {
		return errors.New("event: fold: duplicate session.created")
	}
	s.SessionID = value.ID
	s.Parent, s.ForkOf, s.Advisor = value.Parent, value.ForkOf, value.Advisor
	s.Cwd, s.SessionModel, s.Model, s.CreatedAt = value.Cwd, value.Model, value.Model, value.CreatedAt
	return nil
}

func noteSessionMessage(s *State, seq uint64, value UserMessage) error {
	if err := requireTurn(s, value.TurnID); err != nil {
		return err
	}
	noteModel(s, seq, value.Model)
	notePreview(s, value)
	return nil
}

func noteModel(s *State, seq uint64, model string) {
	if model == "" {
		return
	}
	s.modelMarks = append(s.modelMarks, modelMark{seq: seq, model: model})
	s.Model = model
}

func notePreview(s *State, value UserMessage) {
	if value.Kind != "prompt" || s.Preview != "" {
		return
	}
	if value.Text != "" {
		text := []rune(value.Text)
		s.Preview = string(text[:min(len(text), 80)])
		return
	}
	if value.TextBlob != nil && s.PreviewBlob == nil {
		s.PreviewBlob = value.TextBlob
	}
}

func startTurn(s *State, turnID string) error {
	if s.TurnID != "" {
		return errors.New("event: fold: turn.started while a turn runs")
	}
	if _, exists := s.CompletedTurns[turnID]; exists {
		return fmt.Errorf("event: fold: duplicate turn %s", turnID)
	}
	s.TurnID = turnID
	return nil
}

func foldTurnRecovery(s *State, e TurnRecovery) error {
	if err := requireTurn(s, e.TurnID); err != nil {
		return err
	}
	if want := s.RecoveryAttempts(e.TurnID) + 1; e.Attempt != want {
		return fmt.Errorf("event: fold: turn.recovery attempt %d, want %d", e.Attempt, want)
	}
	s.recovery = recoveryCount{turn: e.TurnID, attempts: e.Attempt}
	return nil
}

func (s *State) RecoveryAttempts(turnID string) int {
	if s.recovery.turn != turnID {
		return 0
	}
	return s.recovery.attempts
}

func completeTurn(s *State, seq uint64, e TurnCompleted) error {
	if err := requireTurn(s, e.TurnID); err != nil {
		return err
	}
	if len(s.InFlight)+len(s.PendingCalls)+len(s.Approvals)+len(s.Scripts) > 0 {
		return errors.New("event: fold: turn.completed with unfinished work")
	}
	if s.CompletedTurns == nil {
		s.CompletedTurns = make(map[string]uint64)
	}
	s.CompletedTurns[e.TurnID] = seq
	s.JudgedCalls = nil
	s.recovery = recoveryCount{}
	s.releaseBinding(e.TurnID)
	s.TurnID = ""
	return nil
}

func requireTurn(s *State, turnID string) error {
	if s.TurnID == "" || s.TurnID != turnID {
		return fmt.Errorf("event: fold: event turn %s does not match open turn %s", turnID, s.TurnID)
	}
	return nil
}

func foldToolJudged(s *State, e ToolJudged) error {
	if err := requireTurn(s, e.TurnID); err != nil {
		return err
	}
	_, pending := s.PendingCalls[e.CallID]
	_, running := s.InFlight[e.CallID]
	if pending || running {
		return fmt.Errorf("event: fold: tool.judged before tool.completed: %s", e.CallID)
	}
	if _, judged := s.JudgedCalls[e.CallID]; judged {
		return fmt.Errorf("event: fold: duplicate tool.judged %s", e.CallID)
	}
	if s.JudgedCalls == nil {
		s.JudgedCalls = make(map[string]struct{})
	}
	s.JudgedCalls[e.CallID] = struct{}{}
	return nil
}

func foldTurnJudged(s *State, e TurnJudged) error {
	if err := requireTurn(s, e.TurnID); err != nil {
		return err
	}
	if _, judged := s.JudgedTurns[e.TurnID]; judged {
		return fmt.Errorf("event: fold: duplicate turn.judged %s", e.TurnID)
	}
	if s.JudgedTurns == nil {
		s.JudgedTurns = make(map[string]struct{})
	}
	s.JudgedTurns[e.TurnID] = struct{}{}
	return nil
}

func foldStateEvent(s *State, seq uint64, e Event) error {
	switch value := e.(type) {
	case Compaction:
		return foldCompaction(s, seq, value)
	case ContextPruned:
		return requireTurn(s, value.TurnID)
	case ChildSpawned:
		return foldChild(s, value)
	case Branch:
		return foldBranch(s, seq, value.ParentSeq)
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func foldCompaction(s *State, seq uint64, marker Compaction) error {
	if marker.Method == CompactionClear {
		if s.TurnID != "" {
			return errors.New("event: fold: clear while a turn runs")
		}
		if marker.FirstKeptSeq != seq {
			return errors.New("event: fold: clear must start at its own sequence")
		}
		s.ClearedAt = seq
		s.Todos, s.TodoBlob = nil, nil
	}
	s.LastCompaction = &marker
	return nil
}

func foldChild(s *State, e ChildSpawned) error {
	started, exists := s.InFlight[e.CallID]
	if (!exists || started.Class != "agent") && !scriptCall(s, e.CallID) {
		return fmt.Errorf("event: fold: child.spawned for unknown agent call %s", e.CallID)
	}
	if _, exists := s.Children[e.ChildID]; exists {
		return fmt.Errorf("event: fold: duplicate child %s", e.ChildID)
	}
	if s.Children == nil {
		s.Children = make(map[string]ChildState)
	}
	s.Children[e.ChildID] = ChildState{CallID: e.CallID, Runner: e.Runner, MailHop: e.MailHop}
	return nil
}

func foldBranch(s *State, seq, parent uint64) error {
	if s.TurnID != "" {
		return errors.New("event: fold: branch while a turn runs")
	}
	if parent >= seq {
		return errors.New("event: fold: branch parent must precede the branch")
	}
	if parent == 0 {
		markBranch(s, seq, parent)
		return nil
	}
	for _, completedSeq := range s.CompletedTurns {
		if completedSeq == parent {
			markBranch(s, seq, parent)
			return nil
		}
	}
	return fmt.Errorf("event: fold: unknown branch parent seq %d", parent)
}

func markBranch(s *State, seq, parent uint64) {
	marks := make([]modelMark, 0, len(s.modelMarks)+2)
	inserted := parent == 0
	for _, mark := range s.modelMarks {
		if !inserted && mark.seq >= parent {
			if mark.seq > parent {
				marks = append(marks, modelMark{seq: parent})
			}
			inserted = true
		}
		marks = append(marks, mark)
	}
	if !inserted {
		marks = append(marks, modelMark{seq: parent})
	}
	marks = append(marks, modelMark{seq: seq, branch: true, parent: parent})
	s.modelMarks = marks
	s.Model = resolveModel(s.SessionModel, marks)
	markOverrideBranch(s, seq, parent)
}

func resolveModel(created string, marks []modelMark) string {
	positions := make(map[uint64]int, len(marks))
	for i, mark := range marks {
		positions[mark.seq] = i
	}
	cursor := len(marks) - 1
	for cursor >= 0 {
		mark := marks[cursor]
		if mark.branch {
			if mark.parent == 0 {
				break
			}
			next, ok := positions[mark.parent]
			if !ok || next >= cursor {
				break
			}
			cursor = next
			continue
		}
		if mark.model != "" {
			return mark.model
		}
		cursor--
	}
	return created
}

func foldScriptEvent(s *State, e Event) error {
	switch value := e.(type) {
	case ScriptStarted:
		return foldScriptStarted(s, value)
	case ScriptEffect:
		return foldScriptEffect(s, value)
	case ScriptCompleted:
		return foldScriptCompleted(s, value)
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func foldScriptStarted(s *State, e ScriptStarted) error {
	if s.TurnID == "" {
		return errors.New("event: fold: script outside a turn")
	}
	if _, exists := s.Scripts[e.RunID]; exists {
		return fmt.Errorf("event: fold: duplicate script %s", e.RunID)
	}
	if s.Scripts == nil {
		s.Scripts = make(map[string]ScriptState)
	}
	s.Scripts[e.RunID] = ScriptState{}
	return nil
}

func foldScriptEffect(s *State, e ScriptEffect) error {
	run, exists := s.Scripts[e.RunID]
	if !exists {
		return fmt.Errorf("event: fold: unexpected script effect %s/%d", e.RunID, e.N)
	}
	if seen, dup := run.Seen[e.N]; dup {
		if seen.Op != e.Op || seen.ArgsSHA != e.ArgsSHA {
			return fmt.Errorf("event: fold: script effect %s/%d mismatch", e.RunID, e.N)
		}
		return fmt.Errorf("event: fold: duplicate script effect %s/%d", e.RunID, e.N)
	}
	if run.Seen == nil {
		run.Seen = make(map[uint64]scriptEffectSeen)
	}
	run.Seen[e.N] = scriptEffectSeen{Op: e.Op, ArgsSHA: e.ArgsSHA}
	run.NextEffect = max(run.NextEffect, e.N+1)
	s.Scripts[e.RunID] = run
	return nil
}

func foldScriptCompleted(s *State, e ScriptCompleted) error {
	if _, exists := s.Scripts[e.RunID]; !exists {
		return fmt.Errorf("event: fold: script.completed without script.started: %s", e.RunID)
	}
	delete(s.Scripts, e.RunID)
	return nil
}

func foldInvocationEvent(s *State, seq uint64, e Event) error {
	switch value := e.(type) {
	case HashlineInvocationStarted:
		return foldInvocationStarted(s, seq, value)
	case HashlineInvocationSettled:
		return foldInvocationSettled(s, seq, value)
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func foldInvocationStarted(s *State, seq uint64, e HashlineInvocationStarted) error {
	if err := requireTurn(s, e.TurnID); err != nil {
		return err
	}
	call, running := s.InFlight[e.CallID]
	if !running {
		return fmt.Errorf("event: fold: hashline.invocation_started for a call that is not in flight: %s", e.CallID)
	}
	if call.Invocation != "" {
		return fmt.Errorf("event: fold: call %s already has invocation %s", e.CallID, call.Invocation)
	}
	if _, exists := s.Invocations[e.Identity]; exists {
		return fmt.Errorf("event: fold: duplicate hashline.invocation_started %s", e.Identity)
	}
	if s.Invocations == nil {
		s.Invocations = make(map[string]InvocationState)
	}
	call.Invocation = e.Identity
	s.InFlight[e.CallID] = call
	s.Invocations[e.Identity] = InvocationState{CallID: e.CallID, TurnID: e.TurnID, Fingerprint: e.Fingerprint, StartedSeq: seq}
	return nil
}

func foldInvocationSettled(s *State, seq uint64, e HashlineInvocationSettled) error {
	invocation, exists := s.Invocations[e.Identity]
	if !exists {
		return fmt.Errorf("event: fold: hashline.invocation_settled without hashline.invocation_started: %s", e.Identity)
	}
	if invocation.Settled() {
		return fmt.Errorf("event: fold: duplicate hashline.invocation_settled %s", e.Identity)
	}
	if err := requireTurn(s, invocation.TurnID); err != nil {
		return err
	}
	if call, running := s.InFlight[invocation.CallID]; !running || call.Invocation != e.Identity {
		return fmt.Errorf("event: fold: hashline.invocation_settled after tool.completed: %s", invocation.CallID)
	}
	invocation.SettledSeq = seq
	s.Invocations[e.Identity] = invocation
	return nil
}

func NoteKey(note AdvisorNote) string {
	return note.Advisor + "\x00" + strconv.FormatUint(note.ReviewSeq, 10) + "\x00" + note.Note
}

func foldMetadata(s *State, seq uint64, e Event) error {
	switch value := e.(type) {
	case ThreadNamed:
		s.Name = value.Name
		return nil
	case ThreadArchived:
		s.Archived = value.Archived
		return nil
	case SandboxChosen:
		s.SandboxChoice = value
		return nil
	case SandboxRootGranted:
		if !slices.Contains(s.SandboxRoots, value.Root) {
			s.SandboxRoots = append(s.SandboxRoots, value.Root)
		}
		return nil
	default:
		return foldAdvisorNote(s, seq, e)
	}
}

func foldAdvisorNote(s *State, seq uint64, e Event) error {
	note, ok := e.(AdvisorNote)
	if !ok {
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
	key := NoteKey(note)
	if _, exists := s.Notes[key]; exists {
		return fmt.Errorf("event: fold: duplicate advisor note from %s for review %d", note.Advisor, note.ReviewSeq)
	}
	if s.Notes == nil {
		s.Notes = make(map[string]uint64)
	}
	s.Notes[key] = seq
	return nil
}

func decodeTodoItems(raw jsontext.Value) ([]TodoItem, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return nil, fmt.Errorf("event: fold: todo arguments: %w", err)
	}
	var items []TodoItem
	r := objectReader{fields: fields}
	r.array("items", func(raw jsontext.Value) error {
		item, err := decodeTodoItem(raw)
		items = append(items, item)
		return err
	})
	if r.err != nil {
		return nil, fmt.Errorf("event: fold: todo arguments: %w", r.err)
	}
	return items, nil
}

func decodeTodoItem(raw jsontext.Value) (TodoItem, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return TodoItem{}, err
	}
	r := objectReader{fields: fields}
	item := TodoItem{Text: r.str("text"), Status: r.str("status")}
	if r.err != nil {
		return TodoItem{}, r.err
	}
	if item.Text == "" {
		return TodoItem{}, errors.New("todo text must not be empty")
	}
	if err := oneOf("todo status", item.Status, "pending", "in_progress", "done"); err != nil {
		return TodoItem{}, err
	}
	return item, nil
}

func decodeSnapshots(meta jsontext.Value) ([]Snapshot, error) {
	trimmed := bytes.TrimSpace(meta)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, nil
	}
	fields, err := decodeObject(trimmed)
	if err != nil {
		return nil, fmt.Errorf("event: fold: snapshot metadata: %w", err)
	}
	snapshots, err := snapshotMetadata(fields)
	if err != nil {
		return nil, fmt.Errorf("event: fold: snapshot metadata: %w", err)
	}
	return snapshots, nil
}

func recordSnapshots(s *State, snapshots []Snapshot) {
	if len(snapshots) > 0 && s.Snapshots == nil {
		s.Snapshots = make(map[string]Snapshot)
	}
	for _, snapshot := range snapshots {
		s.Snapshots[snapshot.Ref] = snapshot
	}
}

func snapshotMetadata(fields map[string]jsontext.Value) ([]Snapshot, error) {
	if hasSnapshotFields(fields) {
		snapshot, err := decodeSnapshot(fields)
		return []Snapshot{snapshot}, err
	}
	raw, exists := fields["captures"]
	if !exists {
		return nil, nil
	}
	var snapshots []Snapshot
	err := decodeArray(raw, func(raw jsontext.Value) error {
		fields, err := decodeObject(raw)
		if err != nil {
			return err
		}
		if !hasSnapshotFields(fields) {
			return nil
		}
		snapshot, err := decodeSnapshot(fields)
		snapshots = append(snapshots, snapshot)
		return err
	})
	return snapshots, err
}

func hasSnapshotFields(fields map[string]jsontext.Value) bool {
	_, ref := fields["ref"]
	_, path := fields["path"]
	_, blob := fields["blob"]
	return ref && path && blob
}

func decodeSnapshot(fields map[string]jsontext.Value) (Snapshot, error) {
	r := objectReader{fields: fields}
	var shown []LineRange
	r.array("shown", func(raw jsontext.Value) error {
		lineRange, err := decodeLineRange(raw)
		shown = append(shown, lineRange)
		return err
	})
	snapshot := Snapshot{
		Ref: r.str("ref"), Path: r.str("path"), Blob: r.str("blob"), Shown: shown,
		Revision: r.uint64("revision"), Epoch: r.uint64("epoch"),
	}
	if r.err != nil {
		return Snapshot{}, r.err
	}
	if snapshot.Ref == "" || snapshot.Path == "" {
		return Snapshot{}, errors.New("snapshot ref and path must not be empty")
	}
	if err := validSHA("snapshot blob", snapshot.Blob); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func decodeLineRange(raw jsontext.Value) (LineRange, error) {
	var values []int
	err := decodeArray(raw, func(raw jsontext.Value) error {
		value, err := decodeInt(raw)
		values = append(values, value)
		return err
	})
	if err != nil {
		return LineRange{}, err
	}
	if len(values) != 2 || values[0] < 1 || values[1] < values[0] {
		return LineRange{}, errors.New("shown range must contain an ascending positive line pair")
	}
	return LineRange{Start: values[0], End: values[1]}, nil
}
