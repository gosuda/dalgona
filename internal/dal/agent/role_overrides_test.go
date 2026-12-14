package agent

import (
	"context"
	"encoding/json/jsontext"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	model "github.com/gosuda/dalgona/llm"
)

func testPresetConfig(h *harness) {
	h.cfg.Config.Model = "openai/gpt-test"
	h.cfg.Config.Presets = map[string]config.PresetSpec{
		"Focus": {
			Name:    "Focus",
			Default: "openai/gpt-6-astra",
			Slow:    "openai/gpt-focus-slow",
			Smol:    "openai/gpt-focus-smol",
			Advisor: "openai/gpt-focus-advisor",
			Effort:  "high",
		},
		"Speed": {
			Name:    "Speed",
			Default: "openai/gpt-6-luna",
			Slow:    "openai/gpt-speed-slow",
			Smol:    "openai/gpt-speed-smol",
			Advisor: "openai/gpt-speed-advisor",
			Effort:  "low",
		},
		"Calm": {
			Name:    "Calm",
			Default: "openai/gpt-6.1-sol",
			Slow:    "openai/gpt-calm-slow",
			Smol:    "openai/gpt-calm-smol",
			Advisor: "openai/gpt-calm-advisor",
			Effort:  "low",
		},
	}
}

func assertResolvedRoles(t *testing.T, host *Host, threadID, fallback string, want map[string]string) {
	t.Helper()
	for _, role := range []string{"default", "slow", "smol", "advisor"} {
		got, err := host.ResolveRoleForThread(t.Context(), threadID, role, fallback)
		if err != nil {
			t.Fatalf("ResolveRoleForThread(%q, %q): %v", threadID, role, err)
		}
		if got != want[role] {
			t.Fatalf("ResolveRoleForThread(%q, %q) = %q, want %q", threadID, role, got, want[role])
		}
	}
}

func TestThreadPresetAndRoleBranchIsolationAcrossForkRevertAndResume(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testPresetConfig)
	h.model.models = []string{"gpt-test", "gpt-6.1-sol", "gpt-6-astra", "gpt-6.3-astra", "gpt-6-luna"}
	thread := h.start()
	h.submit(thread, "turn one")
	h.waitIdle(thread)

	if err := thread.SetPreset(t.Context(), "Focus", false, "op-focus"); err != nil {
		t.Fatalf("SetPreset(Focus): %v", err)
	}
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "advisor", Model: "openai/adv-branch-a", Effort: "high", Operation: "op-adv-a"}); err != nil {
		t.Fatalf("SetRole(advisor): %v", err)
	}
	h.submit(thread, "turn two on branch A")
	h.waitIdle(thread)

	branchATurn := turnIDs(h.events(thread.ID()))[1]
	if got := h.model.request(1)["model"]; got != "gpt-6-astra" {
		t.Fatalf("branch A request model = %v, want gpt-6-astra", got)
	}
	wantA := map[string]string{
		"default": "openai/gpt-6-astra",
		"slow":    "openai/gpt-focus-slow",
		"smol":    "openai/gpt-focus-smol",
		"advisor": "openai/adv-branch-a",
	}
	assertResolvedRoles(t, h.host, thread.ID(), "openai/gpt-test", wantA)

	assertBranchBRevertAndSwitch(t, h, thread, branchATurn)
	assertBranchForkAndResume(t, h, thread, branchATurn, wantA)
}

func assertBranchBRevertAndSwitch(t *testing.T, h *harness, thread *Thread, branchATurn string) {
	t.Helper()
	if err := thread.Revert(t.Context(), branchATurn); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertResolvedRoles(t, h.host, thread.ID(), "openai/gpt-test", map[string]string{
		"default": "openai/gpt-test",
		"slow":    "openai/gpt-6.3-astra",
		"smol":    "openai/gpt-6-luna",
		"advisor": "openai/gpt-6.3-astra",
	})
	if err := thread.SetPreset(t.Context(), "Speed", false, "op-speed"); err != nil {
		t.Fatalf("SetPreset(Speed): %v", err)
	}
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "smol", Model: "openai/smol-branch-b", Effort: "low", Operation: "op-smol-b"}); err != nil {
		t.Fatalf("SetRole(smol): %v", err)
	}
	h.submit(thread, "turn three on branch B")
	h.waitIdle(thread)
	assertResolvedRoles(t, h.host, thread.ID(), "openai/gpt-test", map[string]string{
		"default": "openai/gpt-6-luna",
		"slow":    "openai/gpt-speed-slow",
		"smol":    "openai/smol-branch-b",
		"advisor": "openai/gpt-speed-advisor",
	})
	if err := thread.SetLeaf(t.Context(), branchATurn); err != nil {
		t.Fatalf("SetLeaf(branch A): %v", err)
	}
}

func assertBranchForkAndResume(t *testing.T, h *harness, thread *Thread, branchATurn string, wantA map[string]string) {
	t.Helper()
	assertResolvedRoles(t, h.host, thread.ID(), "openai/gpt-test", wantA)
	forked, err := thread.Fork(t.Context(), branchATurn)
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer closeThread(t, forked)
	assertResolvedRoles(t, h.host, forked.ID(), "openai/gpt-test", wantA)
	if err = forked.SetRole(t.Context(), RoleOverride{Role: "advisor", Model: "openai/adv-fork", Effort: "medium", Operation: "op-adv-fork"}); err != nil {
		t.Fatalf("fork SetRole: %v", err)
	}
	if got, rerr := h.host.ResolveRoleForThread(t.Context(), thread.ID(), "advisor", "openai/gpt-test"); rerr != nil || got != "openai/adv-branch-a" {
		t.Fatalf("parent advisor after fork edit = %q, %v", got, rerr)
	}
	if got, rerr := h.host.ResolveRoleForThread(t.Context(), forked.ID(), "advisor", "openai/gpt-test"); rerr != nil || got != "openai/adv-fork" {
		t.Fatalf("fork advisor = %q, %v", got, rerr)
	}
	id := thread.ID()
	closeThread(t, thread)
	assertResolvedRoles(t, h.host, id, "openai/gpt-test", wantA)
	resumed := resumeOrFail(t, h.host, id)
	defer closeThread(t, resumed)
	assertResolvedRoles(t, h.host, resumed.ID(), "openai/gpt-test", wantA)
}

func TestResetRestoresInheritedWithoutMutatingRunningTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testPresetConfig)
	h.write("a.txt", "hello\n")
	gate := make(chan struct{})
	h.model.push(
		response{body: sseCalls(call{id: "r1", name: "read", args: `{"path":"a.txt"}`}), gate: gate},
		text("turn one complete"),
		text("turn two complete"),
	)
	thread := h.start()
	if err := thread.SetPreset(t.Context(), "Focus", false, "op-focus"); err != nil {
		t.Fatalf("SetPreset(Focus): %v", err)
	}
	h.submit(thread, "read a.txt")
	h.waitRequests(1)

	if err := thread.SetPreset(t.Context(), "", true, "op-reset"); err != nil {
		t.Fatalf("SetPreset(reset): %v", err)
	}
	if err := h.host.WriteSettings(
		config.SettingEdit{Key: "model", Value: "openai/gpt-6.1-sol"},
		config.SettingEdit{Key: "reasoning", Value: "low"},
	); err != nil {
		t.Fatalf("WriteSettings: %v", err)
	}
	close(gate)
	h.waitIdle(thread)

	assertRequestModelAndEffort(t, h.model.request(0), "gpt-6-astra", "high")
	assertRequestModelAndEffort(t, h.model.request(1), "gpt-6-astra", "high")

	h.submit(thread, "next turn after reset")
	h.waitIdle(thread)
	assertRequestModelAndEffort(t, h.model.request(2), "gpt-6.1-sol", "low")
}

func assertRequestModelAndEffort(t *testing.T, req map[string]any, wantModel, wantEffort string) {
	t.Helper()
	if req["model"] != wantModel {
		t.Fatalf("request model = %v, want %q", req["model"], wantModel)
	}
	reasoning, _ := req["reasoning"].(map[string]any)
	if reasoning["effort"] != wantEffort {
		t.Fatalf("request effort = %v, want %q", reasoning["effort"], wantEffort)
	}
}

func TestResolveRoleForThreadPrecedenceAndValidation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testPresetConfig, func(h *harness) {
		h.cfg.Config.Preset = "Calm"
		h.cfg.Config.Roles.Slow = "openai/global-slow"
		h.cfg.Config.Roles.Advisor = "openai/global-advisor"
	})
	thread := h.start()

	assertResolvedRoles(t, h.host, thread.ID(), "openai/gpt-test", map[string]string{
		"default": "openai/gpt-6.1-sol",
		"slow":    "openai/global-slow",
		"smol":    "openai/gpt-calm-smol",
		"advisor": "openai/global-advisor",
	})

	if err := thread.SetRole(t.Context(), RoleOverride{Role: "default", Effort: "xhigh", Operation: "op-effort-only"}); err != nil {
		t.Fatalf("effort-only SetRole: %v", err)
	}
	if got, err := h.host.ResolveRoleForThread(t.Context(), thread.ID(), "default", "openai/gpt-test"); err != nil || got != "openai/gpt-6.1-sol" {
		t.Fatalf("default after effort-only override = %q, %v", got, err)
	}
	if got, err := h.host.ResolveRoleForThread(t.Context(), thread.ID(), "anthropic/claude-opus-5-5", "openai/gpt-test"); err != nil || got != "anthropic/claude-opus-5-5" {
		t.Fatalf("explicit model = %q, %v", got, err)
	}

	assertInvalidOverrideRejections(t, h.host, thread)
}

func assertInvalidOverrideRejections(t *testing.T, host *Host, thread *Thread) {
	t.Helper()
	if err := thread.SetPreset(t.Context(), "", false, ""); err == nil {
		t.Fatal("SetPreset empty name succeeded")
	}
	if err := thread.SetPreset(t.Context(), "Focus", true, ""); err == nil {
		t.Fatal("SetPreset reset with name succeeded")
	}
	if err := thread.SetPreset(t.Context(), "NoSuchPreset", false, ""); err == nil {
		t.Fatal("SetPreset unknown preset succeeded")
	}
	invalidRoles := []RoleOverride{
		{Role: "wizard", Model: "openai/gpt-test"},
		{Role: "advisor"},
		{Role: "advisor", Model: "openai/gpt-test", Reset: true},
		{Role: "advisor", Model: "no-slash"},
		{Role: "advisor", Model: "openai/gpt-test", Effort: "bogus"},
	}
	for _, tc := range invalidRoles {
		if err := thread.SetRole(t.Context(), tc); err == nil {
			t.Fatalf("SetRole(%+v) succeeded, want error", tc)
		}
	}
	if _, err := host.ResolveRoleForThread(t.Context(), "missing-thread-id", "advisor", "openai/gpt-test"); err == nil {
		t.Fatal("ResolveRoleForThread on unknown thread succeeded")
	}
}

func TestTaskRequestEditStylePropagationAndNegativeControls(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.route = func([]byte) (response, bool) { return yieldData("done", `"ok"`), true }
	parent := h.start()

	assertInvalidEditStyleRejected(t, h, parent)
	seedSpawnCalls(t, h, parent, "style", 2)

	childID, err := parent.StartChild(t.Context(), "style-0", TaskRequest{
		Prompt:    "use hashline-light",
		EditStyle: "hashline-light",
	})
	if err != nil {
		t.Fatalf("StartChild: %v", err)
	}
	if _, err = parent.ChildText(t.Context(), childID); err != nil {
		t.Fatalf("ChildText: %v", err)
	}
	assertChildEditStyle(t, h.host, childID, "hashline-light")

	res, err := parent.spawnChild(t.Context(), "style-1", TaskRequest{
		Prompt:    "use hashline-enhanced",
		EditStyle: "hashline-enhanced",
	})
	if err != nil || !res.OK {
		t.Fatalf("spawnChild = %+v, %v", res, err)
	}
	spawnedID := spawnedChildByCall(t, h, parent.ID(), "style-1")
	assertChildEditStyle(t, h.host, spawnedID, "hashline-enhanced")

	parsed, err := parseTask(jsontext.Value(`{"prompt":"hi","edit_style":"anchor"}`))
	if err != nil || parsed.EditStyle != "anchor" {
		t.Fatalf("parseTask = %+v, %v", parsed, err)
	}
	if _, err := parseTask(jsontext.Value(`{"prompt":"hi","edit_style":"bogus"}`)); err == nil {
		t.Fatal("parseTask accepted invalid edit_style")
	}
}

func assertInvalidEditStyleRejected(t *testing.T, h *harness, parent *Thread) {
	t.Helper()
	bad := TaskRequest{Prompt: "work", EditStyle: "not-a-style"}
	if _, err := parent.StartChild(t.Context(), "bad-start", bad); err == nil {
		t.Fatal("StartChild accepted invalid EditStyle")
	}
	if _, err := parent.spawnChild(t.Context(), "bad-spawn", bad); err == nil {
		t.Fatal("spawnChild accepted invalid EditStyle")
	}
	if _, err := parent.launchChild(t.Context(), "bad-launch", "unused-id", bad); err == nil {
		t.Fatal("launchChild accepted invalid EditStyle")
	}
	if len(spawnedChildren(h.events(parent.ID()))) != 0 || runningChildren(parent) != 0 {
		t.Fatal("invalid EditStyle consumed a slot or journaled child.spawned")
	}
}

func assertChildEditStyle(t *testing.T, host *Host, childID, wantStyle string) {
	t.Helper()
	child := resumeOrFail(t, host, childID)
	defer closeThread(t, child)
	settings, err := child.Settings()
	if err != nil {
		t.Fatalf("child.Settings: %v", err)
	}
	if settings.EditStyle != wantStyle {
		t.Fatalf("child Settings.EditStyle = %q, want %q", settings.EditStyle, wantStyle)
	}
	if child.created.Profile != wantStyle {
		t.Fatalf("child created.Profile = %q, want %q", child.created.Profile, wantStyle)
	}
	set, err := child.toolsFor(t.Context(), settings.Model)
	if err != nil {
		t.Fatalf("child toolsFor: %v", err)
	}
	item, ok := set.lookup("patch")
	if !ok {
		t.Fatal("child missing patch tool")
	}
	profile, named := profileOf(item)
	if !named || profile.Style != wantStyle {
		t.Fatalf("child patch profile = %+v (named=%v), want %q", profile, named, wantStyle)
	}
}

func spawnedChildByCall(t *testing.T, h *harness, parentID, callID string) string {
	t.Helper()
	for _, child := range spawnedChildren(h.events(parentID)) {
		if child.CallID == callID {
			return child.ChildID
		}
	}
	t.Fatalf("missing child.spawned for call %s", callID)
	return ""
}

type noticeProvider struct {
	mu      sync.Mutex
	notices []string
}

func (p *noticeProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "gpt-test"}}, nil
}

func (p *noticeProvider) Stream(ctx context.Context, _ model.Request) (model.Stream, error) {
	fc := FallbackContextOf(ctx)
	p.mu.Lock()
	notices := append([]string(nil), p.notices...)
	p.mu.Unlock()
	if fc.OnNotice != nil {
		for _, notice := range notices {
			fc.OnNotice(notice)
		}
	}
	stream := model.NewEventStream(ctx, 4)
	stream.Emit(model.TextDelta{Text: "ok"})
	stream.Emit(model.Done{StopReason: "stop"})
	stream.Finish(nil)
	return stream, nil
}

func TestFallbackContextOnNoticeEmitsThreadWarningAndLogs(t *testing.T) {
	t.Parallel()
	const secret = "secret-fb123456"
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`secret-[a-z0-9]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	provider := &noticeProvider{notices: []string{"   ", "fallback to openai/gpt-6-luna (" + secret + ")"}}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Providers = func(RetryFunc) (*model.Registry, error) {
			reg := model.NewRegistry()
			return reg, reg.Register("openai", provider)
		}
	})
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)

	h.submit(thread, "trigger fallback notice")
	h.waitIdle(thread)

	warnings := collectFallbackWarnings(updates)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %q, want exactly 1 warning (blank notice ignored)", warnings)
	}
	if !strings.Contains(warnings[0], "fallback to openai/gpt-6-luna") || strings.Contains(warnings[0], secret) {
		t.Fatalf("warning = %q, want masked fallback notice", warnings[0])
	}
	logged := h.logs.String()
	if !strings.Contains(logged, "agent: model fallback") || !strings.Contains(logged, "fallback to openai/gpt-6-luna") || strings.Contains(logged, secret) {
		t.Fatalf("logs = %s, want masked fallback notice", logged)
	}
}

func collectFallbackWarnings(updates <-chan Update) []string {
	var out []string
	timer := time.NewTimer(50 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case item, ok := <-updates:
			if !ok {
				return out
			}
			if item.Kind == UpdateWarning {
				out = append(out, item.Warning)
			}
		case <-timer.C:
			return out
		}
	}
}

func assertDefaultModelAndSettings(t *testing.T, h *harness, thread *Thread, wantModel string, wantEffort config.Reasoning) {
	t.Helper()
	gotSettings, err := thread.Settings()
	if err != nil {
		t.Fatalf("thread.Settings: %v", err)
	}
	if gotSettings.Model != wantModel || gotSettings.Effort != wantEffort {
		t.Fatalf("thread.Settings() = (%q, %q), want (%q, %q)", gotSettings.Model, gotSettings.Effort, wantModel, wantEffort)
	}
	eff := h.host.effectiveSettings(thread.created, h.events(thread.ID()), h.host.Config())
	if eff.Model != wantModel || eff.Effort != wantEffort {
		t.Fatalf("effectiveSettings = (%q, %q), want (%q, %q)", eff.Model, eff.Effort, wantModel, wantEffort)
	}
	gotDefault, err := h.host.ResolveRoleForThread(t.Context(), thread.ID(), "default", "openai/gpt-test")
	if err != nil || gotDefault != wantModel {
		t.Fatalf("ResolveRoleForThread(default) = (%q, %v), want %q", gotDefault, err, wantModel)
	}
}

func submitWithModel(t *testing.T, h *harness, thread *Thread, text, modelID string) {
	t.Helper()
	if err := thread.Submit(t.Context(), Input{Kind: InputPrompt, Text: text, Model: modelID}); err != nil {
		t.Fatalf("Submit(%q, %q): %v", text, modelID, err)
	}
	h.waitIdle(thread)
}

func TestEffectiveSettingsAndDefaultRoleFollowSequenceOrder(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testPresetConfig)
	h.model.models = []string{"gpt-test", "gpt-5", "gpt-6-astra", "gpt-6-luna"}
	thread := h.start()

	if err := thread.SetPreset(t.Context(), "Focus", false, "op-focus"); err != nil {
		t.Fatalf("SetPreset(Focus): %v", err)
	}
	submitWithModel(t, h, thread, "turn with gpt-5", "openai/gpt-5")
	if got := h.model.request(0)["model"]; got != "gpt-5" {
		t.Fatalf("request 0 model = %v, want gpt-5", got)
	}
	assertDefaultModelAndSettings(t, h, thread, "openai/gpt-5", config.ReasoningHigh)
	assertResolvedRoles(t, h.host, thread.ID(), "openai/gpt-test", map[string]string{
		"default": "openai/gpt-5",
		"slow":    "openai/gpt-focus-slow",
		"smol":    "openai/gpt-focus-smol",
		"advisor": "openai/gpt-focus-advisor",
	})

	if err := thread.SetRole(t.Context(), RoleOverride{Role: "default", Model: "openai/gpt-6-luna", Effort: "low", Operation: "op-role-luna"}); err != nil {
		t.Fatalf("SetRole(default luna): %v", err)
	}
	submitWithModel(t, h, thread, "turn overrides role default", "openai/gpt-5")
	if got := h.model.request(1)["model"]; got != "gpt-5" {
		t.Fatalf("request 1 model = %v, want gpt-5", got)
	}
	assertDefaultModelAndSettings(t, h, thread, "openai/gpt-5", config.ReasoningLow)

	if err := thread.SetRole(t.Context(), RoleOverride{Role: "default", Model: "anthropic/claude-sonnet-4-6", Operation: "op-role-claude"}); err != nil {
		t.Fatalf("SetRole(default claude): %v", err)
	}
	assertDefaultModelAndSettings(t, h, thread, "anthropic/claude-sonnet-4-6", config.ReasoningLow)

	if err := thread.SetRole(t.Context(), RoleOverride{Role: "default", Reset: true, Operation: "op-role-reset"}); err != nil {
		t.Fatalf("SetRole(default reset): %v", err)
	}
	assertDefaultModelAndSettings(t, h, thread, "openai/gpt-6-astra", config.ReasoningHigh)

	if err := thread.SetPreset(t.Context(), "", true, "op-preset-reset"); err != nil {
		t.Fatalf("SetPreset(reset): %v", err)
	}
	assertDefaultModelAndSettings(t, h, thread, "openai/gpt-test", config.ReasoningDefault)
}

func TestInactiveBranchEventsDoNotAffectEffectiveSettingsOrDefaultRole(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testPresetConfig)
	h.model.models = []string{"gpt-test", "gpt-5", "gpt-6-astra", "gpt-6-luna"}
	thread := h.start()

	h.submit(thread, "base turn")
	h.waitIdle(thread)
	if err := thread.SetPreset(t.Context(), "Focus", false, "op-focus"); err != nil {
		t.Fatalf("SetPreset(Focus): %v", err)
	}
	submitWithModel(t, h, thread, "branch A gpt-5", "openai/gpt-5")
	branchATurn := turnIDs(h.events(thread.ID()))[1]
	assertDefaultModelAndSettings(t, h, thread, "openai/gpt-5", config.ReasoningHigh)

	if err := thread.Revert(t.Context(), branchATurn); err != nil {
		t.Fatalf("Revert(branch A): %v", err)
	}
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "default", Model: "anthropic/claude-sonnet-4-6", Operation: "op-branch-b-role"}); err != nil {
		t.Fatalf("SetRole(branch B): %v", err)
	}
	submitWithModel(t, h, thread, "branch B luna", "openai/gpt-6-luna")
	assertDefaultModelAndSettings(t, h, thread, "openai/gpt-6-luna", "")

	if err := thread.SetLeaf(t.Context(), branchATurn); err != nil {
		t.Fatalf("SetLeaf(branch A): %v", err)
	}
	assertDefaultModelAndSettings(t, h, thread, "openai/gpt-5", config.ReasoningHigh)
}

func TestTaskRequestCwdPropagation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.route = func([]byte) (response, bool) { return yieldData("done", `"ok"`), true }
	parent := h.start()
	wtDir := t.TempDir()
	if wtDir == parent.created.Cwd {
		t.Fatalf("worktree dir %q must differ from parent cwd", wtDir)
	}
	seedSpawnCalls(t, h, parent, "cwd", 2)

	childID, err := parent.StartChild(t.Context(), "cwd-0", TaskRequest{
		Prompt: "run in worktree",
		Cwd:    wtDir,
	})
	if err != nil {
		t.Fatalf("StartChild: %v", err)
	}
	if _, err = parent.ChildText(t.Context(), childID); err != nil {
		t.Fatalf("ChildText: %v", err)
	}
	assertChildCwd(t, h.host, childID, wtDir)

	res, err := parent.spawnChild(t.Context(), "cwd-1", TaskRequest{
		Prompt: "inherit parent cwd",
	})
	if err != nil || !res.OK {
		t.Fatalf("spawnChild = %+v, %v", res, err)
	}
	inheritedID := spawnedChildByCall(t, h, parent.ID(), "cwd-1")
	assertChildCwd(t, h.host, inheritedID, parent.created.Cwd)
}

func assertChildCwd(t *testing.T, host *Host, childID, wantCwd string) {
	t.Helper()
	child := resumeOrFail(t, host, childID)
	defer closeThread(t, child)
	if child.created.Cwd != wantCwd {
		t.Fatalf("child created.Cwd = %q, want %q", child.created.Cwd, wantCwd)
	}
}

func TestBuildThreadOverrideStateMatchesPathSettingsOracle(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testPresetConfig)
	h.model.models = []string{"gpt-test", "gpt-5", "gpt-6-astra", "gpt-6-luna"}
	thread := h.start()

	if err := thread.SetPreset(t.Context(), "Focus", false, "op-focus"); err != nil {
		t.Fatalf("SetPreset(Focus): %v", err)
	}
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "advisor", Model: "openai/adv-a", Operation: "op-adv"}); err != nil {
		t.Fatalf("SetRole(advisor): %v", err)
	}
	submitWithModel(t, h, thread, "branch A turn", "openai/gpt-5")
	branchATurn := turnIDs(h.events(thread.ID()))[0]
	assertOverrideStateParity(t, thread.created, h.events(thread.ID()))

	if err := thread.Revert(t.Context(), branchATurn); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	submitWithModel(t, h, thread, "branch B turn", "openai/gpt-6-luna")
	assertOverrideStateParity(t, thread.created, h.events(thread.ID()))
}

func assertOverrideStateParity(t *testing.T, created event.SessionCreated, records []event.Seqd) {
	t.Helper()
	got := buildThreadOverrideState(created, records)
	wantModel := pathSettings(created, records).Model
	if got.baseModel != wantModel {
		t.Fatalf("baseModel = %q, want %q", got.baseModel, wantModel)
	}
	wantOverrides := event.ResolveThreadOverrides(records)
	if got.overrides.Preset != wantOverrides.Preset || !maps.Equal(got.overrides.Roles, wantOverrides.Roles) {
		t.Fatalf("overrides = %+v, want %+v", got.overrides, wantOverrides)
	}
}

func TestNonDefaultRoleEffortPropagatesToChildAndCompaction(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		testPresetConfig(h)
		h.cfg.Config.CompactionKeepTokens = 1
	})
	h.model.models = []string{"gpt-test", "gpt-5", "gpt-6-astra", "gpt-6-luna"}
	thread := h.start()

	if err := thread.SetRole(t.Context(), RoleOverride{Role: "slow", Model: "openai/gpt-6-astra", Effort: "xhigh", Operation: "op-slow"}); err != nil {
		t.Fatalf("SetRole(slow): %v", err)
	}
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "smol", Model: "openai/gpt-5", Effort: "low", Operation: "op-smol"}); err != nil {
		t.Fatalf("SetRole(smol): %v", err)
	}
	spec, err := thread.childSpec(t.Context(), TaskRequest{Prompt: "deep work", Model: "slow"}, Settings{Model: "openai/gpt-test"})
	if err != nil {
		t.Fatalf("childSpec(slow): %v", err)
	}
	if spec.Model != "openai/gpt-6-astra" || spec.Effort != config.ReasoningXHigh {
		t.Fatalf("childSpec(slow) = model:%q effort:%q, want openai/gpt-6-astra / xhigh", spec.Model, spec.Effort)
	}

	seedSpawnCalls(t, h, thread, "slow-eff", 1)
	h.model.push(
		yieldData("done", `"ok"`),
		textWithInput("parent-reply-one", 20000),
		textWithInput("parent-reply-two", 20000),
		response{body: sseText("short summary")},
	)
	if _, err := thread.spawnChild(t.Context(), "slow-eff-0", TaskRequest{Prompt: "deep work", Model: "slow"}); err != nil {
		t.Fatalf("spawnChild: %v", err)
	}
	childReq := h.model.request(0)
	reasoning, _ := childReq["reasoning"].(map[string]any)
	if childReq["model"] != "gpt-6-astra" || reasoning["effort"] != "xhigh" {
		t.Fatalf("slow child request = model:%v reasoning:%v, want gpt-6-astra / xhigh", childReq["model"], childReq["reasoning"])
	}
	assertCompactionUsesSmolEffort(t, h)
}

func assertCompactionUsesSmolEffort(t *testing.T, h *harness) {
	t.Helper()
	compactThread := h.start()
	if err := compactThread.SetRole(t.Context(), RoleOverride{Role: "smol", Model: "openai/gpt-6-astra", Effort: "low", Operation: "op-smol-2"}); err != nil {
		t.Fatalf("SetRole(smol): %v", err)
	}
	submitWithModel(t, h, compactThread, strings.Repeat("long history ", 150), "openai/gpt-test")
	submitWithModel(t, h, compactThread, "follow up", "openai/gpt-test")
	if err := compactThread.Compact(t.Context()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	lastReq := h.model.request(h.model.count() - 1)
	sumReasoning, _ := lastReq["reasoning"].(map[string]any)
	if lastReq["model"] != "gpt-6-astra" || sumReasoning["effort"] != "low" {
		t.Fatalf("smol compaction request = model:%v reasoning:%v, want gpt-6-astra / low", lastReq["model"], lastReq["reasoning"])
	}
}

func TestCompactionClampsUnsupportedSmolEffort(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		testPresetConfig(h)
		h.cfg.Config.CompactionKeepTokens = 1
	})
	h.model.models = []string{"gpt-test", "non-reasoning-smol"}
	thread := h.start()
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "smol", Model: "openai/non-reasoning-smol", Effort: "high", Operation: "op-smol-clamp"}); err != nil {
		t.Fatalf("SetRole(smol): %v", err)
	}
	h.model.push(
		textWithInput("parent-reply-one", 20000),
		textWithInput("parent-reply-two", 20000),
		response{body: sseText("clamped summary")},
	)
	submitWithModel(t, h, thread, strings.Repeat("long history ", 150), "openai/gpt-test")
	submitWithModel(t, h, thread, "follow up", "openai/gpt-test")
	if err := thread.Compact(t.Context()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	lastReq := h.model.request(h.model.count() - 1)
	if _, hasReasoning := lastReq["reasoning"]; hasReasoning {
		t.Fatalf("non-reasoning smol compaction sent reasoning = %v, want omitted", lastReq["reasoning"])
	}
}

func TestHigherPrecedenceRoleDoesNotInheritGlobalPresetEffort(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Preset = "Deep"
		h.cfg.Config.Roles = config.RolesConfig{Slow: "openai/global-slow"}
		h.cfg.Config.Presets = map[string]config.PresetSpec{
			"Deep": {
				Name:   "Deep",
				Slow:   "openai/deep-slow",
				Smol:   "openai/deep-smol",
				Effort: "max",
				Roles: map[string]config.PresetRoleSpec{
					"slow": {Model: "openai/deep-slow", Effort: "max"},
					"smol": {Model: "openai/deep-smol", Effort: "medium"},
				},
			},
			"Fast": {
				Name: "Fast",
				Slow: "openai/fast-slow",
				Smol: "openai/fast-smol",
			},
		}
	})
	thread := h.start()
	gotGlobal, err := h.host.ResolveRoleSpecForThread(t.Context(), thread.ID(), "slow", "openai/gpt-test")
	if err != nil {
		t.Fatalf("ResolveRoleSpecForThread(global slow): %v", err)
	}
	if gotGlobal.Model != "openai/global-slow" || gotGlobal.Effort != "" {
		t.Fatalf("explicit global slow = %+v, want model=openai/global-slow effort empty", gotGlobal)
	}
	if err = thread.SetPreset(t.Context(), "Fast", false, "op-fast"); err != nil {
		t.Fatalf("SetPreset(Fast): %v", err)
	}
	gotThread, err := h.host.ResolveRoleSpecForThread(t.Context(), thread.ID(), "smol", "openai/gpt-test")
	if err != nil {
		t.Fatalf("ResolveRoleSpecForThread(thread smol): %v", err)
	}
	if gotThread.Model != "openai/fast-smol" || gotThread.Effort != "" {
		t.Fatalf("thread Fast smol = %+v, want model=openai/fast-smol effort empty", gotThread)
	}
}

func TestGlobalRoleEffortOverrideAndPrecedence(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Preset = "Deep"
		h.cfg.Config.Roles = config.RolesConfig{
			Slow:          "openai/global-slow",
			SlowEffort:    "high",
			SmolEffort:    "low",
			AdvisorEffort: "xhigh",
		}
		h.cfg.Config.Presets = map[string]config.PresetSpec{
			"Deep": {
				Name:    "Deep",
				Slow:    "openai/deep-slow",
				Smol:    "openai/deep-smol",
				Advisor: "openai/deep-advisor",
				Effort:  "max",
				Roles: map[string]config.PresetRoleSpec{
					"slow":    {Model: "openai/deep-slow", Effort: "max"},
					"smol":    {Model: "openai/deep-smol", Effort: "medium"},
					"advisor": {Model: "openai/deep-advisor", Effort: "medium"},
				},
			},
		}
	})
	thread := h.start()
	requireResolvedRoleSpec(t, h.host, thread.ID(), "slow", ResolvedRole{Model: "openai/global-slow", Effort: "high"})
	requireResolvedRoleSpec(t, h.host, thread.ID(), "smol", ResolvedRole{Model: "openai/deep-smol", Effort: "low"})
	if setErr := thread.SetRole(t.Context(), RoleOverride{Role: "slow", Effort: "max", Operation: "op-thread-slow"}); setErr != nil {
		t.Fatalf("SetRole(thread slow effort): %v", setErr)
	}
	requireResolvedRoleSpec(t, h.host, thread.ID(), "slow", ResolvedRole{Model: "openai/global-slow", Effort: "max"})
}

func requireResolvedRoleSpec(t *testing.T, host *Host, threadID, role string, want ResolvedRole) {
	t.Helper()
	got, err := host.ResolveRoleSpecForThread(t.Context(), threadID, role, "openai/gpt-test")
	if err != nil || got != want {
		t.Fatalf("ResolveRoleSpecForThread(%s) = %+v, %v; want %+v", role, got, err, want)
	}
}
