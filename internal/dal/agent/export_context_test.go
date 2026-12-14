package agent

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestExportContextIsAFunctionOfItsHead(t *testing.T) {
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.CompactionKeepTokens = 1
		h.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 100_000}}
		h.cfg.Config.CompactionThreshold = 0.025
	})
	h.model.push(textWithInput(distinctProse("first-", 720), 1_000), textWithInput(distinctProse("second-", 600), 10_000), text("prefix summary"), text("future summary"), text("future answer"))
	thread := h.start()
	for _, input := range []string{"first prompt", "second prompt"} {
		h.submit(thread, input)
		h.waitIdle(thread)
	}
	if err := thread.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	content, head, err := thread.ExportContext(t.Context())
	if err != nil || !bytes.Contains(content, []byte("prefix summary")) {
		t.Fatalf("missing summary at head %d: %v", head, err)
	}
	h.submit(thread, distinctProse("later-", 12_000))
	h.waitIdle(thread)
	if n := compactionMarkers(h.events(thread.ID())); n != 2 {
		t.Fatalf("got %d compactions, want two", n)
	}
	replay := replayExportPrefix(t, h, thread.ID(), head)
	got, replayHead, err := replay.ExportContext(t.Context())
	if err != nil || replayHead != head || !bytes.Equal(got, content) {
		t.Fatalf("export changed after replay at %d, got head %d: %v", head, replayHead, err)
	}
}

func replayExportPrefix(t *testing.T, h *harness, id string, head uint64) *Thread {
	t.Helper()
	fresh := newHarness(t)
	err := h.journal.Replay(id, func(seq uint64, raw []byte) error {
		if seq > head {
			return nil
		}
		_, err := fresh.journal.Append(t.Context(), id, raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := fresh.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return thread
}

func TestExportContextAppendsNothing(t *testing.T) {
	judge := &effortJudge{}
	h := newHarness(t, judge.configure, func(h *harness) { h.cfg.Config.Reasoning = config.ReasoningAuto })
	thread := h.start()
	baseErr, err := ask(t.Context(), thread, func(a *actor) error { return a.establishBase(t.Context()) })
	if err != nil || baseErr != nil {
		t.Fatalf("base: %v, %v", err, baseErr)
	}
	assertExportReadOnly(t, h, thread, "")
	assertExportReadOnly(t, h, h.start(), "export: thread has no context yet")
	if h.model.count() != 0 || len(judge.states) != 0 {
		t.Fatal("export called the provider or effort judge")
	}
}

func assertExportReadOnly(t *testing.T, h *harness, thread *Thread, wantErr string) {
	t.Helper()
	before := h.journalBytes(thread.ID())
	status, err := thread.Status()
	if err != nil {
		t.Fatal(err)
	}
	_, head, err := thread.ExportContext(t.Context())
	if wantErr == "" {
		if err != nil {
			t.Fatalf("export head %d, want %d: %v", head, status.Head, err)
		}
	} else if err == nil || err.Error() != wantErr {
		t.Fatalf("export error %v, want %s", err, wantErr)
	}
	after, err := thread.Status()
	if err != nil || after.Head != status.Head || before != h.journalBytes(thread.ID()) {
		t.Fatalf("journal changed at %d: %v", status.Head, err)
	}
}

func TestExportContextMasksLaterSecret(t *testing.T) {
	h := newHarness(t, withCatalog(t))
	thread := h.start()
	const raw = "violet-spring-57291"
	h.model.push(text("done"))
	h.submit(thread, "remember "+raw)
	h.waitIdle(thread)
	if !strings.Contains(h.journalBytes(thread.ID()), raw) {
		t.Fatal("value not journaled")
	}
	if err := h.cfg.Auth.SetAPIKey("stub", raw); err != nil {
		t.Fatal(err)
	}
	content, _, err := thread.ExportContext(t.Context())
	if err != nil || bytes.Contains(content, []byte(raw)) || !bytes.Contains(content, []byte(h.cfg.Auth.Mask(raw))) {
		t.Fatalf("late secret not masked: %v", err)
	}
}

func TestExportContextMasksEscapedSecrets(t *testing.T) {
	h := newHarness(t, withCatalog(t))
	thread := h.start()
	var secrets []string
	for i, ch := range "\"\\/\b\f\n\r\t\x00\x01\x1f雪\u2028\U0001f30a" {
		secrets = append(secrets, fmt.Sprintf("violet-%d%cspring", i, ch))
	}
	h.model.push(text(strings.Join(secrets, " ")))
	h.submit(thread, "remember")
	h.waitIdle(thread)
	for i, secret := range secrets {
		if err := h.cfg.Auth.SetAPIKey("stub", secret); err != nil {
			t.Fatal(err)
		}
		content, _, err := thread.ExportContext(t.Context())
		want := strings.ReplaceAll(strings.Join(secrets, " "), secret, "{{secret:auth:stub}}")
		quoted, quoteErr := jsontext.AppendQuote(nil, want)
		if err != nil || quoteErr != nil || !jsontext.Value(content).IsValid() || !bytes.Contains(content, quoted) {
			t.Errorf("escape case %d: missing masked message: %v", i, err)
		}
	}
}
