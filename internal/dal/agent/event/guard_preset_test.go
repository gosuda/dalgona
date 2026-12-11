package event_test

import (
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestGuardActionCodecAndValidation(t *testing.T) {
	t.Parallel()
	valid := []event.GuardAction{
		{TurnID: "turn-1", Kind: event.GuardActionLoopWrapup, Rule: "cycle", Reason: "period-2 loop"},
		{TurnID: "turn-2", Kind: event.GuardActionStreamRecovery, Rule: "control-token-leak", Reason: "leaked end token"},
		{TurnID: "turn-3", Kind: event.GuardActionLoopWrapup},
	}
	for i, item := range valid {
		assertRoundTrip(t, i, item)
	}
	invalid := []event.GuardAction{
		{Kind: event.GuardActionLoopWrapup},
		{TurnID: "t1", Kind: "other"},
		{TurnID: "t1", Kind: event.GuardActionLoopWrapup, Rule: strings.Repeat("r", event.MaxOperationBytes+1)},
		{TurnID: "t1", Kind: event.GuardActionStreamRecovery, Reason: strings.Repeat("x", event.MaxInlineBytes+1)},
	}
	for i, item := range invalid {
		if err := item.Validate(); err == nil {
			t.Errorf("case %d (%+v): expected validation error", i, item)
		}
	}
}

func TestGuardActionRequiresOpenTurnAndPreservesHumanState(t *testing.T) {
	t.Parallel()
	var s event.State
	if err := s.Apply(1, event.SessionCreated{
		ID: "s1", Cwd: "/work", Model: "openai/gpt-test", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := event.Fold(s, 2, event.GuardAction{TurnID: "t1", Kind: event.GuardActionLoopWrapup}); err == nil {
		t.Fatal("guard.action folded outside an open turn")
	}
	if err := s.Apply(2, event.TurnStarted{TurnID: "t1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(3, event.GuardAction{TurnID: "t1", Kind: event.GuardActionStreamRecovery, Rule: "control-token-leak"}); err != nil {
		t.Fatalf("guard.action fold failed: %v", err)
	}
	if s.Preview != "" || s.Model != "openai/gpt-test" || s.Status != event.StatusTurnRunning {
		t.Fatalf("guard.action mutated human state: preview=%q model=%q status=%q", s.Preview, s.Model, s.Status)
	}
	if len(s.CompletedTurns) != 0 {
		t.Fatalf("guard.action created rewind anchor: %+v", s.CompletedTurns)
	}
}

func TestThreadPresetAndRoleValidation(t *testing.T) {
	t.Parallel()
	valid := []event.Event{
		event.ThreadPresetSet{Preset: "Focus", Operation: "op-1"},
		event.ThreadPresetSet{Reset: true, Operation: "op-2"},
		event.ThreadRoleSet{Role: "default", Model: "openai/gpt-6.1-sol", Effort: "high", Operation: "op-3"},
		event.ThreadRoleSet{Role: "slow", Model: "anthropic/claude-fable-5-1"},
		event.ThreadRoleSet{Role: "smol", Effort: "low"},
		event.ThreadRoleSet{Role: "advisor", Reset: true},
	}
	for i, item := range valid {
		assertRoundTrip(t, i, item)
	}
	invalid := []event.Event{
		event.ThreadPresetSet{},
		event.ThreadPresetSet{Preset: "Focus", Reset: true},
		event.ThreadRoleSet{Role: "unknown", Model: "openai/gpt-6.1-sol"},
		event.ThreadRoleSet{Role: "advisor"},
		event.ThreadRoleSet{Role: "advisor", Model: "openai/gpt-6.1-sol", Reset: true},
		event.ThreadRoleSet{Role: "advisor", Effort: "low", Reset: true},
		event.ThreadRoleSet{Role: "advisor", Model: "openai/gpt-6.1-sol", Effort: "bogus"},
	}
	for i, item := range invalid {
		if err := item.Validate(); err == nil {
			t.Errorf("invalid case %d (%+v): expected validation error", i, item)
		}
	}
}

func TestThreadPresetAndRoleBranchSafeFoldingAndReset(t *testing.T) {
	t.Parallel()
	records := []event.Seqd{
		{Seq: 1, Event: event.SessionCreated{
			ID: "s1", Cwd: "/work", Model: "openai/gpt-test", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
		}},
		{Seq: 2, Event: event.ThreadPresetSet{Preset: "Focus"}},
		{Seq: 3, Event: event.ThreadRoleSet{Role: "advisor", Model: "anthropic/claude-fable-5-1", Effort: "high"}},
		{Seq: 4, Event: event.TurnStarted{TurnID: "t1"}},
		{Seq: 5, Event: event.TurnCompleted{TurnID: "t1", Status: "completed"}},
		{Seq: 6, Event: event.ThreadPresetSet{Preset: "Speed"}},
		{Seq: 7, Event: event.ThreadRoleSet{Role: "smol", Model: "openai/gpt-6-luna"}},
		{Seq: 8, Event: event.ThreadRoleSet{Role: "advisor", Reset: true}},
		{Seq: 9, Event: event.TurnStarted{TurnID: "t2"}},
		{Seq: 10, Event: event.TurnCompleted{TurnID: "t2", Status: "completed"}},
		{Seq: 11, Event: event.Branch{ParentSeq: 5}},
	}
	state := foldSeqdRecords(t, records)
	want := event.ThreadOverrides{
		Preset: "Focus",
		Roles:  map[string]event.ThreadRoleOverride{"advisor": {Model: "anthropic/claude-fable-5-1", Effort: "high"}},
	}
	assertOverridesMatch(t, state, records, want)

	records = append(records,
		event.Seqd{Seq: 12, Event: event.ThreadPresetSet{Reset: true}},
		event.Seqd{Seq: 13, Event: event.ThreadRoleSet{Role: "advisor", Reset: true}},
	)
	state = foldSeqdRecords(t, records)
	assertOverridesMatch(t, state, records, event.ThreadOverrides{})

	records = append(records, event.Seqd{Seq: 14, Event: event.Branch{ParentSeq: 10}})
	state = foldSeqdRecords(t, records)
	wantBranch2 := event.ThreadOverrides{
		Preset: "Speed",
		Roles:  map[string]event.ThreadRoleOverride{"smol": {Model: "openai/gpt-6-luna"}},
	}
	assertOverridesMatch(t, state, records, wantBranch2)

	records = append(records, event.Seqd{Seq: 15, Event: event.Branch{ParentSeq: 0}})
	state = foldSeqdRecords(t, records)
	assertOverridesMatch(t, state, records, event.ThreadOverrides{})
}

func TestThreadOverrideStateMatchesActivePathRandomBranches(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(20261211, 42))
	roles := []string{"default", "slow", "smol", "advisor"}
	presets := []string{"Focus", "Speed", "Balanced"}
	for iter := range 100 {
		records, state := buildRandomOverrideHistory(t, rng, roles, presets)
		want := event.ResolveThreadOverrides(records)
		if state.ThreadPreset != want.Preset || !reflect.DeepEqual(state.ThreadRoles, want.Roles) {
			t.Fatalf("iter %d state=(%q, %#v) != ActivePath=(%q, %#v)",
				iter, state.ThreadPreset, state.ThreadRoles, want.Preset, want.Roles)
		}
	}
}

func buildRandomOverrideHistory(t *testing.T, rng *rand.Rand, roles, presets []string) ([]event.Seqd, event.State) {
	t.Helper()
	h := &randomOverrideHistory{t: t, rng: rng, roles: roles, presets: presets}
	h.add(event.SessionCreated{
		ID: "s-rand", Cwd: "/work", Model: "openai/gpt-test", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	})
	for range 30 {
		h.step()
	}
	return h.records, h.state
}

type randomOverrideHistory struct {
	t         *testing.T
	rng       *rand.Rand
	roles     []string
	presets   []string
	state     event.State
	records   []event.Seqd
	completed []uint64
	seq       uint64
	turns     int
}

func (h *randomOverrideHistory) add(ev event.Event) {
	h.seq++
	if err := h.state.Apply(h.seq, ev); err != nil {
		h.t.Fatalf("apply seq %d (%T): %v", h.seq, ev, err)
	}
	h.records = append(h.records, event.Seqd{Seq: h.seq, Event: ev})
}

func (h *randomOverrideHistory) step() {
	switch h.rng.IntN(5) {
	case 0:
		h.add(event.ThreadPresetSet{Preset: h.presets[h.rng.IntN(len(h.presets))]})
	case 1:
		h.add(event.ThreadPresetSet{Reset: true})
	case 2:
		h.addRoleStep()
	case 3:
		h.addTurnStep()
	case 4:
		h.addBranchStep()
	}
}

func (h *randomOverrideHistory) addRoleStep() {
	role := h.roles[h.rng.IntN(len(h.roles))]
	if h.rng.IntN(3) == 0 {
		h.add(event.ThreadRoleSet{Role: role, Reset: true})
		return
	}
	h.add(event.ThreadRoleSet{Role: role, Model: "openai/m-" + role, Effort: pick(h.rng, "", "low", "high")})
}

func (h *randomOverrideHistory) addTurnStep() {
	h.turns++
	id := "t-" + strconv.Itoa(h.turns)
	h.add(event.TurnStarted{TurnID: id})
	h.add(event.TurnCompleted{TurnID: id, Status: "completed"})
	h.completed = append(h.completed, h.seq)
}

func (h *randomOverrideHistory) addBranchStep() {
	parent := uint64(0)
	if len(h.completed) > 0 && h.rng.IntN(4) > 0 {
		parent = h.completed[h.rng.IntN(len(h.completed))]
	}
	h.add(event.Branch{ParentSeq: parent})
}

func foldSeqdRecords(t *testing.T, records []event.Seqd) event.State {
	t.Helper()
	var state event.State
	for _, rec := range records {
		if err := state.Apply(rec.Seq, rec.Event); err != nil {
			t.Fatalf("apply seq %d (%T): %v", rec.Seq, rec.Event, err)
		}
	}
	return state
}

func assertOverridesMatch(t *testing.T, state event.State, records []event.Seqd, want event.ThreadOverrides) {
	t.Helper()
	got := event.ResolveThreadOverrides(records)
	if got.Preset != want.Preset || !reflect.DeepEqual(got.Roles, want.Roles) {
		t.Fatalf("ResolveThreadOverrides = %#v, want %#v", got, want)
	}
	if state.ThreadPreset != want.Preset || !reflect.DeepEqual(state.ThreadRoles, want.Roles) {
		t.Fatalf("State overrides = (%q, %#v), want (%q, %#v)", state.ThreadPreset, state.ThreadRoles, want.Preset, want.Roles)
	}
}
