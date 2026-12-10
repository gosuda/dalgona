package orchestrate_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	corescript "github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type toolFunc func(ctx context.Context, name string, args jsontext.Value) (jsontext.Value, error)

type judgeFunc func(ctx context.Context, req corescript.JudgeRequest) (jsontext.Value, error)

type fakeScriptJournal struct {
	mu         sync.Mutex
	starts     map[string]corescript.RunStart
	records    map[string]map[int]corescript.Recorded
	tool       toolFunc
	judge      judgeFunc
	attempts   int
	executed   int
	judged     int
	killBefore int
	killDuring int
	kill       context.CancelFunc
	logs       []string
	completed  map[string]corescript.Outcome
}

func newScriptJournal(fn toolFunc) *fakeScriptJournal {
	return &fakeScriptJournal{starts: map[string]corescript.RunStart{}, records: map[string]map[int]corescript.Recorded{}, tool: fn}
}

func (j *fakeScriptJournal) Started(start corescript.RunStart) (corescript.RunStart, *corescript.Outcome, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if pinned, ok := j.starts[start.ID]; ok {
		return pinned, nil, nil
	}
	j.starts[start.ID] = start
	return start, nil, nil
}

func (j *fakeScriptJournal) Lookup(run string, n int) (corescript.Recorded, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	rec, ok := j.records[run][n]
	return rec, ok
}

func (j *fakeScriptJournal) put(slot corescript.Slot, rec corescript.Recorded) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.records[slot.Run] == nil {
		j.records[slot.Run] = map[int]corescript.Recorded{}
	}
	j.records[slot.Run][slot.N] = rec
}

func (j *fakeScriptJournal) Record(slot corescript.Slot, result jsontext.Value) error {
	j.put(slot, corescript.Recorded{Op: slot.Op, ArgsSHA: slot.ArgsSHA, Result: result})
	return nil
}

func (j *fakeScriptJournal) Completed(run string, outcome corescript.Outcome) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, started := j.starts[run]; !started {
		return errors.New("completed a run that never started: " + run)
	}
	if j.completed == nil {
		j.completed = map[string]corescript.Outcome{}
	}
	j.completed[run] = outcome
	return nil
}

func (j *fakeScriptJournal) attempt() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.attempts++
	return j.attempts
}

func (j *fakeScriptJournal) CallTool(ctx context.Context, slot corescript.Slot, name string, args jsontext.Value) (jsontext.Value, error) {
	n := j.attempt()
	if n == j.killBefore {
		j.kill()
		return nil, ctx.Err()
	}
	j.put(slot, corescript.Recorded{Op: slot.Op, ArgsSHA: slot.ArgsSHA, Interrupted: true})
	if n == j.killDuring {
		j.kill()
		return nil, ctx.Err()
	}
	j.mu.Lock()
	j.executed++
	j.mu.Unlock()
	value, err := j.tool(ctx, name, args)
	rec := corescript.Recorded{Op: slot.Op, ArgsSHA: slot.ArgsSHA, Result: value}
	if err != nil {
		rec.Result = nil
		rec.Error = err.Error()
		rec.Denied = errors.Is(err, corescript.ErrDenied)
	}
	j.put(slot, rec)
	return value, err
}

func (j *fakeScriptJournal) Spawn(_ context.Context, slot corescript.Slot, prompt string, _ corescript.SpawnOpts) (string, error) {
	id := "child-" + prompt
	value, err := jsontext.AppendQuote(nil, id)
	if err != nil {
		return "", err
	}
	j.put(slot, corescript.Recorded{Op: slot.Op, ArgsSHA: slot.ArgsSHA, Result: value})
	return id, nil
}

func (j *fakeScriptJournal) Wait(_ context.Context, ids []string) ([]string, error) {
	texts := make([]string, len(ids))
	for i, id := range ids {
		texts[i] = "final:" + id
	}
	return texts, nil
}

func (j *fakeScriptJournal) Judge(ctx context.Context, _ corescript.Slot, req corescript.JudgeRequest) (jsontext.Value, error) {
	j.mu.Lock()
	j.judged++
	j.mu.Unlock()
	return j.judge(ctx, req)
}

func (j *fakeScriptJournal) Log(_, msg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.logs = append(j.logs, msg)
}

func echoTool(_ context.Context, name string, args jsontext.Value) (jsontext.Value, error) {
	return jsontext.Value(`{"tool":"` + name + `","args":` + string(args) + `}`), nil
}

type pluginReply struct {
	InvocationID string         `json:"invocation_id"`
	Status       string         `json:"status"`
	Value        jsontext.Value `json:"value"`
	Error        *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Stage   string `json:"stage"`
	} `json:"error"`
	Prints struct {
		Lines     []string `json:"lines"`
		Truncated bool     `json:"truncated"`
	} `json:"prints"`
}

func decodePluginReply(t *testing.T, result tool.Result) pluginReply {
	t.Helper()
	var out pluginReply
	if err := json.Unmarshal(result.Output, &out); err != nil {
		t.Fatalf("decode reply %s: %v", result.Output, err)
	}
	return out
}

func runEval(ctx context.Context, t *testing.T, eval *corescript.Eval, id, args string) pluginReply {
	t.Helper()
	result, err := eval.Run(ctx, tool.Call{ID: id, Name: corescript.EvalName, Args: jsontext.Value(args)}, tool.Env{})
	if err != nil {
		t.Fatalf("eval run: %v", err)
	}
	got := decodePluginReply(t, result)
	if result.OK != (got.Status == "completed") {
		t.Fatalf("result OK = %v for status %s", result.OK, got.Status)
	}
	return got
}

func pluginSpecs(names ...string) []tool.Spec {
	out := make([]tool.Spec, len(names))
	for i, name := range names {
		out[i] = tool.Spec{Name: name, Description: "Run " + name + ".\nSecond line."}
	}
	return out
}

var pluginThreadTools = pluginSpecs("read", "search", "patch", "exec", "web_fetch", "task", "todo", "mcp__docs__lookup", "eval")

func writePlugin(t *testing.T, home, name, src string) {
	t.Helper()
	dir := filepath.Join(home, "plugins")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

func loadPlugins(t *testing.T, files map[string]string) *orchestrate.Plugins {
	t.Helper()
	home := t.TempDir()
	for name, src := range files {
		writePlugin(t, home, name, src)
	}
	plugins, err := orchestrate.LoadPlugins(home)
	if err != nil {
		t.Fatal(err)
	}
	return plugins
}
