package agent

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func (t *Thread) SandboxCapabilities() runner.Capabilities {
	return t.host.SandboxCapabilities()
}

func (t *Thread) GrantedSandboxRoots() ([]string, error) {
	v, err := t.view(context.Background())
	if err != nil {
		return nil, err
	}
	return slices.Clone(v.state.SandboxRoots), nil
}

func (t *Thread) RequestedSandbox() (config.SandboxMode, error) {
	settings, err := t.Settings()
	if err != nil {
		return "", err
	}
	return requestedSandboxMode(settings, false), nil
}

func (t *Thread) EffectiveSandbox() (config.SandboxMode, error) {
	settings, err := t.Settings()
	if err != nil {
		return "", err
	}
	if settings.Approval == config.ApprovalYolo {
		return config.SandboxOff, nil
	}
	if settings.Sandbox != config.SandboxOff && !t.SandboxCapabilities().Available {
		return config.SandboxOff, nil
	}
	return settings.Sandbox, nil
}

func (t *Thread) CompiledSandbox() (runner.CompiledPolicy, error) {
	v, err := t.view(context.Background())
	if err != nil {
		return runner.CompiledPolicy{}, err
	}
	settings := pathSettings(t.created, v.records)
	return t.compilePolicyFor(settings, v.state, false, nil)
}

func (t *Thread) ExecSandbox() (runner.Sandbox, error) {
	v, err := t.view(context.Background())
	if err != nil {
		return runner.Sandbox{}, err
	}
	settings := pathSettings(t.created, v.records)
	if err = t.checkSandboxAvailability(settings); err != nil {
		return runner.Sandbox{}, err
	}
	compiled, err := t.compilePolicyFor(settings, v.state, false, nil)
	if err != nil {
		return runner.Sandbox{}, err
	}
	return compiled.Sandbox(), nil
}

func (t *Thread) checkSandboxAvailability(settings Settings) error {
	if settings.Approval == config.ApprovalYolo || settings.Sandbox == config.SandboxOff || t.created.Runner != "local" {
		return nil
	}
	caps := t.SandboxCapabilities()
	if caps.Available {
		return nil
	}
	if sandboxUnavailablePolicy(t.host.Config().Sandbox) != config.SandboxUnavailableFail {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrSandboxUnavailable, cmp.Or(caps.UnavailableCause, "host sandbox unavailable"))
}

func (t *Thread) compilePolicyFor(settings Settings, state event.State, unsandboxed bool, extra []string) (runner.CompiledPolicy, error) {
	cfg := t.host.Config()
	caps := t.SandboxCapabilities()
	requested := requestedSandboxMode(settings, unsandboxed)
	network := sandboxNetworkMode(cfg.Sandbox)
	local := t.created.Runner == "local"
	if err := checkNetworkEnforcement(local, requested, network, caps); err != nil {
		return runner.CompiledPolicy{}, err
	}
	grantedRoots, err := t.host.unmaskSandboxRoots(state.SandboxRoots)
	if err != nil {
		return runner.CompiledPolicy{}, err
	}
	effective := effectiveRunnerMode(requested, state.SandboxChoice.Choice, caps)
	roots := mergedExtraRoots(cfg.Sandbox.WritableRoots, grantedRoots, extra)
	return compileWithCapabilities(compileArgs{
		requested: requested,
		effective: effective,
		network:   network,
		cwd:       t.created.Cwd,
		home:      cfg.Home,
		roots:     roots,
		caps:      caps,
		local:     local,
	})
}

func (h *Host) compileHostSandbox(mode config.SandboxMode, cwd string, extra []string) (runner.CompiledPolicy, error) {
	cfg := h.Config()
	caps := h.SandboxCapabilities()
	if mode != config.SandboxOff && !caps.Available && sandboxUnavailablePolicy(cfg.Sandbox) == config.SandboxUnavailableFail {
		return runner.CompiledPolicy{}, fmt.Errorf("%w: %s", ErrSandboxUnavailable, cmp.Or(caps.UnavailableCause, "host sandbox unavailable"))
	}
	network := sandboxNetworkMode(cfg.Sandbox)
	if err := checkNetworkEnforcement(true, mode, network, caps); err != nil {
		return runner.CompiledPolicy{}, err
	}
	effective := effectiveRunnerMode(mode, "", caps)
	roots := mergedExtraRoots(cfg.Sandbox.WritableRoots, nil, extra)
	return compileWithCapabilities(compileArgs{
		requested: mode,
		effective: effective,
		network:   network,
		cwd:       cwd,
		home:      cfg.Home,
		roots:     roots,
		caps:      caps,
		local:     true,
	})
}

func checkNetworkEnforcement(local bool, requested config.SandboxMode, network runner.NetworkMode, caps runner.Capabilities) error {
	if !local || requested == config.SandboxOff || network != runner.NetworkDeny {
		return nil
	}
	if caps.Available && caps.NetworkEnforcement != "" && caps.NetworkEnforcement != "none" {
		return nil
	}
	cause := cmp.Or(caps.NetworkDetail, caps.UnavailableCause, "host backend cannot enforce network denial")
	return fmt.Errorf("%w: network deny unsupported: %s", ErrSandboxUnavailable, cause)
}

type compileArgs struct {
	requested config.SandboxMode
	effective runner.SandboxMode
	network   runner.NetworkMode
	cwd       string
	home      string
	roots     []string
	caps      runner.Capabilities
	local     bool
}

func compileWithCapabilities(in compileArgs) (runner.CompiledPolicy, error) {
	input := runner.PolicyInput{
		Mode:          in.effective,
		Network:       in.network,
		Profile:       runner.ProfileWorkspace,
		Cwd:           in.cwd,
		ExtraRoots:    in.roots,
		DeniedSockets: deniedSocketsFor(in.effective, in.home),
	}
	compiled, err := runner.CompilePolicy(input)
	if err != nil {
		if !in.local {
			return nonLocalPolicy(in), nil
		}
		return runner.CompiledPolicy{}, err
	}
	applyHostCapabilities(&compiled, in.requested, in.caps)
	return compiled, nil
}

func nonLocalPolicy(in compileArgs) runner.CompiledPolicy {
	var roots []string
	if in.effective == runner.SandboxWorkspaceWrite {
		roots = append([]string{in.cwd}, in.roots...)
	}
	return runner.CompiledPolicy{
		Mode:          in.effective,
		Network:       in.network,
		Profile:       runner.ProfileWorkspace,
		Cwd:           in.cwd,
		WritableRoots: roots,
		DeniedSockets: deniedSocketsFor(in.effective, in.home),
		Confinement: runner.EffectiveConfinement{
			Engine:        in.caps.Backend,
			Mode:          in.effective,
			Network:       in.network,
			WritableRoots: slices.Clone(roots),
			OuterSandbox:  in.caps.OuterSandbox,
			Fallback:      in.requested != config.SandboxOff && !in.caps.Available,
		},
	}
}

func applyHostCapabilities(compiled *runner.CompiledPolicy, requested config.SandboxMode, caps runner.Capabilities) {
	if caps.Backend != "" {
		compiled.Confinement.Engine = caps.Backend
	}
	compiled.Confinement.OuterSandbox = caps.OuterSandbox
	compiled.Confinement.Fallback = requested != config.SandboxOff && !caps.Available
	if compiled.Network == runner.NetworkDeny && caps.NetworkDetail != "" {
		compiled.Confinement.NetworkDetail = caps.NetworkDetail
	}
}

func requestedSandboxMode(settings Settings, unsandboxed bool) config.SandboxMode {
	if unsandboxed || settings.Approval == config.ApprovalYolo {
		return config.SandboxOff
	}
	return cmp.Or(settings.Sandbox, config.SandboxWorkspaceWrite)
}

func effectiveRunnerMode(requested config.SandboxMode, choice string, caps runner.Capabilities) runner.SandboxMode {
	if requested == config.SandboxOff || choice == event.SandboxChoiceDangerous || !caps.Available {
		return runner.SandboxOff
	}
	return execSandboxMode(requested)
}

func (h *Host) unmaskSandboxRoots(roots []string) ([]string, error) {
	if len(roots) == 0 {
		return nil, nil
	}
	out := make([]string, len(roots))
	for i, root := range roots {
		restored, err := h.unmaskStrict(root)
		if err != nil {
			return nil, err
		}
		out[i] = restored
	}
	return out, nil
}

func mergedExtraRoots(configured, granted, extra []string) []string {
	total := len(configured) + len(granted) + len(extra)
	if total == 0 {
		return nil
	}
	out := make([]string, 0, total)
	out = append(out, configured...)
	out = append(out, granted...)
	out = append(out, extra...)
	return out
}

func sandboxUnavailablePolicy(cfg config.SandboxConfig) config.SandboxUnavailablePolicy {
	return cmp.Or(cfg.OnUnavailable, config.SandboxUnavailableAdaptive)
}

func sandboxNetworkMode(cfg config.SandboxConfig) runner.NetworkMode {
	switch cfg.Network {
	case config.SandboxNetworkDeny:
		return runner.NetworkDeny
	case config.SandboxNetworkAllow:
		return runner.NetworkAllow
	}
	return runner.NetworkAllow
}

func deniedSocketsFor(mode runner.SandboxMode, home string) []string {
	if mode == runner.SandboxOff || home == "" || runtime.GOOS == "windows" {
		return nil
	}
	return []string{filepath.Join(home, "dalgona.sock")}
}

func (w *worker) compileWorkerSandbox(v verdict, extra []string) (runner.CompiledPolicy, error) {
	snap, err := w.t.view(context.Background())
	if err != nil {
		return runner.CompiledPolicy{}, err
	}
	return w.t.compilePolicyFor(w.settings, snap.state, v.unsandboxed, extra)
}
