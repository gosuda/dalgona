package agent

import (
	"cmp"
	"context"
	"fmt"
	"net/url"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

const (
	sandboxAccept    = "Accept"
	sandboxDangerous = "Dangerously accept"
	sandboxNoChoice  = "declined: no sandbox choice was made"
)

type sandboxAsk struct {
	done  chan struct{}
	reply asktool.Reply
	err   error
}

func (w *worker) gateSandbox(ctx context.Context, run gateRun) (verdict, bool) {
	caps := w.t.SandboxCapabilities()
	if v, denied := w.gateNetworkDeny(run.gc, caps); denied {
		return v, true
	}
	if !w.sandboxApplies(run.gc, caps) {
		return verdict{}, false
	}
	cause := cmp.Or(caps.UnavailableCause, "host sandbox unavailable")
	policy := sandboxUnavailablePolicy(w.t.host.Config().Sandbox)
	switch policy {
	case config.SandboxUnavailableAdaptive:
		if caps.OuterSandbox {
			w.t.noteOuterSandbox(ctx, caps.OuterSandboxReason)
			return verdict{}, false
		}
		return w.gateSandboxAsk(ctx, run, cause)
	case config.SandboxUnavailableAsk:
		return w.gateSandboxAsk(ctx, run, cause)
	case config.SandboxUnavailablePromptEach:
		return w.humanSkippingGrants(ctx, run.gc, run.requestID), true
	case config.SandboxUnavailableAllow:
		return verdict{}, false
	case config.SandboxUnavailableFail:
		return decline("sandbox", fmt.Sprintf("declined: sandbox is unavailable (%s) and sandbox.on_unavailable = \"fail\"", cause)), true
	}
	return decline("sandbox", fmt.Sprintf("declined: unsupported sandbox.on_unavailable policy %q", policy)), true
}

func (w *worker) gateSandboxAsk(ctx context.Context, run gateRun, cause string) (verdict, bool) {
	switch w.sandboxChoice() {
	case event.SandboxChoiceAccept:
		return w.humanSkippingGrants(ctx, run.gc, run.requestID), true
	case event.SandboxChoiceDangerous:
		return verdict{}, false
	}
	return w.askSandboxChoice(ctx, run.gc, run.requestID, cause)
}

func (w *worker) gateNetworkDeny(gc gateCall, caps runner.Capabilities) (verdict, bool) {
	if gc.class != tool.ClassExec || gc.escalate || w.settings.Sandbox == config.SandboxOff ||
		w.settings.Approval == config.ApprovalYolo || w.t.created.Runner != "local" {
		return verdict{}, false
	}
	if err := checkNetworkEnforcement(true, w.settings.Sandbox, sandboxNetworkMode(w.t.host.Config().Sandbox), caps); err != nil {
		return decline("sandbox", "declined: "+err.Error()), true
	}
	return verdict{}, false
}

func (w *worker) sandboxApplies(gc gateCall, caps runner.Capabilities) bool {
	return gc.class == tool.ClassExec && !gc.escalate && w.settings.Sandbox != config.SandboxOff &&
		w.t.created.Runner == "local" && w.t.created.Advisor == "" && !caps.Available
}

func (t *Thread) noteOuterSandbox(ctx context.Context, reason string) {
	t.sandboxStateMu.Lock()
	if t.outerSandboxNoted {
		t.sandboxStateMu.Unlock()
		return
	}
	t.outerSandboxNoted = true
	t.sandboxStateMu.Unlock()
	notice := "Outer sandbox active; running without nested local sandbox."
	if reason != "" {
		notice = "Outer sandbox active (" + reason + "); running without nested local sandbox."
	}
	_, _ = ask(ctx, t, func(a *actor) bool {
		a.publish(Update{Kind: UpdateWarning, Thread: a.t.id, Warning: notice})
		return true
	})
}

func (w *worker) askSandboxChoice(ctx context.Context, gc gateCall, requestID, cause string) (verdict, bool) {
	reply, err := w.sandboxAsker().askSandbox(ctx, url.PathEscape(gc.call.ID), cause, string(w.settings.Approval))
	if err == nil && reply.Outcome == asktool.OutcomeNoClient {
		return decline("sandbox", fmt.Sprintf("declined: no client could choose how to run without a sandbox (%s); set [sandbox] mode = \"off\" to run without one", cause)), true
	}
	choice, ok := sandboxChoiceFrom(reply)
	if err != nil || !ok {
		return decline("sandbox", sandboxNoChoice), true
	}
	return w.recordSandboxChoice(ctx, gc, requestID, cause, choice)
}

func (w *worker) recordSandboxChoice(ctx context.Context, gc gateCall, requestID, cause, choice string) (verdict, bool) {
	chosen := event.SandboxChosen{RequestID: requestID, Choice: choice, Cause: cause}
	if choice == event.SandboxChoiceDangerous {
		if _, err := w.t.appendEvents(ctx, chosen); err != nil {
			return decline("sandbox", sandboxNoChoice), true
		}
		w.propagateChoiceToParent(ctx, chosen)
		return verdict{}, false
	}
	v := w.humanSkippingGrants(ctx, gc, requestID)
	if _, err := w.t.appendEvents(context.WithoutCancel(ctx), chosen); err != nil {
		return decline("sandbox", sandboxNoChoice), true
	}
	w.propagateChoiceToParent(context.WithoutCancel(ctx), chosen)
	return v, true
}

func (w *worker) propagateChoiceToParent(ctx context.Context, chosen event.SandboxChosen) {
	asker := w.sandboxAsker()
	if asker == w.t {
		return
	}
	v, err := asker.view(ctx)
	if err != nil || v.state.SandboxChoice.Choice != "" {
		return
	}
	_, _ = asker.appendEvents(ctx, chosen)
}

func sandboxChoiceFrom(reply asktool.Reply) (string, bool) {
	if reply.Outcome != asktool.OutcomeAnswered || len(reply.Answers) != 1 || len(reply.Answers[0]) != 1 {
		return "", false
	}
	switch reply.Answers[0][0] {
	case OptionIDSandboxAccept, sandboxAccept:
		return event.SandboxChoiceAccept, true
	case OptionIDSandboxDangerousAccept, sandboxDangerous:
		return event.SandboxChoiceDangerous, true
	}
	return "", false
}

func (w *worker) sandboxChoice() string {
	v, err := w.t.view(context.Background())
	if err != nil {
		return ""
	}
	return v.state.SandboxChoice.Choice
}

func (w *worker) sandboxAsker() *Thread {
	if w.t.created.Advisor != "" {
		return w.t
	}
	if parent, open := w.t.host.loadedThread(w.t.created.Parent); open {
		return parent
	}
	return w.t
}

func (t *Thread) askSandbox(ctx context.Context, callID, cause, approval string) (asktool.Reply, error) {
	t.sandboxStateMu.Lock()
	if pending := t.sandboxPending; pending != nil {
		t.sandboxStateMu.Unlock()
		select {
		case <-pending.done:
			return pending.reply, pending.err
		case <-ctx.Done():
			return asktool.Reply{Outcome: asktool.OutcomeInterrupted}, nil
		}
	}
	pending := &sandboxAsk{done: make(chan struct{})}
	t.sandboxPending = pending
	t.sandboxStateMu.Unlock()
	warning := fmt.Sprintf("Sandbox unavailable: %s. Choose how commands in this thread run.", cause)
	_, _ = ask(ctx, t, func(a *actor) bool {
		a.publish(Update{Kind: UpdateWarning, Thread: a.t.id, Warning: warning})
		return true
	})
	pending.reply, pending.err = t.AskTyped(ctx, callID, sandboxQuestions(cause, approval))
	t.sandboxStateMu.Lock()
	t.sandboxPending = nil
	t.sandboxStateMu.Unlock()
	close(pending.done)
	return pending.reply, pending.err
}

func sandboxQuestions(cause, approval string) []Question {
	return []Question{{
		Kind:   QuestionKindSandboxChoice,
		Header: "Sandbox",
		Text:   fmt.Sprintf("The harness sandbox is not available: %s. How should commands in this thread run?", cause),
		Options: []QuestionOption{
			{
				ID:          OptionIDSandboxAccept,
				Label:       sandboxAccept,
				Description: "Run without a sandbox. Every command asks for your approval first.",
			},
			{
				ID:          OptionIDSandboxDangerousAccept,
				Label:       sandboxDangerous,
				Description: "Run without a sandbox under approval mode " + approval + ".",
			},
		},
		NoOther: true,
	}}
}

func (t *Thread) SandboxFallback() (cause, choice string, err error) {
	settings, err := t.Settings()
	if err != nil {
		return "", "", err
	}
	caps := t.SandboxCapabilities()
	if !t.sandboxFallbackApplies(settings, caps) {
		return "", "", nil
	}
	cause = cmp.Or(caps.UnavailableCause, "host sandbox unavailable")
	v, err := t.view(context.Background())
	if err != nil {
		return "", "", err
	}
	return cause, wireSandboxChoice(v.state.SandboxChoice.Choice), nil
}

func (t *Thread) sandboxFallbackApplies(settings Settings, caps runner.Capabilities) bool {
	if settings.Sandbox == config.SandboxOff || t.created.Runner != "local" || t.created.Advisor != "" || caps.Available {
		return false
	}
	return sandboxUnavailablePolicy(t.host.Config().Sandbox) != config.SandboxUnavailableAdaptive || !caps.OuterSandbox
}

func wireSandboxChoice(choice string) string {
	switch choice {
	case event.SandboxChoiceAccept:
		return "accept"
	case event.SandboxChoiceDangerous:
		return "dangerouslyAccept"
	}
	return ""
}
