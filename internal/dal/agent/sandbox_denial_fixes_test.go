package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	exectool "github.com/gosuda/dalgona/internal/dal/tool/exec"
)

func TestBackgroundPollDenialSkipsRootGrantAndRetry(t *testing.T) {
	t.Parallel()
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, withAvailableSandbox(config.ApprovalAuto))
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	settings, err := thread.Settings()
	if err != nil {
		t.Fatal(err)
	}
	w := &worker{t: thread, settings: settings, turnID: "t-poll"}
	exitCode := 1
	diag := runner.DenialDiagnosis{
		BlockedDir: outside,
		RawPath:    filepath.Join(outside, "out.txt"),
		Hint:       "[sandbox] write blocked outside writable roots",
	}
	metaBytes, err := (runner.DenialMeta{Diagnosis: diag}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	orig := tool.Result{
		OK:       false,
		Output:   []byte("permission denied\n" + diag.Hint),
		ExitCode: &exitCode,
		Meta:     metaBytes,
	}
	p := &prepared{
		call:  event.ToolCall{ID: "c-poll", Name: "exec"},
		class: tool.ClassExec,
		args:  jsontext.Value(`{"action":"poll","job_id":"job-1"}`),
	}
	env := tool.Env{Sandbox: runner.Sandbox{Mode: runner.SandboxWorkspaceWrite}}
	got, retryTee, retryErr := w.recoverExecDenial(t.Context(), p, env, orig)
	if retryErr != nil || retryTee != nil {
		t.Fatalf("recoverExecDenial(poll) = tee:%v err:%v, want nil/nil", retryTee, retryErr)
	}
	if string(got.Output) != string(orig.Output) {
		t.Fatalf("poll output changed: got %q want %q", got.Output, orig.Output)
	}
	if prompts := pendingSandboxQuestions(updates); len(prompts) != 0 {
		t.Fatalf("poll denial offered root grant prompt: %+v", prompts)
	}
}

func TestDenialMetaMasksSecretsBeforeJournaling(t *testing.T) {
	t.Parallel()
	const secret = "sk-super-secret-sandbox-token-99999"
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`sk-super-secret-[a-z0-9-]+`})
	if err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(outside, secret, "out.txt")
	scripted := &denialScriptRunner{
		blockedDir: outside,
		denialText: "touch: cannot touch '" + secretPath + "': Permission denied\n",
	}
	h := newHarness(t, withAvailableSandbox(config.ApprovalAuto), func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Decider = &countingDecider{}
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			inner, runErr := h.runner(ctx, id, name)
			scripted.Runner = inner
			return scripted, runErr
		}
	})
	thread := h.start()
	h.model.push(calls(call{id: "c-secret", name: "exec", args: `{"command":` + strconv.Quote("touch "+secretPath) + `}`}), text("done"))
	h.submit(thread, "trigger secret denial")
	h.waitIdle(thread)
	done := completedOutputs(h.events(thread.ID()))["c-secret"]
	if strings.Contains(string(done.Meta), secret) {
		t.Fatalf("journaled ToolCompleted.Meta leaked secret: %s", done.Meta)
	}
	if strings.Contains(done.Output, secret) {
		t.Fatalf("journaled ToolCompleted.Output leaked secret: %s", done.Output)
	}
	if sandboxDenialFromMeta(done.Meta) == nil {
		t.Fatalf("expected masked sandbox_denial metadata, got %s", done.Meta)
	}
}

func TestDenialMetaMasksEscapedFieldsAndKeepsExtensions(t *testing.T) {
	t.Parallel()
	const secret = "token-123456789"
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`token-[0-9]+`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	w := &worker{t: h.start()}
	const original = `{
		"trace":{"steps":[true,null,{"sandbox_denial":"nested"}]},
		"sandbox\u005fdenial":{
			"kind":"mxc-denial","blocked_dir":"/token-123456789",
			"raw\u005fpath":"/token-123456789/file\"name",
			"hint":"[sandbox] denied\ntoken-123456789","extension":{"code":7}
		},
		"elapsed_ms":2.5
	}`
	p := &prepared{call: event.ToolCall{ID: "c-mixed", Name: "exec"}, tool: exectool.New(), class: tool.ClassExec}
	done, err := w.completion(t.Context(), p, tool.Result{Meta: jsontext.Value(original)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(done.Meta, []byte(secret)) {
		t.Fatal("unmasked denial in the completion metadata")
	}
	want := jsontext.Value(strings.ReplaceAll(original, secret, store.Mask(secret)))
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if err := done.Meta.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(done.Meta, want) {
		t.Fatalf("completion changed fields beyond the masked paths and hint: got %s, want %s", done.Meta, want)
	}
}

func TestDenialMetaRejectsAmbiguousOrMalformedDiagnosis(t *testing.T) {
	t.Parallel()
	w := &worker{t: newHarness(t).start()}
	p := &prepared{call: event.ToolCall{ID: "c-malformed", Name: "exec"}, tool: exectool.New(), class: tool.ClassExec}
	for _, raw := range []string{
		`{"sandbox\u005fdenial":{}}`,
		`{"sandbox_denial":{"hint":"blocked"}}`,
		`{"sandbox_denial":{"kind":null,"hint":"blocked"}}`,
		`{"sandbox_denial":{"kind":"denied"}}`,
		`{"sandbox_denial":{"kind":"denied","hint":null}}`,
		`{"sandbox_denial":{"kind":"denied","hint":"blocked","blocked_dir":false}}`,
		`{"sandbox_denial":{"kind":"denied","hint":"blocked","raw_path":null}}`,
		`{"sandbox_denial":{"kind":"denied","hint":"blocked","h\u0069nt":"other"}}`,
		`{"sandbox_denial":{"kind":"denied","hint":"blocked"}} {}`,
	} {
		result := tool.Result{Meta: jsontext.Value(raw)}
		if diag := sandboxDenialFromResult(result, runner.Sandbox{}); diag != nil {
			t.Fatalf("recovered a denial from malformed metadata %s: %+v", raw, diag)
		}
		if _, err := w.completion(t.Context(), p, result, nil); err == nil {
			t.Fatalf("accepted malformed denial metadata for journaling: %s", raw)
		}
	}
}

func TestDenialMetaDecodesProducerEncoding(t *testing.T) {
	t.Parallel()
	for _, diag := range []runner.DenialDiagnosis{
		{Hint: "[sandbox] denied"},
		{Kind: "mxc-denial", RawPath: "/opt/blocked/x", Hint: "[sandbox] denied"},
		{Kind: "filesystem-or-sandbox-denied", BlockedDir: "/opt/blocked", RawPath: "/opt/blocked/x", Hint: "[sandbox] denied"},
	} {
		meta, err := (runner.DenialMeta{Diagnosis: diag}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		if got := sandboxDenialFromMeta(meta); got == nil || *got != diag {
			t.Fatalf("decode(%s) = %+v, want %+v", meta, got, diag)
		}
	}
}

type storedOutputRunner struct {
	runner.Runner
	outputs map[string]storedProcRecord
}

type storedProcRecord struct {
	path string
	data []byte
	exit *runner.Exit
}

func (r *storedOutputRunner) Read(_ context.Context, id string, offset int64) (runner.Output, error) {
	rec, ok := r.outputs[id]
	if !ok {
		return runner.Output{}, runner.ErrProcessNotFound
	}
	if offset >= int64(len(rec.data)) {
		return runner.Output{Next: int64(len(rec.data)), Exit: rec.exit, Path: rec.path}, nil
	}
	return runner.Output{Data: rec.data[offset:], Next: int64(len(rec.data)), Exit: rec.exit, Path: rec.path}, nil
}

func (r *storedOutputRunner) ReadPage(_ context.Context, id string, offset, limit int64) (runner.Output, error) {
	rec, ok := r.outputs[id]
	if !ok {
		return runner.Output{}, runner.ErrProcessNotFound
	}
	if offset >= int64(len(rec.data)) {
		return runner.Output{Next: int64(len(rec.data)), Exit: rec.exit, Path: rec.path}, nil
	}
	end := min(offset+limit, int64(len(rec.data)))
	return runner.Output{Data: rec.data[offset:end], Next: end, Exit: rec.exit, Path: rec.path}, nil
}

func TestStoredExecOutputPreservesDenialHintInlineAndSpill(t *testing.T) {
	t.Parallel()
	const hint = "[sandbox] write to /opt/blocked was denied"
	metaBytes := []byte(`{"sandbox_denial":{"kind":"filesystem-or-sandbox-denied","blocked_dir":"/opt/blocked","hint":"[sandbox] write to /opt/blocked was denied"}}`)
	t.Run("inline stored output reload preserves hint", func(t *testing.T) {
		t.Parallel()
		raw := []byte("touch: /opt/blocked/x: Permission denied\n")
		out, spill := runStoredCompletionCase(t, "c-inline", raw, metaBytes)
		if spill != nil {
			t.Fatalf("expected inline output, got spill %+v", spill)
		}
		if !strings.Contains(out, hint) {
			t.Fatalf("inline completion dropped sandbox hint: %q", out)
		}
	})
	t.Run("large stored output spill preserves hint", func(t *testing.T) {
		t.Parallel()
		raw := append(bytes.Repeat([]byte("a"), event.MaxInlineBytes+1024), []byte("\ntouch: /opt/blocked/x: Permission denied\n")...)
		out, spill := runStoredCompletionCase(t, "c-spill", raw, metaBytes)
		if spill == nil {
			t.Fatal("expected spill for oversized exec output")
		}
		if !strings.Contains(out, hint) {
			t.Fatalf("spilled completion dropped sandbox hint: %q", out)
		}
	})
}

func runStoredCompletionCase(t *testing.T, callID string, raw []byte, metaBytes []byte) (string, *event.Spill) {
	t.Helper()
	outPath := filepath.Join(t.TempDir(), callID+".out")
	if err := os.WriteFile(outPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	exitCode := 1
	rec := storedProcRecord{path: outPath, data: raw, exit: &runner.Exit{Code: exitCode}}
	h := newHarness(t, func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			inner, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return &storedOutputRunner{Runner: inner, outputs: map[string]storedProcRecord{callID: rec}}, nil
		}
	})
	thread := h.start()
	settings, err := thread.Settings()
	if err != nil {
		t.Fatal(err)
	}
	w := &worker{t: thread, settings: settings, turnID: "t1"}
	execTool := exectool.New()
	p := &prepared{call: event.ToolCall{ID: callID, Name: "exec"}, tool: execTool, class: tool.ClassExec}
	res := tool.Result{
		OK:                  false,
		Output:              append(append([]byte{}, raw...), append([]byte{'\n'}, []byte("[sandbox] write to /opt/blocked was denied")...)...),
		Path:                outPath,
		ObservedOutputBytes: int64(len(raw)),
		ExitCode:            &exitCode,
		Meta:                jsontext.Value(metaBytes),
	}
	done, err := w.completion(t.Context(), p, res, nil)
	if err != nil {
		t.Fatalf("completion: %v", err)
	}
	return done.Output, done.Spill
}

func seedCrashGrantOutputs(t *testing.T) map[string]storedProcRecord {
	t.Helper()
	dir := t.TempDir()
	origPath := filepath.Join(dir, "c1.out")
	grantPath := filepath.Join(dir, "c1-grant.out")
	origBytes := []byte("permission denied on original attempt\n")
	grantBytes := []byte("granted retry succeeded\n")
	if err := os.WriteFile(origPath, origBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grantPath, grantBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]storedProcRecord{
		"c1":       {path: origPath, data: origBytes, exit: &runner.Exit{Code: 1}},
		"c1-grant": {path: grantPath, data: grantBytes, exit: &runner.Exit{Code: 0}},
	}
}

func TestGrantRetryProcessIdentityPersistsAcrossCrashRecovery(t *testing.T) {
	t.Parallel()
	records := seedCrashGrantOutputs(t)
	h := newHarness(t, func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			inner, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return &storedOutputRunner{Runner: inner, outputs: records}, nil
		}
	})
	thread := h.start()
	id := thread.ID()
	args := jsontext.Value(`{"command":"touch /outside/a.txt"}`)
	if _, err := thread.appendEvents(t.Context(),
		event.TurnStarted{TurnID: "turn-crash"},
		event.UserMessage{ItemID: "u1", TurnID: "turn-crash", Text: "run it", Kind: string(InputPrompt)},
		event.AssistantMessage{
			ItemID:     "a1",
			TurnID:     "turn-crash",
			ToolCalls:  []event.ToolCall{{ID: "c1", Name: "exec", Args: args}},
			StopReason: "tool_calls",
		},
		event.ToolStarted{CallID: "c1", TurnID: "turn-crash", Tool: "exec", Class: "exec", Args: args},
		event.ToolProcessBound{CallID: "c1", ProcessID: "c1-grant"},
	); err != nil {
		t.Fatal(err)
	}
	if err := thread.Close(); err != nil {
		t.Fatal(err)
	}
	h.model.push(text("recovered after grant"))
	resumed, err := h.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(resumed)
	assertRecoveredGrantResult(t, completedOutputs(h.events(id))["c1"])
}

func assertRecoveredGrantResult(t *testing.T, done event.ToolCompleted) {
	t.Helper()
	if !done.OK || done.ExitCode == nil || *done.ExitCode != 0 || !strings.Contains(done.Output, "granted retry succeeded") {
		t.Fatalf("recovered c1 = %+v, want OK exit 0 with grant output", done)
	}
	if done.Recovered != recoveredReplay {
		t.Fatalf("recovered c1 Recovered = %q, want %q", done.Recovered, recoveredReplay)
	}
}
