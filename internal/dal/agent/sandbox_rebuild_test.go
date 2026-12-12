package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

type denialScriptRunner struct {
	runner.Runner
	mu         sync.Mutex
	specs      []runner.ProcessSpec
	blockedDir string
	denialText string
	calls      atomic.Int32
}

func (r *denialScriptRunner) Start(_ context.Context, spec runner.ProcessSpec) error {
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	r.mu.Unlock()
	r.calls.Add(1)
	return nil
}

func (r *denialScriptRunner) Read(_ context.Context, id string, offset int64) (runner.Output, error) {
	if offset > 0 {
		return runner.Output{Next: offset, Exit: &runner.Exit{Code: r.exitCodeFor(id)}}, nil
	}
	code := r.exitCodeFor(id)
	body := []byte("ok\n")
	if code != 0 {
		body = []byte(r.denialText)
	}
	return runner.Output{Data: body, Next: int64(len(body)), Exit: &runner.Exit{Code: code}}, nil
}

func (r *denialScriptRunner) exitCodeFor(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, spec := range r.specs {
		if spec.ID != id {
			continue
		}
		if r.blockedDir != "" && slices.Contains(spec.Sandbox.WritableRoots, r.blockedDir) {
			return 0
		}
		return 1
	}
	return 1
}

func (r *denialScriptRunner) Signal(context.Context, string, runner.Signal) error { return nil }

func withCapabilities(caps runner.Capabilities) func(*harness) {
	return func(h *harness) {
		h.cfg.SandboxCapabilities = func() runner.Capabilities { return caps }
	}
}

func newOutsideRootFixture(t *testing.T, name, filename string, opts ...func(*harness)) (string, *denialScriptRunner, *harness) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scopedTmp := filepath.Join(base, "scoped-tmp")
	outside := filepath.Clean(filepath.Join(base, name))
	for _, dir := range []string{scopedTmp, outside} {
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			t.Fatal(mkErr)
		}
	}
	t.Setenv("TMPDIR", scopedTmp)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	scripted := &denialScriptRunner{
		blockedDir: outside,
		denialText: "touch: cannot touch '" + filepath.Join(outside, filename) + "': Permission denied\n",
	}
	harnessOpts := []func(*harness){
		withApproval(config.ApprovalAuto),
		func(h *harness) {
			h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite}
			h.cfg.SandboxCapabilities = func() runner.Capabilities {
				return runner.Capabilities{Backend: "landlock", Available: true}
			}
			h.cfg.Decider = &countingDecider{}
			h.cfg.Runner = func(ctx context.Context, id, runnerName string) (runner.Runner, error) {
				inner, runErr := h.runner(ctx, id, runnerName)
				scripted.Runner = inner
				return scripted, runErr
			}
		},
	}
	harnessOpts = append(harnessOpts, opts...)
	h := newHarness(t, harnessOpts...)
	return outside, scripted, h
}

func requireReadOnlyPolicy(t *testing.T, thread *Thread) {
	t.Helper()
	mode, err := thread.EffectiveSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if mode != config.SandboxReadOnly {
		t.Fatalf("EffectiveSandbox = %q, want %q", mode, config.SandboxReadOnly)
	}
	compiled, err := thread.CompiledSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if compiled.Mode != runner.SandboxReadOnly || len(compiled.WritableRoots) != 0 || compiled.Network != runner.NetworkDeny {
		t.Fatalf("CompiledSandbox = %+v, want read-only empty roots network=deny", compiled)
	}
}

func TestReadOnlySandboxModeBlocksEditAndCompilesReadOnlyExec(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var modes []runner.SandboxMode
	h := newHarness(t, withApproval(config.ApprovalAuto), withRecordingRunner(&mu, &modes), func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxReadOnly, Network: config.SandboxNetworkDeny}
		h.cfg.SandboxCapabilities = func() runner.Capabilities {
			return runner.Capabilities{Backend: "landlock", Available: true, NetworkEnforcement: "tcp-only", NetworkDetail: "tcp only"}
		}
		h.cfg.Decider = &countingDecider{}
	})
	thread := h.start()
	requireReadOnlyPolicy(t, thread)
	h.write("a.txt", threeLines)
	h.model.push(
		calls(
			call{id: "c-edit", name: "patch", args: `{"changes":[{"path":"a.txt","old":"one","new":"ONE"}]}`},
			call{id: "c-exec", name: "exec", args: `{"command":"true"}`},
		),
		text("done"),
	)
	h.submit(thread, "try edit and exec")
	h.waitIdle(thread)
	outputs := completedOutputs(h.events(thread.ID()))
	if outputs["c-edit"].OK || !strings.Contains(outputs["c-edit"].Output, "[sandbox]") || !strings.Contains(outputs["c-edit"].Output, "read-only mode") {
		t.Fatalf("read-only edit output = %+v, want [sandbox] read-only refusal", outputs["c-edit"])
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(modes, []runner.SandboxMode{runner.SandboxReadOnly}) {
		t.Fatalf("exec sandbox modes = %q, want [%q]", modes, runner.SandboxReadOnly)
	}
}

func TestThreadLiveSwitchToReadOnlyDoesNotMutateHostConfig(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite}
		h.cfg.SandboxCapabilities = func() runner.Capabilities {
			return runner.Capabilities{Backend: "landlock", Available: true}
		}
	})
	h.model.push(text("ok"))
	thread := h.start()
	if err := thread.Submit(t.Context(), Input{Kind: InputPrompt, Text: "tighten", Sandbox: config.SandboxReadOnly}); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	mode, err := thread.EffectiveSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if mode != config.SandboxReadOnly {
		t.Fatalf("thread EffectiveSandbox = %q, want %q", mode, config.SandboxReadOnly)
	}
	if hostMode := h.host.Config().Sandbox.Mode; hostMode != config.SandboxWorkspaceWrite {
		t.Fatalf("host config sandbox mode mutated to %q", hostMode)
	}
}

func requireOuterSandboxConfinement(t *testing.T, thread *Thread) {
	t.Helper()
	compiled, err := thread.CompiledSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if !compiled.Confinement.OuterSandbox || !compiled.Confinement.Fallback {
		t.Fatalf("Confinement = %+v, want OuterSandbox=true Fallback=true", compiled.Confinement)
	}
	if cause, choice, fbErr := thread.SandboxFallback(); fbErr != nil || cause != "" || choice != "" {
		t.Fatalf("SandboxFallback under adaptive outer sandbox = (%q, %q, %v), want empty", cause, choice, fbErr)
	}
}

func TestAdaptivePolicyOuterSandboxRunsCalmlyWithoutPrompt(t *testing.T) {
	t.Parallel()
	caps := runner.Capabilities{
		Backend:            "landlock",
		Available:          false,
		UnavailableCause:   sandboxCauseText,
		OuterSandbox:       true,
		OuterSandboxReason: "/.dockerenv",
	}
	h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{
			Mode:          config.SandboxWorkspaceWrite,
			OnUnavailable: config.SandboxUnavailableAdaptive,
		}
		h.cfg.Decider = &countingDecider{}
	})
	h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	requireOuterSandboxConfinement(t, thread)
	h.submit(thread, "run inside docker")
	h.waitIdle(thread)
	if asked := pendingSandboxQuestions(updates); len(asked) != 0 {
		t.Fatalf("adaptive outer sandbox prompted: %+v", asked)
	}
	if chosen := sandboxChoices(h.events(thread.ID())); len(chosen) != 0 {
		t.Fatalf("adaptive outer sandbox journaled choices: %+v", chosen)
	}
	if !completedOutputs(h.events(thread.ID()))["c1"].OK {
		t.Fatalf("exec failed under adaptive outer sandbox: %+v", completedOutputs(h.events(thread.ID()))["c1"])
	}
}

func TestAdaptiveBareHostEmitsTypedQuestionAndAcceptsOptionID(t *testing.T) {
	t.Parallel()
	caps := runner.Capabilities{
		Backend:          "landlock",
		Available:        false,
		UnavailableCause: sandboxCauseText,
		OuterSandbox:     false,
	}
	h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{
			Mode:          config.SandboxWorkspaceWrite,
			OnUnavailable: config.SandboxUnavailableAdaptive,
		}
		h.cfg.Decider = &countingDecider{}
	})
	h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	h.submit(thread, "run on bare host")
	prompt := nextQuestionUpdate(t, updates, false)
	if len(prompt.TypedQuestions) != 1 || prompt.TypedQuestions[0].Kind != QuestionKindSandboxChoice {
		t.Fatalf("TypedQuestions = %+v, want kind %q", prompt.TypedQuestions, QuestionKindSandboxChoice)
	}
	opts := prompt.TypedQuestions[0].Options
	if len(opts) != 2 || opts[0].ID != OptionIDSandboxAccept || opts[1].ID != OptionIDSandboxDangerousAccept {
		t.Fatalf("typed options = %+v, want IDs %q and %q", opts, OptionIDSandboxAccept, OptionIDSandboxDangerousAccept)
	}
	reply := asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{OptionIDSandboxDangerousAccept}}}
	if err := thread.AnswerQuestion(prompt.RequestID, reply); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	h.waitIdle(thread)
	chosen := sandboxChoices(h.events(thread.ID()))
	if len(chosen) != 1 || chosen[0].Choice != event.SandboxChoiceDangerous {
		t.Fatalf("sandbox choices = %+v, want dangerously_accept", chosen)
	}
}

func TestUnavailablePoliciesAskPromptEachAllowFail(t *testing.T) {
	t.Parallel()
	caps := runner.Capabilities{
		Backend:            "landlock",
		Available:          false,
		UnavailableCause:   sandboxCauseText,
		OuterSandbox:       true,
		OuterSandboxReason: "/.dockerenv",
	}
	t.Run("ask prompts even in outer sandbox", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
			h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite, OnUnavailable: config.SandboxUnavailableAsk}
		})
		h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
		thread := h.start()
		updates := thread.Subscribe()
		h.submit(thread, "ask policy")
		prompt := nextQuestionUpdate(t, updates, false)
		if len(prompt.TypedQuestions) != 1 || prompt.TypedQuestions[0].Kind != QuestionKindSandboxChoice {
			t.Fatalf("ask policy prompt = %+v, want sandbox_choice", prompt.TypedQuestions)
		}
		_ = thread.AnswerQuestion(prompt.RequestID, asktool.Reply{Outcome: asktool.OutcomeCancelled})
		h.waitIdle(thread)
	})
	t.Run("prompt-each asks approval per command without sandbox question", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
			h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite, OnUnavailable: config.SandboxUnavailablePromptEach}
		})
		h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
		thread := h.start()
		updates := thread.Subscribe()
		h.submit(thread, "prompt-each")
		approval := nextApprovalPrompt(t, updates)
		_ = thread.Answer(approval.RequestID, ReplyDecline)
		h.waitIdle(thread)
		if asked := pendingSandboxQuestions(updates); len(asked) != 0 {
			t.Fatalf("prompt-each asked sandbox_choice: %+v", asked)
		}
	})
	t.Run("allow runs without prompt", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
			h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite, OnUnavailable: config.SandboxUnavailableAllow}
			h.cfg.Decider = &countingDecider{}
		})
		h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
		thread := h.start()
		h.submit(thread, "allow policy")
		h.waitIdle(thread)
		if !completedOutputs(h.events(thread.ID()))["c1"].OK {
			t.Fatalf("allow policy failed: %+v", completedOutputs(h.events(thread.ID()))["c1"])
		}
	})
	t.Run("fail closes exec gate and ExecSandbox", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
			h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite, OnUnavailable: config.SandboxUnavailableFail}
			h.cfg.Decider = &countingDecider{}
		})
		thread := h.start()
		if _, err := thread.ExecSandbox(); !errors.Is(err, ErrSandboxUnavailable) {
			t.Fatalf("ExecSandbox err = %v, want ErrSandboxUnavailable", err)
		}
		h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
		h.submit(thread, "fail policy")
		h.waitIdle(thread)
		events := h.events(thread.ID())
		if started(events, "c1") {
			t.Fatal("fail policy started exec")
		}
		if got := completedOutputs(events)["c1"].Output; !strings.Contains(got, `on_unavailable = "fail"`) {
			t.Fatalf("fail policy output = %q", got)
		}
	})
}

func requireRootGrantPrompt(t *testing.T, prompt QuestionPrompt) {
	t.Helper()
	if len(prompt.TypedQuestions) != 1 || prompt.TypedQuestions[0].Kind != QuestionKindSandboxRootGrant {
		t.Fatalf("TypedQuestions = %+v, want kind %q", prompt.TypedQuestions, QuestionKindSandboxRootGrant)
	}
	opts := prompt.TypedQuestions[0].Options
	if len(opts) != 3 || opts[0].ID != OptionIDSandboxGrantOnce || opts[1].ID != OptionIDSandboxGrantThread || opts[2].ID != OptionIDSandboxDeny {
		t.Fatalf("root grant option IDs = %+v", opts)
	}
}

func requireReplayedGrantedRoot(t *testing.T, h *harness, id, outside string) {
	t.Helper()
	resumed, err := h.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := resumed.GrantedSandboxRoots()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(roots, []string{outside}) {
		t.Fatalf("replayed GrantedSandboxRoots = %q, want [%q]", roots, outside)
	}
	compiled, err := resumed.CompiledSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(compiled.WritableRoots, outside) {
		t.Fatalf("replayed CompiledSandbox.WritableRoots = %q, missing %q", compiled.WritableRoots, outside)
	}
}

func TestSandboxRootGrantRecoveryAndJournalReplay(t *testing.T) {
	outside, scripted, h := newOutsideRootFixture(t, "outside-root", "out.txt")
	h.model.push(calls(call{id: "c-grant", name: "exec", args: `{"command":"touch out"}`}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	h.submit(thread, "write outside")
	prompt := nextQuestionUpdate(t, updates, false)
	requireRootGrantPrompt(t, prompt)
	reply := asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{OptionIDSandboxGrantThread}}}
	if err := thread.AnswerQuestion(prompt.RequestID, reply); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	h.waitIdle(thread)
	if !completedOutputs(h.events(thread.ID()))["c-grant"].OK {
		t.Fatalf("recovered exec failed: %+v", completedOutputs(h.events(thread.ID()))["c-grant"])
	}
	if scripted.calls.Load() != 2 {
		t.Fatalf("runner Start calls = %d, want 2 (initial denial + granted retry)", scripted.calls.Load())
	}
	id := thread.ID()
	if err := thread.Close(); err != nil {
		t.Fatal(err)
	}
	requireReplayedGrantedRoot(t, h, id, outside)
}

func TestSandboxRootGrantOnceDoesNotPersistToJournal(t *testing.T) {
	_, _, h := newOutsideRootFixture(t, "outside-once", "once.txt")
	h.model.push(calls(call{id: "c-once", name: "exec", args: `{"command":"touch once"}`}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	h.submit(thread, "write once")
	prompt := nextQuestionUpdate(t, updates, false)
	reply := asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{OptionIDSandboxGrantOnce}}}
	if err := thread.AnswerQuestion(prompt.RequestID, reply); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	h.waitIdle(thread)
	if !completedOutputs(h.events(thread.ID()))["c-once"].OK {
		t.Fatalf("grant_once retry failed: %+v", completedOutputs(h.events(thread.ID()))["c-once"])
	}
	roots, err := thread.GrantedSandboxRoots()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 0 {
		t.Fatalf("grant_once persisted roots = %q, want empty", roots)
	}
}

func TestClassifiedSandboxDenialAbortsBlindRetryLoopAndGateRetries(t *testing.T) {
	t.Parallel()
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside = filepath.Clean(outside)
	t.Run("agent exec blind retry aborts immediately", func(t *testing.T) {
		t.Parallel()
		scripted := &denialScriptRunner{
			blockedDir: outside,
			denialText: "touch: cannot touch '" + filepath.Join(outside, "a.txt") + "': Permission denied\n",
		}
		h := newHarness(t, withApproval(config.ApprovalAuto), func(h *harness) {
			h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite}
			h.cfg.SandboxCapabilities = func() runner.Capabilities {
				return runner.Capabilities{Backend: "landlock", Available: true}
			}
			h.cfg.Decider = &countingDecider{}
			h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
				inner, runErr := h.runner(ctx, id, name)
				scripted.Runner = inner
				return scripted, runErr
			}
		})
		h.model.push(
			calls(call{id: "c1", name: "exec", args: `{"command":"touch /outside/a.txt"}`}),
			calls(call{id: "c2", name: "exec", args: `{"command":"touch /outside/a.txt"}`}),
			text("done"),
		)
		thread := h.start()
		h.submit(thread, "try twice")
		h.waitIdle(thread)
		events := h.events(thread.ID())
		if scripted.calls.Load() != 1 {
			t.Fatalf("exec started %d times, want 1 (blind retry must abort immediately)", scripted.calls.Load())
		}
		if started(events, "c2") {
			t.Fatal("blind retry c2 started despite prior classified sandbox denial")
		}
		if got := completedOutputs(events)["c2"].Output; !strings.Contains(got, "sandbox denial retry aborted") {
			t.Fatalf("c2 output = %q, want sandbox denial retry abort", got)
		}
	})
	t.Run("gate command aborts immediately on classified sandbox denial", func(t *testing.T) {
		t.Parallel()
		scripted := &denialScriptRunner{
			blockedDir: outside,
			denialText: "touch: cannot touch '" + filepath.Join(outside, "gate.txt") + "': Permission denied\n",
		}
		h := newHarness(t, withApproval(config.ApprovalAuto), func(h *harness) {
			h.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite}
			h.cfg.SandboxCapabilities = func() runner.Capabilities {
				return runner.Capabilities{Backend: "landlock", Available: true}
			}
			h.cfg.GateCommand = "touch " + filepath.Join(outside, "gate.txt")
			h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
				inner, runErr := h.runner(ctx, id, name)
				scripted.Runner = inner
				return scripted, runErr
			}
		})
		h.model.push(text("done"))
		thread := h.start()
		h.submit(thread, "complete with gate")
		h.waitIdle(thread)
		if scripted.calls.Load() != 1 {
			t.Fatalf("gate command ran %d times, want 1 (must abort instead of 3 blind retries)", scripted.calls.Load())
		}
		if h.model.count() != 1 {
			t.Fatalf("model called %d times, want 1 (must not steer LLM on sandbox gate denial)", h.model.count())
		}
	})
}

func onlyChildID(t *testing.T, parent *Thread) string {
	t.Helper()
	parentView, err := parent.view(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for id := range parentView.state.Children {
		return id
	}
	t.Fatal("no child thread spawned")
	return ""
}

func requireInheritedChildSandbox(t *testing.T, h *harness, childID, grantedRoot string) {
	t.Helper()
	childEvents := h.events(childID)
	if choices := sandboxChoices(childEvents); len(choices) != 1 || choices[0].Choice != event.SandboxChoiceDangerous {
		t.Fatalf("child sandbox choices = %+v, want inherited dangerously_accept", choices)
	}
	child, err := h.host.Resume(t.Context(), childID)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := child.GrantedSandboxRoots()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(roots, []string{grantedRoot}) {
		t.Fatalf("child GrantedSandboxRoots = %q, want [%q]", roots, grantedRoot)
	}
}

func TestParentPropagatesSandboxChoiceAndGrantedRootsToChild(t *testing.T) {
	t.Parallel()
	grantedRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	grantedRoot = filepath.Clean(grantedRoot)
	caps := runner.Capabilities{
		Backend:          "landlock",
		Available:        false,
		UnavailableCause: sandboxCauseText,
		OuterSandbox:     false,
	}
	h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{
			Mode:          config.SandboxWorkspaceWrite,
			OnUnavailable: config.SandboxUnavailableAsk,
		}
		h.cfg.Decider = &countingDecider{}
	})
	script := newChildScript(map[string][]response{
		"child work": {calls(call{id: "cx", name: "exec", args: `{"command":"echo child"}`}), text("child done")},
	})
	h.model.route = script.route
	h.model.push(calls(call{id: "spawn-1", name: "task", args: `{"prompt":"child work"}`}), text("parent done"))
	parent := h.start()
	if _, appendErr := parent.appendEvents(t.Context(),
		event.SandboxChosen{RequestID: "req-p", Choice: event.SandboxChoiceDangerous, Cause: sandboxCauseText},
		event.SandboxRootGranted{RequestID: "req-r", Root: grantedRoot, Reason: "shared build dir"},
	); appendErr != nil {
		t.Fatal(appendErr)
	}
	updates := parent.Subscribe()
	h.submit(parent, "delegate")
	h.waitIdle(parent)
	if asked := pendingSandboxQuestions(updates); len(asked) != 0 {
		t.Fatalf("child re-asked sandbox_choice despite parent choice: %+v", asked)
	}
	requireInheritedChildSandbox(t, h, onlyChildID(t, parent), grantedRoot)
}

func TestSandboxRootGrantMasksPersistedRootAndUnmasksExecution(t *testing.T) {
	sampleKey := strings.Join([]string{"sk", "ant", "api03", "testrootgrantvalue123456"}, "-")
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if setErr := store.SetAPIKey("anthropic", sampleKey); setErr != nil {
		t.Fatal(setErr)
	}
	outside, _, h := newOutsideRootFixture(t, "dir-"+sampleKey, "out.txt", func(h *harness) {
		h.cfg.Auth = store
	})
	h.model.push(calls(call{id: "c-secret-grant", name: "exec", args: `{"command":"touch out"}`}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	h.submit(thread, "write secret dir")
	prompt := nextQuestionUpdate(t, updates, false)
	if ansErr := thread.AnswerQuestion(prompt.RequestID, asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{OptionIDSandboxGrantThread}}}); ansErr != nil {
		t.Fatal(ansErr)
	}
	h.waitIdle(thread)
	requireMaskedGrantAndRestoredPolicy(t, h, thread, sampleKey, outside)
}

func requireMaskedGrantAndRestoredPolicy(t *testing.T, h *harness, thread *Thread, sampleKey, outside string) {
	t.Helper()
	for _, ev := range h.events(thread.ID()) {
		if grant, ok := ev.Event.(event.SandboxRootGranted); ok && strings.Contains(grant.Root, sampleKey) {
			t.Fatalf("journaled SandboxRootGranted leaked raw secret: %q", grant.Root)
		}
	}
	roots, err := thread.GrantedSandboxRoots()
	if err != nil || len(roots) != 1 || strings.Contains(roots[0], sampleKey) {
		t.Fatalf("GrantedSandboxRoots = %q, err=%v; want masked root", roots, err)
	}
	compiled, err := thread.CompiledSandbox()
	if err != nil {
		t.Fatalf("CompiledSandbox: %v", err)
	}
	if !slices.Contains(compiled.WritableRoots, outside) {
		t.Fatalf("CompiledSandbox WritableRoots = %q, want restored %q", compiled.WritableRoots, outside)
	}
}
