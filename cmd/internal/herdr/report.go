package herdr

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/app"
)

const (
	resumeMaxArgs  = 64
	resumeMaxBytes = 8192
	bareChars      = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-."
	exitWait       = 500 * time.Millisecond
)

type runner func(ctx context.Context, binary string, args []string) ([]byte, error)

type sequence struct {
	mu   sync.Mutex
	last uint64
	now  func() time.Time
}

func (s *sequence) next() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = max(s.last+1, uint64(max(s.now().UnixNano(), 0)))
	return strconv.FormatUint(s.last, 10)
}

type reporter struct {
	product Product
	pane    string
	binary  string
	run     runner
	seq     *sequence
	logf    func(string, ...any)
	failed  sync.Once
	claimed bool
}

type commandOutput struct {
	buf bytes.Buffer
}

func (out *commandOutput) Write(data []byte) (int, error) {
	if len(data) > (64<<10)-out.buf.Len() {
		return 0, errors.New("herdr: command output exceeds 64 KiB")
	}
	return out.buf.Write(data)
}

func execute(ctx context.Context, binary string, args []string) ([]byte, error) {
	if filepath.Base(binary) == binary {
		path, err := filepath.Abs(binary)
		if err != nil {
			return nil, err
		}
		binary = path
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = exitWait
	var out commandOutput
	cmd.Stdout = &out
	if err := runCommand(cmd); err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

func (r *reporter) report(ctx context.Context, status app.Status) {
	state, message := herdrState(status.State)
	args := append([]string{"pane", "report-agent", r.pane}, r.identity()...)
	args = append(args, "--state", state)
	if message != "" {
		args = append(args, "--message", message)
	}
	args = append(args, "--seq", r.seq.next(), "--agent-session-id", sessionID(status))
	if resume := r.resume(status.Remote, status.ThreadID); validResume(resume) {
		args = append(append(args, "--"), resume...)
	}
	r.claimed = true
	r.call(ctx, args)
}

func (r *reporter) release(ctx context.Context) {
	if !r.claimed {
		return
	}
	args := append([]string{"pane", "release-agent", r.pane}, r.identity()...)
	r.call(ctx, append(args, "--seq", r.seq.next()))
}

func (r *reporter) subagentPane(ctx context.Context, childID, cwd string) {
	if !bareWord(childID) {
		r.fail(fmt.Errorf("herdr: subagent thread %q is not a bare word", childID))
		return
	}
	output, err := r.run(ctx, r.binary, []string{"pane", "split", r.pane, "--direction", "right", "--cwd", cwd, "--no-focus"})
	if err != nil {
		r.fail(fmt.Errorf("herdr split: %w", err))
		return
	}
	paneID, err := splitPaneID(output)
	if err != nil {
		r.fail(err)
		return
	}
	r.call(ctx, []string{"pane", "run", paneID, strings.Join(r.resume("", childID), " ")})
}

func (r *reporter) identity() []string {
	return []string{"--source", string(r.product), "--agent", string(r.product)}
}

func (r *reporter) resume(remote, threadID string) []string {
	switch {
	case r.product == Dal:
		return []string{string(Dal), "--resume", threadID}
	case remote != "":
		return []string{string(Dalgona), "--remote", remote, "--resume", threadID}
	default:
		return []string{string(Dalgona), "--local", "--resume", threadID}
	}
}

func (r *reporter) call(ctx context.Context, args []string) {
	if _, err := r.run(ctx, r.binary, args); err != nil {
		r.fail(fmt.Errorf("herdr %s: %w", args[1], err))
	}
}

func (r *reporter) fail(err error) {
	r.failed.Do(func() { r.logf("herdr: command failed", "error", err) })
}

func sessionID(status app.Status) string {
	if status.Remote == "" {
		return status.ThreadID
	}
	return "remote:" + strconv.Itoa(len(status.Remote)) + ":" + status.Remote + status.ThreadID
}

func herdrState(state string) (string, string) {
	switch state {
	case "running":
		return "working", ""
	case "awaiting approval":
		return "blocked", "Approval required"
	case "awaiting input":
		return "blocked", "Answer required"
	default:
		return "idle", ""
	}
}

func validResume(argv []string) bool {
	if len(argv) == 0 || len(argv) > resumeMaxArgs || !bareWord(argv[0]) {
		return false
	}
	size := 0
	for _, arg := range argv {
		size += len(arg)
		if size > resumeMaxBytes || !utf8.ValidString(arg) || strings.ContainsFunc(arg, refusedInResume) {
			return false
		}
	}
	return true
}

func refusedInResume(r rune) bool {
	return r == '\'' || unicode.IsControl(r)
}

func bareWord(word string) bool {
	return word != "" && word[0] != '-' && strings.Trim(word, bareChars) == ""
}

func splitPaneID(data []byte) (string, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(data))
	for _, field := range [...]string{"result", "pane", "pane_id"} {
		if err := seekField(decoder, field); err != nil {
			return "", fmt.Errorf("herdr split response: %w", err)
		}
	}
	token, err := decoder.ReadToken()
	if err != nil {
		return "", fmt.Errorf("herdr split response: %w", err)
	}
	if token.Kind() != jsontext.KindString {
		return "", errors.New("herdr split response: pane_id is not a string")
	}
	id := token.String()
	if id == "" {
		return "", errors.New("herdr split response: pane_id is empty")
	}
	if err := finishSplitResponse(decoder); err != nil {
		return "", fmt.Errorf("herdr split response: %w", err)
	}
	return id, nil
}

func seekField(decoder *jsontext.Decoder, want string) error {
	token, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	if token.Kind() != jsontext.KindBeginObject {
		return errors.New("expected an object")
	}
	for {
		name, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		if name.Kind() == jsontext.KindEndObject {
			return fmt.Errorf("missing field %q", want)
		}
		if name.String() == want {
			return nil
		}
		if err := decoder.SkipValue(); err != nil {
			return err
		}
	}
}

func finishSplitResponse(decoder *jsontext.Decoder) error {
	for decoder.StackDepth() > 0 {
		if _, err := decoder.ReadToken(); err != nil {
			return err
		}
	}
	_, err := decoder.ReadToken()
	if err == nil {
		return errors.New("unexpected trailing value")
	}
	if !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
