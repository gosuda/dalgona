package exec

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type Tool struct {
	grace    time.Duration
	killWait time.Duration
	jobsMu   sync.Mutex
	jobs     *JobTable
}

func New() *Tool { return NewWithJobs(NewJobTable()) }

func NewWithJobs(jobs *JobTable) *Tool {
	if jobs == nil {
		jobs = NewJobTable()
	}
	return &Tool{grace: 5 * time.Second, jobs: jobs}
}

func (t *Tool) Spec() tool.Spec {
	return tool.Spec{
		Name:        "exec",
		Description: "Run a non-interactive shell command, or manage lease-bound background jobs with background/lease_ms/action/job_id. Use escalate only after a sandbox denial. Declined calls return their reason so you can change course.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"command":{"type":"string"},"cwd":{"type":"string"},"timeout_ms":{"type":"integer"},"escalate":{"type":"boolean"},"justification":{"type":"string"},"background":{"type":"boolean"},"lease_ms":{"type":"integer"},"action":{"type":"string","enum":["start","poll","stop","list"]},"job_id":{"type":"string"}}}`),
		Keep:        tool.KeepTail,
	}
}

func (t *Tool) Class() tool.Class { return tool.ClassExec }

func (t *Tool) Run(ctx context.Context, call tool.Call, env tool.Env) (tool.Result, error) {
	args, err := parseArgs(call.Args)
	if err != nil {
		return tool.Result{}, err
	}
	if env.Runner == nil {
		return tool.Result{Failure: tool.FailureInternal}, errors.New("exec: runner is required")
	}
	if res, handled, bgErr := t.runBackgroundAction(ctx, args); handled {
		return res, bgErr
	}
	spec, err := buildProcessSpec(args, call.ID, env)
	if err != nil {
		return tool.Result{}, err
	}
	if args.background {
		return t.startBackground(ctx, env.Runner, spec, args.command, args.lease)
	}
	if err := env.Runner.Start(ctx, spec); err != nil {
		return startFailure(ctx, err)
	}
	return t.wait(ctx, env.Runner, spec, args.timeout)
}

func (t *Tool) runBackgroundAction(ctx context.Context, args arguments) (tool.Result, bool, error) {
	switch args.action {
	case "poll":
		res, err := t.pollBackground(ctx, args)
		return res, true, err
	case "stop":
		res, err := t.stopBackground(ctx, args.jobID)
		return res, true, err
	case "list":
		return t.listBackground(), true, nil
	default:
		return tool.Result{}, false, nil
	}
}

func buildProcessSpec(args arguments, callID string, env tool.Env) (runner.ProcessSpec, error) {
	command := args.command
	if env.Masker != nil {
		unmasked, unmaskErr := env.Masker.UnmaskStrict(command)
		if unmaskErr != nil {
			return runner.ProcessSpec{}, fmt.Errorf("exec: secret placeholder cannot be restored: %w", unmaskErr)
		}
		command = unmasked
	}
	sandbox := env.Sandbox
	if args.escalate {
		sandbox = runner.Sandbox{Mode: runner.SandboxOff}
	}
	cwd, err := commandDirectory(args.cwd, env, sandbox.Mode)
	if err != nil {
		return runner.ProcessSpec{}, err
	}
	return runner.ProcessSpec{
		ID:      effectiveJobID(args, callID),
		Argv:    shellArgvFor(env.Runner, command),
		Dir:     cwd,
		Sandbox: sandbox,
	}, nil
}

func startFailure(ctx context.Context, err error) (tool.Result, error) {
	if errors.Is(err, runner.ErrProcessKillGuard) {
		return tool.Result{OK: false, Output: []byte("refused: process-kill guard prevents signaling daemon or parent")}, nil
	}
	if errors.Is(err, runner.ErrSandboxDowngrade) {
		return tool.Result{}, fmt.Errorf("exec: start: %w", err)
	}
	return tool.Result{Failure: tool.MachineryFailure(ctx, err)}, fmt.Errorf("exec: start: %w", err)
}

type arguments struct {
	command    string
	cwd        string
	timeout    time.Duration
	escalate   bool
	background bool
	lease      time.Duration
	action     string
	jobID      string
}

func parseArgs(raw jsontext.Value) (arguments, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.ReadToken()
	if err != nil {
		return arguments{}, fmt.Errorf("exec: read arguments: %w", err)
	}
	if start.Kind() != '{' {
		return arguments{}, errors.New("exec: arguments must be an object")
	}
	result := arguments{timeout: 600 * time.Second}
	for decoder.PeekKind() != '}' {
		nameTok, err := decoder.ReadToken()
		if err != nil {
			return arguments{}, fmt.Errorf("exec: read argument name: %w", err)
		}
		name := nameTok.String()
		val, err := decoder.ReadValue()
		if err != nil {
			return arguments{}, fmt.Errorf("exec: read argument value: %w", err)
		}
		if err := applyArgField(name, val, &result); err != nil {
			return arguments{}, err
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return arguments{}, fmt.Errorf("exec: read argument end: %w", err)
	}
	if err := validateArgs(result); err != nil {
		return arguments{}, err
	}
	return result, nil
}

func validateArgs(result arguments) error {
	switch result.action {
	case "", "start":
		if result.command == "" {
			return errors.New("exec: command is required")
		}
	case "poll", "stop":
		if result.jobID == "" {
			return fmt.Errorf("exec: %s requires job_id", result.action)
		}
	case "list":
	default:
		return fmt.Errorf("exec: unknown action %q", result.action)
	}
	return nil
}

func applyArgField(name string, val []byte, result *arguments) error {
	switch name {
	case "command", "cwd", "timeout_ms":
		return applyExecutionField(name, val, result)
	case "escalate", "justification":
		return applyEscalationField(name, val, result)
	case "background", "lease_ms", "action", "job_id":
		return applyBackgroundField(name, val, result)
	}
	return nil
}

func applyBackgroundField(name string, val []byte, result *arguments) error {
	switch name {
	case "background":
		flag, err := parseBool(val)
		if err != nil {
			return fmt.Errorf("exec: invalid background: %w", err)
		}
		result.background = flag
	case "lease_ms":
		if err := setLease(result, val); err != nil {
			return fmt.Errorf("exec: invalid lease_ms: %w", err)
		}
	case "action":
		text, err := stringValue(val)
		if err != nil {
			return fmt.Errorf("exec: invalid action: %w", err)
		}
		result.action = text
	case "job_id":
		text, err := stringValue(val)
		if err != nil {
			return fmt.Errorf("exec: invalid job_id: %w", err)
		}
		result.jobID = text
	}
	return nil
}

func applyExecutionField(name string, val []byte, result *arguments) error {
	switch name {
	case "command":
		text, err := stringValue(val)
		if err != nil {
			return fmt.Errorf("exec: invalid command: %w", err)
		}
		result.command = text
	case "cwd":
		text, err := stringValue(val)
		if err != nil {
			return fmt.Errorf("exec: invalid cwd: %w", err)
		}
		result.cwd = text
	case "timeout_ms":
		if err := setTimeout(result, val); err != nil {
			return fmt.Errorf("exec: invalid timeout_ms: %w", err)
		}
	}
	return nil
}

func applyEscalationField(name string, val []byte, result *arguments) error {
	switch name {
	case "escalate":
		flag, err := parseBool(val)
		if err != nil {
			return fmt.Errorf("exec: invalid escalate: %w", err)
		}
		result.escalate = flag
	case "justification":
		if _, err := stringValue(val); err != nil {
			return fmt.Errorf("exec: invalid justification: %w", err)
		}
	}
	return nil
}

func setTimeout(result *arguments, value []byte) error {
	milliseconds, err := strconv.ParseInt(string(value), 10, 64)
	if err != nil {
		return fmt.Errorf("parse timeout: %w", err)
	}
	if milliseconds <= 0 || milliseconds > (1<<63-1)/int64(time.Millisecond) {
		return errors.New("timeout_ms must be positive and representable")
	}
	result.timeout = time.Duration(milliseconds) * time.Millisecond
	return nil
}

func commandDirectory(argument string, env tool.Env, mode runner.SandboxMode) (string, error) {
	if argument == "" {
		return execBaseDir(env)
	}
	base, err := execBaseDir(env)
	if err != nil {
		return "", err
	}
	candidate := resolveExecDir(argument, base)
	if mode == "" {
		mode = runner.SandboxWorkspaceWrite
	}
	if mode != runner.SandboxWorkspaceWrite {
		return candidate, nil
	}
	if !insideWritableRoots(env, candidate) {
		return "", fmt.Errorf("exec: cwd %q is outside the writable roots", candidate)
	}
	return candidate, nil
}

func execBaseDir(env tool.Env) (string, error) {
	if env.Cwd != "" {
		if filepath.IsAbs(env.Cwd) {
			return env.Cwd, nil
		}
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("exec: working directory: %w", err)
		}
		return filepath.Join(cwd, env.Cwd), nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("exec: working directory: %w", err)
	}
	return cwd, nil
}

func resolveExecDir(argument string, base string) string {
	if filepath.IsAbs(argument) {
		return filepath.Clean(argument)
	}
	return filepath.Join(base, argument)
}

func insideWritableRoots(env tool.Env, candidate string) bool {
	base, err := execBaseDir(env)
	if err != nil {
		return false
	}
	target := resolveExistingLink(candidate)
	for _, root := range writableRoots(env, base) {
		if withinRoot(root, target) {
			return true
		}
	}
	return false
}

func writableRoots(env tool.Env, base string) []string {
	roots := make([]string, 0, len(env.Sandbox.WritableRoots)+1)
	if env.Cwd != "" {
		roots = append(roots, resolveExistingLink(base))
	}
	for _, root := range env.Sandbox.WritableRoots {
		if !filepath.IsAbs(root) {
			root = filepath.Join(base, root)
		}
		roots = append(roots, resolveExistingLink(root))
	}
	return roots
}

func withinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func resolveExistingLink(path string) string {
	suffix := ""
	for current := path; ; current = filepath.Dir(current) {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(real, suffix)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		suffix = filepath.Join(filepath.Base(current), suffix)
	}
}

const execOutputKeep = 64 * 1024

type waitState struct {
	tail   []byte
	total  int64
	offset int64
	path   string
}

func (s *waitState) appendOutput(data []byte) {
	s.total += int64(len(data))
	keep := data
	if len(keep) > execOutputKeep {
		keep = keep[len(keep)-execOutputKeep:]
	}
	s.tail = append(s.tail, keep...)
	if len(s.tail) > execOutputKeep {
		copy(s.tail, s.tail[len(s.tail)-execOutputKeep:])
		s.tail = s.tail[:execOutputKeep]
	}
}

func (s *waitState) take(out runner.Output) {
	s.appendOutput(out.Data)
	s.offset = out.Next
	s.path = out.Path
}

func projectBounded(tail []byte, total int64, spill string) string {
	if total <= execOutputKeep {
		return string(tail)
	}
	window := trimTailStart(tail)
	return string(window) + "\n[output truncated: " + strconv.FormatInt(total, 10) + " bytes total; full output: " + spill + "; page it with read offset/limit]"
}

func trimTailStart(data []byte) []byte {
	index := 0
	for index < len(data) && index < utf8.UTFMax-1 && !utf8.RuneStart(data[index]) {
		index++
	}
	return data[index:]
}

func (t *Tool) wait(ctx context.Context, run runner.Runner, spec runner.ProcessSpec, timeout time.Duration) (tool.Result, error) {
	id := spec.ID
	timeoutErr := fmt.Errorf("exec: timed out after %s", timeout)
	waitCtx, cancel := context.WithTimeoutCause(ctx, timeout, timeoutErr)
	defer cancel()
	state := waitState{}
	delay := 10 * time.Millisecond
	for {
		current, readErr := runner.ReadProcessPage(waitCtx, run, id, state.offset, runner.MaxProcessPageBytes)
		if readErr != nil {
			failure := tool.MachineryFailure(waitCtx, readErr)
			result, err := t.terminate(ctx, run, id, state, timeoutCauseOr(readErr, waitCtx, ctx))
			result.Failure = failure
			return result, err
		}
		more := len(current.Data) == runner.MaxProcessPageBytes && current.Next > state.offset
		state.take(current)
		if more {
			continue
		}
		if current.Exit != nil {
			result := projectedResult(state, current.Exit)
			attachSandboxDenial(&result, current.Exit, state.tail, spec.Sandbox)
			return result, nil
		}
		sleepErr := sleep(waitCtx, delay)
		if sleepErr != nil {
			if cause := context.Cause(waitCtx); cause != nil {
				sleepErr = cause
			}
			return t.terminate(ctx, run, id, state, sleepErr)
		}
		delay = min(delay*2, 100*time.Millisecond)
	}
}

type sandboxDenialMeta struct {
	Denial *runner.DenialDiagnosis `json:"sandbox_denial"`
}

func attachSandboxDenial(result *tool.Result, exit *runner.Exit, outputTail []byte, sandbox runner.Sandbox) {
	if exit == nil || exit.Code == 0 {
		return
	}
	diag := runner.ClassifyDenial(exit.Code, outputTail, sandbox)
	if diag == nil || diag.Hint == "" {
		return
	}
	if len(result.Output) == 0 {
		result.Output = []byte(diag.Hint)
	} else {
		result.Output = append(result.Output, '\n')
		result.Output = append(result.Output, diag.Hint...)
	}
	if encoded, err := json.Marshal(sandboxDenialMeta{Denial: diag}); err == nil {
		result.Meta = jsontext.Value(encoded)
	}
}

func timeoutCauseOr(readErr error, waitCtx context.Context, parent context.Context) error {
	if parent.Err() != nil {
		return readErr
	}
	if waitCtx.Err() == nil {
		return readErr
	}
	if !errors.Is(readErr, context.DeadlineExceeded) && !errors.Is(readErr, context.Canceled) {
		return readErr
	}
	return context.Cause(waitCtx)
}

const (
	cancelTermGrace = 500 * time.Millisecond
	cancelKillWait  = time.Second
	exitPollDelay   = 20 * time.Millisecond
	rpcOpTimeout    = time.Second
)

func (t *Tool) terminate(ctx context.Context, run runner.Runner, id string, state waitState, cause error) (tool.Result, error) {
	termErr := signalProcess(ctx, run, id, runner.SignalTerm)
	current, waitErr := t.awaitExit(ctx, run, id, state.offset, termErr)
	if current.Path != "" {
		waitErr = errors.Join(waitErr, state.drainExit(ctx, run, id, current))
	}
	if ctxErr := context.Cause(ctx); ctxErr != nil && !errors.Is(cause, ctxErr) {
		cause = errors.Join(cause, ctxErr)
	}
	result := projectedResult(state, current.Exit)
	result.OK = false
	return result, errors.Join(cause, termErr, waitErr)
}

func (s *waitState) drainExit(ctx context.Context, run runner.Runner, id string, out runner.Output) error {
	drainCtx, cancel := exitWaitContext(ctx, 5*time.Second, cancelKillWait)
	defer cancel()
	for {
		more := out.Exit != nil && len(out.Data) == runner.MaxProcessPageBytes && out.Next > s.offset
		s.take(out)
		if !more {
			return nil
		}
		next, err := readOnce(drainCtx, run, id, s.offset)
		if err != nil {
			return err
		}
		out = next
	}
}

var errNoExit = errors.New("exec: process did not report an exit after SIGKILL")

func (t *Tool) awaitExit(ctx context.Context, run runner.Runner, id string, offset int64, termErr error) (runner.Output, error) {
	grace := cmp.Or(t.grace, 5*time.Second)
	waitCtx, cancel := exitWaitContext(ctx, grace, cancelTermGrace)
	defer cancel()
	for {
		current, readErr := readOnce(waitCtx, run, id, offset)
		if readErr == nil && current.Exit != nil {
			return current, nil
		}
		if termErr != nil || waitCtx.Err() != nil || sleep(waitCtx, exitPollDelay) != nil {
			return t.killAndAwait(ctx, run, id, offset)
		}
	}
}

func (t *Tool) killAndAwait(ctx context.Context, run runner.Runner, id string, offset int64) (runner.Output, error) {
	killErr := signalProcess(context.WithoutCancel(ctx), run, id, runner.SignalKill)
	killWait := cmp.Or(t.killWait, 5*time.Second)
	waitCtx, cancel := exitWaitContext(ctx, killWait, cancelKillWait)
	defer cancel()
	for {
		current, readErr := readOnce(waitCtx, run, id, offset)
		if readErr == nil && current.Exit != nil {
			return current, killErr
		}
		if waitCtx.Err() != nil || sleep(waitCtx, exitPollDelay) != nil {
			return current, errors.Join(killErr, readErr, exitWaitFailure(ctx))
		}
	}
}

func exitWaitContext(ctx context.Context, normal, canceled time.Duration) (context.Context, context.CancelFunc) {
	if ctx.Err() != nil {
		return context.WithTimeout(context.WithoutCancel(ctx), min(normal, canceled))
	}
	return context.WithTimeout(ctx, normal)
}

func exitWaitFailure(ctx context.Context) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return errNoExit
}

func opContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx.Err() != nil {
		return context.WithTimeout(context.WithoutCancel(ctx), timeout)
	}
	return context.WithTimeout(ctx, timeout)
}

func readOnce(ctx context.Context, run runner.Runner, id string, offset int64) (runner.Output, error) {
	readCtx, cancel := opContext(ctx, rpcOpTimeout)
	defer cancel()
	return runner.ReadProcessPage(readCtx, run, id, offset, runner.MaxProcessPageBytes)
}

func signalProcess(ctx context.Context, run runner.Runner, id string, signal runner.Signal) error {
	sigCtx, cancel := opContext(ctx, rpcOpTimeout)
	defer cancel()
	if err := run.Signal(sigCtx, id, signal); err != nil {
		return fmt.Errorf("exec: signal %d: %w", signal, err)
	}
	return nil
}

func projectedResult(state waitState, exit *runner.Exit) tool.Result {
	projection := projectBounded(state.tail, state.total, state.path)
	result := tool.Result{
		Output: []byte(projection), Path: state.path, ObservedOutputBytes: max(state.total, state.offset),
		OutputTruncated: state.total > execOutputKeep,
	}
	if exit != nil {
		result.OK = exit.Code == 0
		result.ExitCode = new(int)
		*result.ExitCode = exit.Code
	}
	return result
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("exec: wait: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

func shellArgvFor(run runner.Runner, command string) []string {
	return shellArgvForHost(run, runtime.GOOS, command)
}

func shellArgvForHost(run runner.Runner, hostGOOS, command string) []string {
	type remoteHost interface{ RemoteHost() bool }
	if host, ok := run.(remoteHost); ok && host.RemoteHost() {
		return []string{"sh", "-c", command}
	}
	if hostGOOS == "windows" {
		return runner.WindowsShellArgv(command)
	}
	return []string{"sh", "-c", command}
}

func stringValue(value []byte) (string, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(value))
	token, err := decoder.ReadToken()
	if err != nil {
		return "", fmt.Errorf("read string: %w", err)
	}
	if token.Kind() != '"' {
		return "", errors.New("expected string")
	}
	return token.String(), nil
}

func parseBool(value []byte) (bool, error) {
	switch strings.TrimSpace(string(value)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errors.New("expected boolean")
	}
}

var _ tool.Tool = (*Tool)(nil)
