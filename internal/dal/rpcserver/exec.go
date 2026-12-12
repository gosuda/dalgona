package rpcserver

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
)

const (
	execDefaultTimeoutMS = 600000
	execMaxTimeoutMS     = math.MaxInt64 / int64(time.Millisecond)
	execDefaultOutputCap = 1 << 20
	execMaxOutputCap     = 64 << 20
	execStreamChunkBytes = 1 << 20
	execMaxProcesses     = 16
)

type execProcKey struct {
	named bool
	id    string
}

type commandOutputDelta struct {
	processID  string
	data       []byte
	capReached bool
}

func (d commandOutputDelta) Encode(o *rpc.Writer) {
	o.Open()
	o.Str("processId", d.processID)
	o.Str("stream", "stdout")
	o.Str("deltaBase64", base64.StdEncoding.EncodeToString(d.data))
	o.Bool("capReached", d.capReached)
	o.Close()
}

type execParams struct {
	command            []string
	cwd                string
	env                map[string]*string
	timeoutMS          int
	hasTimeout         bool
	disableTimeout     bool
	outputCap          int
	hasOutputCap       bool
	disableOutputCap   bool
	processID          string
	streamStdoutStderr bool
	tty                bool
	streamStdin        bool
	size               bool
	hasSandboxPolicy   bool
	sandboxPolicy      string
}

type execMember func(p *execParams, d *jsontext.Decoder) error

var execMembers = map[string]execMember{
	"command":            readExecCommand,
	"cwd":                readExecString(func(p *execParams) *string { return &p.cwd }),
	"processId":          readExecString(func(p *execParams) *string { return &p.processID }),
	"env":                readExecEnv,
	"timeoutMs":          readExecLimit(func(p *execParams) (*int, *bool) { return &p.timeoutMS, &p.hasTimeout }),
	"outputBytesCap":     readExecLimit(func(p *execParams) (*int, *bool) { return &p.outputCap, &p.hasOutputCap }),
	"disableTimeout":     readExecBool(func(p *execParams) *bool { return &p.disableTimeout }),
	"disableOutputCap":   readExecBool(func(p *execParams) *bool { return &p.disableOutputCap }),
	"streamStdoutStderr": readExecBool(func(p *execParams) *bool { return &p.streamStdoutStderr }),
	"tty":                readExecBool(func(p *execParams) *bool { return &p.tty }),
	"streamStdin":        readExecBool(func(p *execParams) *bool { return &p.streamStdin }),
	"size":               readExecSize,
	"sandboxPolicy":      readExecSandboxPolicy,
}

func (p *execParams) member(name string, d *jsontext.Decoder) error {
	if read, ok := execMembers[name]; ok {
		return read(p, d)
	}
	return d.SkipValue()
}

func readExecStringStrict(d *jsontext.Decoder) (string, error) {
	t, ok, err := rpc.ReadToken(d, jsontext.KindString)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("expected a string")
	}
	return t.String(), nil
}

func readExecCommand(p *execParams, d *jsontext.Decoder) error {
	return rpc.ReadArray(d, func() error {
		v, err := readExecStringStrict(d)
		p.command = append(p.command, v)
		return err
	})
}

func readExecString(field func(p *execParams) *string) execMember {
	return func(p *execParams, d *jsontext.Decoder) error {
		v, err := readNullableString(d)
		*field(p) = v
		return err
	}
}

func readExecBool(field func(p *execParams) *bool) execMember {
	return func(p *execParams, d *jsontext.Decoder) error {
		if null, err := consumeNull(d); null || err != nil {
			return err
		}
		v, err := rpc.ReadBool(d)
		*field(p) = v
		return err
	}
}

func readExecLimit(field func(p *execParams) (*int, *bool)) execMember {
	return func(p *execParams, d *jsontext.Decoder) error {
		if null, err := consumeNull(d); null || err != nil {
			return err
		}
		v, err := rpc.ReadInt(d)
		value, set := field(p)
		*value, *set = v, true
		return err
	}
}

func readExecSize(p *execParams, d *jsontext.Decoder) error {
	if null, err := consumeNull(d); null || err != nil {
		return err
	}
	p.size = true
	return d.SkipValue()
}

func readExecEnv(p *execParams, d *jsontext.Decoder) error {
	if null, err := consumeNull(d); null || err != nil {
		return err
	}
	p.env = map[string]*string{}
	return rpc.ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		null, err := consumeNull(d)
		if err != nil {
			return err
		}
		if null {
			p.env[name] = nil
			return nil
		}
		v, err := rpc.ReadString(d)
		p.env[name] = &v
		return err
	})
}

func readExecSandboxPolicy(p *execParams, d *jsontext.Decoder) error {
	if null, err := consumeNull(d); null || err != nil {
		return err
	}
	p.hasSandboxPolicy = true
	return rpc.ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		if name != "type" {
			return d.SkipValue()
		}
		v, err := readExecStringStrict(d)
		p.sandboxPolicy = v
		return err
	})
}

func decodeExec(params jsontext.Value) (execParams, error) {
	var p execParams
	if err := decodeParams(params, p.member); err != nil {
		return p, err
	}
	if err := p.validateShape(); err != nil {
		return p, err
	}
	return p, p.validateLimits()
}

func (p execParams) validateShape() error {
	if err := p.validateCommand(); err != nil {
		return err
	}
	if err := p.validatePathsAndID(); err != nil {
		return err
	}
	if err := p.validateEnv(); err != nil {
		return err
	}
	if err := p.validateStreams(); err != nil {
		return err
	}
	return p.validateExclusive()
}

func (p execParams) validateCommand() error {
	if len(p.command) == 0 {
		return invalidParams("command must not be empty")
	}
	if p.command[0] == "" {
		return invalidParams("command[0] must not be empty")
	}
	for _, arg := range p.command {
		if strings.IndexByte(arg, 0) >= 0 {
			return invalidParams("command must not contain NUL")
		}
	}
	return nil
}

func (p execParams) validatePathsAndID() error {
	switch {
	case strings.IndexByte(p.cwd, 0) >= 0:
		return invalidParams("cwd must not contain NUL")
	case p.cwd != "" && !filepath.IsAbs(p.cwd):
		return invalidParams("cwd must be absolute")
	case strings.IndexByte(p.processID, 0) >= 0:
		return invalidParams("processId must not contain NUL")
	case len(p.processID) > rpc.IDLimit:
		return invalidParams(fmt.Sprintf("processId must not exceed %d bytes", rpc.IDLimit))
	}
	return nil
}

func (p execParams) validateEnv() error {
	for name, value := range p.env {
		if name == "" {
			return invalidParams("env name must not be empty")
		}
		if strings.ContainsRune(name, '=') || strings.IndexByte(name, 0) >= 0 {
			return invalidParams("env name must not contain = or NUL")
		}
		if value != nil && strings.IndexByte(*value, 0) >= 0 {
			return invalidParams("env value must not contain NUL")
		}
	}
	return nil
}

func (p execParams) validateStreams() error {
	switch {
	case p.tty:
		return invalidParams("tty is not supported")
	case p.streamStdin:
		return invalidParams("streamStdin is not supported")
	case p.size:
		return invalidParams("size needs tty")
	case p.streamStdoutStderr && p.processID == "":
		return invalidParams("streamStdoutStderr needs a processId")
	}
	return nil
}

func (p execParams) validateExclusive() error {
	switch {
	case p.hasTimeout && p.disableTimeout:
		return invalidParams("timeoutMs and disableTimeout exclude each other")
	case p.hasOutputCap && p.disableOutputCap:
		return invalidParams("outputBytesCap and disableOutputCap exclude each other")
	case p.hasSandboxPolicy && p.sandboxPolicy == "":
		return invalidParams("sandboxPolicy needs type")
	case p.hasSandboxPolicy:
		if _, err := sandboxPolicyMode(p.sandboxPolicy); err != nil {
			return err
		}
	}
	return nil
}

func (p execParams) validateLimits() error {
	if p.timeoutMS < 0 {
		return invalidParams("timeoutMs must not be negative")
	}
	if int64(p.timeoutMS) > execMaxTimeoutMS {
		return invalidParams(fmt.Sprintf("timeoutMs must not exceed %d", execMaxTimeoutMS))
	}
	if p.hasOutputCap && (p.outputCap < 1 || p.outputCap > execMaxOutputCap) {
		return invalidParams(fmt.Sprintf("outputBytesCap must be from 1 to %d", execMaxOutputCap))
	}
	return nil
}

func (p execParams) spec(defaultMode config.SandboxMode, cfg config.Config) agent.ExecSpec {
	mode := defaultMode
	if p.hasSandboxPolicy {
		if resolved, err := sandboxPolicyMode(p.sandboxPolicy); err == nil {
			mode = resolved
		}
	}
	return agent.ExecSpec{
		Argv: p.command, Dir: cmp.Or(p.cwd, cfg.Cwd), Env: p.env, Sandbox: mode,
		Timeout: p.timeout(), OutputCap: p.outputLimit(),
	}
}

func (p execParams) timeout() time.Duration {
	if p.disableTimeout {
		return 0
	}
	return time.Duration(cmp.Or(p.timeoutMS, execDefaultTimeoutMS)) * time.Millisecond
}

func (p execParams) outputLimit() int64 {
	if p.disableOutputCap {
		return 0
	}
	return int64(cmp.Or(p.outputCap, execDefaultOutputCap))
}

func (s *server) commandExec(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeExec(params)
	if err != nil {
		return nil, err
	}
	scoped, release := rpc.RequestScope(ctx)
	defer release()
	procCtx, cancel := context.WithCancel(scoped)
	defer cancel()
	id, err := newExecID()
	if err != nil {
		return nil, internalError(err)
	}
	key := execProcKey{named: p.processID != "", id: cmp.Or(p.processID, id)}
	if err = s.startProcess(key, cancel); err != nil {
		return nil, err
	}
	defer s.finishProcess(key)
	spec := p.spec(s.activeThreadSandbox(), s.host.Config())
	if p.streamStdoutStderr {
		spec.OnOutput = s.execOutputSink(p.processID)
	}
	result, err := s.host.Exec(procCtx, id, spec)
	return s.execResult(ctx, scoped, p, result, err)
}

func (s *server) execOutputSink(processID string) func([]byte) {
	return func(data []byte) {
		for len(data) > 0 {
			chunk := data[:min(len(data), execStreamChunkBytes)]
			s.send("command/exec/outputDelta", commandOutputDelta{processID: processID, data: chunk})
			data = data[len(chunk):]
		}
	}
}

func (s *server) execResult(ctx, scoped context.Context, p execParams, result agent.ExecResult, runErr error) (jsontext.Value, error) {
	if err := execCallError(ctx, scoped, runErr); err != nil {
		return nil, err
	}
	if p.streamStdoutStderr {
		if result.CapReached {
			s.send("command/exec/outputDelta", commandOutputDelta{processID: p.processID, capReached: true})
		}
		return rpc.Marshal(rpc.CommandExecResponse{ExitCode: result.ExitCode})
	}
	raw, err := rpc.Marshal(rpc.CommandExecResponse{ExitCode: result.ExitCode, Stdout: strings.ToValidUTF8(string(result.Output), "\uFFFD")})
	if err == nil && len(raw) >= rpc.FrameLimit {
		return nil, rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	return raw, err
}

func execCallError(ctx, scoped context.Context, runErr error) error {
	if ctx.Err() != nil {
		return internalError(ctx.Err())
	}
	if errors.Is(context.Cause(scoped), rpc.ErrRequestCancelled) {
		return rpc.NativeKind(rpc.ErrorCancelled)
	}
	if runErr != nil {
		return internalError(runErr)
	}
	return nil
}

func (s *server) commandExecTerminate(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	var id string
	seen := false
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if name != "processId" {
			return d.SkipValue()
		}
		seen = true
		v, err := readExecStringStrict(d)
		id = v
		return err
	})
	if err != nil {
		return nil, err
	}
	if !seen || id == "" {
		return nil, invalidParams("processId is required")
	}
	if strings.IndexByte(id, 0) >= 0 {
		return nil, invalidParams("processId must not contain NUL")
	}
	s.mu.Lock()
	cancel, running := s.procs[execProcKey{named: true, id: id}]
	s.mu.Unlock()
	if !running {
		return nil, invalidParams("unknown process " + id)
	}
	cancel()
	return emptyObject(), nil
}

func (s *server) startProcess(key execProcKey, cancel context.CancelFunc) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return invalidRequest("the connection is closing")
	}
	if s.procs == nil {
		s.procs = map[execProcKey]context.CancelFunc{}
	}
	if _, running := s.procs[key]; running {
		return invalidParams("process " + key.id + " is running")
	}
	if len(s.procs) >= execMaxProcesses {
		return invalidParams("too many running commands")
	}
	s.procs[key] = cancel
	s.tasks.Add(1)
	return nil
}

func (s *server) finishProcess(key execProcKey) {
	s.mu.Lock()
	delete(s.procs, key)
	s.tasks.Done()
	s.mu.Unlock()
}

func newExecID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("rpc: exec id: %w", err)
	}
	return "exec-" + hex.EncodeToString(raw[:]), nil
}
