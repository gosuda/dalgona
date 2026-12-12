package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
)

type TerminalSpec struct {
	Dir     string
	Env     []string
	Sandbox Sandbox
	Columns int
	Rows    int
}

type TerminalLaunch struct {
	Shell   string
	Sandbox SandboxMode
}

type Terminal interface {
	io.ReadWriter
	Launch() TerminalLaunch
	Resize(columns, rows int) error
	Signal(signal Signal) error
	Done() <-chan struct{}
	Exit() Exit
	Close() error
}

type TerminalOpener interface {
	OpenTerminal(ctx context.Context, spec TerminalSpec) (Terminal, error)
}

var (
	errTerminalSize = errors.New("runner: terminal columns and rows must be positive")
	ErrTerminalLost = errors.New("runner: terminal execution target lost")
)

type preparedTerminal struct {
	cmd     *exec.Cmd
	launch  TerminalLaunch
	cleanup func()
}

func (l *Local) OpenTerminal(ctx context.Context, spec TerminalSpec) (Terminal, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("runner: open terminal: %w", err)
	}
	if spec.Columns < 1 || spec.Rows < 1 {
		return nil, errTerminalSize
	}
	prep, err := terminalCommand(spec, l.startEnvironment(ctx, ProcessSpec{Env: spec.Env}), l.dir)
	if err != nil {
		return nil, err
	}
	term, err := startTerminal(prep.cmd, prep.launch, spec.Columns, spec.Rows)
	if err != nil {
		runCleanup(prep.cleanup)
		return nil, err
	}
	return newCleanedTerminal(term, prep.cleanup), nil
}

func terminalCommand(spec TerminalSpec, env []string, runsDir string) (preparedTerminal, error) {
	if len(env) == 0 {
		env = os.Environ()
	}
	mode := cmp.Or(spec.Sandbox.Mode, SandboxWorkspaceWrite)
	compiled, err := CompilePolicy(PolicyInput{
		Mode:          mode,
		Network:       spec.Sandbox.Network,
		Profile:       spec.Sandbox.Profile,
		Cwd:           spec.Dir,
		ExtraRoots:    spec.Sandbox.WritableRoots,
		DeniedSockets: spec.Sandbox.DeniedSockets,
		Env:           env,
	})
	if err != nil {
		return preparedTerminal{}, fmt.Errorf("runner: terminal policy: %w", err)
	}
	cleanEnv := withoutRunnerEnvironment(env)
	if compiled.Mode != SandboxOff {
		cleanEnv = withoutHomeEnvironment(cleanEnv)
	}
	cleanEnv = overlayEnvironment(cleanEnv, compiled.EnvOverrides)
	cleanEnv = overlayEnvironment(cleanEnv, []string{"TERM=xterm-256color"})
	cleanEnv = commandEnvironment(cleanEnv)
	launch := TerminalLaunch{Shell: interactiveShell(environmentValue(cleanEnv, shellVariable)), Sandbox: appliedSandbox(compiled.Mode)}
	cmd := exec.Command(launch.Shell)
	cmd.Dir = spec.Dir
	cmd.Env = cleanEnv
	sandboxDir, cleanup, err := terminalSandboxDir(runsDir, compiled.Mode)
	if err != nil {
		return preparedTerminal{}, fmt.Errorf("runner: terminal sandbox dir: %w", err)
	}
	if err := configureSandbox(cmd, sandboxDir, compiled.Sandbox()); err != nil {
		runCleanup(cleanup)
		return preparedTerminal{}, fmt.Errorf("runner: terminal sandbox: %w", err)
	}
	return preparedTerminal{cmd: cmd, launch: launch, cleanup: cleanup}, nil
}

func terminalSandboxDir(runsDir string, mode SandboxMode) (string, func(), error) {
	if mode == SandboxOff {
		return "", nil, nil
	}
	dir, err := os.MkdirTemp(runsDir, "terminal-*")
	if err != nil {
		return "", nil, err
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

func runCleanup(cleanup func()) {
	if cleanup != nil {
		cleanup()
	}
}

type cleanedTerminal struct {
	Terminal
	once    sync.Once
	cleanup func()
}

func newCleanedTerminal(term Terminal, cleanup func()) Terminal {
	if cleanup == nil {
		return term
	}
	ct := &cleanedTerminal{Terminal: term, cleanup: cleanup}
	go func() {
		<-term.Done()
		ct.once.Do(ct.cleanup)
	}()
	return ct
}

func (t *cleanedTerminal) Close() error {
	err := t.Terminal.Close()
	t.once.Do(t.cleanup)
	return err
}

func appliedSandbox(mode SandboxMode) SandboxMode {
	caps := HostCapabilities()
	switch mode {
	case SandboxOff:
		return SandboxOff
	case SandboxReadOnly:
		if !caps.Available || !slices.Contains(caps.Modes, SandboxReadOnly) {
			return SandboxOff
		}
		return SandboxReadOnly
	case SandboxWorkspaceWrite:
		if !caps.Available || !slices.Contains(caps.Modes, SandboxWorkspaceWrite) {
			return SandboxOff
		}
		return SandboxWorkspaceWrite
	}
	return SandboxOff
}
