package agent

import (
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func (t *Thread) EffectiveSandbox() (config.SandboxMode, error) {
	settings, err := t.Settings()
	if err != nil {
		return "", err
	}
	if settings.Approval == config.ApprovalYolo {
		return config.SandboxOff, nil
	}
	if settings.Sandbox != config.SandboxOff && t.host.cfg.SandboxCause() != "" {
		return config.SandboxOff, nil
	}
	return settings.Sandbox, nil
}

func (t *Thread) ExecSandbox() (runner.Sandbox, error) {
	mode, err := t.EffectiveSandbox()
	if err != nil {
		return runner.Sandbox{}, err
	}
	roots := append([]string{t.created.Cwd}, t.host.roots...)
	return deniedSocketSandbox(execSandboxMode(mode), roots, t.host.Config().Home), nil
}
