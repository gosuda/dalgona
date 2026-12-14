package event

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"
)

const (
	TypeGuardAction     = "guard.action"
	TypeThreadPresetSet = "thread.preset_set"
	TypeThreadRoleSet   = "thread.role_set"
)

const (
	GuardActionLoopWrapup     = "loop_wrapup"
	GuardActionStreamRecovery = "stream_recovery"
)

type GuardAction struct {
	TurnID string
	Kind   string
	Rule   string
	Reason string
}

func (GuardAction) Type() string { return TypeGuardAction }

func (e GuardAction) Validate() error {
	if err := required(map[string]string{"turn_id": e.TurnID}); err != nil {
		return err
	}
	if err := oneOf("kind", e.Kind, GuardActionLoopWrapup, GuardActionStreamRecovery); err != nil {
		return err
	}
	if len(e.Rule) > MaxOperationBytes || !utf8.ValidString(e.Rule) {
		return fmt.Errorf("rule must be valid UTF-8 of at most %d bytes", MaxOperationBytes)
	}
	if len(e.Reason) > MaxInlineBytes || !utf8.ValidString(e.Reason) {
		return errors.New("reason must be valid UTF-8 of at most 64 KiB")
	}
	return nil
}

type ThreadPresetSet struct {
	Preset    string
	Reset     bool
	Operation string
}

func (ThreadPresetSet) Type() string { return TypeThreadPresetSet }

func (e ThreadPresetSet) Validate() error {
	if e.Reset && e.Preset != "" {
		return errors.New("thread.preset_set reset must leave preset empty")
	}
	if !e.Reset && e.Preset == "" {
		return errors.New("preset must not be empty")
	}
	if len(e.Preset) > MaxThreadNameBytes || !utf8.ValidString(e.Preset) {
		return errors.New("preset must be valid UTF-8 of at most 1 KiB")
	}
	return validateOperation(e.Operation)
}

type ThreadRoleSet struct {
	Role      string
	Model     string
	Effort    string
	Reset     bool
	Operation string
}

func (ThreadRoleSet) Type() string { return TypeThreadRoleSet }

func (e ThreadRoleSet) Validate() error {
	if err := oneOf("role", e.Role, "default", "slow", "smol", "advisor"); err != nil {
		return err
	}
	if err := e.validatePayload(); err != nil {
		return err
	}
	return validateOperation(e.Operation)
}

func (e ThreadRoleSet) validatePayload() error {
	if e.Reset {
		if e.Model != "" || e.Effort != "" {
			return errors.New("thread.role_set reset must leave model and effort empty")
		}
		return nil
	}
	if e.Model == "" && e.Effort == "" {
		return errors.New("thread.role_set needs model or effort when reset is false")
	}
	if len(e.Model) > MaxThreadNameBytes || !utf8.ValidString(e.Model) {
		return errors.New("model must be valid UTF-8 of at most 1 KiB")
	}
	if e.Effort != "" {
		return oneOf("effort", e.Effort, "auto", "low", "medium", "high", "xhigh", "max")
	}
	return nil
}

type ThreadRoleOverride struct {
	Model  string
	Effort string
}

type ThreadOverrides struct {
	Preset string
	Roles  map[string]ThreadRoleOverride
}

type overrideMark struct {
	seq       uint64
	branch    bool
	parent    uint64
	presetSet *ThreadPresetSet
	roleSet   *ThreadRoleSet
}

func ResolveThreadOverrides(records []Seqd) ThreadOverrides {
	var out ThreadOverrides
	for _, item := range ActivePath(records) {
		switch value := item.Event.(type) {
		case ThreadPresetSet:
			applyPresetOverride(&out, value)
		case ThreadRoleSet:
			out.ApplyRole(value)
		}
	}
	return out
}

func applyPresetOverride(out *ThreadOverrides, value ThreadPresetSet) {
	if value.Reset {
		out.Preset = ""
		return
	}
	out.Preset = value.Preset
}

func (out *ThreadOverrides) ApplyRole(value ThreadRoleSet) {
	if value.Reset {
		delete(out.Roles, value.Role)
		if len(out.Roles) == 0 {
			out.Roles = nil
		}
		return
	}
	if out.Roles == nil {
		out.Roles = make(map[string]ThreadRoleOverride)
	}
	prior := out.Roles[value.Role]
	out.Roles[value.Role] = ThreadRoleOverride{Model: cmp.Or(value.Model, prior.Model), Effort: cmp.Or(value.Effort, prior.Effort)}
}

func guardPresetMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case GuardAction:
		fields := []member{
			field("turn_id", stringValue(value.TurnID)),
			field("kind", stringValue(value.Kind)),
		}
		fields = optionalString(fields, "rule", value.Rule)
		return optionalString(fields, "reason", value.Reason), nil
	case ThreadPresetSet:
		fields := []member{
			field("preset", stringValue(value.Preset)),
			field("reset", boolValue(value.Reset)),
		}
		return optionalString(fields, "operation_id", value.Operation), nil
	case ThreadRoleSet:
		fields := []member{
			field("role", stringValue(value.Role)),
			field("reset", boolValue(value.Reset)),
		}
		fields = optionalString(fields, "model", value.Model)
		fields = optionalString(fields, "effort", value.Effort)
		return optionalString(fields, "operation_id", value.Operation), nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func decodeGuardPresetEvent(kind string, r *objectReader) (Event, error) {
	switch kind {
	case TypeGuardAction:
		return GuardAction{
			TurnID: r.str("turn_id"), Kind: r.str("kind"), Rule: r.str("rule"), Reason: r.str("reason"),
		}, nil
	case TypeThreadPresetSet:
		return ThreadPresetSet{
			Preset: r.str("preset"), Reset: r.boolean("reset"), Operation: r.str("operation_id"),
		}, nil
	case TypeThreadRoleSet:
		return ThreadRoleSet{
			Role: r.str("role"), Model: r.str("model"), Effort: r.str("effort"),
			Reset: r.boolean("reset"), Operation: r.str("operation_id"),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported guard or preset event %q", kind)
	}
}

func foldGuardPresetEvent(s *State, seq uint64, e Event) error {
	switch value := e.(type) {
	case GuardAction:
		return requireTurn(s, value.TurnID)
	case ThreadPresetSet:
		copy := value
		s.overrideMarks = append(s.overrideMarks, overrideMark{seq: seq, presetSet: &copy})
		out := ThreadOverrides{Preset: s.ThreadPreset, Roles: s.ThreadRoles}
		applyPresetOverride(&out, value)
		s.ThreadPreset = out.Preset
		return nil
	case ThreadRoleSet:
		copy := value
		s.overrideMarks = append(s.overrideMarks, overrideMark{seq: seq, roleSet: &copy})
		out := ThreadOverrides{Preset: s.ThreadPreset, Roles: s.ThreadRoles}
		out.ApplyRole(value)
		s.ThreadRoles = out.Roles
		return nil
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func markOverrideBranch(s *State, seq, parent uint64) {
	if len(s.overrideMarks) == 0 {
		return
	}
	marks := make([]overrideMark, 0, len(s.overrideMarks)+2)
	inserted := parent == 0
	for _, mark := range s.overrideMarks {
		if !inserted && mark.seq >= parent {
			if mark.seq > parent {
				marks = append(marks, overrideMark{seq: parent})
			}
			inserted = true
		}
		marks = append(marks, mark)
	}
	if !inserted {
		marks = append(marks, overrideMark{seq: parent})
	}
	marks = append(marks, overrideMark{seq: seq, branch: true, parent: parent})
	s.overrideMarks = marks
	s.ThreadPreset, s.ThreadRoles = resolveOverrideMarks(marks)
}

func resolveOverrideMarks(marks []overrideMark) (string, map[string]ThreadRoleOverride) {
	positions := make(map[uint64]int, len(marks))
	for i, mark := range marks {
		positions[mark.seq] = i
	}
	included := make([]bool, len(marks))
	for cursor := len(marks) - 1; cursor >= 0; {
		mark := marks[cursor]
		if !mark.branch {
			included[cursor] = true
			cursor--
			continue
		}
		next, ok := branchTarget(positions, mark.parent, cursor)
		if !ok {
			break
		}
		cursor = next
	}
	var out ThreadOverrides
	for i, mark := range marks {
		if included[i] {
			applyOverrideMark(&out, mark)
		}
	}
	return out.Preset, out.Roles
}

func branchTarget(positions map[uint64]int, parent uint64, cursor int) (int, bool) {
	if parent == 0 {
		return 0, false
	}
	next, ok := positions[parent]
	if !ok || next >= cursor {
		return 0, false
	}
	return next, true
}

func applyOverrideMark(out *ThreadOverrides, mark overrideMark) {
	if mark.presetSet != nil {
		applyPresetOverride(out, *mark.presetSet)
	}
	if mark.roleSet != nil {
		out.ApplyRole(*mark.roleSet)
	}
}

func cloneOverrideMarks(marks []overrideMark) []overrideMark {
	return slices.Clone(marks)
}
