package agent

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func availableSandboxCapabilities() runner.Capabilities {
	return runner.Capabilities{
		Backend:            "landlock",
		Available:          true,
		Modes:              []runner.SandboxMode{runner.SandboxWorkspaceWrite, runner.SandboxReadOnly, runner.SandboxOff},
		NetworkEnforcement: "tcp-only",
		NetworkDetail:      "Landlock ABI v5 denies TCP only (UDP requires ABI v10+; MPTCP not covered)",
		SocketIsolation:    "peer-pid-registry",
		Detail:             "Landlock ABI v5",
	}
}

func unavailableSandboxCapabilities() runner.Capabilities {
	return runner.Capabilities{
		Backend:            "landlock",
		Available:          false,
		UnavailableCause:   sandboxCauseText,
		Modes:              nil,
		NetworkEnforcement: "none",
		SocketIsolation:    "peer-pid-registry",
		Detail:             "Landlock ABI unavailable",
	}
}

func TestEffectiveSandboxReportsNoHarness(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withUnavailableSandbox(config.ApprovalAsk))
	thread := h.start()
	mode, err := thread.EffectiveSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if mode != config.SandboxOff {
		t.Fatalf("effective sandbox = %q, want %q", mode, config.SandboxOff)
	}
	caps := thread.SandboxCapabilities()
	if caps.Available || caps.UnavailableCause != sandboxCauseText || len(caps.Modes) != 0 || caps.NetworkEnforcement != "none" {
		t.Fatalf("unavailable sandbox capabilities = %+v", caps)
	}
}

func TestEffectiveSandboxReportsWorkspaceWrite(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withAvailableSandbox(config.ApprovalAuto))
	thread := h.start()
	mode, err := thread.EffectiveSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if mode != config.SandboxWorkspaceWrite {
		t.Fatalf("effective sandbox = %q, want %q", mode, config.SandboxWorkspaceWrite)
	}
}

func TestEffectiveSandboxIsOffUnderYolo(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withAvailableSandbox(config.ApprovalYolo))
	thread := h.start()
	mode, err := thread.EffectiveSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if mode != config.SandboxOff {
		t.Fatalf("effective sandbox under yolo = %q, want %q", mode, config.SandboxOff)
	}
}

type networkDenyCase struct {
	name          string
	onUnavailable config.SandboxUnavailablePolicy
	caps          runner.Capabilities
}

func TestNetworkDenyFailsClosedWhenSandboxUnavailable(t *testing.T) {
	t.Parallel()
	cases := []networkDenyCase{
		{
			name:          "adaptive outer sandbox fallback",
			onUnavailable: config.SandboxUnavailableAdaptive,
			caps: runner.Capabilities{
				Backend:            "landlock",
				Available:          false,
				UnavailableCause:   "Landlock unavailable",
				NetworkEnforcement: "none",
				OuterSandbox:       true,
				OuterSandboxReason: "docker",
			},
		},
		{
			name:          "ask policy rejects without prompt",
			onUnavailable: config.SandboxUnavailableAsk,
			caps: runner.Capabilities{
				Backend:            "landlock",
				Available:          false,
				UnavailableCause:   "Landlock unavailable",
				NetworkEnforcement: "none",
			},
		},
		{
			name:          "available backend without network enforcement",
			onUnavailable: config.SandboxUnavailableAdaptive,
			caps: runner.Capabilities{
				Backend:            "landlock",
				Available:          true,
				Modes:              []runner.SandboxMode{runner.SandboxWorkspaceWrite, runner.SandboxReadOnly, runner.SandboxOff},
				NetworkEnforcement: "none",
				NetworkDetail:      "Landlock ABI v3 does not enforce network rules",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertNetworkDenyFailsClosed(t, tc)
		})
	}
}

func assertNetworkDenyFailsClosed(t *testing.T, tc networkDenyCase) {
	t.Helper()
	var mu sync.Mutex
	var modes []runner.SandboxMode
	h := newHarness(t, withApproval(config.ApprovalAuto), withRecordingRunner(&mu, &modes), withCapabilities(tc.caps), func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{
			Mode:          config.SandboxWorkspaceWrite,
			Network:       config.SandboxNetworkDeny,
			OnUnavailable: tc.onUnavailable,
		}
		h.cfg.Decider = &countingDecider{}
	})
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	if _, err := thread.ExecSandbox(); !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("ExecSandbox err = %v, want ErrSandboxUnavailable", err)
	}
	if _, err := h.host.compileHostSandbox(config.SandboxWorkspaceWrite, h.cwd, nil); !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("compileHostSandbox err = %v, want ErrSandboxUnavailable", err)
	}
	h.model.push(calls(call{id: "c-net", name: "exec", args: `{"command":"echo leaked"}`}), text("done"))
	h.submit(thread, "try network deny")
	h.waitIdle(thread)
	if prompts := pendingSandboxQuestions(updates); len(prompts) != 0 {
		t.Fatalf("unexpected sandbox questions under network=deny: %+v", prompts)
	}
	out := completedOutputs(h.events(thread.ID()))["c-net"]
	if out.OK || !strings.Contains(out.Output, "network deny unsupported") {
		t.Fatalf("exec output = %+v, want network deny unsupported failure", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(modes) != 0 {
		t.Fatalf("exec started despite unsupported network deny: modes=%v", modes)
	}
}

func TestNonExecToolsWorkWhenSandboxUnavailableFail(t *testing.T) {
	t.Parallel()
	caps := runner.Capabilities{
		Backend:            "landlock",
		Available:          false,
		UnavailableCause:   "unavailable",
		NetworkEnforcement: "none",
	}
	h := newHarness(t, withApproval(config.ApprovalAuto), withCapabilities(caps), func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{
			Mode:          config.SandboxWorkspaceWrite,
			OnUnavailable: config.SandboxUnavailableFail,
		}
		h.cfg.Decider = &countingDecider{}
	})
	h.write("note.txt", "hello sandbox\n")
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	h.model.push(
		calls(
			call{id: "c-read", name: "read", args: `{"path":"note.txt"}`},
			call{id: "c-ask", name: "ask", args: `{"questions":[{"header":"Choice","question":"Continue?","options":[{"label":"Yes","description":"keep going"},{"label":"No","description":"stop"}]}]}`},
			call{id: "c-exec", name: "exec", args: `{"command":"echo nope"}`},
		),
		text("done"),
	)
	h.submit(thread, "read ask and exec")
	prompt := nextQuestionUpdate(t, updates, false)
	if err := thread.AnswerQuestion(prompt.RequestID, asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{"Yes"}}}); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	outputs := completedOutputs(h.events(thread.ID()))
	if !outputs["c-read"].OK || !strings.Contains(outputs["c-read"].Output, "hello sandbox") {
		t.Fatalf("read output = %+v, want OK with file content", outputs["c-read"])
	}
	if !outputs["c-ask"].OK || !strings.Contains(callOutputs(h.model.request(1))["c-ask"], "Yes") {
		t.Fatalf("ask completion = %+v, want success and model delivery", outputs["c-ask"])
	}
	if outputs["c-exec"].OK || !strings.Contains(outputs["c-exec"].Output, `on_unavailable = "fail"`) {
		t.Fatalf("exec output = %+v, want on_unavailable = fail refusal", outputs["c-exec"])
	}
}
