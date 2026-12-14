package rpcserver

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type journalAttack struct {
	name, input, wantName string
	mirror                bool
	badSeq                int
}

func stoppedJournal(t *testing.T, r *rig, id string) string {
	t.Helper()
	if err := r.host.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.cfg.Journal.Close(); err != nil {
		t.Fatal(err)
	}
	return readFileText(t, filepath.Join(r.home, "sessions", id, "journal.jsonl"))
}

func (tc journalAttack) restart(t *testing.T, source *rig, id string, omit ...string) (*wireClient, *rig) {
	t.Helper()
	r := *source
	r.t = t
	r.home = t.TempDir()
	r.cfg.Config.Home = r.home
	r.cfg.Runner = func(_ context.Context, threadID, _ string) (runner.Runner, error) {
		return runner.NewLocal(filepath.Join(r.home, "sessions", threadID, "runs"))
	}
	t.Setenv("DAL_HOME", r.home)
	if err := os.CopyFS(r.home, os.DirFS(source.home)); err != nil {
		t.Fatal(err)
	}
	if !tc.mirror {
		omit = append(omit, "state.db", "state.db.bak")
	}
	for _, name := range omit {
		if err := os.RemoveAll(filepath.Join(r.home, name)); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(r.home, "sessions", id, "journal.jsonl")
	if err := os.WriteFile(path, []byte(tc.input), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := journal.Open(r.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r.cfg.Journal = store
	r.openHost()
	return r.connect(), &r
}

func exportedJournal(t *testing.T, c *wireClient, id string) rpc.Thread {
	t.Helper()
	var result rpc.ThreadExportResult
	c.ok(rpc.MethodThreadExport, rpc.ThreadExportParams{ThreadID: id, Format: "json"}, &result)
	var thread rpc.Thread
	if err := json.Unmarshal([]byte(result.Content), &thread); err != nil || thread.ID != id {
		t.Fatalf("export of %s returned %s: %v", id, result.Content, err)
	}
	return thread
}

func journalAttacks(t *testing.T, raw string) []journalAttack {
	t.Helper()
	middle := strings.Index(raw, `"middle"`)
	if middle < 0 {
		t.Fatal("missing middle rename")
	}
	prefix := raw[:strings.LastIndexByte(raw[:middle], '\n')+1]
	end := middle + strings.IndexByte(raw[middle:], '\n') + 1
	gap := prefix + raw[end:]
	last := strings.LastIndexByte(strings.TrimSuffix(raw, "\n"), '\n') + 1
	bad := strings.Count(prefix, "\n") + 1
	return []journalAttack{
		{"flipped", strings.Replace(raw, `"middle"`, `"Middle"`, 1), "prefix", false, bad},
		{"duplicate", raw[:end] + raw[len(prefix):], "middle", false, bad + 1},
		{"gap", gap, "prefix", false, bad},
		{"missingMirror", raw, "suffix", false, 0},
		{"torn", raw[:len(raw)-2], "middle", false, 0},
		{"missingNewline", raw[:len(raw)-1], "middle", false, 0},
		{"truncated", raw[:last], "suffix", true, 0},
		{"empty", "", "suffix", true, 0},
		{"mirroredGap", gap, "suffix", true, 0},
	}
}

func TestJournalDamageLimitsRPCExportAndWritesToVerifiedHistory(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	sibling := startThread(t, r, c, nil)
	id := startThread(t, r, c, nil)
	r.llm.push(llmReply{body: sseText("verified reply")}, llmReply{body: sseText("later reply")})
	first := startTurn(t, c, id, "verified question")
	c.await("turn/completed", nil)
	for _, name := range []string{"prefix", "middle"} {
		c.ok("thread/name/set", rpc.ThreadNameSetParams{ThreadID: id, Name: name}, nil)
	}
	startTurn(t, c, id, "later question")
	c.await("turn/completed", nil)
	c.ok("thread/name/set", rpc.ThreadNameSetParams{ThreadID: id, Name: "suffix"}, nil)
	raw := stoppedJournal(t, r, id)
	for _, tc := range journalAttacks(t, raw) {
		t.Run(tc.name, func(t *testing.T) {
			client, restored := tc.restart(t, r, id)
			thread := exportedJournal(t, client, id)
			if thread.Name != tc.wantName || len(thread.Turns) == 0 || thread.Turns[0].ID != first {
				t.Fatalf("want name %q and first turn %s, got name %q and turns %+v", tc.wantName, first, thread.Name, thread.Turns)
			}
			if tc.badSeq == 0 {
				tc.checkRepair(t, client, thread, restored.home, raw)
				return
			}
			tc.checkReadOnly(t, client, thread, restored.home)
			client.ok("thread/name/set", rpc.ThreadNameSetParams{ThreadID: sibling, Name: "still writable"}, nil)
			if got := exportedJournal(t, client, sibling).Name; got != "still writable" {
				t.Fatalf("sibling rename lost: %q", got)
			}
		})
	}
}

func (tc journalAttack) checkReadOnly(t *testing.T, c *wireClient, thread rpc.Thread, home string) {
	t.Helper()
	if thread.Status.Type != "systemError" || len(thread.Turns) != 1 {
		t.Fatalf("want only the verified turn and damage status, got %d turns and %s", len(thread.Turns), thread.Status.Type)
	}
	file := filepath.Join(home, "sessions", thread.ID, "journal.jsonl")
	before := readFileText(t, file)
	m := c.call("thread/name/set", rpc.ThreadNameSetParams{ThreadID: thread.ID, Name: "forbidden"})
	if m.Error == nil || !strings.Contains(m.Error.Message, fmt.Sprintf("damaged at seq %d", tc.badSeq)) {
		t.Fatalf("want damage at sequence %d, got %+v", tc.badSeq, m.Error)
	}
	if readFileText(t, file) != before {
		t.Fatal("rejected rename modified damaged journal")
	}
}

func (tc journalAttack) checkRepair(t *testing.T, c *wireClient, thread rpc.Thread, home, raw string) {
	t.Helper()
	if len(thread.Turns) != 2 || thread.Status.Type != "idle" {
		t.Fatalf("want two recovered turns and idle thread, got %d turns and %s", len(thread.Turns), thread.Status.Type)
	}
	if tc.wantName == "middle" {
		offset := strings.LastIndexByte(strings.TrimSuffix(raw, "\n"), '\n') + 1
		q := filepath.Join(home, "quarantine", fmt.Sprintf("%s-%d.bin", thread.ID, offset))
		if tail := readFileText(t, q); tail != tc.input[offset:] {
			t.Fatalf("wrong torn tail: %q", tail)
		}
		raw = raw[:offset]
	}
	if readFileText(t, filepath.Join(home, "sessions", thread.ID, "journal.jsonl")) != raw {
		t.Fatal("repaired bytes do not match the surviving records")
	}
	c.ok("thread/name/set", rpc.ThreadNameSetParams{ThreadID: thread.ID, Name: "writable"}, nil)
	if got := exportedJournal(t, c, thread.ID).Name; got != "writable" {
		t.Fatalf("repaired thread lost rename: %q", got)
	}
}

func TestJournalDamageUnknownExecOutcomeNeverRepeatsEffect(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	t.Setenv("HOME", r.home)
	writer := r.connect()
	r.llm.push(llmReply{body: sseCall("count-once", "exec", `{"command":"printf x >> counter"}`)}, llmReply{body: sseText("done")})
	id := startThread(t, r, writer, nil)
	startTurn(t, writer, id, "count")
	writer.await("turn/completed", nil)
	counter := filepath.Join(r.cwd, "counter")
	if got := readFileText(t, counter); got != "x" {
		t.Fatalf("first execution wrote %q", got)
	}
	raw := stoppedJournal(t, r, id)
	at := strings.Index(raw, `"tool.started"`)
	if at < 0 {
		t.Fatal("missing tool start")
	}
	r.llm.push(llmReply{body: sseText("recovered")})
	crash := journalAttack{input: raw[:at+strings.IndexByte(raw[at:], '\n')+1]}
	c, restored := crash.restart(t, r, id, filepath.Join("sessions", id, "runs"))
	var resumed rpc.ThreadResumeResponse
	c.ok("thread/resume", rpc.ThreadResumeParams{ThreadID: id}, &resumed)
	if resumed.Thread.Status.Type == "active" {
		c.await("turn/completed", nil)
	}
	if got := readFileText(t, counter); got != "x" {
		t.Fatalf("unknown command ran again: counter=%q", got)
	}
	checkInterruptedCall(t, restored, id)
}

func checkInterruptedCall(t *testing.T, r *rig, id string) {
	t.Helper()
	var outcomes []event.ToolCompleted
	for _, rec := range journalRecords(t, r, id) {
		if call, ok := rec.Event.(event.ToolCompleted); ok && call.CallID == "count-once" {
			outcomes = append(outcomes, call)
		}
	}
	if len(outcomes) != 1 || outcomes[0].OK || outcomes[0].Recovered != "interrupted" {
		t.Fatalf("want one interrupted failure, got %+v", outcomes)
	}
}
